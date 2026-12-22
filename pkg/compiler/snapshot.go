// Package compiler links and statically validates flat raw resources and a driver
// Registry into an immutable, executable Snapshot.
package compiler

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/mindmain/hok/pkg/spi"
)

// Snapshot is an immutable compiled execution graph swapped atomically by the Engine.
type Snapshot struct {
	Funcs      []spi.QualifiedID
	Actions    map[spi.QualifiedID]spi.CompiledAction
	Nodes      map[spi.QualifiedID]spi.CompiledNode
	Routes     map[spi.QualifiedID]spi.CompiledTrigger
	HTTPRoutes map[string]map[string]spi.CompiledTrigger
	CreatedAt  time.Time
}

// Action returns the compiled action for id, if present.
func (s *Snapshot) Action(id spi.QualifiedID) (spi.CompiledAction, bool) {
	if s == nil {
		return nil, false
	}
	a, ok := s.Actions[id]
	return a, ok
}

// Node returns the compiled graph node for id, if present.
func (s *Snapshot) Node(id spi.QualifiedID) (spi.CompiledNode, bool) {
	if s == nil {
		return nil, false
	}
	n, ok := s.Nodes[id]
	return n, ok
}

// Route returns the compiled trigger route for id, if present.
func (s *Snapshot) Route(id spi.QualifiedID) (spi.CompiledTrigger, bool) {
	if s == nil {
		return nil, false
	}
	r, ok := s.Routes[id]
	return r, ok
}

// ResolveRoute looks up a route by qualified ("ns.id") or bare ("id") reference.
// Bare references prefer DefaultNamespace and otherwise succeed only if uniquely matched.
func (s *Snapshot) ResolveRoute(ref string) (spi.CompiledTrigger, error) {
	if s == nil {
		return nil, spi.ErrNoSnapshot
	}
	if ref == "" {
		return nil, fmt.Errorf("%w: empty route reference", spi.ErrRouteNotFound)
	}
	if ns, id, ok := strings.Cut(ref, "."); ok {
		r, found := s.Routes[spi.QualifiedID{Namespace: ns, ID: id}]
		if !found {
			return nil, fmt.Errorf("%w: %s", spi.ErrRouteNotFound, ref)
		}
		return r, nil
	}

	if r, found := s.Routes[spi.QualifiedID{Namespace: spi.DefaultNamespace, ID: ref}]; found {
		return r, nil
	}

	var matches []spi.CompiledTrigger
	for qid, r := range s.Routes {
		if qid.ID == ref {
			matches = append(matches, r)
		}
	}
	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("%w: %s", spi.ErrRouteNotFound, ref)
	case 1:
		return matches[0], nil
	default:
		return nil, fmt.Errorf("%w: ambiguous route reference %q", spi.ErrRouteNotFound, ref)
	}
}

// MatchHTTP looks up an HTTP trigger matching exact path and HTTP method.
// If the path matches but the method is disallowed, allowedMethods contains the sorted allowed methods.
func (s *Snapshot) MatchHTTP(path, method string) (trigger spi.CompiledTrigger, allowedMethods []string, pathMatched bool) {
	if s == nil {
		return nil, nil, false
	}
	methods, ok := s.HTTPRoutes[path]
	if !ok {
		return nil, nil, false
	}
	upper := strings.ToUpper(method)
	if trig, found := methods[upper]; found {
		return trig, nil, true
	}
	allowed := slices.Sorted(maps.Keys(methods))
	return nil, allowed, true
}

// Summary contains resource counts for a compiled snapshot.
type Summary struct {
	Funcs   int `json:"funcs"`
	Actions int `json:"actions"`
	Nodes   int `json:"nodes"`
	Routes  int `json:"routes"`
}

// Summary returns aggregate counts for the compiled graph.
func (s *Snapshot) Summary() Summary {
	if s == nil {
		return Summary{}
	}
	return Summary{
		Funcs:   len(s.Funcs),
		Actions: len(s.Actions),
		Nodes:   len(s.Nodes),
		Routes:  len(s.Routes),
	}
}

// GraphEdge represents a directed edge in the compiled execution graph.
type GraphEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Kind string `json:"kind"` // "entry", "next", "action", "subflow"
}

// GraphNode represents a node in the exported graph description.
type GraphNode struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Type string `json:"type,omitempty"`
}

// GraphInfo is a serializable, defensive view of the compiled snapshot.
type GraphInfo struct {
	Summary Summary     `json:"summary"`
	Nodes   []GraphNode `json:"nodes"`
	Edges   []GraphEdge `json:"edges"`
}

// GraphInfo builds a deterministic graph description suitable for text, JSON, or DOT rendering.
func (s *Snapshot) GraphInfo() GraphInfo {
	if s == nil {
		return GraphInfo{}
	}
	info := GraphInfo{Summary: s.Summary()}

	for _, id := range slices.SortedFunc(maps.Keys(s.Routes), compareQID) {
		r := s.Routes[id]
		info.Nodes = append(info.Nodes, GraphNode{ID: id.String(), Kind: string(spi.KindRoute), Type: r.Type()})
		if entry := r.EntryNodeRef(); !entry.IsZero() {
			info.Edges = append(info.Edges, GraphEdge{From: id.String(), To: entry.String(), Kind: "entry"})
		}
	}
	for _, id := range slices.SortedFunc(maps.Keys(s.Nodes), compareQID) {
		n := s.Nodes[id]
		info.Nodes = append(info.Nodes, GraphNode{ID: id.String(), Kind: string(n.Kind())})
		for _, act := range n.ActionRefs() {
			info.Edges = append(info.Edges, GraphEdge{From: id.String(), To: act.String(), Kind: "action"})
		}
		for _, next := range n.NextNodeRefs() {
			info.Edges = append(info.Edges, GraphEdge{From: id.String(), To: next.String(), Kind: "next"})
		}
	}
	for _, id := range slices.SortedFunc(maps.Keys(s.Actions), compareQID) {
		a := s.Actions[id]
		info.Nodes = append(info.Nodes, GraphNode{ID: id.String(), Kind: string(spi.KindCommand), Type: a.Type()})
		if decl, ok := a.(spi.NodeRefDeclarer); ok {
			for _, ref := range decl.NodeRefs() {
				info.Edges = append(info.Edges, GraphEdge{From: id.String(), To: ref.String(), Kind: "subflow"})
			}
		}
	}
	return info
}
