// Package spi defines the Service Provider Interfaces and core resource contracts
// shared by the compiler, engine, stores, coordinators, observers, and plugins.
package spi

import "fmt"

const (
	// DefaultNamespace is assigned to resources that omit an explicit namespace.
	DefaultNamespace = "global"

	// TerminalRef is the sentinel reference indicating graph termination.
	TerminalRef = "stop"
)

// ResourceKind identifies the category of a flat graph resource.
type ResourceKind string

const (
	// KindFunc identifies a reusable compiled expression function resource.
	KindFunc ResourceKind = "func"
	// KindCommand identifies a polymorphic action resource executed by steps.
	KindCommand ResourceKind = "command"
	// KindStep identifies a graph node that evaluates inputs and invokes a command.
	KindStep ResourceKind = "step"
	// KindBranch identifies a pure decision node that routes based on ordered rules.
	KindBranch ResourceKind = "branch"
	// KindRoute identifies a trigger resource that binds events to an entry node.
	KindRoute ResourceKind = "route"
	// KindNode is the logical lookup kind spanning all compiled graph node kinds.
	KindNode ResourceKind = "node"
)

// QualifiedID uniquely addresses a resource within its kind-space using namespace and ID.
type QualifiedID struct {
	Namespace string `json:"namespace" yaml:"namespace"`
	ID        string `json:"id" yaml:"id"`
}

// String returns the canonical "namespace.id" representation, or empty if zero.
func (q QualifiedID) String() string {
	if q.Namespace == "" && q.ID == "" {
		return ""
	}
	if q.Namespace == "" {
		return q.ID
	}
	return q.Namespace + "." + q.ID
}

// IsZero reports whether both Namespace and ID are empty.
func (q QualifiedID) IsZero() bool {
	return q.Namespace == "" && q.ID == ""
}

// ResourceKey uniquely identifies a raw resource envelope within a layer.
type ResourceKey struct {
	Namespace string
	Kind      ResourceKind
	ID        string
}

// String returns the canonical "namespace.kind.id" key representation.
func (k ResourceKey) String() string {
	return fmt.Sprintf("%s.%s.%s", k.Namespace, k.Kind, k.ID)
}

// SpecDecoder performs lazy, strictly typed stage-2 decoding of a resource spec.
type SpecDecoder interface {
	Decode(target any) error
}

// RawResource is the normalized envelope produced by every RawResourceStore.
type RawResource struct {
	Namespace string            // Defaults to DefaultNamespace ("global").
	Kind      ResourceKind      // Resource kind such as command, route, step, branch, func, or custom node kind.
	Type      string            // Driver type (optional for single-driver kinds like step, branch, func).
	ID        string            // Unique within (Namespace, Kind).
	Labels    map[string]string // Optional arbitrary metadata.
	Spec      SpecDecoder       // Lazy stage-2 decoder wrapping YAML/JSON/struct payload.
	Source    string            // Origin location (e.g., file:line) for compile diagnostics.
}

// QualifiedID returns the resource's namespace-qualified identifier, applying DefaultNamespace if empty.
func (r RawResource) QualifiedID() QualifiedID {
	ns := r.Namespace
	if ns == "" {
		ns = DefaultNamespace
	}
	return QualifiedID{Namespace: ns, ID: r.ID}
}

// Key returns the unique (Namespace, Kind, ID) key for this resource envelope.
func (r RawResource) Key() ResourceKey {
	q := r.QualifiedID()
	return ResourceKey{
		Namespace: q.Namespace,
		Kind:      r.Kind,
		ID:        q.ID,
	}
}
