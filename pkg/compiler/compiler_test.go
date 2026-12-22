package compiler_test

import (
	"context"
	"strings"
	"testing"

	"github.com/mindmain/hok/pkg/compiler"
	"github.com/mindmain/hok/pkg/registry"
	"github.com/mindmain/hok/pkg/spi"
	"github.com/mindmain/hok/pkg/store/memory"
)

type testActionSpec struct {
	SubflowRef string `json:"subflow_ref,omitempty"`
}

type testActionDriver struct{}

func (testActionDriver) Compile(ctx spi.CompileContext, raw spi.RawResource) (spi.CompiledAction, error) {
	var spec testActionSpec
	if raw.Spec != nil {
		if err := raw.Spec.Decode(&spec); err != nil {
			return nil, err
		}
	}
	var refs []spi.QualifiedID
	if spec.SubflowRef != "" {
		qid, err := ctx.ResolveRef(ctx.Namespace(), spi.KindNode, spec.SubflowRef)
		if err != nil {
			return nil, err
		}
		refs = append(refs, qid)
	}
	return testAction{id: raw.QualifiedID(), typ: raw.Type, nodeRefs: refs}, nil
}

type testAction struct {
	id       spi.QualifiedID
	typ      string
	nodeRefs []spi.QualifiedID
}

func (a testAction) ID() spi.QualifiedID { return a.id }
func (a testAction) Type() string        { return a.typ }
func (a testAction) Execute(_ context.Context, _ spi.ActionInput) (spi.ActionResult, error) {
	return spi.ActionResult{}, nil
}
func (a testAction) NodeRefs() []spi.QualifiedID { return a.nodeRefs }

type testNodeSpec struct {
	CommandRef string `json:"command_ref,omitempty"`
	NextRef    string `json:"next_ref,omitempty"`
	When       string `json:"when,omitempty"`
}

type testNodeDriver struct {
	kind spi.ResourceKind
}

func (d testNodeDriver) Compile(ctx spi.CompileContext, raw spi.RawResource) (spi.CompiledNode, error) {
	var spec testNodeSpec
	if raw.Spec != nil {
		if err := raw.Spec.Decode(&spec); err != nil {
			return nil, err
		}
	}
	if spec.When != "" {
		if _, err := ctx.CompileBool(spec.When); err != nil {
			return nil, err
		}
	}
	var actRefs []spi.QualifiedID
	if spec.CommandRef != "" {
		qid, err := ctx.ResolveRef(ctx.Namespace(), spi.KindCommand, spec.CommandRef)
		if err != nil {
			return nil, err
		}
		actRefs = append(actRefs, qid)
	}
	var nextRefs []spi.QualifiedID
	if spec.NextRef != "" && spec.NextRef != spi.TerminalRef {
		qid, err := ctx.ResolveRef(ctx.Namespace(), spi.KindNode, spec.NextRef)
		if err != nil {
			return nil, err
		}
		nextRefs = append(nextRefs, qid)
	}
	return testNode{id: raw.QualifiedID(), kind: d.kind, actRefs: actRefs, nextRefs: nextRefs}, nil
}

type testNode struct {
	id       spi.QualifiedID
	kind     spi.ResourceKind
	actRefs  []spi.QualifiedID
	nextRefs []spi.QualifiedID
}

func (n testNode) ID() spi.QualifiedID           { return n.id }
func (n testNode) Kind() spi.ResourceKind        { return n.kind }
func (n testNode) ActionRefs() []spi.QualifiedID { return n.actRefs }
func (n testNode) NextNodeRefs() []spi.QualifiedID {
	return n.nextRefs
}
func (n testNode) Run(_ context.Context, _ *spi.RunState) (spi.Transition, error) {
	return spi.Transition{Terminal: true}, nil
}

type testTriggerSpec struct {
	EntryRef string   `json:"entry_ref"`
	Path     string   `json:"path,omitempty"`
	Methods  []string `json:"methods,omitempty"`
	When     string   `json:"when,omitempty"`
}

type testTriggerDriver struct{}

func (testTriggerDriver) Compile(ctx spi.CompileContext, raw spi.RawResource) (spi.CompiledTrigger, error) {
	var spec testTriggerSpec
	if raw.Spec != nil {
		if err := raw.Spec.Decode(&spec); err != nil {
			return nil, err
		}
	}
	if spec.When != "" {
		if _, err := ctx.CompileBool(spec.When); err != nil {
			return nil, err
		}
	}
	entry, err := ctx.ResolveRef(ctx.Namespace(), spi.KindNode, spec.EntryRef)
	if err != nil {
		return nil, err
	}
	methods := spec.Methods
	if len(methods) == 0 {
		methods = []string{"POST"}
	}
	return testTrigger{id: raw.QualifiedID(), typ: raw.Type, entry: entry, path: spec.Path, methods: methods}, nil
}

type testTrigger struct {
	id      spi.QualifiedID
	typ     string
	entry   spi.QualifiedID
	path    string
	methods []string
}

