package compiler

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/mindmain/hok/pkg/exprvm"
	"github.com/mindmain/hok/pkg/registry"
	"github.com/mindmain/hok/pkg/spi"
)

// Compiler links flat raw resources against a Registry into an immutable Snapshot.
type Compiler struct{}

// New returns a new Compiler instance.
func New() *Compiler {
	return &Compiler{}
}

// Compile validates, decodes, compiles expressions, and statically links all references.
// Any missing driver, unknown YAML field, invalid expression, cyclic func, broken reference,
// or duplicate route collision fails fast with a descriptive error.
func (c *Compiler) Compile(ctx context.Context, resources []spi.RawResource, reg *registry.Registry) (*Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("compile aborted: %w", err)
	}
	if reg == nil {
		return nil, fmt.Errorf("compile: registry must not be nil")
	}

	cat, err := catalogResources(resources, reg)
	if err != nil {
		return nil, err
	}

	// Pass 2: decode and compile custom func resources in topological order.
	funcResources := make([]exprvm.FuncResource, 0, len(cat.funcs))
	funcIDs := make([]spi.QualifiedID, 0, len(cat.funcs))
	for _, raw := range cat.funcs {
		var spec exprvm.FuncSpec
		if raw.Spec == nil {
			return nil, fmt.Errorf("func %s (%s): missing spec", raw.QualifiedID(), raw.Source)
		}
		if err := raw.Spec.Decode(&spec); err != nil {
			return nil, fmt.Errorf("decode func %s (%s): %w", raw.QualifiedID(), raw.Source, err)
		}
		funcResources = append(funcResources, exprvm.FuncResource{
			ID:     raw.QualifiedID(),
			Spec:   spec,
			Source: raw.Source,
		})
		funcIDs = append(funcIDs, raw.QualifiedID())
	}
	slices.SortFunc(funcIDs, compareQID)

	exprSet, err := exprvm.NewCompilerSet(funcResources, reg.ExprFuncProviders())
	if err != nil {
		return nil, fmt.Errorf("compile funcs: %w", err)
	}

	resolver := &catalogResolver{cat: cat}

	// Pass 3: compile command actions.
	actions := make(map[spi.QualifiedID]spi.CompiledAction, len(cat.actions))
	actionSources := make(map[spi.QualifiedID]string, len(cat.actions))
	for _, raw := range cat.actions {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("compile aborted: %w", err)
		}
		if raw.Type == "" {
			return nil, fmt.Errorf("command %s (%s): driver type is required", raw.QualifiedID(), raw.Source)
		}
		drv, ok := reg.ActionDriver(raw.Type)
		if !ok {
			return nil, fmt.Errorf("command %s (%s): unknown action driver type %q", raw.QualifiedID(), raw.Source, raw.Type)
		}
		cctx := newCompileContext(raw.QualifiedID().Namespace, exprSet, resolver)
		compiled, err := drv.Compile(cctx, raw)
		if err != nil {
			return nil, fmt.Errorf("compile command %s (%s): %w", raw.QualifiedID(), raw.Source, err)
		}
		qid := raw.QualifiedID()
		actions[qid] = compiled
		actionSources[qid] = raw.Source
	}

	// Pass 4: compile graph nodes (step, branch, and any custom NodeDriver kinds).
	nodes := make(map[spi.QualifiedID]spi.CompiledNode, len(cat.nodes))
	nodeSources := make(map[spi.QualifiedID]string, len(cat.nodes))
	for _, raw := range cat.nodes {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("compile aborted: %w", err)
		}
		drv, ok := reg.NodeDriver(raw.Kind, raw.Type)
		if !ok {
			return nil, fmt.Errorf("node %s %s (%s): unknown node driver type %q", raw.Kind, raw.QualifiedID(), raw.Source, raw.Type)
		}
		cctx := newCompileContext(raw.QualifiedID().Namespace, exprSet, resolver)
		compiled, err := drv.Compile(cctx, raw)
		if err != nil {
			return nil, fmt.Errorf("compile %s %s (%s): %w", raw.Kind, raw.QualifiedID(), raw.Source, err)
		}
		qid := raw.QualifiedID()
		nodes[qid] = compiled
		nodeSources[qid] = raw.Source
	}

	// Pass 5: compile route triggers.
	routes := make(map[spi.QualifiedID]spi.CompiledTrigger, len(cat.routes))
	routeSources := make(map[spi.QualifiedID]string, len(cat.routes))
	for _, raw := range cat.routes {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("compile aborted: %w", err)
		}
		if raw.Type == "" {
			return nil, fmt.Errorf("route %s (%s): driver type is required", raw.QualifiedID(), raw.Source)
		}
		drv, ok := reg.TriggerDriver(raw.Type)
		if !ok {
			return nil, fmt.Errorf("route %s (%s): unknown trigger driver type %q", raw.QualifiedID(), raw.Source, raw.Type)
		}
		cctx := newCompileContext(raw.QualifiedID().Namespace, exprSet, resolver)
		compiled, err := drv.Compile(cctx, raw)
		if err != nil {
			return nil, fmt.Errorf("compile route %s (%s): %w", raw.QualifiedID(), raw.Source, err)
		}
		qid := raw.QualifiedID()
		routes[qid] = compiled
		routeSources[qid] = raw.Source
	}

	// Pass 6: static link verification and HTTP path/method collision checks.
	for _, id := range slices.SortedFunc(maps.Keys(nodes), compareQID) {
		node := nodes[id]
		src := nodeSources[id]
		for _, actRef := range node.ActionRefs() {
			if _, ok := actions[actRef]; !ok {
				return nil, fmt.Errorf("%s %s (%s): references unknown command %s", node.Kind(), id, src, actRef)
			}
		}
		for _, nextRef := range node.NextNodeRefs() {
			if _, ok := nodes[nextRef]; !ok {
				return nil, fmt.Errorf("%s %s (%s): references unknown node %s", node.Kind(), id, src, nextRef)
			}
		}
	}

	for _, id := range slices.SortedFunc(maps.Keys(actions), compareQID) {
		act := actions[id]
		src := actionSources[id]
		if decl, ok := act.(spi.NodeRefDeclarer); ok {
			for _, nodeRef := range decl.NodeRefs() {
				if _, exists := nodes[nodeRef]; !exists {
					return nil, fmt.Errorf("command %s (%s): references unknown node %s", id, src, nodeRef)
				}
			}
		}
	}

	httpRoutes := make(map[string]map[string]spi.CompiledTrigger)
	for _, id := range slices.SortedFunc(maps.Keys(routes), compareQID) {
		rt := routes[id]
		src := routeSources[id]
		entry := rt.EntryNodeRef()
		if entry.IsZero() {
			return nil, fmt.Errorf("route %s (%s): entry_ref must not be empty", id, src)
		}
		if _, ok := nodes[entry]; !ok {
			return nil, fmt.Errorf("route %s (%s): entry_ref references unknown node %s", id, src, entry)
		}

		ht, ok := rt.(spi.HTTPTrigger)
		if !ok {
			continue
		}
		path := ht.HTTPPath()
		if path == "" || !strings.HasPrefix(path, "/") {
			return nil, fmt.Errorf("route %s (%s): HTTP path %q must start with '/'", id, src, path)
		}
		if httpRoutes[path] == nil {
			httpRoutes[path] = make(map[string]spi.CompiledTrigger)
		}
		for _, m := range ht.HTTPMethods() {
			method := strings.ToUpper(strings.TrimSpace(m))
			if method == "" {
				return nil, fmt.Errorf("route %s (%s): HTTP method must not be empty", id, src)
			}
			if prev, exists := httpRoutes[path][method]; exists {
				return nil, fmt.Errorf("route %s (%s): HTTP %s %s collides with route %s", id, src, method, path, prev.ID())
			}
			httpRoutes[path][method] = rt
		}
	}

	return &Snapshot{
		Funcs:      funcIDs,
		Actions:    actions,
		Nodes:      nodes,
		Routes:     routes,
		HTTPRoutes: httpRoutes,
		CreatedAt:  time.Now().UTC(),
	}, nil
}

