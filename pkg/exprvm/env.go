// Package exprvm wraps github.com/expr-lang/expr with typed evaluation environments,
// safe standard helper functions, and topologically compiled custom func resources.
package exprvm

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/parser"
	"github.com/expr-lang/expr/vm"

	"github.com/mindmain/hok/pkg/spi"
)

// FuncSpec defines the stage-2 schema for a custom "func" resource.
type FuncSpec struct {
	Params []string `yaml:"params" json:"params"`
	Expr   string   `yaml:"expr" json:"expr"`
}

// FuncResource pairs a qualified resource ID and source location with its decoded FuncSpec.
type FuncResource struct {
	ID     spi.QualifiedID
	Spec   FuncSpec
	Source string
}

type compiledFunc struct {
	id     spi.QualifiedID
	params []string
	prog   *vm.Program
	def    spi.ExprFuncDef
}

// CompilerSet holds built-in helpers, provider functions, and topologically compiled
// custom func resources ready to produce namespace-scoped spi.ExprCompiler instances.
type CompilerSet struct {
	baseDefs []spi.ExprFuncDef
	byNS     map[string]map[string]compiledFunc
}

// NewCompilerSet validates, topologically orders, and compiles all custom func resources.
// Circular dependencies (including self-recursion) return an explicit cycle error.
func NewCompilerSet(funcs []FuncResource, providers []spi.ExprFuncProvider) (*CompilerSet, error) {
	baseDefs := Builtins()
	for _, p := range providers {
		if p == nil {
			continue
		}
		for _, def := range p.ExprFuncs() {
			if def.Name == "" {
				return nil, fmt.Errorf("expr provider returned function with empty name")
			}
			if def.Fn == nil {
				return nil, fmt.Errorf("expr provider function %q has nil callback", def.Name)
			}
			baseDefs = append(baseDefs, def)
		}
	}

	byID := make(map[spi.QualifiedID]FuncResource, len(funcs))
	byNameNS := make(map[string]map[string]spi.QualifiedID)
	for _, f := range funcs {
		if f.ID.Namespace == "" {
			f.ID.Namespace = spi.DefaultNamespace
		}
		if f.ID.ID == "" {
			return nil, fmt.Errorf("func %s: empty id", f.Source)
		}
		if f.Spec.Expr == "" {
			return nil, fmt.Errorf("func %s (%s): expr must not be empty", f.ID, f.Source)
		}
		seenParams := make(map[string]struct{}, len(f.Spec.Params))
		for _, p := range f.Spec.Params {
			if p == "" {
				return nil, fmt.Errorf("func %s (%s): parameter name must not be empty", f.ID, f.Source)
			}
			if _, dup := seenParams[p]; dup {
				return nil, fmt.Errorf("func %s (%s): duplicate parameter %q", f.ID, f.Source, p)
			}
			seenParams[p] = struct{}{}
		}
		if _, dup := byID[f.ID]; dup {
			return nil, fmt.Errorf("duplicate func resource %s", f.ID)
		}
		byID[f.ID] = f
		if byNameNS[f.ID.Namespace] == nil {
			byNameNS[f.ID.Namespace] = make(map[string]spi.QualifiedID)
		}
		byNameNS[f.ID.Namespace][f.ID.ID] = f.ID
	}

	deps, err := buildFuncDeps(byID, byNameNS)
	if err != nil {
		return nil, err
	}

	order, err := topoSortFuncs(byID, deps)
	if err != nil {
		return nil, err
	}

	set := &CompilerSet{
		baseDefs: baseDefs,
		byNS:     make(map[string]map[string]compiledFunc),
	}

	for _, id := range order {
		f := byID[id]
		cf, err := compileSingleFunc(f, set.optionsForNamespace(id.Namespace))
		if err != nil {
			return nil, err
		}
		if set.byNS[id.Namespace] == nil {
			set.byNS[id.Namespace] = make(map[string]compiledFunc)
		}
		set.byNS[id.Namespace][id.ID] = cf
	}

	return set, nil
}

// ForNamespace returns an spi.ExprCompiler that resolves custom funcs in ns, falling back to global.
func (s *CompilerSet) ForNamespace(ns string) spi.ExprCompiler {
	if ns == "" {
		ns = spi.DefaultNamespace
	}
	return nsCompiler{opts: s.optionsForNamespace(ns)}
}

func (s *CompilerSet) optionsForNamespace(ns string) []expr.Option {
	defs := make(map[string]spi.ExprFuncDef, len(s.baseDefs))
	for _, d := range s.baseDefs {
		defs[d.Name] = d
	}
	for name, cf := range s.byNS[spi.DefaultNamespace] {
		defs[name] = cf.def
	}
	if ns != spi.DefaultNamespace {
		for name, cf := range s.byNS[ns] {
			defs[name] = cf.def
		}
	}

	names := slices.Sorted(maps.Keys(defs))
	opts := make([]expr.Option, 0, len(names))
	for _, name := range names {
		d := defs[name]
		opts = append(opts, expr.Function(d.Name, d.Fn, d.Types...))
	}
	return opts
}

