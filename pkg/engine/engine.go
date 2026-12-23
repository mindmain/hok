// Package engine orchestrates lock-free Snapshot reads, coordinated trigger dispatch,
// bounded hop execution, subflows, atomic hot-reloads, and graceful shutdown draining.
package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/mindmain/hok/pkg/compiler"
	"github.com/mindmain/hok/pkg/coord/memcoord"
	"github.com/mindmain/hok/pkg/registry"
	"github.com/mindmain/hok/pkg/spi"
)

const (
	// DefaultMaxSubflowDepth caps nested subflow recursion depth.
	DefaultMaxSubflowDepth = 8
	// DefaultMaxHops is used if a trigger policy omits MaxHops.
	DefaultMaxHops = 15
)

// Option configures an Engine instance.
type Option func(*Engine)

// WithCoordinator overrides the default in-memory Coordinator.
func WithCoordinator(c spi.Coordinator) Option {
	return func(e *Engine) {
		if c != nil {
			e.coord = c
		}
	}
}

// WithObserver configures a RunObserver to receive lifecycle and reload events.
func WithObserver(obs spi.RunObserver) Option {
	return func(e *Engine) {
		e.obs = obs
	}
}

// WithEnv supplies an immutable environment map snapshot exposed to expressions as "env".
func WithEnv(env map[string]string) Option {
	return func(e *Engine) {
		e.env = maps.Clone(env)
	}
}

// WithMaxSubflowDepth sets the maximum allowed nested subflow recursion depth.
func WithMaxSubflowDepth(depth int) Option {
	return func(e *Engine) {
		if depth > 0 {
			e.maxSubflowDepth = depth
		}
	}
}

// WithDryRun enables or disables dry-run mode for runs executed by the Engine.
func WithDryRun(enabled bool) Option {
	return func(e *Engine) {
		e.dryRun = enabled
	}
}

// Engine executes compiled event-driven graphs against an atomically swapped Snapshot.
type Engine struct {
	reg             *registry.Registry
	comp            *compiler.Compiler
	coord           spi.Coordinator
	obs             spi.RunObserver
	env             map[string]string
	maxSubflowDepth int
	dryRun          bool

	snapshot atomic.Pointer[compiler.Snapshot]

	lifecycleMu sync.RWMutex
	closed      bool
	wg          sync.WaitGroup

	reloadMu       sync.Mutex
	activeTriggers []spi.LifecycleTrigger

	baseCtx    context.Context
	baseCancel context.CancelFunc
}

// New constructs an Engine bound to reg.
// If WithEnv is omitted, New snapshots the current process environment.
func New(reg *registry.Registry, opts ...Option) (*Engine, error) {
	if reg == nil {
		return nil, fmt.Errorf("engine.New: registry must not be nil")
	}
	baseCtx, baseCancel := context.WithCancel(context.Background())
	e := &Engine{
		reg:             reg,
		comp:            compiler.New(),
		coord:           memcoord.New(),
		maxSubflowDepth: DefaultMaxSubflowDepth,
		baseCtx:         baseCtx,
		baseCancel:      baseCancel,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(e)
		}
	}
	if e.env == nil {
		e.env = snapshotOSEnv()
	}
	return e, nil
}

// Snapshot returns the currently active immutable Snapshot (or nil if never loaded).
func (e *Engine) Snapshot() *compiler.Snapshot {
	return e.snapshot.Load()
}

// DryRun reports whether the Engine is configured to execute runs in dry-run mode.
func (e *Engine) DryRun() bool {
	return e.dryRun
}

// Reload loads resources from store, compiles a fresh Snapshot off-thread, and swaps it
// atomically only if compilation and lifecycle trigger startup succeed.
// In-flight runs continue executing against the Snapshot captured when triggered.
func (e *Engine) Reload(ctx context.Context, store spi.RawResourceStore) error {
	if store == nil {
		return fmt.Errorf("engine.Reload: store must not be nil")
	}

	e.reloadMu.Lock()
	defer e.reloadMu.Unlock()

	if e.isClosed() {
		return spi.ErrEngineClosed
	}

	resources, err := store.Load(ctx)
	if err != nil {
		e.emit(ctx, spi.RunEvent{Type: spi.EventReloadFailed, Err: err, Message: "load store failed"})
		return fmt.Errorf("reload load store: %w", err)
	}

	nextSnap, err := e.comp.Compile(ctx, resources, e.reg)
	if err != nil {
		e.emit(ctx, spi.RunEvent{Type: spi.EventReloadFailed, Err: err, Message: "compile snapshot failed"})
		return fmt.Errorf("reload compile: %w", err)
	}

	newLifecycle := make([]spi.LifecycleTrigger, 0)
	for _, rt := range nextSnap.Routes {
		lt, ok := rt.(spi.LifecycleTrigger)
		if !ok {
			continue
		}
		//nolint:contextcheck // lifecycle triggers outlive Reload and bind to engine lifecycle baseCtx
		if err := lt.Start(e.baseCtx, e.TriggerDispatch()); err != nil {
			for _, started := range newLifecycle {
				_ = started.Stop(ctx)
			}
			e.emit(ctx, spi.RunEvent{Type: spi.EventReloadFailed, RouteID: rt.ID(), Err: err, Message: "start lifecycle trigger failed"})
			return fmt.Errorf("reload start trigger %s: %w", rt.ID(), err)
		}
		newLifecycle = append(newLifecycle, lt)
	}

	prevLifecycle := e.activeTriggers
	e.activeTriggers = newLifecycle
	e.snapshot.Store(nextSnap)

	for _, prev := range prevLifecycle {
		if err := prev.Stop(ctx); err != nil {
			e.emit(ctx, spi.RunEvent{Type: spi.EventReloadFailed, Err: err, Message: "stop previous lifecycle trigger failed"})
		}
	}

	sum := nextSnap.Summary()
	e.emit(ctx, spi.RunEvent{
		Type:    spi.EventReloadSucceeded,
		Message: fmt.Sprintf("funcs=%d actions=%d nodes=%d routes=%d", sum.Funcs, sum.Actions, sum.Nodes, sum.Routes),
	})
	return nil
}

