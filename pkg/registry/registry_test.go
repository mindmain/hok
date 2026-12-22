package registry_test

import (
	"context"
	"sync"
	"testing"

	"github.com/mindmain/hok/pkg/registry"
	"github.com/mindmain/hok/pkg/spi"
)

type stubActionDriver struct{ tag string }

func (d stubActionDriver) Compile(_ spi.CompileContext, _ spi.RawResource) (spi.CompiledAction, error) {
	return nil, nil
}

type stubNodeDriver struct{ tag string }

func (d stubNodeDriver) Compile(_ spi.CompileContext, _ spi.RawResource) (spi.CompiledNode, error) {
	return nil, nil
}

type stubTriggerDriver struct{ tag string }

func (d stubTriggerDriver) Compile(_ spi.CompileContext, _ spi.RawResource) (spi.CompiledTrigger, error) {
	return nil, nil
}

type stubExprProvider struct{}

func (stubExprProvider) ExprFuncs() []spi.ExprFuncDef {
	return []spi.ExprFuncDef{{
		Name: "ping",
		Fn: func(_ ...any) (any, error) {
			return "pong", nil
		},
	}}
}

func TestRegistryRegistrationAndLookup(t *testing.T) {
	t.Parallel()

	reg, err := registry.NewBuilder().
		Action("exec", stubActionDriver{tag: "exec"}).
		Node(spi.KindStep, "", stubNodeDriver{tag: "step"}).
		Node(spi.ResourceKind("transform"), "jq", stubNodeDriver{tag: "jq"}).
		Trigger("http", stubTriggerDriver{tag: "http"}).
		ExprFuncs(stubExprProvider{}).
		Build()
	if err != nil {
		t.Fatalf("Build() unexpected error: %v", err)
	}

	if _, ok := reg.ActionDriver("exec"); !ok {
		t.Fatalf("expected action driver 'exec'")
	}
	if _, ok := reg.NodeDriver(spi.KindStep, ""); !ok {
		t.Fatalf("expected node driver for step")
	}
	if _, ok := reg.NodeDriver(spi.KindStep, "step"); !ok {
		t.Fatalf("expected fallback node driver for (step, step)")
	}
	if !reg.IsNodeKind(spi.ResourceKind("transform")) {
		t.Fatalf("expected custom kind 'transform' to be registered as node kind")
	}
	if _, ok := reg.NodeDriver(spi.ResourceKind("transform"), "jq"); !ok {
		t.Fatalf("expected custom node driver (transform, jq)")
	}
	if _, ok := reg.TriggerDriver("http"); !ok {
		t.Fatalf("expected trigger driver 'http'")
	}
	if got := len(reg.ExprFuncProviders()); got != 1 {
		t.Fatalf("expected 1 expr provider, got %d", got)
	}
}

func TestRegistryRejectsDuplicatesAndInvalidInputs(t *testing.T) {
	t.Parallel()

	reg := registry.New()
	if err := reg.RegisterAction("exec", stubActionDriver{}); err != nil {
		t.Fatalf("first RegisterAction failed: %v", err)
	}
	if err := reg.RegisterAction("exec", stubActionDriver{}); err == nil {
		t.Fatalf("expected duplicate action registration error")
	}
	if err := reg.RegisterAction("", stubActionDriver{}); err == nil {
		t.Fatalf("expected empty action type error")
	}
	if err := reg.RegisterAction("nil", nil); err == nil {
		t.Fatalf("expected nil action driver error")
	}
	if err := reg.RegisterNode(spi.KindCommand, "", stubNodeDriver{}); err == nil {
		t.Fatalf("expected reserved kind error for command")
	}
	if err := reg.RegisterTrigger("http", stubTriggerDriver{}); err != nil {
		t.Fatalf("first RegisterTrigger failed: %v", err)
	}
	if err := reg.RegisterTrigger("http", stubTriggerDriver{}); err == nil {
		t.Fatalf("expected duplicate trigger registration error")
	}
	if err := reg.RegisterExprFuncs(nil); err == nil {
		t.Fatalf("expected nil expr provider error")
	}
}

func TestRegistryCloneAndConcurrency(t *testing.T) {
	t.Parallel()

	base := registry.New()
	if err := base.RegisterAction("a", stubActionDriver{}); err != nil {
		t.Fatalf("RegisterAction failed: %v", err)
	}
	cloned := base.Clone()
	if err := cloned.RegisterAction("b", stubActionDriver{}); err != nil {
		t.Fatalf("cloned RegisterAction failed: %v", err)
	}
	if _, ok := base.ActionDriver("b"); ok {
		t.Fatalf("mutating clone must not affect base registry")
	}

	providers := base.ExprFuncProviders()
	_ = append(providers, stubExprProvider{})
	if len(base.ExprFuncProviders()) != 0 {
		t.Fatalf("mutating returned provider slice must not affect registry")
	}

	var wg sync.WaitGroup
	ctx := context.Background()
	for i := range 16 {
		wg.Go(func() {
			_, _ = base.ActionDriver("a")
			_ = base.IsNodeKind(spi.KindStep)
			if i%2 == 0 {
				_ = base.Clone()
			}
			_ = ctx.Err()
		})
	}
	wg.Wait()
}
