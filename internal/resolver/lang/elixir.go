package lang

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strings"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	"github.com/roshankumar0036singh/gographctx/internal/resolver"
)

const elixirLanguage = "elixir"

// elixirKernel lists the Kernel functions and macros that are auto-imported
// into every module.
var elixirKernel = func() map[string]bool {
	set := make(map[string]bool)
	for _, name := range strings.Fields(`
		abs alias! apply binary_part binary_slice binding bit_size byte_size ceil
		dbg destructure div elem exit floor function_exported? get_and_update_in
		get_in hd inspect is_atom is_binary is_bitstring is_boolean is_exception
		is_float is_function is_integer is_list is_map is_map_key is_nil
		is_non_struct is_number is_pid is_port is_reference is_struct is_tuple
		length macro_exported? make_ref map_size match? max min node not pop_in
		put_elem put_in raise rem reraise round self send spawn spawn_link
		spawn_monitor struct struct! super tap then throw tl to_charlist
		to_string to_timeout trunc tuple_size update_in var!`) {
		set[name] = true
	}
	return set
}()

// ElixirResolver resolves statically named Elixir calls through alias, import,
// and arity rules. Calls injected by `use` are not expanded.
type ElixirResolver struct{}

// NewElixirResolver returns an Elixir LanguageResolver.
func NewElixirResolver() *ElixirResolver {
	return &ElixirResolver{}
}

// Language returns "elixir".
func (r *ElixirResolver) Language() string {
	return elixirLanguage
}

// ResolveImports expands each directive's module name through the aliases
// declared before it and links it to the file that defines the module.
func (r *ElixirResolver) ResolveImports(ctx context.Context, file *parser.ParsedFile, rc *resolver.ResolutionContext) ([]resolver.ResolvedImport, error) {
	if err := ctx.Err(); err != nil || file == nil {
		return nil, err
	}
	index := elixirIndexFor(rc)
	imports := make([]resolver.ResolvedImport, 0, len(file.Imports))
	for _, imp := range file.Imports {
		ri := resolver.ResolvedImport{
			SourceFile:    file.Path,
			ImportPath:    elixirExpand(file, imports, imp.Path, imp.Line),
			Alias:         imp.Alias,
			ImportedNames: slices.Clone(imp.Names),
			Line:          imp.Line,
			IsWildcard:    imp.IsWildcard,
		}
		if nodes := index.modules[ri.ImportPath]; len(nodes) == 0 {
			ri.IsExternal = true
		} else if len(nodes) == 1 {
			ri.TargetFile = nodes[0].File
			ri.TargetPackage = PackageScopePrefix(nodes[0].QName)
		}
		imports = append(imports, ri)
	}
	return imports, nil
}

// InferTypes returns no bindings: Elixir calls name their module explicitly.
func (r *ElixirResolver) InferTypes(ctx context.Context, _ *parser.ParsedFile, _ *resolver.ResolutionContext) (map[string]resolver.TypeInfo, error) {
	return map[string]resolver.TypeInfo{}, ctx.Err()
}