// Trigger resolves routeRef against the active Snapshot and dispatches event.
func (e *Engine) Trigger(ctx context.Context, routeRef string, event spi.TriggerEvent) (spi.TriggerAck, error) {
	snap := e.snapshot.Load()
	if snap == nil {
		return spi.TriggerAck{}, spi.ErrNoSnapshot
	}
	rt, err := snap.ResolveRoute(routeRef)
	if err != nil {
		return spi.TriggerAck{}, err
	}
	return e.dispatch(ctx, snap, rt, event)
}

// dispatch implements spi.TriggerDispatch for LifecycleTrigger implementations using qualified route IDs.
func (e *Engine) dispatchByID(ctx context.Context, routeID spi.QualifiedID, event spi.TriggerEvent) (spi.TriggerAck, error) {
	snap := e.snapshot.Load()
	if snap == nil {
		return spi.TriggerAck{}, spi.ErrNoSnapshot
	}
	rt, ok := snap.Route(routeID)
	if !ok {
		return spi.TriggerAck{}, fmt.Errorf("%w: %s", spi.ErrRouteNotFound, routeID)
	}
	return e.dispatch(ctx, snap, rt, event)
}

// Compile-time check that *Engine satisfies spi.TriggerDispatch via dispatchAdapter.
type triggerDispatchAdapter struct {
	engine *Engine
}

func (a triggerDispatchAdapter) Trigger(ctx context.Context, routeID spi.QualifiedID, event spi.TriggerEvent) (spi.TriggerAck, error) {
	return a.engine.dispatchByID(ctx, routeID, event)
}

func (e *Engine) TriggerDispatch() spi.TriggerDispatch {
	return triggerDispatchAdapter{engine: e}
}

