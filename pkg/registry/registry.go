// Package registry provides a thread-safe, instance-scoped polymorphic registry
// for action, node, trigger, and expression function drivers.
package registry

import (
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/mindmain/hok/pkg/spi"
)

type nodeKey struct {
	kind spi.ResourceKind
	typ  string
}

// Registry stores registered drivers for an engine instance without relying on global state.
type Registry struct {
	mu            sync.RWMutex
	actions       map[string]spi.ActionDriver
	nodes         map[nodeKey]spi.NodeDriver
	nodeKinds     map[spi.ResourceKind]struct{}
	triggers      map[string]spi.TriggerDriver
	exprProviders []spi.ExprFuncProvider
}

// New returns an empty Registry.
func New() *Registry {
	return &Registry{
		actions:   make(map[string]spi.ActionDriver),
		nodes:     make(map[nodeKey]spi.NodeDriver),
		nodeKinds: make(map[spi.ResourceKind]struct{}),
		triggers:  make(map[string]spi.TriggerDriver),
	}
}

// RegisterAction registers an ActionDriver under driverType.
func (r *Registry) RegisterAction(driverType string, driver spi.ActionDriver) error {
	if driverType == "" {
		return fmt.Errorf("register action driver: empty driver type")
	}
	if driver == nil {
		return fmt.Errorf("register action driver %q: nil driver", driverType)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.actions[driverType]; exists {
		return fmt.Errorf("register action driver %q: already registered", driverType)
	}
	r.actions[driverType] = driver
	return nil
}

// RegisterNode registers a NodeDriver under (kind, driverType).
// Pass driverType == "" for single-driver kinds such as step or branch.
func (r *Registry) RegisterNode(kind spi.ResourceKind, driverType string, driver spi.NodeDriver) error {
	if kind == "" {
		return fmt.Errorf("register node driver: empty resource kind")
	}
	if kind == spi.KindFunc || kind == spi.KindCommand || kind == spi.KindRoute || kind == spi.KindNode {
		return fmt.Errorf("register node driver %q: reserved resource kind", kind)
	}
	if driver == nil {
		return fmt.Errorf("register node driver (%s, %q): nil driver", kind, driverType)
	}
	k := nodeKey{kind: kind, typ: driverType}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.nodes[k]; exists {
		return fmt.Errorf("register node driver (%s, %q): already registered", kind, driverType)
	}
	r.nodes[k] = driver
	r.nodeKinds[kind] = struct{}{}
	return nil
}

// RegisterTrigger registers a TriggerDriver under driverType.
func (r *Registry) RegisterTrigger(driverType string, driver spi.TriggerDriver) error {
	if driverType == "" {
		return fmt.Errorf("register trigger driver: empty driver type")
	}
	if driver == nil {
		return fmt.Errorf("register trigger driver %q: nil driver", driverType)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.triggers[driverType]; exists {
		return fmt.Errorf("register trigger driver %q: already registered", driverType)
	}
	r.triggers[driverType] = driver
	return nil
}

// RegisterExprFuncs registers an ExprFuncProvider for expression compilation.
func (r *Registry) RegisterExprFuncs(provider spi.ExprFuncProvider) error {
	if provider == nil {
		return fmt.Errorf("register expr func provider: nil provider")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.exprProviders = append(r.exprProviders, provider)
	return nil
}

// ActionDriver returns the ActionDriver registered for driverType, if any.
func (r *Registry) ActionDriver(driverType string) (spi.ActionDriver, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.actions[driverType]
	return d, ok
}

// NodeDriver returns the NodeDriver registered for (kind, driverType).
// When no exact match exists and driverType equals string(kind) or is empty,
// it falls back to the default driver registered under (kind, "").
func (r *Registry) NodeDriver(kind spi.ResourceKind, driverType string) (spi.NodeDriver, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if d, ok := r.nodes[nodeKey{kind: kind, typ: driverType}]; ok {
		return d, true
	}
	if driverType == "" || driverType == string(kind) {
		d, ok := r.nodes[nodeKey{kind: kind, typ: ""}]
		return d, ok
	}
	return nil, false
}

// TriggerDriver returns the TriggerDriver registered for driverType, if any.
func (r *Registry) TriggerDriver(driverType string) (spi.TriggerDriver, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.triggers[driverType]
	return d, ok
}

// IsNodeKind reports whether kind has at least one registered NodeDriver.
func (r *Registry) IsNodeKind(kind spi.ResourceKind) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.nodeKinds[kind]
	return ok
}

// ExprFuncProviders returns a defensive copy of all registered expression function providers.
func (r *Registry) ExprFuncProviders() []spi.ExprFuncProvider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Clone(r.exprProviders)
}

// Clone returns an independent shallow copy of the registry so callers can add
// test or environment-specific drivers without mutating the original.
func (r *Registry) Clone() *Registry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return &Registry{
		actions:       maps.Clone(r.actions),
		nodes:         maps.Clone(r.nodes),
		nodeKinds:     maps.Clone(r.nodeKinds),
		triggers:      maps.Clone(r.triggers),
		exprProviders: slices.Clone(r.exprProviders),
	}
}

// Builder provides a fluent API for constructing a Registry.
type Builder struct {
	reg *Registry
	err error
}

// NewBuilder returns a new fluent Registry builder.
func NewBuilder() *Builder {
	return &Builder{reg: New()}
}

// Action registers an ActionDriver on the builder.
func (b *Builder) Action(driverType string, driver spi.ActionDriver) *Builder {
	if b.err != nil {
		return b
	}
	b.err = b.reg.RegisterAction(driverType, driver)
	return b
}

// Node registers a NodeDriver on the builder.
func (b *Builder) Node(kind spi.ResourceKind, driverType string, driver spi.NodeDriver) *Builder {
	if b.err != nil {
		return b
	}
	b.err = b.reg.RegisterNode(kind, driverType, driver)
	return b
}

// Trigger registers a TriggerDriver on the builder.
func (b *Builder) Trigger(driverType string, driver spi.TriggerDriver) *Builder {
	if b.err != nil {
		return b
	}
	b.err = b.reg.RegisterTrigger(driverType, driver)
	return b
}

// ExprFuncs registers an ExprFuncProvider on the builder.
func (b *Builder) ExprFuncs(provider spi.ExprFuncProvider) *Builder {
	if b.err != nil {
		return b
	}
	b.err = b.reg.RegisterExprFuncs(provider)
	return b
}

// Build returns the constructed Registry or the first registration error encountered.
func (b *Builder) Build() (*Registry, error) {
	if b.err != nil {
		return nil, b.err
	}
	return b.reg.Clone(), nil
}