// ResolveCalls resolves local calls against the enclosing module and visible
// imports, and remote calls against visible aliases. Only a single definition
// of matching arity produces an edge.
func (r *ElixirResolver) ResolveCalls(
	ctx context.Context,
	file *parser.ParsedFile,
	rc *resolver.ResolutionContext,
	imports []resolver.ResolvedImport,
	_ map[string]resolver.TypeInfo,
) ([]resolver.ResolvedCall, []resolver.UnresolvedCall, error) {
	if err := ctx.Err(); err != nil || file == nil {
		return nil, nil, err
	}
	index := elixirIndexFor(rc)
	modules := make(map[string]bool, len(file.Classes))
	for _, cls := range file.Classes {
		modules[cls.QName] = true
	}

	var resolved []resolver.ResolvedCall
	var unresolved []resolver.UnresolvedCall
	for _, call := range file.Calls {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		u := resolver.UnresolvedCall{
			CallerUID:   ResolveCallerUIDForFile(rc, file, call.CallerQName, call.Line),
			CallerQName: call.CallerQName,
			File:        file.Path,
			Line:        call.Line,
			Column:      uint16(call.Col),
			CalleeExpr:  call.CalleeName,
			LookupKey:   resolver.BuildLookupKey(call.ReceiverName, file.Package, call.CalleeName),
			Status:      graph.CallStatusUnresolved,
			Tier:        resolver.TierUnresolved,
			Reason:      "unresolved Elixir call",
		}
		if call.ReceiverName != "" {
			u.CalleeExpr = call.ReceiverName + "." + call.CalleeName
		}

		// The module the call is written in, or "" at the top level of a file.
		module := ""
		owner := call.CallerQName
		if !modules[owner] {
			owner = owner[:max(strings.LastIndex(owner, "::"), 0)]
		}
		if modules[owner] {
			module = elixirModuleName(owner)
		}

		var matches []graph.Node
		var tier graph.ResolutionTier
		switch {
		case call.IsDynamic:
			u.Reason = "dynamic Elixir call cannot be resolved statically"
		case strings.HasPrefix(call.ReceiverName, ":"):
			u.Status, u.Reason = graph.CallStatusExternal, "external Erlang module call"
		case call.ReceiverName != "":
			target := elixirExpand(file, imports, call.ReceiverName, call.Line)
			if len(index.modules[target]) == 0 {
				u.Status, u.Reason = graph.CallStatusExternal, "module is not defined in the repository"
				break
			}
			// Private functions cannot be called through a module name.
			matches = index.lookup(target, call.CalleeName, int(call.ArgumentCount), true)
			tier = resolver.TierQualifiedImport
			if target == module {
				tier = resolver.TierSelf
			}
		default:
			if module != "" {
				matches = index.lookup(module, call.CalleeName, int(call.ArgumentCount), false)
			}
			if len(matches) > 0 {
				tier = resolver.TierModuleUnique
				if len(matches) == 1 && matches[0].File == file.Path {
					tier = resolver.TierLocal
				}
				break
			}
			matches = index.imported(file, imports, call)
			tier = resolver.TierQualifiedImport
			if len(matches) == 0 && elixirKernel[call.CalleeName] {
				u.Status, u.Reason = graph.CallStatusExternal, "Elixir Kernel call"
			}
		}

		if len(matches) == 1 {
			resolved = append(resolved, resolver.ResolvedCall{
				CallerUID:   u.CallerUID,
				CallerQName: call.CallerQName,
				TargetUID:   matches[0].UID,
				TargetQName: matches[0].QName,
				Tier:        tier,
				EdgeKind:    resolver.EdgeKindForTier(tier),
				Line:        call.Line,
				Column:      u.Column,
				Method:      "Elixir " + tier.String() + ": " + matches[0].QName,
				LookupKey:   u.LookupKey,
			})
			continue
		}
		if len(matches) > 1 {
			u.Status, u.Tier = graph.CallStatusAmbiguous, resolver.TierTypeNarrowed
			u.Reason = "several Elixir definitions match"
			for _, m := range matches {
				u.Candidates = append(u.Candidates, m.UID)
			}
		}
		unresolved = append(unresolved, u)
	}
	return resolved, unresolved, nil
}

// ResolveLinks maps defimpl to IMPLEMENTS and `use` of a repository module to
// INHERITS.
func (r *ElixirResolver) ResolveLinks(ctx context.Context, file *parser.ParsedFile, rc *resolver.ResolutionContext, imports []resolver.ResolvedImport) ([]resolver.ResolvedLink, error) {
	if err := ctx.Err(); err != nil || file == nil {
		return nil, err
	}
	index := elixirIndexFor(rc)
	var links []resolver.ResolvedLink
	for _, cls := range file.Classes {
		source := ResolveClassOrSymbolUID(rc, cls.EffectiveKind(), cls.QName)
		link := func(name string, line uint32, kind graph.EdgeKind, verb string) {
			nodes := index.modules[elixirExpand(file, imports, name, line)]
			if len(nodes) != 1 || nodes[0].UID == source {
				return
			}
			tier := resolver.TierQualifiedImport
			if nodes[0].File == file.Path {
				tier = resolver.TierLocal
			}
			links = append(links, MakeResolvedLink(source, cls.QName, nodes[0], kind, tier, cls.StartLine, verb+" "+name))
		}
		for _, protocol := range cls.Implements {
			link(protocol, cls.StartLine, graph.EdgeImplements, "defimpl")
		}
		for _, used := range cls.Bases {
			link(used, cls.EndLine, graph.EdgeInherits, "use")
		}
	}
	return DedupeResolvedLinks(links), nil
}

// elixirIndex finds modules and functions by full module name, independent of
// the directory that prefixes their QNames.
type elixirIndex struct {
	modules   map[string][]graph.Node // "Full.Module"
	functions map[string][]graph.Node // "Full.Module::name"
}

