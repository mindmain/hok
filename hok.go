// Package hok provides the high-level embedding facade for the hok polymorphic
// event-driven execution graph engine. Specialized extension contracts and
// pluggable drivers live under pkg/*.
package hok

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/mindmain/hok/pkg/compiler"
	"github.com/mindmain/hok/pkg/engine"
	"github.com/mindmain/hok/pkg/observe/multiobs"
	"github.com/mindmain/hok/pkg/registry"
	"github.com/mindmain/hok/pkg/spi"
	"github.com/mindmain/hok/pkg/stdlib"
	execaction "github.com/mindmain/hok/pkg/stdlib/actions/exec"
	"github.com/mindmain/hok/pkg/stdlib/actions/gofunc"
	"github.com/mindmain/hok/pkg/store/memory"
	"github.com/mindmain/hok/pkg/store/yamlstore"
)

// Engine is the high-level runtime handle for compiling, reloading, triggering,
// serving over HTTP, and gracefully shutting down an execution graph.
type Engine struct {
	inner *engine.Engine
}

// New constructs an Engine configured with the built-in stdlib drivers by default
// (unless WithRegistry is supplied) plus any registered Go callbacks, custom drivers,
// observers, coordinator, and environment snapshot.
func New(opts ...Option) (*Engine, error) {
	cfg := buildConfig(opts...)
	reg, err := buildRegistry(cfg)
	if err != nil {
		return nil, err
	}

	var engOpts []engine.Option
	if cfg.coord != nil {
		engOpts = append(engOpts, engine.WithCoordinator(cfg.coord))
	}
	switch len(cfg.observers) {
	case 0:
	case 1:
		engOpts = append(engOpts, engine.WithObserver(cfg.observers[0]))
	default:
		engOpts = append(engOpts, engine.WithObserver(multiobs.New(cfg.observers...)))
	}
	if cfg.envSet {
		engOpts = append(engOpts, engine.WithEnv(cfg.env))
	}
	if cfg.maxSubflowDepth > 0 {
		engOpts = append(engOpts, engine.WithMaxSubflowDepth(cfg.maxSubflowDepth))
	}
	if cfg.dryRun {
		engOpts = append(engOpts, engine.WithDryRun(true))
	}

	inner, err := engine.New(reg, engOpts...)
	if err != nil {
		return nil, err
	}
	return &Engine{inner: inner}, nil
}

// Open constructs an Engine and immediately loads and compiles store.
// If loading or compilation fails, the Engine is shut down before returning the error.
func Open(ctx context.Context, store RawResourceStore, opts ...Option) (*Engine, error) {
	eng, err := New(opts...)
	if err != nil {
		return nil, err
	}
	if err := eng.Reload(ctx, store); err != nil {
		if shutErr := eng.Shutdown(context.WithoutCancel(ctx)); shutErr != nil {
			return nil, errors.Join(err, shutErr)
		}
		return nil, err
	}
	return eng, nil
}

// OpenYAML constructs an Engine and compiles resources from YAML basePaths and overlayPaths.
func OpenYAML(ctx context.Context, basePaths, overlayPaths []string, opts ...Option) (*Engine, error) {
	return Open(ctx, YAMLStore(basePaths, overlayPaths...), opts...)
}

// Compile loads store and compiles an immutable Snapshot without starting runtime goroutines.
func Compile(ctx context.Context, store RawResourceStore, opts ...Option) (*Snapshot, error) {
	if store == nil {
		return nil, fmt.Errorf("hok.Compile: store must not be nil")
	}
	cfg := buildConfig(opts...)
	reg, err := buildRegistry(cfg)
	if err != nil {
		return nil, err
	}
	resources, err := store.Load(ctx)
	if err != nil {
		return nil, fmt.Errorf("load resources: %w", err)
	}
	snap, err := compiler.New().Compile(ctx, resources, reg)
	if err != nil {
		return nil, fmt.Errorf("compile failed: %w", err)
	}
	return snap, nil
}

// ValidateYAML loads YAML basePaths and overlayPaths and compiles a Snapshot to verify
// all schemas, expressions, functions, references, and route collisions.
func ValidateYAML(ctx context.Context, basePaths, overlayPaths []string, opts ...Option) (*Snapshot, error) {
	return Compile(ctx, YAMLStore(basePaths, overlayPaths...), opts...)
}

// YAMLStore returns a RawResourceStore backed by YAML files, directories, and ordered overlays.
func YAMLStore(basePaths []string, overlayPaths ...string) RawResourceStore {
	return yamlstore.New(basePaths, overlayPaths...)
}

// MemoryStore returns a thread-safe in-memory store initialized with resources.
func MemoryStore(resources ...RawResource) *memory.Store {
	return memory.New(resources...)
}