type nsCompiler struct {
	opts []expr.Option
}

func (c nsCompiler) CompileBool(src string) (*vm.Program, error) {
	if strings.TrimSpace(src) == "" {
		return nil, fmt.Errorf("expression must not be empty")
	}
	opts := make([]expr.Option, 0, len(c.opts)+2)
	opts = append(opts, c.opts...)
	opts = append(opts, expr.Env(spi.EvalEnv{}), expr.AsBool())
	prog, err := expr.Compile(src, opts...)
	if err != nil {
		return nil, fmt.Errorf("compile bool expr %q: %w", src, err)
	}
	return prog, nil
}

func (c nsCompiler) CompileString(src string) (*vm.Program, error) {
	if strings.TrimSpace(src) == "" {
		return nil, fmt.Errorf("expression must not be empty")
	}
	opts := make([]expr.Option, 0, len(c.opts)+2)
	opts = append(opts, c.opts...)
	opts = append(opts, expr.Env(spi.EvalEnv{}), expr.AsKind(reflect.String))
	prog, err := expr.Compile(src, opts...)
	if err != nil {
		return nil, fmt.Errorf("compile string expr %q: %w", src, err)
	}
	return prog, nil
}

func (c nsCompiler) CompileAny(src string) (*vm.Program, error) {
	if strings.TrimSpace(src) == "" {
		return nil, fmt.Errorf("expression must not be empty")
	}
	opts := make([]expr.Option, 0, len(c.opts)+1)
	opts = append(opts, c.opts...)
	opts = append(opts, expr.Env(spi.EvalEnv{}))
	prog, err := expr.Compile(src, opts...)
	if err != nil {
		return nil, fmt.Errorf("compile expr %q: %w", src, err)
	}
	return prog, nil
}

// EvalBool executes a compiled boolean program against env.
func EvalBool(prog *vm.Program, env spi.EvalEnv) (bool, error) {
	out, err := expr.Run(prog, env)
	if err != nil {
		return false, fmt.Errorf("eval bool expr: %w", err)
	}
	b, ok := out.(bool)
	if !ok {
		return false, fmt.Errorf("eval bool expr: expected bool result, got %T", out)
	}
	return b, nil
}

// EvalString executes a compiled string program against env.
func EvalString(prog *vm.Program, env spi.EvalEnv) (string, error) {
	out, err := expr.Run(prog, env)
	if err != nil {
		return "", fmt.Errorf("eval string expr: %w", err)
	}
	s, ok := out.(string)
	if !ok {
		return "", fmt.Errorf("eval string expr: expected string result, got %T", out)
	}
	return s, nil
}

// EvalAny executes a compiled program of any return type against env.
func EvalAny(prog *vm.Program, env spi.EvalEnv) (any, error) {
	out, err := expr.Run(prog, env)
	if err != nil {
		return nil, fmt.Errorf("eval expr: %w", err)
	}
	return out, nil
}

type callCollector struct {
	names []string
}

func (v *callCollector) Visit(node *ast.Node) {
	call, ok := (*node).(*ast.CallNode)
	if !ok {
		return
	}
	if ident, ok := call.Callee.(*ast.IdentifierNode); ok {
		v.names = append(v.names, ident.Value)
	}
}

func buildFuncDeps(
	byID map[spi.QualifiedID]FuncResource,
	byNameNS map[string]map[string]spi.QualifiedID,
) (map[spi.QualifiedID][]spi.QualifiedID, error) {
	deps := make(map[spi.QualifiedID][]spi.QualifiedID, len(byID))
	for _, id := range slices.SortedFunc(maps.Keys(byID), compareQID) {
		f := byID[id]
		tree, err := parser.Parse(f.Spec.Expr)
		if err != nil {
			return nil, fmt.Errorf("parse func %s (%s): %w", id, f.Source, err)
		}
		paramSet := make(map[string]struct{}, len(f.Spec.Params))
		for _, p := range f.Spec.Params {
			paramSet[p] = struct{}{}
		}
		collector := &callCollector{}
		ast.Walk(&tree.Node, collector)

		seen := make(map[spi.QualifiedID]struct{})
		for _, callee := range collector.names {
			if _, isParam := paramSet[callee]; isParam {
				continue
			}
			target, ok := resolveFuncCallee(id.Namespace, callee, byNameNS)
			if !ok {
				continue
			}
			if _, dup := seen[target]; !dup {
				seen[target] = struct{}{}
				deps[id] = append(deps[id], target)
			}
		}
		slices.SortFunc(deps[id], compareQID)
	}
	return deps, nil
}

