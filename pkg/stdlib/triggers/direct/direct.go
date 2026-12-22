// Package direct implements the "direct" TriggerDriver for programmatic Go invocation.
package direct

import (
	"fmt"
	"strings"

	"github.com/expr-lang/expr/vm"

	"github.com/mindmain/hok/pkg/exprvm"
	"github.com/mindmain/hok/pkg/spi"
)

const (
	// DefaultConcurrency is the default concurrent run limit per direct route.
	DefaultConcurrency = 4
	// DefaultQueueSize is the default bounded queue size per direct route.
	DefaultQueueSize = 16
	// DefaultMaxHops is the default node hop budget per run.
	DefaultMaxHops = 15
)

// Spec defines the configuration for a route with type "direct".
type Spec struct {
	When        string `yaml:"when" json:"when"`
	LockKey     string `yaml:"lock_key" json:"lock_key"`
	Concurrency int    `yaml:"concurrency" json:"concurrency"`
	QueueSize   *int   `yaml:"queue_size" json:"queue_size"`
	MaxHops     int    `yaml:"max_hops" json:"max_hops"`
	Mode        string `yaml:"mode" json:"mode"`
	EntryRef    string `yaml:"entry_ref" json:"entry_ref"`
}

// Driver compiles "direct" route resources.
type Driver struct{}

// New returns a new direct TriggerDriver.
func New() *Driver {
	return &Driver{}
}

// Compile strictly decodes Spec, resolves entry_ref, and compiles guard and lock_key expressions.
func (d *Driver) Compile(ctx spi.CompileContext, raw spi.RawResource) (spi.CompiledTrigger, error) {
	if raw.Spec == nil {
		return nil, fmt.Errorf("missing spec")
	}
	var spec Spec
	if err := raw.Spec.Decode(&spec); err != nil {
		return nil, fmt.Errorf("decode direct trigger spec: %w", err)
	}
	if strings.TrimSpace(spec.EntryRef) == "" {
		return nil, fmt.Errorf("direct trigger spec: entry_ref must not be empty")
	}
	entryRef, err := ctx.ResolveRef(ctx.Namespace(), spi.KindNode, spec.EntryRef)
	if err != nil {
		return nil, fmt.Errorf("direct trigger entry_ref: %w", err)
	}

	var whenProg *vm.Program
	if strings.TrimSpace(spec.When) != "" {
		whenProg, err = ctx.CompileBool(spec.When)
		if err != nil {
			return nil, fmt.Errorf("direct trigger when: %w", err)
		}
	}

	var lockKeyProg *vm.Program
	if strings.TrimSpace(spec.LockKey) != "" {
		lockKeyProg, err = ctx.CompileString(spec.LockKey)
		if err != nil {
			return nil, fmt.Errorf("direct trigger lock_key: %w", err)
		}
	}

	concurrency := spec.Concurrency
	if concurrency == 0 {
		concurrency = DefaultConcurrency
	}
	if concurrency < 0 {
		return nil, fmt.Errorf("direct trigger spec: concurrency must be positive, got %d", concurrency)
	}
	queueSize := DefaultQueueSize
	if spec.QueueSize != nil {
		queueSize = *spec.QueueSize
	}
	if queueSize < 0 {
		return nil, fmt.Errorf("direct trigger spec: queue_size must be non-negative, got %d", queueSize)
	}
	maxHops := spec.MaxHops
	if maxHops == 0 {
		maxHops = DefaultMaxHops
	}
	if maxHops < 0 {
		return nil, fmt.Errorf("direct trigger spec: max_hops must be positive, got %d", maxHops)
	}

	mode := strings.ToLower(strings.TrimSpace(spec.Mode))
	if mode == "" {
		mode = "sync"
	}
	if mode != "async" && mode != "sync" {
		return nil, fmt.Errorf("direct trigger spec: unsupported mode %q (expected \"async\" or \"sync\")", spec.Mode)
	}

	return &compiledTrigger{
		id:          raw.QualifiedID(),
		typ:         raw.Type,
		entryRef:    entryRef,
		whenProg:    whenProg,
		lockKeyProg: lockKeyProg,
		policy: spi.ConcurrencyPolicy{
			Concurrency: concurrency,
			QueueSize:   queueSize,
			MaxHops:     maxHops,
		},
		mode: mode,
	}, nil
}

type compiledTrigger struct {
	id          spi.QualifiedID
	typ         string
	entryRef    spi.QualifiedID
	whenProg    *vm.Program
	lockKeyProg *vm.Program
	policy      spi.ConcurrencyPolicy
	mode        string
}

func (t *compiledTrigger) ID() spi.QualifiedID                    { return t.id }
func (t *compiledTrigger) Type() string                           { return t.typ }
func (t *compiledTrigger) EntryNodeRef() spi.QualifiedID          { return t.entryRef }
func (t *compiledTrigger) ConcurrencyPolicy() spi.ConcurrencyPolicy { return t.policy }
func (t *compiledTrigger) ResponseMode() string                   { return t.mode }

func (t *compiledTrigger) EvalGuard(env spi.EvalEnv) (bool, error) {
	if t.whenProg == nil {
		return true, nil
	}
	return exprvm.EvalBool(t.whenProg, env)
}

func (t *compiledTrigger) EvalLockKey(env spi.EvalEnv) (string, error) {
	if t.lockKeyProg == nil {
		return "", nil
	}
	return exprvm.EvalString(t.lockKeyProg, env)
}
