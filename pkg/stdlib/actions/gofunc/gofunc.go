// Package gofunc implements the "gofunc" ActionDriver allowing Go library consumers
// and tests to register native Go callbacks as polymorphic command implementations.
package gofunc

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/mindmain/hok/pkg/spi"
)

// HandlerFunc is a simplified native callback returning structured output or error.
type HandlerFunc func(ctx context.Context, inputs map[string]any) (any, error)

// ActionFunc is a full native callback returning a structured ActionResult.
type ActionFunc func(ctx context.Context, input spi.ActionInput) (spi.ActionResult, error)

// ExitError lets a HandlerFunc report a non-zero action exit code without triggering a fatal runtime abort.
type ExitError struct {
	Code   int
	Stderr string
	Err    error
}

func (e *ExitError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("exit code %d: %v", e.Code, e.Err)
	}
	return fmt.Sprintf("exit code %d: %s", e.Code, e.Stderr)
}

func (e *ExitError) Unwrap() error { return e.Err }

// Spec defines the optional configuration for a command with type "gofunc".
type Spec struct {
	Handler string `yaml:"handler" json:"handler"`
}

// Driver maintains a thread-safe map of native Go callbacks bound to command resources.
type Driver struct {
	mu       sync.RWMutex
	handlers map[string]ActionFunc
}

// New returns an empty gofunc Driver.
func New() *Driver {
	return &Driver{handlers: make(map[string]ActionFunc)}
}

// Register binds a HandlerFunc under name (typically a qualified ID like "team.notify" or bare "notify").
func (d *Driver) Register(name string, fn HandlerFunc) {
	if fn == nil {
		return
	}
	d.RegisterAction(name, func(ctx context.Context, input spi.ActionInput) (spi.ActionResult, error) {
		if input.DryRun && !spi.IsDryRun(ctx) {
			ctx = spi.WithDryRun(ctx, true)
		}
		out, err := fn(ctx, input.Inputs)
		if err != nil {
			if exitErr, ok := errors.AsType[*ExitError](err); ok {
				return spi.ActionResult{Code: exitErr.Code, Stderr: exitErr.Stderr, Err: exitErr}, nil
			}
			return spi.ActionResult{Code: -1, Stderr: err.Error(), Err: err}, nil
		}
		return spi.ActionResult{Code: 0, Out: out}, nil
	})
}

// RegisterAction binds a full ActionFunc under name.
func (d *Driver) RegisterAction(name string, fn ActionFunc) {
	if name == "" || fn == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.handlers[name] = fn
}

// Compile resolves the registered Go callback matching spec.handler, the qualified ID, or the local ID.
func (d *Driver) Compile(_ spi.CompileContext, raw spi.RawResource) (spi.CompiledAction, error) {
	var spec Spec
	if raw.Spec != nil {
		if err := raw.Spec.Decode(&spec); err != nil {
			return nil, fmt.Errorf("decode gofunc spec: %w", err)
		}
	}

	candidates := make([]string, 0, 3)
	if spec.Handler != "" {
		candidates = append(candidates, spec.Handler)
	}
	qid := raw.QualifiedID()
	candidates = append(candidates, qid.String(), qid.ID)

	d.mu.RLock()
	var fn ActionFunc
	var matched string
	for _, key := range candidates {
		if h, ok := d.handlers[key]; ok {
			fn = h
			matched = key
			break
		}
	}
	d.mu.RUnlock()

	if fn == nil {
		return nil, fmt.Errorf("gofunc %s: no handler registered (checked %v)", qid, candidates)
	}
	return &compiledAction{
		id:      qid,
		typ:     raw.Type,
		handler: matched,
		fn:      fn,
	}, nil
}

type compiledAction struct {
	id      spi.QualifiedID
	typ     string
	handler string
	fn      ActionFunc
}

func (a *compiledAction) ID() spi.QualifiedID { return a.id }
func (a *compiledAction) Type() string        { return a.typ }

func (a *compiledAction) Execute(ctx context.Context, input spi.ActionInput) (spi.ActionResult, error) {
	return a.fn(ctx, input)
}