func (e *Engine) dispatch(
	ctx context.Context,
	snap *compiler.Snapshot,
	rt spi.CompiledTrigger,
	event spi.TriggerEvent,
) (spi.TriggerAck, error) {
	triggerData := normalizeTriggerEvent(event)
	initEnv := spi.EvalEnv{
		Trigger: triggerData,
		Env:     maps.Clone(e.env),
		DryRun:  e.dryRun,
	}

	allowed, err := rt.EvalGuard(initEnv)
	if err != nil {
		e.emit(ctx, spi.RunEvent{Type: spi.EventRunRejected, RouteID: rt.ID(), Err: err, Message: "guard eval error"})
		return spi.TriggerAck{}, fmt.Errorf("route %s guard: %w", rt.ID(), err)
	}
	if !allowed {
		e.emit(ctx, spi.RunEvent{Type: spi.EventRunRejected, RouteID: rt.ID(), Err: spi.ErrGuardRejected, Message: "guard rejected"})
		return spi.TriggerAck{}, spi.ErrGuardRejected
	}

	lockKey, err := rt.EvalLockKey(initEnv)
	if err != nil {
		e.emit(ctx, spi.RunEvent{Type: spi.EventRunRejected, RouteID: rt.ID(), Err: err, Message: "lock_key eval error"})
		return spi.TriggerAck{}, fmt.Errorf("route %s lock_key: %w", rt.ID(), err)
	}

	policy := rt.ConcurrencyPolicy()
	ticket, err := e.coord.Admit(rt.ID(), policy)
	if err != nil {
		e.emit(ctx, spi.RunEvent{Type: spi.EventRunRejected, RouteID: rt.ID(), Err: err, Message: "queue full"})
		return spi.TriggerAck{}, err
	}

	runID := newRunID()

	// Guard closed check and wg.Add(1) under lifecycleMu.RLock to prevent races with Shutdown.
	e.lifecycleMu.RLock()
	if e.closed {
		e.lifecycleMu.RUnlock()
		ticket.Release()
		return spi.TriggerAck{}, spi.ErrEngineClosed
	}
	e.wg.Add(1)
	e.lifecycleMu.RUnlock()

	mode := rt.ResponseMode()
	e.emit(ctx, spi.RunEvent{Type: spi.EventRunAccepted, RunID: runID, RouteID: rt.ID(), Message: mode})

	if mode == "async" {
		done := make(chan spi.RunOutcome, 1)
		go func() {
			defer e.wg.Done()
			defer close(done)

			lease, acqErr := e.coord.Acquire(e.baseCtx, rt.ID(), policy, ticket, lockKey)
			if acqErr != nil {
				outcome := spi.RunOutcome{RunID: runID, RouteID: rt.ID(), Err: acqErr}
				e.emit(e.baseCtx, spi.RunEvent{Type: spi.EventRunFailed, RunID: runID, RouteID: rt.ID(), Err: acqErr})
				done <- outcome
				return
			}
			defer lease.Release()

			outcome := e.executeRun(e.baseCtx, snap, rt, runID, triggerData)
			done <- outcome
		}()

		return spi.TriggerAck{
			RunID:    runID,
			RouteID:  rt.ID(),
			Accepted: true,
			Mode:     mode,
			Done:     done,
		}, nil
	}

	// Sync mode inherits caller ctx values/deadlines and cancels early if engine shuts down.
	defer e.wg.Done()
	runCtx, cancel := context.WithCancel(ctx)
	//nolint:contextcheck // link engine shutdown cancellation to caller-derived runCtx
	stopAfter := context.AfterFunc(e.baseCtx, cancel)
	defer func() {
		stopAfter()
		cancel()
	}()

	done := make(chan spi.RunOutcome, 1)
	lease, acqErr := e.coord.Acquire(runCtx, rt.ID(), policy, ticket, lockKey)
	if acqErr != nil {
		outcome := spi.RunOutcome{RunID: runID, RouteID: rt.ID(), Err: acqErr}
		done <- outcome
		close(done)
		e.emit(runCtx, spi.RunEvent{Type: spi.EventRunFailed, RunID: runID, RouteID: rt.ID(), Err: acqErr})
		return spi.TriggerAck{
			RunID:    runID,
			RouteID:  rt.ID(),
			Accepted: true,
			Mode:     mode,
			Outcome:  &outcome,
			Done:     done,
		}, acqErr
	}
	defer lease.Release()

	outcome := e.executeRun(runCtx, snap, rt, runID, triggerData)
	done <- outcome
	close(done)
	return spi.TriggerAck{
		RunID:    runID,
		RouteID:  rt.ID(),
		Accepted: true,
		Mode:     mode,
		Outcome:  &outcome,
		Done:     done,
	}, outcome.Err
}

// Shutdown stops accepting new triggers, stops active lifecycle triggers, and waits for
// in-flight runs to finish up to ctx's deadline before canceling their contexts.
func (e *Engine) Shutdown(ctx context.Context) error {
	e.lifecycleMu.Lock()
	if !e.closed {
		e.closed = true
	}
	e.lifecycleMu.Unlock()

	e.reloadMu.Lock()
	triggers := e.activeTriggers
	e.activeTriggers = nil
	e.reloadMu.Unlock()

	var stopErr error
	for _, lt := range triggers {
		if err := lt.Stop(ctx); err != nil {
			stopErr = errors.Join(stopErr, fmt.Errorf("stop lifecycle trigger: %w", err))
		}
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		e.wg.Wait()
	}()

	select {
	case <-done:
		e.baseCancel()
		return stopErr
	case <-ctx.Done():
		e.baseCancel()
		return errors.Join(stopErr, ctx.Err())
	}
}

func (e *Engine) isClosed() bool {
	e.lifecycleMu.RLock()
	defer e.lifecycleMu.RUnlock()
	return e.closed
}

func (e *Engine) emit(ctx context.Context, ev spi.RunEvent) {
	if e.obs == nil {
		return
	}
	if e.dryRun {
		ev.DryRun = true
	}
	if ev.Time.IsZero() {
		ev.Time = time.Now().UTC()
	}
	e.obs.OnEvent(ctx, ev)
}

func normalizeTriggerEvent(ev spi.TriggerEvent) spi.TriggerData {
	headers := make(map[string]string, len(ev.Headers))
	for k, v := range ev.Headers {
		headers[strings.ToLower(k)] = v
	}
	return spi.TriggerData{
		Headers: headers,
		Query:   maps.Clone(ev.Query),
		Body:    ev.Body,
		RawBody: ev.RawBody,
		Method:  ev.Method,
		Path:    ev.Path,
		Source:  ev.Source,
	}
}

func snapshotOSEnv() map[string]string {
	raw := os.Environ()
	env := make(map[string]string, len(raw))
	for _, entry := range raw {
		k, v, ok := strings.Cut(entry, "=")
		if ok {
			env[k] = v
		}
	}
	return env
}

func newRunID() string {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.New().String()
	}
	return id.String()
}