type catalog struct {
	funcs   []spi.RawResource
	actions []spi.RawResource
	nodes   []spi.RawResource
	routes  []spi.RawResource

	funcIDs   map[spi.QualifiedID]struct{}
	actionIDs map[spi.QualifiedID]struct{}
	nodeIDs   map[spi.QualifiedID]struct{}
	routeIDs  map[spi.QualifiedID]struct{}
}

func catalogResources(resources []spi.RawResource, reg *registry.Registry) (*catalog, error) {
	cat := &catalog{
		funcIDs:   make(map[spi.QualifiedID]struct{}),
		actionIDs: make(map[spi.QualifiedID]struct{}),
		nodeIDs:   make(map[spi.QualifiedID]struct{}),
		routeIDs:  make(map[spi.QualifiedID]struct{}),
	}
	seenKeys := make(map[spi.ResourceKey]string, len(resources))

	for _, raw := range resources {
		if raw.Namespace == "" {
			raw.Namespace = spi.DefaultNamespace
		}
		if strings.Contains(raw.Namespace, ".") {
			return nil, fmt.Errorf("resource %s (%s): namespace %q must not contain '.'", raw.Key(), raw.Source, raw.Namespace)
		}
		if raw.ID == "" {
			return nil, fmt.Errorf("resource kind %q (%s): id must not be empty", raw.Kind, raw.Source)
		}
		if strings.Contains(raw.ID, ".") {
			return nil, fmt.Errorf("resource %s (%s): id %q must not contain '.'", raw.Key(), raw.Source, raw.ID)
		}
		if raw.Kind == "" {
			return nil, fmt.Errorf("resource %s (%s): kind must not be empty", raw.QualifiedID(), raw.Source)
		}

		key := raw.Key()
		if prevSrc, dup := seenKeys[key]; dup {
			return nil, fmt.Errorf("duplicate resource %s (first: %s, duplicate: %s)", key, prevSrc, raw.Source)
		}
		seenKeys[key] = raw.Source

		qid := raw.QualifiedID()
		switch {
		case raw.Kind == spi.KindFunc:
			cat.funcs = append(cat.funcs, raw)
			cat.funcIDs[qid] = struct{}{}
		case raw.Kind == spi.KindCommand:
			cat.actions = append(cat.actions, raw)
			cat.actionIDs[qid] = struct{}{}
		case raw.Kind == spi.KindRoute:
			cat.routes = append(cat.routes, raw)
			cat.routeIDs[qid] = struct{}{}
		case reg.IsNodeKind(raw.Kind):
			if raw.ID == spi.TerminalRef {
				return nil, fmt.Errorf("node %s %s (%s): id %q is reserved as terminal sentinel", raw.Kind, qid, raw.Source, spi.TerminalRef)
			}
			if _, dup := cat.nodeIDs[qid]; dup {
				return nil, fmt.Errorf("duplicate graph node id %s across node kinds (%s)", qid, raw.Source)
			}
			cat.nodes = append(cat.nodes, raw)
			cat.nodeIDs[qid] = struct{}{}
		default:
			return nil, fmt.Errorf("resource %s (%s): unknown resource kind %q", key, raw.Source, raw.Kind)
		}
	}

	return cat, nil
}