func elixirIndexFor(rc *resolver.ResolutionContext) *elixirIndex {
	build := func() any {
		index := &elixirIndex{modules: map[string][]graph.Node{}, functions: map[string][]graph.Node{}}
		if rc == nil || rc.View == nil {
			return index
		}
		nodes := rc.View.AllNodes()
		slices.SortFunc(nodes, func(a, b graph.Node) int {
			return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.StartLine, b.StartLine))
		})
		moduleQNames := map[string]bool{}
		for _, n := range nodes {
			// "mod:" nodes stand for files, not Elixir modules.
			if n.Language == elixirLanguage && (n.Kind == graph.KindModule || n.Kind == graph.KindInterface) && !strings.HasPrefix(n.QName, "mod:") {
				moduleQNames[n.QName] = true
				name := elixirModuleName(n.QName)
				index.modules[name] = append(index.modules[name], n)
			}
		}
		for _, n := range nodes {
			if n.Language != elixirLanguage || n.Kind != graph.KindFunction {
				continue
			}
			if parent := n.QName[:max(strings.LastIndex(n.QName, "::"), 0)]; moduleQNames[parent] {
				key := elixirModuleName(parent) + "::" + n.Name
				index.functions[key] = append(index.functions[key], n)
			}
		}
		return index
	}
	if rc == nil {
		return build().(*elixirIndex)
	}
	return rc.GetOrComputeCache("elixir:index", build).(*elixirIndex)
}

// lookup returns the definitions of module.name that accept argc arguments.
func (x *elixirIndex) lookup(module, name string, argc int, publicOnly bool) []graph.Node {
	var out []graph.Node
	for _, n := range x.functions[module+"::"+name] {
		required := 0
		for _, p := range n.Params {
			if !p.Optional {
				required++
			}
		}
		if argc >= required && argc <= len(n.Params) && (n.Exported || !publicOnly) {
			out = append(out, n)
		}
	}
	return out
}

// imported returns the definitions a bare call can reach through visible
// `import` directives.
func (x *elixirIndex) imported(file *parser.ParsedFile, imports []resolver.ResolvedImport, call parser.ParsedCall) []graph.Node {
	var out []graph.Node
	seen := make(map[string]bool)
	for _, imp := range imports {
		// Only `import` is a wildcard or names functions.
		if !imp.IsWildcard && !slices.Contains(imp.ImportedNames, call.CalleeName) {
			continue
		}
		if seen[imp.ImportPath] || !elixirVisible(file, imp.Line, call.Line) {
			continue
		}
		seen[imp.ImportPath] = true
		out = append(out, x.lookup(imp.ImportPath, call.CalleeName, int(call.ArgumentCount), true)...)
	}
	return out
}

// elixirExpand returns the full name of a module reference written at line,
// applying visible aliases and the implicit alias of a nested defmodule.
func elixirExpand(file *parser.ParsedFile, imports []resolver.ResolvedImport, name string, line uint32) string {
	if full, ok := strings.CutPrefix(name, "Elixir."); ok {
		return full
	}
	head, rest, nested := strings.Cut(name, ".")
	if nested {
		rest = "." + rest
	}
	for _, imp := range slices.Backward(imports) {
		if imp.Alias == head && elixirVisible(file, imp.Line, line) {
			return imp.ImportPath + rest
		}
	}
	for _, outer := range file.Classes {
		if line < outer.StartLine || line > outer.EndLine {
			continue
		}
		child := elixirModuleName(outer.QName) + "." + head
		for _, cls := range file.Classes {
			if elixirModuleName(cls.QName) == child && cls.StartLine >= outer.StartLine && cls.StartLine <= line {
				return child + rest
			}
		}
	}
	return name
}

// elixirVisible reports whether a directive at from is in lexical scope at line:
// it applies until the end of the innermost module or function that holds it.
func elixirVisible(file *parser.ParsedFile, from, line uint32) bool {
	start, end := uint32(0), uint32(math.MaxUint32)
	narrow := func(s, e uint32) {
		if s <= from && from <= e && e-s < end-start {
			start, end = s, e
		}
	}
	for _, cls := range file.Classes {
		narrow(cls.StartLine, cls.EndLine)
	}
	for _, fn := range file.Functions {
		narrow(fn.StartLine, fn.EndLine)
	}
	return from <= line && line <= end
}

// elixirModuleName strips the directory scope from a module QName.
func elixirModuleName(qname string) string {
	if i := strings.LastIndex(qname, "::"); i >= 0 {
		return qname[i+2:]
	}
	return qname
}

var (
	_ resolver.LanguageResolver = (*ElixirResolver)(nil)
	_ resolver.LinkResolver     = (*ElixirResolver)(nil)
)