func (t testTrigger) ID() spi.QualifiedID                    { return t.id }
func (t testTrigger) Type() string                           { return t.typ }
func (t testTrigger) EntryNodeRef() spi.QualifiedID          { return t.entry }
func (t testTrigger) ConcurrencyPolicy() spi.ConcurrencyPolicy { return spi.ConcurrencyPolicy{} }
func (t testTrigger) ResponseMode() string                   { return "async" }
func (t testTrigger) EvalGuard(_ spi.EvalEnv) (bool, error)  { return true, nil }
func (t testTrigger) EvalLockKey(_ spi.EvalEnv) (string, error) {
	return "", nil
}
func (t testTrigger) HTTPPath() string      { return t.path }
func (t testTrigger) HTTPMethods() []string { return t.methods }
func (t testTrigger) MaxBodyBytes() int64   { return 1024 }
func (t testTrigger) ResponseStatus() int   { return 200 }
func (t testTrigger) ResponseBody() string  { return "" }

func newTestRegistry(t *testing.T) *registry.Registry {
	t.Helper()
	reg, err := registry.NewBuilder().
		Action("mock", testActionDriver{}).
		Node(spi.KindStep, "", testNodeDriver{kind: spi.KindStep}).
		Node(spi.KindBranch, "", testNodeDriver{kind: spi.KindBranch}).
		Trigger("http", testTriggerDriver{}).
		Build()
	if err != nil {
		t.Fatalf("Build registry failed: %v", err)
	}
	return reg
}

func TestCompilerSuccessAndNamespaceFallback(t *testing.T) {
	t.Parallel()

	reg := newTestRegistry(t)
	resources := []spi.RawResource{
		memory.NewResource("global", spi.KindCommand, "mock", "shared_cmd", testActionSpec{}),
		memory.NewResource("team", spi.KindStep, "", "start", testNodeSpec{
			CommandRef: "shared_cmd", // falls back to global.shared_cmd
			NextRef:    "stop",
		}),
		memory.NewResource("team", spi.KindRoute, "http", "hook", testTriggerSpec{
			EntryRef: "start",
			Path:     "/hooks/team",
		}),
	}

	snap, err := compiler.New().Compile(context.Background(), resources, reg)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}

	if snap.Summary().Actions != 1 || snap.Summary().Nodes != 1 || snap.Summary().Routes != 1 {
		t.Fatalf("unexpected snapshot summary: %+v", snap.Summary())
	}
	rt, _, matched := snap.MatchHTTP("/hooks/team", "post")
	if !matched || rt == nil || rt.ID().String() != "team.hook" {
		t.Fatalf("expected team.hook match, got rt=%v matched=%v", rt, matched)
	}
	if _, err := snap.ResolveRoute("hook"); err != nil {
		t.Fatalf("expected unique bare route lookup to succeed: %v", err)
	}
}

func TestCompilerDiagnostics(t *testing.T) {
	t.Parallel()

	reg := newTestRegistry(t)
	cases := []struct {
		name      string
		resources []spi.RawResource
		wantErr   string
	}{
		{
			name: "unknown command_ref",
			resources: []spi.RawResource{
				memory.NewResource("global", spi.KindStep, "", "s1", testNodeSpec{CommandRef: "missing", NextRef: "stop"}),
			},
			wantErr: "unknown command reference",
		},
		{
			name: "unknown next_ref",
			resources: []spi.RawResource{
				memory.NewResource("global", spi.KindStep, "", "s1", testNodeSpec{NextRef: "ghost"}),
			},
			wantErr: "unknown node reference",
		},
		{
			name: "unknown subflow entry_ref",
			resources: []spi.RawResource{
				memory.NewResource("global", spi.KindCommand, "mock", "sub", testActionSpec{SubflowRef: "missing_node"}),
			},
			wantErr: "unknown node reference",
		},
		{
			name: "cyclic funcs",
			resources: []spi.RawResource{
				memory.NewResource("global", spi.KindFunc, "", "f1", map[string]any{"params": []string{"x"}, "expr": "f2(x)"}),
				memory.NewResource("global", spi.KindFunc, "", "f2", map[string]any{"params": []string{"x"}, "expr": "f1(x)"}),
			},
			wantErr: "cyclic func dependency",
		},
		{
			name: "invalid bool expr return type",
			resources: []spi.RawResource{
				memory.NewResource("global", spi.KindStep, "", "s1", testNodeSpec{When: `"not-a-bool"`}),
			},
			wantErr: "expected bool",
		},
		{
			name: "unregistered action driver",
			resources: []spi.RawResource{
				memory.NewResource("global", spi.KindCommand, "nope", "c1", testActionSpec{}),
			},
			wantErr: "unknown action driver",
		},
		{
			name: "duplicate HTTP route collision",
			resources: []spi.RawResource{
				memory.NewResource("global", spi.KindStep, "", "s1", testNodeSpec{NextRef: "stop"}),
				memory.NewResource("global", spi.KindRoute, "http", "r1", testTriggerSpec{EntryRef: "s1", Path: "/dup"}),
				memory.NewResource("global", spi.KindRoute, "http", "r2", testTriggerSpec{EntryRef: "s1", Path: "/dup"}),
			},
			wantErr: "collides",
		},
		{
			name: "duplicate node ID across step and branch",
			resources: []spi.RawResource{
				memory.NewResource("global", spi.KindStep, "", "same", testNodeSpec{}),
				memory.NewResource("global", spi.KindBranch, "", "same", testNodeSpec{}),
			},
			wantErr: "duplicate graph node id",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := compiler.New().Compile(context.Background(), tc.resources, reg)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got: %v", tc.wantErr, err)
			}
		})
	}
}
