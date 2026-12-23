package hok

import (
	"io"
	"log/slog"

	"github.com/mindmain/hok/pkg/compiler"
	"github.com/mindmain/hok/pkg/observe/metrics"
	"github.com/mindmain/hok/pkg/observe/slogobs"
	"github.com/mindmain/hok/pkg/registry"
	"github.com/mindmain/hok/pkg/spi"
	"github.com/mindmain/hok/pkg/stdlib/actions/gofunc"
)

// Core type aliases re-exported at the module root for ergonomic embedding
// with zero conversion overhead when interoperating with pkg/*.
type (
	Snapshot         = compiler.Snapshot
	GraphInfo        = compiler.GraphInfo
	Summary          = compiler.Summary
	Registry         = registry.Registry
	ResourceKind     = spi.ResourceKind
	QualifiedID      = spi.QualifiedID
	RawResource      = spi.RawResource
	RawResourceStore = spi.RawResourceStore
	TriggerEvent     = spi.TriggerEvent
	TriggerAck       = spi.TriggerAck
	RunOutcome       = spi.RunOutcome
	StepResult       = spi.StepResult
	ActionInput      = spi.ActionInput
	ActionResult     = spi.ActionResult
	Coordinator      = spi.Coordinator
	RunObserver      = spi.RunObserver
	RunEvent         = spi.RunEvent
	RunEventType     = spi.RunEventType
	HandlerFunc      = gofunc.HandlerFunc
	ActionFunc       = gofunc.ActionFunc
	ExitError        = gofunc.ExitError
	MetricsSnapshot  = metrics.Snapshot
)

// Core resource constants and sentinel errors re-exported from pkg/spi.
const (
	DefaultNamespace = spi.DefaultNamespace
	TerminalRef      = spi.TerminalRef

	KindFunc    = spi.KindFunc
	KindCommand = spi.KindCommand
	KindStep    = spi.KindStep
	KindBranch  = spi.KindBranch
	KindRoute   = spi.KindRoute
	KindNode    = spi.KindNode
)

var (
	ErrQueueFull       = spi.ErrQueueFull
	ErrGuardRejected   = spi.ErrGuardRejected
	ErrRouteNotFound   = spi.ErrRouteNotFound
	ErrEngineClosed    = spi.ErrEngineClosed
	ErrNoSnapshot      = spi.ErrNoSnapshot
	ErrMaxHopsExceeded = spi.ErrMaxHopsExceeded
	ErrMaxSubflowDepth = spi.ErrMaxSubflowDepth
	ErrActionFailed    = spi.ErrActionFailed
)

type actionReg struct {
	driverType string
	driver     spi.ActionDriver
}

type nodeReg struct {
	kind       ResourceKind
	driverType string
	driver     spi.NodeDriver
}

type triggerReg struct {
	driverType string
	driver     spi.TriggerDriver
}

type goFuncReg struct {
	name string
	fn   HandlerFunc
}

type goActionReg struct {
	name string
	fn   ActionFunc
}

type config struct {
	reg             *Registry
	actions         []actionReg
	nodes           []nodeReg
	triggers        []triggerReg
	exprProviders   []spi.ExprFuncProvider
	goFuncs         []goFuncReg
	goActions       []goActionReg
	coord           Coordinator
	observers       []RunObserver
	logger          *slog.Logger
	dryRun          bool
	dryRunWriter    io.Writer
	env             map[string]string
	envSet          bool
	maxSubflowDepth int
}

// Option configures a root Engine, Compile, or ValidateYAML call.
type Option func(*config)

// WithRegistry supplies a pre-configured Registry, bypassing automatic stdlib registration.
// It cannot be combined with WithGoFunc or WithGoAction.
func WithRegistry(reg *Registry) Option {
	return func(c *config) {
		c.reg = reg
	}
}

// WithActionDriver registers an additional ActionDriver on the engine's Registry.
func WithActionDriver(driverType string, driver spi.ActionDriver) Option {
	return func(c *config) {
		c.actions = append(c.actions, actionReg{driverType: driverType, driver: driver})
	}
}

// WithNodeDriver registers an additional graph NodeDriver kind/type on the engine's Registry.
func WithNodeDriver(kind ResourceKind, driverType string, driver spi.NodeDriver) Option {
	return func(c *config) {
		c.nodes = append(c.nodes, nodeReg{kind: kind, driverType: driverType, driver: driver})
	}
}

// WithTriggerDriver registers an additional TriggerDriver on the engine's Registry.
func WithTriggerDriver(driverType string, driver spi.TriggerDriver) Option {
	return func(c *config) {
		c.triggers = append(c.triggers, triggerReg{driverType: driverType, driver: driver})
	}
}

// WithExprFuncs registers a custom expression function provider for compilation.
func WithExprFuncs(provider spi.ExprFuncProvider) Option {
	return func(c *config) {
		c.exprProviders = append(c.exprProviders, provider)
	}
}

// WithGoFunc registers a native Go callback for commands with type "gofunc".
func WithGoFunc(name string, fn HandlerFunc) Option {
	return func(c *config) {
		c.goFuncs = append(c.goFuncs, goFuncReg{name: name, fn: fn})
	}
}

// WithGoAction registers a full native ActionFunc for commands with type "gofunc".
func WithGoAction(name string, fn ActionFunc) Option {
	return func(c *config) {
		c.goActions = append(c.goActions, goActionReg{name: name, fn: fn})
	}
}

// WithCoordinator overrides the default in-memory Coordinator.
func WithCoordinator(coord Coordinator) Option {
	return func(c *config) {
		c.coord = coord
	}
}

// WithObserver appends one or more RunObservers to receive runtime and reload events.
func WithObserver(obs ...RunObserver) Option {
	return func(c *config) {
		for _, o := range obs {
			if o != nil {
				c.observers = append(c.observers, o)
			}
		}
	}
}

// WithLogger attaches a structured slog RunObserver backed by logger and configures
// the default exec driver to log simulated commands in dry-run mode.
func WithLogger(logger *slog.Logger) Option {
	return func(c *config) {
		if logger != nil {
			c.logger = logger
			c.observers = append(c.observers, slogobs.New(logger))
		}
	}
}

// WithDryRun enables or disables dry-run mode for runs executed by the Engine.
func WithDryRun(enabled bool) Option {
	return func(c *config) {
		c.dryRun = enabled
	}
}

// WithDryRunWriter configures an append-safe writer on the default exec driver for dry-run command records.
// It cannot be combined with WithRegistry.
func WithDryRunWriter(w io.Writer) Option {
	return func(c *config) {
		c.dryRunWriter = w
	}
}

// WithEnv supplies an immutable environment map exposed to expressions as "env".
func WithEnv(env map[string]string) Option {
	return func(c *config) {
		c.env = env
		c.envSet = true
	}
}

// WithMaxSubflowDepth sets the maximum allowed nested subflow recursion depth.
func WithMaxSubflowDepth(depth int) Option {
	return func(c *config) {
		c.maxSubflowDepth = depth
	}
}
