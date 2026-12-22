// Package httptrigger implements the "http" TriggerDriver binding HTTP paths and methods
// to compiled graph entry nodes with configurable async/sync responses.
package httptrigger

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/expr-lang/expr/vm"

	"github.com/mindmain/hok/pkg/exprvm"
	"github.com/mindmain/hok/pkg/spi"
)

const (
	// DefaultConcurrency is the default concurrent run limit per HTTP route.
	DefaultConcurrency = 4
	// DefaultQueueSize is the default bounded queue size per HTTP route.
	DefaultQueueSize = 16
	// DefaultMaxHops is the default node hop budget per run.
	DefaultMaxHops = 15
	// DefaultMaxBodyBytes caps incoming request payloads at 1 MiB.
	DefaultMaxBodyBytes int64 = 1 << 20
)

// ResponseSpec configures the HTTP response behavior of a route.
type ResponseSpec struct {
	Mode   string `yaml:"mode" json:"mode"`
	Status int    `yaml:"status" json:"status"`
	Body   string `yaml:"body" json:"body"`
}

// Spec defines the configuration for a route with type "http".
type Spec struct {
	Path         string       `yaml:"path" json:"path"`
	Methods      []string     `yaml:"methods" json:"methods"`
	When         string       `yaml:"when" json:"when"`
	LockKey      string       `yaml:"lock_key" json:"lock_key"`
	Concurrency  int          `yaml:"concurrency" json:"concurrency"`
	QueueSize    *int         `yaml:"queue_size" json:"queue_size"`
	MaxHops      int          `yaml:"max_hops" json:"max_hops"`
	MaxBodyBytes int64        `yaml:"max_body_bytes" json:"max_body_bytes"`
	EntryRef     string       `yaml:"entry_ref" json:"entry_ref"`
	Response     ResponseSpec `yaml:"response" json:"response"`
}

// Driver compiles "http" route resources.
type Driver struct{}

// New returns a new HTTP TriggerDriver.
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
		return nil, fmt.Errorf("decode http trigger spec: %w", err)
	}
	if spec.Path == "" || !strings.HasPrefix(spec.Path, "/") {
		return nil, fmt.Errorf("http trigger spec: path %q must start with '/'", spec.Path)
	}
	if strings.TrimSpace(spec.EntryRef) == "" {
		return nil, fmt.Errorf("http trigger spec: entry_ref must not be empty")
	}

	entryRef, err := ctx.ResolveRef(ctx.Namespace(), spi.KindNode, spec.EntryRef)
	if err != nil {
		return nil, fmt.Errorf("http trigger entry_ref: %w", err)
	}

	methods := make([]string, 0, len(spec.Methods))
	for _, m := range spec.Methods {
		upper := strings.ToUpper(strings.TrimSpace(m))
		if upper != "" {
			methods = append(methods, upper)
		}
	}
	if len(methods) == 0 {
		methods = []string{http.MethodPost}
	}

	var whenProg *vm.Program
	if strings.TrimSpace(spec.When) != "" {
		whenProg, err = ctx.CompileBool(spec.When)
		if err != nil {
			return nil, fmt.Errorf("http trigger when: %w", err)
		}
	}

	var lockKeyProg *vm.Program
	if strings.TrimSpace(spec.LockKey) != "" {
		lockKeyProg, err = ctx.CompileString(spec.LockKey)
		if err != nil {
			return nil, fmt.Errorf("http trigger lock_key: %w", err)
		}
	}

	concurrency := spec.Concurrency
	if concurrency == 0 {
		concurrency = DefaultConcurrency
	}
	if concurrency < 0 {
		return nil, fmt.Errorf("http trigger spec: concurrency must be positive, got %d", concurrency)
	}
	queueSize := DefaultQueueSize
	if spec.QueueSize != nil {
		queueSize = *spec.QueueSize
	}
	if queueSize < 0 {
		return nil, fmt.Errorf("http trigger spec: queue_size must be non-negative, got %d", queueSize)
	}
	maxHops := spec.MaxHops
	if maxHops == 0 {
		maxHops = DefaultMaxHops
	}
	if maxHops < 0 {
		return nil, fmt.Errorf("http trigger spec: max_hops must be positive, got %d", maxHops)
	}
	maxBodyBytes := spec.MaxBodyBytes
	if maxBodyBytes == 0 {
		maxBodyBytes = DefaultMaxBodyBytes
	}
	if maxBodyBytes < 0 {
		return nil, fmt.Errorf("http trigger spec: max_body_bytes must be positive, got %d", maxBodyBytes)
	}

	mode := strings.ToLower(strings.TrimSpace(spec.Response.Mode))
	if mode == "" {
		mode = "async"
	}
	if mode != "async" && mode != "sync" {
		return nil, fmt.Errorf("http trigger spec: unsupported response.mode %q (expected \"async\" or \"sync\")", spec.Response.Mode)
	}

	status := spec.Response.Status
	if status == 0 {
		status = http.StatusOK
	}
	if status < 100 || status > 599 {
		return nil, fmt.Errorf("http trigger spec: invalid response.status %d", status)
	}

	return &compiledTrigger{
		id:          raw.QualifiedID(),
		typ:         raw.Type,
		path:        spec.Path,
		methods:     methods,
		entryRef:    entryRef,
		whenProg:    whenProg,
		lockKeyProg: lockKeyProg,
		policy: spi.ConcurrencyPolicy{
			Concurrency: concurrency,
			QueueSize:   queueSize,
			MaxHops:     maxHops,
		},
		maxBodyBytes:   maxBodyBytes,
		responseMode:   mode,
		responseStatus: status,
		responseBody:   spec.Response.Body,
	}, nil
}

type compiledTrigger struct {
	id             spi.QualifiedID
	typ            string
	path           string
	methods        []string
	entryRef       spi.QualifiedID
	whenProg       *vm.Program
	lockKeyProg    *vm.Program
	policy         spi.ConcurrencyPolicy
	maxBodyBytes   int64
	responseMode   string
	responseStatus int
	responseBody   string
}

func (t *compiledTrigger) ID() spi.QualifiedID                    { return t.id }
func (t *compiledTrigger) Type() string                           { return t.typ }
func (t *compiledTrigger) EntryNodeRef() spi.QualifiedID          { return t.entryRef }
func (t *compiledTrigger) ConcurrencyPolicy() spi.ConcurrencyPolicy { return t.policy }
func (t *compiledTrigger) ResponseMode() string                   { return t.responseMode }
func (t *compiledTrigger) HTTPPath() string                       { return t.path }
func (t *compiledTrigger) HTTPMethods() []string                  { return slices.Clone(t.methods) }
func (t *compiledTrigger) MaxBodyBytes() int64                    { return t.maxBodyBytes }
func (t *compiledTrigger) ResponseStatus() int                    { return t.responseStatus }
func (t *compiledTrigger) ResponseBody() string                   { return t.responseBody }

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