// ChainStores merges multiple RawResourceStore layers in order so later layers override
// matching (Namespace, Kind, ID) entries from earlier layers.
func ChainStores(stores ...RawResourceStore) RawResourceStore {
	return memory.Chain(stores...)
}

// NewResource constructs a RawResource using strict JSON spec decoding.
func NewResource(namespace string, kind ResourceKind, driverType, id string, spec any) RawResource {
	return memory.NewResource(namespace, kind, driverType, id, spec)
}

// Reload loads resources from store, compiles a fresh Snapshot off-thread, and swaps it atomically.
func (e *Engine) Reload(ctx context.Context, store RawResourceStore) error {
	return e.inner.Reload(ctx, store)
}

// ReloadYAML reloads resources from YAML basePaths and ordered overlayPaths.
func (e *Engine) ReloadYAML(ctx context.Context, basePaths, overlayPaths []string) error {
	return e.inner.Reload(ctx, YAMLStore(basePaths, overlayPaths...))
}

// ReloadResources atomically reloads the Engine from an explicit slice of RawResources.
func (e *Engine) ReloadResources(ctx context.Context, resources ...RawResource) error {
	return e.inner.Reload(ctx, MemoryStore(resources...))
}

// Trigger resolves routeRef against the active Snapshot and dispatches event.
func (e *Engine) Trigger(ctx context.Context, routeRef string, event TriggerEvent) (TriggerAck, error) {
	return e.inner.Trigger(ctx, routeRef, event)
}

// HTTPHandler returns an http.Handler dispatching requests against the active Snapshot.
func (e *Engine) HTTPHandler() http.Handler {
	return e.inner.HTTPHandler()
}

// IsDryRun reports whether ctx is executing in dry-run mode.
func IsDryRun(ctx context.Context) bool {
	return spi.IsDryRun(ctx)
}

// Snapshot returns the currently active immutable Snapshot, or nil if none has been loaded.
func (e *Engine) Snapshot() *Snapshot {
	return e.inner.Snapshot()
}

// DryRun reports whether the Engine is configured to execute runs in dry-run mode.
func (e *Engine) DryRun() bool {
	return e.inner.DryRun()
}

// Shutdown stops accepting new triggers and drains in-flight runs up to ctx's deadline.
func (e *Engine) Shutdown(ctx context.Context) error {
	return e.inner.Shutdown(ctx)
}

// Unwrap returns the underlying *engine.Engine for advanced integrations.
func (e *Engine) Unwrap() *engine.Engine {
	return e.inner
}

func buildConfig(opts ...Option) config {
	var cfg config
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return cfg
}

func buildRegistry(cfg config) (*Registry, error) {
	var reg *Registry
	if cfg.reg != nil {
		if len(cfg.goFuncs) > 0 || len(cfg.goActions) > 0 {
			return nil, fmt.Errorf("hok: WithGoFunc and WithGoAction cannot be combined with WithRegistry; register handlers on the gofunc driver passed to your custom Registry")
		}
		if cfg.dryRunWriter != nil {
			return nil, fmt.Errorf("hok: WithDryRunWriter cannot be combined with WithRegistry; configure the exec driver passed to your custom Registry")
		}
		reg = cfg.reg
	} else {
		var execOpts []execaction.Option
		if cfg.logger != nil {
			execOpts = append(execOpts, execaction.WithLogger(cfg.logger))
		}
		if cfg.dryRunWriter != nil {
			execOpts = append(execOpts, execaction.WithDryRunWriter(cfg.dryRunWriter))
		}
		execDrv := execaction.New(execOpts...)

		gf := gofunc.New()
		for _, h := range cfg.goFuncs {
			gf.Register(h.name, h.fn)
		}
		for _, a := range cfg.goActions {
			gf.RegisterAction(a.name, a.fn)
		}
		reg = registry.New()
		if err := stdlib.RegisterAll(reg, stdlib.WithExecDriver(execDrv), stdlib.WithGoFuncDriver(gf)); err != nil {
			return nil, fmt.Errorf("register stdlib drivers: %w", err)
		}
	}

	for _, a := range cfg.actions {
		if err := reg.RegisterAction(a.driverType, a.driver); err != nil {
			return nil, err
		}
	}
	for _, n := range cfg.nodes {
		if err := reg.RegisterNode(n.kind, n.driverType, n.driver); err != nil {
			return nil, err
		}
	}
	for _, t := range cfg.triggers {
		if err := reg.RegisterTrigger(t.driverType, t.driver); err != nil {
			return nil, err
		}
	}
	for _, p := range cfg.exprProviders {
		if err := reg.RegisterExprFuncs(p); err != nil {
			return nil, err
		}
	}
	return reg, nil
}
