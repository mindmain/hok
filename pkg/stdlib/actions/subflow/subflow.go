// Package subflow implements the "subflow" ActionDriver allowing a subgraph to be
// invoked as a reusable command with an isolated steps scope and shared hop budget.
package subflow

import (
	"context"
	"fmt"
	"strings"

	"github.com/expr-lang/expr/vm"

	"github.com/mindmain/hok/pkg/exprvm"
	"github.com/mindmain/hok/pkg/spi"
)

// Spec defines the configuration for a command with type "subflow".
type Spec struct {
	EntryRef   string `yaml:"entry_ref" json:"entry_ref"`
	OutputExpr string `yaml:"output_expr" json:"output_expr"`
}

// Driver compiles "subflow" command resources.
type Driver struct{}

// New returns a new subflow ActionDriver.
func New() *Driver {
	return &Driver{}
}

// Compile resolves entry_ref and compiles optional output_expr.
func (d *Driver) Compile(ctx spi.CompileContext, raw spi.RawResource) (spi.CompiledAction, error) {
	if raw.Spec == nil {
		return nil, fmt.Errorf("missing spec")
	}
	var spec Spec
	if err := raw.Spec.Decode(&spec); err != nil {
		return nil, fmt.Errorf("decode subflow spec: %w", err)
	}
	if strings.TrimSpace(spec.EntryRef) == "" {
		return nil, fmt.Errorf("subflow spec: entry_ref must not be empty")
	}
	entryRef, err := ctx.ResolveRef(ctx.Namespace(), spi.KindNode, spec.EntryRef)
	if err != nil {
		return nil, fmt.Errorf("subflow entry_ref: %w", err)
	}
	var outputProg *vm.Program
	if strings.TrimSpace(spec.OutputExpr) != "" {
		outputProg, err = ctx.CompileAny(spec.OutputExpr)
		if err != nil {
			return nil, fmt.Errorf("subflow output_expr: %w", err)
		}
	}
	return &compiledAction{
		id:         raw.QualifiedID(),
		typ:        raw.Type,
		entryRef:   entryRef,
		outputProg: outputProg,
	}, nil
}

type compiledAction struct {
	id         spi.QualifiedID
	typ        string
	entryRef   spi.QualifiedID
	outputProg *vm.Program
}

func (a *compiledAction) ID() spi.QualifiedID { return a.id }
func (a *compiledAction) Type() string        { return a.typ }

// NodeRefs declares the entry node so the compiler statically validates the target exists.
func (a *compiledAction) NodeRefs() []spi.QualifiedID {
	return []spi.QualifiedID{a.entryRef}
}

func (a *compiledAction) Execute(ctx context.Context, input spi.ActionInput) (spi.ActionResult, error) {
	if input.Subflow == nil {
		return spi.ActionResult{Code: -1, Err: spi.ErrNoSnapshot}, fmt.Errorf("subflow %s: runtime subflow invoker not available", a.id)
	}
	res, err := input.Subflow.RunSubflow(ctx, spi.SubflowRequest{
		EntryRef: a.entryRef,
		Inputs:   input.Inputs,
	})
	if err != nil {
		return spi.ActionResult{Code: -1, Err: err}, err
	}

	out := res.Curr.Out
	if a.outputProg != nil {
		out, err = exprvm.EvalAny(a.outputProg, res.FinalEnv)
		if err != nil {
			return spi.ActionResult{Code: -1, Err: err}, fmt.Errorf("subflow %s output_expr: %w", a.id, err)
		}
	}

	return spi.ActionResult{
		Code:   res.Curr.ExitCode,
		Stdout: res.Curr.Stdout,
		Stderr: res.Curr.Stderr,
		Out:    out,
	}, nil
}
