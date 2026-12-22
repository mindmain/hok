// Package step implements the "step" NodeDriver which evaluates "with" input expressions,
// executes a referenced command action, records StepResult, and yields the next node transition.
package step

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/expr-lang/expr/vm"

	"github.com/mindmain/hok/pkg/exprvm"
	"github.com/mindmain/hok/pkg/spi"
)

// Spec defines the schema for a "step" graph node.
type Spec struct {
	CommandRef string            `yaml:"command_ref" json:"command_ref"`
	With       map[string]string `yaml:"with" json:"with"`
	NextRef    string            `yaml:"next_ref" json:"next_ref"`
}

// Driver compiles "step" node resources.
type Driver struct{}

// New returns a new step NodeDriver.
func New() *Driver {
	return &Driver{}
}

// Compile strictly decodes Spec, resolves command_ref and next_ref, and compiles all "with" expressions.
func (d *Driver) Compile(ctx spi.CompileContext, raw spi.RawResource) (spi.CompiledNode, error) {
	if raw.Spec == nil {
		return nil, fmt.Errorf("missing spec")
	}
	var spec Spec
	if err := raw.Spec.Decode(&spec); err != nil {
		return nil, fmt.Errorf("decode step spec: %w", err)
	}
	if strings.TrimSpace(spec.CommandRef) == "" {
		return nil, fmt.Errorf("step spec: command_ref must not be empty")
	}

	cmdRef, err := ctx.ResolveRef(ctx.Namespace(), spi.KindCommand, spec.CommandRef)
	if err != nil {
		return nil, fmt.Errorf("step command_ref: %w", err)
	}

	withProgs := make(map[string]*vm.Program, len(spec.With))
	for _, k := range slices.Sorted(maps.Keys(spec.With)) {
		prog, err := ctx.CompileAny(spec.With[k])
		if err != nil {
			return nil, fmt.Errorf("step with[%q]: %w", k, err)
		}
		withProgs[k] = prog
	}

	var nextRef spi.QualifiedID
	terminal := false
	nextRaw := strings.TrimSpace(spec.NextRef)
	if nextRaw == "" || nextRaw == spi.TerminalRef {
		terminal = true
	} else {
		nextRef, err = ctx.ResolveRef(ctx.Namespace(), spi.KindNode, nextRaw)
		if err != nil {
			return nil, fmt.Errorf("step next_ref: %w", err)
		}
	}

	return &compiledNode{
		id:         raw.QualifiedID(),
		commandRef: cmdRef,
		withProgs:  withProgs,
		nextRef:    nextRef,
		terminal:   terminal,
	}, nil
}

type compiledNode struct {
	id         spi.QualifiedID
	commandRef spi.QualifiedID
	withProgs  map[string]*vm.Program
	nextRef    spi.QualifiedID
	terminal   bool
}

func (n *compiledNode) ID() spi.QualifiedID    { return n.id }
func (n *compiledNode) Kind() spi.ResourceKind { return spi.KindStep }

func (n *compiledNode) ActionRefs() []spi.QualifiedID {
	return []spi.QualifiedID{n.commandRef}
}

func (n *compiledNode) NextNodeRefs() []spi.QualifiedID {
	if n.terminal {
		return nil
	}
	return []spi.QualifiedID{n.nextRef}
}

func (n *compiledNode) Run(ctx context.Context, state *spi.RunState) (spi.Transition, error) {
	env := state.EvalEnv(n.id.Namespace)
	inputs := make(map[string]any, len(n.withProgs))
	for _, k := range slices.Sorted(maps.Keys(n.withProgs)) {
		val, err := exprvm.EvalAny(n.withProgs[k], env)
		if err != nil {
			return spi.Transition{}, fmt.Errorf("step %s eval with[%q]: %w", n.id, k, err)
		}
		inputs[k] = val
	}

	res, err := state.InvokeAction(ctx, n.commandRef, inputs)
	if err != nil {
		return spi.Transition{}, err
	}

	state.RecordStep(n.id, spi.StepResult{
		ExitCode: res.Code,
		Stdout:   res.Stdout,
		Stderr:   res.Stderr,
		Out:      res.Out,
	})

	return spi.Transition{
		Next:         n.nextRef,
		Terminal:     n.terminal,
		ActionFailed: res.Code != 0 || res.Err != nil,
		ActionCode:   res.Code,
		ActionErr:    res.Err,
	}, nil
}
