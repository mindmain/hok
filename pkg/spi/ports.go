package spi

import (
	"context"
	"errors"
	"time"
)

// Sentinel errors returned by the engine, compiler, and coordinator.
var (
	ErrQueueFull        = errors.New("route queue is full")
	ErrGuardRejected    = errors.New("route guard expression returned false")
	ErrRouteNotFound    = errors.New("route not found")
	ErrEngineClosed     = errors.New("engine is shutting down or closed")
	ErrNoSnapshot       = errors.New("engine has no compiled snapshot")
	ErrMaxHopsExceeded  = errors.New("max hops exceeded")
	ErrMaxSubflowDepth  = errors.New("max subflow recursion depth exceeded")
	ErrActionFailed     = errors.New("action failed without handling branch")
)

// RawResourceStore loads flat resource envelopes from a backing source such as YAML or memory.
type RawResourceStore interface {
	Load(ctx context.Context) ([]RawResource, error)
}

// Ticket represents an admitted slot in a route's bounded queue.
// Calling Release more than once must be a safe no-op.
type Ticket interface {
	Release()
}

// Lease represents an acquired execution lease (keyed lock plus concurrency slot).
// Calling Release more than once must be a safe no-op.
type Lease interface {
	Release()
}

// Coordinator enforces per-route admission queues, concurrency semaphores, and keyed locks.
type Coordinator interface {
	Admit(routeID QualifiedID, policy ConcurrencyPolicy) (Ticket, error)
	Acquire(ctx context.Context, routeID QualifiedID, policy ConcurrencyPolicy, ticket Ticket, lockKey string) (Lease, error)
}

// TriggerEvent is the normalized input payload supplied when triggering a route.
type TriggerEvent struct {
	Headers map[string]string
	Query   map[string]string
	Body    any
	RawBody string
	Method  string
	Path    string
	Source  string
}

// RunOutcome summarizes the final result of a completed or failed graph execution.
type RunOutcome struct {
	RunID    string
	RouteID  QualifiedID
	Curr     StepResult
	Steps    map[string]StepResult
	Hops     int
	Err      error
	Duration time.Duration
}

// TriggerAck reports whether a trigger event was accepted and provides its outcome or completion channel.
type TriggerAck struct {
	RunID    string
	RouteID  QualifiedID
	Accepted bool
	Mode     string
	Outcome  *RunOutcome
	Done     <-chan RunOutcome
}

// RunEventType identifies lifecycle and reload events emitted to RunObserver.
type RunEventType string

const (
	EventRunAccepted     RunEventType = "run.accepted"
	EventRunRejected     RunEventType = "run.rejected"
	EventRunStarted      RunEventType = "run.started"
	EventNodeExecuted    RunEventType = "node.executed"
	EventActionExecuted  RunEventType = "action.executed"
	EventRunCompleted    RunEventType = "run.completed"
	EventRunFailed       RunEventType = "run.failed"
	EventReloadSucceeded RunEventType = "reload.succeeded"
	EventReloadFailed    RunEventType = "reload.failed"
)

// RunEvent is a structured observation event emitted by the engine.
type RunEvent struct {
	Type     RunEventType
	RunID    string
	RouteID  QualifiedID
	NodeID   QualifiedID
	ActionID QualifiedID
	Hops     int
	ExitCode int
	Duration time.Duration
	Err      error
	Message  string
	DryRun   bool
	Time     time.Time
}

// RunObserver receives structured runtime and reload events from the engine.
type RunObserver interface {
	OnEvent(ctx context.Context, ev RunEvent)
}
