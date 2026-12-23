// Package stdlib registers all built-in trigger, action, and node drivers into a Registry.
package stdlib

import (
	"fmt"

	"github.com/mindmain/hok/pkg/registry"
	"github.com/mindmain/hok/pkg/spi"
	execaction "github.com/mindmain/hok/pkg/stdlib/actions/exec"
	"github.com/mindmain/hok/pkg/stdlib/actions/gofunc"
	"github.com/mindmain/hok/pkg/stdlib/actions/subflow"
	"github.com/mindmain/hok/pkg/stdlib/nodes/branch"
	"github.com/mindmain/hok/pkg/stdlib/nodes/step"
	"github.com/mindmain/hok/pkg/stdlib/triggers/direct"
	httptrigger "github.com/mindmain/hok/pkg/stdlib/triggers/http"
)

type options struct {
	execDriver   *execaction.Driver
	goFuncDriver *gofunc.Driver
}

// Option configures standard library driver registration.
type Option func(*options)

// WithExecDriver supplies a pre-configured execaction.Driver (for example with dry-run logging options).
func WithExecDriver(drv *execaction.Driver) Option {
	return func(o *options) {
		o.execDriver = drv
	}
}

// WithGoFuncDriver supplies a pre-populated gofunc.Driver containing native Go command handlers.
func WithGoFuncDriver(drv *gofunc.Driver) Option {
	return func(o *options) {
		o.goFuncDriver = drv
	}
}

// RegisterAll registers built-in actions (exec, subflow, gofunc), nodes (step, branch),
// and triggers (http, direct) into reg.
func RegisterAll(reg *registry.Registry, opts ...Option) error {
	if reg == nil {
		return fmt.Errorf("stdlib.RegisterAll: registry must not be nil")
	}
	var cfg options
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.execDriver == nil {
		cfg.execDriver = execaction.New()
	}
	if cfg.goFuncDriver == nil {
		cfg.goFuncDriver = gofunc.New()
	}

	if err := reg.RegisterAction("exec", cfg.execDriver); err != nil {
		return err
	}
	if err := reg.RegisterAction("subflow", subflow.New()); err != nil {
		return err
	}
	if err := reg.RegisterAction("gofunc", cfg.goFuncDriver); err != nil {
		return err
	}
	if err := reg.RegisterNode(spi.KindStep, "", step.New()); err != nil {
		return err
	}
	if err := reg.RegisterNode(spi.KindBranch, "", branch.New()); err != nil {
		return err
	}
	if err := reg.RegisterTrigger("http", httptrigger.New()); err != nil {
		return err
	}
	if err := reg.RegisterTrigger("direct", direct.New()); err != nil {
		return err
	}
	return nil
}
