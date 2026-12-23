package spi

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/expr-lang/expr/vm"
)

// ExprCompiler compiles typed expressions within a resource's namespace scope.
type ExprCompiler interface {
	CompileBool(src string) (*vm.Program, error)
	CompileString(src string) (*vm.Program, error)
	CompileAny(src string) (*vm.Program, error)
}

// CompileContext is passed to every driver during graph compilation.
type CompileContext interface {
	ExprCompiler
	ResolveRef(currentNS string, kind ResourceKind, ref string) (QualifiedID, error)
	Namespace() string
}

// TriggerData is the immutable trigger payload exposed to expressions as "trigger".
type TriggerData struct {
	Headers map[string]string `expr:"headers" json:"headers"`
	Query   map[string]string `expr:"query" json:"query"`
	Body    any               `expr:"body" json:"body"`
	RawBody string            `expr:"raw_body" json:"raw_body"`
	Method  string            `expr:"method" json:"method"`
	Path    string            `expr:"path" json:"path"`
	Source  string            `expr:"source" json:"source"`
}

// StepResult captures the outcome of executing a step or action node.
type StepResult struct {
	ExitCode int    `expr:"exit_code" json:"exit_code"`
	Stdout   string `expr:"stdout" json:"stdout"`
	Stderr   string `expr:"stderr" json:"stderr"`
	Out      any    `expr:"out" json:"out"`
}

// EvalEnv is the typed root environment against which all expressions compile and evaluate.
type EvalEnv struct {
	Trigger TriggerData           `expr:"trigger" json:"trigger"`
	Env     map[string]string     `expr:"env" json:"env"`
	Inputs  map[string]any        `expr:"inputs" json:"inputs"`
	Steps   map[string]StepResult `expr:"steps" json:"steps"`
	Curr    StepResult            `expr:"curr" json:"curr"`
	Hops    int                   `expr:"hops" json:"hops"`
	RunID   string                `expr:"run_id" json:"run_id"`
	DryRun  bool                  `expr:"dry_run" json:"dry_run"`
}

// SubflowRequest describes a nested graph invocation initiated by a subflow action.
type SubflowRequest struct {
	EntryRef QualifiedID
	Inputs   map[string]any
}

// SubflowResult contains the isolated expression environment and final step result of a subflow.
type SubflowResult struct {
	FinalEnv EvalEnv
	Curr     StepResult
}

// SubflowInvoker executes a nested graph starting from an entry node using the shared run budget.
type SubflowInvoker interface {
	RunSubflow(ctx context.Context, req SubflowRequest) (SubflowResult, error)
}

// ActionInput carries evaluated parameters and runtime capabilities into a CompiledAction.
type ActionInput struct {
	Inputs  map[string]any
	Env     map[string]string
	EvalEnv EvalEnv
	RunID   string
	DryRun  bool
	Subflow SubflowInvoker
}

// ActionResult is the structured result returned by executing a CompiledAction.
type ActionResult struct {
	Code   int
	Stdout string
	Stderr string
	Out    any
	Err    error
}

// ActionInvoker allows graph nodes to execute compiled actions via the engine.
type ActionInvoker interface {
	InvokeAction(ctx context.Context, actionID QualifiedID, inputs map[string]any) (ActionResult, error)
}

// RunState holds mutable execution state scoped to a single graph run or subflow.
type RunState struct {
	RunID   string
	Trigger TriggerData
	Env     map[string]string
	Inputs  map[string]any
	Steps   map[string]StepResult
	Curr    StepResult
	Hops    int
	DryRun  bool

	Actions ActionInvoker
}

// EvalEnv builds a snapshot EvalEnv scoped to currentNS.
// Steps are always exposed by qualified ID ("ns.id"). Local IDs are also exposed,
// giving precedence to DefaultNamespace first and currentNS over all others.
func (s *RunState) EvalEnv(currentNS string) EvalEnv {
	envSteps := make(map[string]StepResult, len(s.Steps)*2)
	keys := slices.Sorted(maps.Keys(s.Steps))

	for _, qid := range keys {
		envSteps[qid] = s.Steps[qid]
	}
	for _, qid := range keys {
		ns, local, ok := strings.Cut(qid, ".")
		if !ok {
			continue
		}
		if ns == DefaultNamespace {
			envSteps[local] = s.Steps[qid]
		}
	}
	if currentNS != "" && currentNS != DefaultNamespace {
		for _, qid := range keys {
			ns, local, ok := strings.Cut(qid, ".")
			if !ok {
				continue
			}
			if ns == currentNS {
				envSteps[local] = s.Steps[qid]
			}
		}
	}

	return EvalEnv{
		Trigger: TriggerData{
			Headers: maps.Clone(s.Trigger.Headers),
			Query:   maps.Clone(s.Trigger.Query),
			Body:    s.Trigger.Body,
			RawBody: s.Trigger.RawBody,
			Method:  s.Trigger.Method,
			Path:    s.Trigger.Path,
			Source:  s.Trigger.Source,
		},
		Env:    maps.Clone(s.Env),
		Inputs: maps.Clone(s.Inputs),
		Steps:  envSteps,
		Curr:   s.Curr,
		Hops:   s.Hops,
		RunID:  s.RunID,
		DryRun: s.DryRun,
	}
}

type dryRunContextKey struct{}

// WithDryRun returns a copy of ctx carrying the dry-run mode flag.
func WithDryRun(ctx context.Context, dryRun bool) context.Context {
	return context.WithValue(ctx, dryRunContextKey{}, dryRun)
}

// IsDryRun reports whether ctx is executing in dry-run mode.
func IsDryRun(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(dryRunContextKey{}).(bool)
	return v
}

// RecordStep stores res under nodeID's qualified key and updates Curr.
func (s *RunState) RecordStep(nodeID QualifiedID, res StepResult) {
	if s.Steps == nil {
		s.Steps = make(map[string]StepResult)
	}
	s.Steps[nodeID.String()] = res
	s.Curr = res
}

// InvokeAction delegates action execution to the engine-provided ActionInvoker.
func (s *RunState) InvokeAction(ctx context.Context, actionID QualifiedID, inputs map[string]any) (ActionResult, error) {
	if s.Actions == nil {
		return ActionResult{}, ErrNoSnapshot
	}
	return s.Actions.InvokeAction(ctx, actionID, maps.Clone(inputs))
}

// Transition directs the engine from a completed node to the next node or terminal stop.
// FanOut reserves space for future parallel fan-out node implementations.
type Transition struct {
	Next           QualifiedID
	Terminal       bool
	ActionFailed   bool
	ActionCode     int
	ActionErr      error
	HandledFailure bool
	FanOut         []QualifiedID
}

// ConcurrencyPolicy configures admission, concurrency, and hop limits for a route.
type ConcurrencyPolicy struct {
	Concurrency int
	QueueSize   int
	MaxHops     int
}
