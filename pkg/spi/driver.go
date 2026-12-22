package spi

import "context"

// RefDeclarer exposes all resource references held by a compiled graph node
// so the compiler can statically validate links before execution.
type RefDeclarer interface {
	ActionRefs() []QualifiedID
	NextNodeRefs() []QualifiedID
}

// NodeRefDeclarer is an optional interface implemented by CompiledActions (such as subflow)
// that reference graph nodes.
type NodeRefDeclarer interface {
	NodeRefs() []QualifiedID
}

// ActionDriver compiles command resources of a registered driver type.
type ActionDriver interface {
	Compile(ctx CompileContext, raw RawResource) (CompiledAction, error)
}

// CompiledAction is an immutable, executable action compiled from a command resource.
type CompiledAction interface {
	ID() QualifiedID
	Type() string
	Execute(ctx context.Context, input ActionInput) (ActionResult, error)
}

// NodeDriver compiles graph node resources of a registered (kind, type) pair.
type NodeDriver interface {
	Compile(ctx CompileContext, raw RawResource) (CompiledNode, error)
}

// CompiledNode is an immutable, executable graph node compiled from a node resource.
type CompiledNode interface {
	RefDeclarer
	ID() QualifiedID
	Kind() ResourceKind
	Run(ctx context.Context, state *RunState) (Transition, error)
}

// TriggerDispatch allows background push/streaming triggers to dispatch events into the engine.
type TriggerDispatch interface {
	Trigger(ctx context.Context, routeID QualifiedID, event TriggerEvent) (TriggerAck, error)
}

// TriggerDriver compiles route resources of a registered trigger type.
type TriggerDriver interface {
	Compile(ctx CompileContext, raw RawResource) (CompiledTrigger, error)
}

// CompiledTrigger is an immutable compiled route trigger.
type CompiledTrigger interface {
	ID() QualifiedID
	Type() string
	EntryNodeRef() QualifiedID
	ConcurrencyPolicy() ConcurrencyPolicy
	ResponseMode() string // "async" or "sync"
	EvalGuard(env EvalEnv) (bool, error)
	EvalLockKey(env EvalEnv) (string, error)
}

// LifecycleTrigger is an optional interface for triggers that manage active background listeners.
type LifecycleTrigger interface {
	Start(ctx context.Context, dispatch TriggerDispatch) error
	Stop(ctx context.Context) error
}

// HTTPTrigger is an optional interface implemented by HTTP-bound route triggers.
type HTTPTrigger interface {
	HTTPPath() string
	HTTPMethods() []string
	MaxBodyBytes() int64
	ResponseStatus() int
	ResponseBody() string
}

// ExprFuncDef describes a callable expression function exported by an ExprFuncProvider.
type ExprFuncDef struct {
	Name  string
	Fn    func(params ...any) (any, error)
	Types []any
}

// ExprFuncProvider contributes custom expression functions to the compiler environment.
type ExprFuncProvider interface {
	ExprFuncs() []ExprFuncDef
}