func resolveFuncCallee(
	currentNS string,
	name string,
	byNameNS map[string]map[string]spi.QualifiedID,
) (spi.QualifiedID, bool) {
	if nsMap, ok := byNameNS[currentNS]; ok {
		if target, ok := nsMap[name]; ok {
			return target, true
		}
	}
	if currentNS != spi.DefaultNamespace {
		if globalMap, ok := byNameNS[spi.DefaultNamespace]; ok {
			if target, ok := globalMap[name]; ok {
				return target, true
			}
		}
	}
	return spi.QualifiedID{}, false
}

const (
	visitUnvisited uint8 = 0
	visitActive    uint8 = 1
	visitDone      uint8 = 2
)

func topoSortFuncs(
	byID map[spi.QualifiedID]FuncResource,
	deps map[spi.QualifiedID][]spi.QualifiedID,
) ([]spi.QualifiedID, error) {
	state := make(map[spi.QualifiedID]uint8, len(byID))
	stack := make([]spi.QualifiedID, 0, len(byID))
	order := make([]spi.QualifiedID, 0, len(byID))

	var visit func(id spi.QualifiedID) error
	visit = func(id spi.QualifiedID) error {
		switch state[id] {
		case visitDone:
			return nil
		case visitActive:
			idx := slices.Index(stack, id)
			cycle := append(slices.Clone(stack[idx:]), id)
			parts := make([]string, len(cycle))
			for i, item := range cycle {
				parts[i] = item.String()
			}
			return fmt.Errorf("cyclic func dependency detected: %s", strings.Join(parts, " -> "))
		}

		state[id] = visitActive
		stack = append(stack, id)
		for _, dep := range deps[id] {
			if err := visit(dep); err != nil {
				return err
			}
		}
		stack = stack[:len(stack)-1]
		state[id] = visitDone
		order = append(order, id)
		return nil
	}

	for _, id := range slices.SortedFunc(maps.Keys(byID), compareQID) {
		if err := visit(id); err != nil {
			return nil, err
		}
	}
	return order, nil
}

func compileSingleFunc(f FuncResource, existingOpts []expr.Option) (compiledFunc, error) {
	// Build a dynamic struct type with fields typed as `any` and tagged with each parameter name.
	// Using a struct avoids expr-lang/expr inferring nil-literal types from map[string]any{p: nil}
	// while still enforcing strict undefined-variable rejection at compile time.
	fields := make([]reflect.StructField, len(f.Spec.Params))
	for i, name := range f.Spec.Params {
		fields[i] = reflect.StructField{
			Name: fmt.Sprintf("P%d", i),
			Type: anyType,
			Tag:  reflect.StructTag(fmt.Sprintf(`expr:%q`, name)),
		}
	}
	structType := reflect.StructOf(fields)

	opts := make([]expr.Option, 0, len(existingOpts)+1)
	opts = append(opts, existingOpts...)
	opts = append(opts, expr.Env(reflect.New(structType).Elem().Interface()))

	prog, err := expr.Compile(f.Spec.Expr, opts...)
	if err != nil {
		return compiledFunc{}, fmt.Errorf("compile func %s (%s): %w", f.ID, f.Source, err)
	}

	params := slices.Clone(f.Spec.Params)
	returnType := inferFuncReturnType(prog)
	fnType := buildFuncType(len(params), returnType)

	fn := func(args ...any) (any, error) {
		if len(args) != len(params) {
			return nil, fmt.Errorf("func %s: expected %d arguments, got %d", f.ID, len(params), len(args))
		}
		envVal := reflect.New(structType).Elem()
		for i, arg := range args {
			if arg != nil {
				envVal.Field(i).Set(reflect.ValueOf(arg))
			}
		}
		out, err := expr.Run(prog, envVal.Interface())
		if err != nil {
			return nil, fmt.Errorf("func %s: %w", f.ID, err)
		}
		return out, nil
	}

	return compiledFunc{
		id:     f.ID,
		params: params,
		prog:   prog,
		def: spi.ExprFuncDef{
			Name:  f.ID.ID,
			Fn:    fn,
			Types: []any{fnType},
		},
	}, nil
}

var anyType = reflect.TypeFor[any]()

func inferFuncReturnType(prog *vm.Program) reflect.Type {
	if prog == nil || prog.Node() == nil {
		return anyType
	}
	t := prog.Node().Type()
	if t == nil {
		return anyType
	}
	return t
}

func buildFuncType(arity int, ret reflect.Type) any {
	in := make([]reflect.Type, arity)
	for i := range arity {
		in[i] = anyType
	}
	if ret == nil {
		ret = anyType
	}
	ft := reflect.FuncOf(in, []reflect.Type{ret}, false)
	return reflect.New(ft).Interface()
}

func compareQID(a, b spi.QualifiedID) int {
	if c := strings.Compare(a.Namespace, b.Namespace); c != 0 {
		return c
	}
	return strings.Compare(a.ID, b.ID)
}
