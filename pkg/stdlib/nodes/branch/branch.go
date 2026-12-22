// Package branch implements the "branch" NodeDriver, a pure decision node that evaluates
// ordered boolean expression rules and falls back to default_ref.
package branch

import (
	"context"
	"fmt"
	"strings"

	"github.com/expr-lang/expr/vm"

	"github.com/mindmain/hok/pkg/exprvm"
	"github.com/mindmain/hok/pkg/spi"
)

// RuleSpec defines a single conditional transition rule.
type RuleSpec struct {
	When      string `yaml:"when" json:"when"`
	TargetRef string `yaml:"target_ref" json:"target_ref"`
}

// Spec defines the schema for a "branch" graph node.
type Spec struct {
	Rules      []RuleSpec `yaml:"rules" json:"rules"`
	DefaultRef string     `yaml:"default_ref" json:"default_ref"`
}

// Driver compiles "branch" node resources.
type Driver struct{}

// New returns a new branch NodeDriver.
func New() *Driver {
	return &Driver{}
}

type compiledRule struct {
	prog     *vm.Program
	target   spi.QualifiedID
	terminal bool
}

// Compile strictly decodes Spec, compiles every rule condition as bool, and resolves all target references.
func (d *Driver) Compile(ctx spi.CompileContext, raw spi.RawResource) (spi.CompiledNode, error) {
	if raw.Spec == nil {
		return nil, fmt.Errorf("missing spec")
	}
	var spec Spec
	if err := raw.Spec.Decode(&spec); err != nil {
		return nil, fmt.Errorf("decode branch spec: %w", err)
	}

	rules := make([]compiledRule, 0, len(spec.Rules))
	for i, r := range spec.Rules {
		if strings.TrimSpace(r.When) == "" {
			return nil, fmt.Errorf("branch rules[%d]: when must not be empty", i)
		}
		prog, err := ctx.CompileBool(r.When)
		if err != nil {
			return nil, fmt.Errorf("branch rules[%d] when: %w", i, err)
		}
		target, terminal, err := resolveTarget(ctx, r.TargetRef)
		if err != nil {
			return nil, fmt.Errorf("branch rules[%d] target_ref: %w", i, err)
		}
		rules = append(rules, compiledRule{prog: prog, target: target, terminal: terminal})
	}

	defaultRef, defaultTerminal, err := resolveTarget(ctx, spec.DefaultRef)
	if err != nil {
		return nil, fmt.Errorf("branch default_ref: %w", err)
	}

	return &compiledNode{
		id:              raw.QualifiedID(),
		rules:           rules,
		defaultRef:      defaultRef,
		defaultTerminal: defaultTerminal,
	}, nil
}

func resolveTarget(ctx spi.CompileContext, ref string) (spi.QualifiedID, bool, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" || trimmed == spi.TerminalRef {
		return spi.QualifiedID{}, true, nil
	}
	qid, err := ctx.ResolveRef(ctx.Namespace(), spi.KindNode, trimmed)
	if err != nil {
		return spi.QualifiedID{}, false, err
	}
	return qid, false, nil
}

type compiledNode struct {
	id              spi.QualifiedID
	rules           []compiledRule
	defaultRef      spi.QualifiedID
	defaultTerminal bool
}

func (n *compiledNode) ID() spi.QualifiedID           { return n.id }
func (n *compiledNode) Kind() spi.ResourceKind        { return spi.KindBranch }
func (n *compiledNode) ActionRefs() []spi.QualifiedID { return nil }

func (n *compiledNode) NextNodeRefs() []spi.QualifiedID {
	refs := make([]spi.QualifiedID, 0, len(n.rules)+1)
	for _, r := range n.rules {
		if !r.terminal {
			refs = append(refs, r.target)
		}
	}
	if !n.defaultTerminal {
		refs = append(refs, n.defaultRef)
	}
	return refs
}

func (n *compiledNode) Run(_ context.Context, state *spi.RunState) (spi.Transition, error) {
	env := state.EvalEnv(n.id.Namespace)
	for i, r := range n.rules {
		matched, err := exprvm.EvalBool(r.prog, env)
		if err != nil {
			return spi.Transition{}, fmt.Errorf("branch %s rules[%d]: %w", n.id, i, err)
		}
		if matched {
			return spi.Transition{
				Next:           r.target,
				Terminal:       r.terminal,
				HandledFailure: true,
			}, nil
		}
	}
	return spi.Transition{
		Next:           n.defaultRef,
		Terminal:       n.defaultTerminal,
		HandledFailure: false,
	}, nil
}