type catalogResolver struct {
	cat *catalog
}

func (r *catalogResolver) resolve(currentNS string, kind spi.ResourceKind, ref string) (spi.QualifiedID, error) {
	if currentNS == "" {
		currentNS = spi.DefaultNamespace
	}
	if ref == "" {
		return spi.QualifiedID{}, fmt.Errorf("reference for kind %q must not be empty", kind)
	}

	var index map[spi.QualifiedID]struct{}
	switch kind {
	case spi.KindFunc:
		index = r.cat.funcIDs
	case spi.KindCommand:
		index = r.cat.actionIDs
	case spi.KindRoute:
		index = r.cat.routeIDs
	default:
		// All graph node kinds (step, branch, custom) share the node ID space.
		index = r.cat.nodeIDs
	}

	if ns, id, ok := strings.Cut(ref, "."); ok {
		if ns == "" || id == "" {
			return spi.QualifiedID{}, fmt.Errorf("invalid qualified reference %q", ref)
		}
		qid := spi.QualifiedID{Namespace: ns, ID: id}
		if _, exists := index[qid]; !exists {
			return spi.QualifiedID{}, fmt.Errorf("unknown %s reference %q", kind, ref)
		}
		return qid, nil
	}

	local := spi.QualifiedID{Namespace: currentNS, ID: ref}
	if _, exists := index[local]; exists {
		return local, nil
	}
	if currentNS != spi.DefaultNamespace {
		global := spi.QualifiedID{Namespace: spi.DefaultNamespace, ID: ref}
		if _, exists := index[global]; exists {
			return global, nil
		}
	}
	return spi.QualifiedID{}, fmt.Errorf("unknown %s reference %q (checked namespace %q and %q)", kind, ref, currentNS, spi.DefaultNamespace)
}

type compileContext struct {
	spi.ExprCompiler
	namespace string
	resolver  *catalogResolver
}

func newCompileContext(ns string, exprSet *exprvm.CompilerSet, resolver *catalogResolver) spi.CompileContext {
	if ns == "" {
		ns = spi.DefaultNamespace
	}
	return &compileContext{
		ExprCompiler: exprSet.ForNamespace(ns),
		namespace:    ns,
		resolver:     resolver,
	}
}

func (c *compileContext) Namespace() string {
	return c.namespace
}

func (c *compileContext) ResolveRef(currentNS string, kind spi.ResourceKind, ref string) (spi.QualifiedID, error) {
	if currentNS == "" {
		currentNS = c.namespace
	}
	return c.resolver.resolve(currentNS, kind, ref)
}

func compareQID(a, b spi.QualifiedID) int {
	if c := strings.Compare(a.Namespace, b.Namespace); c != 0 {
		return c
	}
	return strings.Compare(a.ID, b.ID)
}
