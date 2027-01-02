package lang

import (
	"bufio"
	"cmp"
	"context"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	"github.com/roshankumar0036singh/gographctx/internal/resolver"
)

const dartLanguage = "dart"

// dartMaxDepth bounds type inference through initializers and export chains.
const dartMaxDepth = 8

// DartResolver resolves Dart calls through libraries (imports, exports, parts,
// and package: URIs), the class hierarchy in mixin linearization order,
// constructors, extensions, and declared or constructed receiver types.
type DartResolver struct{}

// NewDartResolver returns a Dart LanguageResolver.
func NewDartResolver() *DartResolver { return &DartResolver{} }

// Language returns "dart".
func (r *DartResolver) Language() string { return dartLanguage }

// ResolveImports links each directive's URI to a file in the repository.
func (r *DartResolver) ResolveImports(ctx context.Context, file *parser.ParsedFile, rc *resolver.ResolutionContext) ([]resolver.ResolvedImport, error) {
	if err := ctx.Err(); err != nil || file == nil {
		return nil, err
	}
	index := dartIndexFor(rc)
	imports := make([]resolver.ResolvedImport, 0, len(file.Imports))
	for _, imp := range file.Imports {
		ri := resolver.ResolvedImport{
			SourceFile:    file.Path,
			ImportPath:    imp.Path,
			Alias:         imp.Alias,
			ImportedNames: slices.Clone(imp.Names),
			Line:          imp.Line,
			IsWildcard:    imp.IsWildcard,
			IsRelative:    imp.IsRelative,
		}
		if target := index.resolveURI(file.Path, imp.Path); target != "" {
			ri.TargetFile = target
		} else {
			ri.IsExternal = true
		}
		imports = append(imports, ri)
	}
	return imports, nil
}

// InferTypes returns no bindings: ResolveCalls infers receiver types lazily.
func (r *DartResolver) InferTypes(ctx context.Context, _ *parser.ParsedFile, _ *resolver.ResolutionContext) (map[string]resolver.TypeInfo, error) {
	return map[string]resolver.TypeInfo{}, ctx.Err()
}

// ResolveCalls emits an edge only when a call has exactly one Dart target.
func (r *DartResolver) ResolveCalls(
	ctx context.Context,
	file *parser.ParsedFile,
	rc *resolver.ResolutionContext,
	_ []resolver.ResolvedImport,
	_ map[string]resolver.TypeInfo,
) ([]resolver.ResolvedCall, []resolver.UnresolvedCall, error) {
	if err := ctx.Err(); err != nil || file == nil {
		return nil, nil, err
	}
	f := newDartFile(dartIndexFor(rc), file)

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
			Reason:      "unresolved Dart call",
		}
		if call.ReceiverName != "" {
			u.CalleeExpr = call.ReceiverName + "." + call.CalleeName
		}

		res := f.resolve(call)
		if len(res.matches) == 1 {
			target := res.matches[0]
			resolved = append(resolved, resolver.ResolvedCall{
				CallerUID:   u.CallerUID,
				CallerQName: call.CallerQName,
				TargetUID:   target.UID,
				TargetQName: target.QName,
				Tier:        res.tier,
				EdgeKind:    resolver.EdgeKindForTier(res.tier),
				Line:        call.Line,
				Column:      u.Column,
				Method:      "Dart " + res.tier.String() + ": " + target.QName,
				LookupKey:   u.LookupKey,
			})
			continue
		}
		switch {
		case len(res.matches) > 1:
			u.Status, u.Tier = graph.CallStatusAmbiguous, resolver.TierTypeNarrowed
			u.Reason = "several Dart definitions match"
			for _, m := range res.matches {
				u.Candidates = append(u.Candidates, m.UID)
			}
		case res.dynamic:
			u.Reason = "call of a local Dart function value"
		case res.external || len(f.index.names[call.CalleeName]) == 0:
			u.Status, u.Reason = graph.CallStatusExternal, "not defined in the repository"
		}
		unresolved = append(unresolved, u)
	}
	return resolved, unresolved, nil
}

// ResolveLinks maps extends and with to INHERITS, and implements to IMPLEMENTS.
func (r *DartResolver) ResolveLinks(ctx context.Context, file *parser.ParsedFile, rc *resolver.ResolutionContext, _ []resolver.ResolvedImport) ([]resolver.ResolvedLink, error) {
	if err := ctx.Err(); err != nil || file == nil {
		return nil, err
	}
	f := newDartFile(dartIndexFor(rc), file)
	var links []resolver.ResolvedLink
	for _, cls := range file.Classes {
		// An extension's type and a mixin's `on` types are not supertypes.
		if slices.Contains(cls.Decorators, "dart:extension") {
			continue
		}
		source := ResolveClassOrSymbolUID(rc, cls.EffectiveKind(), cls.QName)
		for _, n := range f.index.types[cls.Name] {
			if n.File == file.Path && n.StartLine == cls.StartLine {
				source = n.UID
			}
		}
		link := func(name string, kind graph.EdgeKind, verb string) {
			target, ok := f.index.typeIn(file.Path, name)
			if !ok || target.UID == source {
				return
			}
			tier := resolver.TierQualifiedImport
			if target.File == file.Path {
				tier = resolver.TierLocal
			}
			links = append(links, MakeResolvedLink(source, cls.QName, target, kind, tier, cls.StartLine, verb+" "+name))
		}
		if !slices.Contains(cls.Decorators, "dart:mixin") {
			for _, base := range cls.Bases {
				link(base, graph.EdgeInherits, "extends or with")
			}
		}
		for _, in := range cls.Implements {
			link(in, graph.EdgeImplements, "implements")
		}
	}
	return DedupeResolvedLinks(links), nil
}

// dartDirective is an import, export, or part directive.
type dartDirective struct {
	keyword    string // "import", "export", or "part"
	uri        string
	prefix     string
	show, hide []string
}

// exposes reports whether name passes the directive's show and hide lists.
func (d dartDirective) exposes(name string) bool {
	return (len(d.show) == 0 || slices.Contains(d.show, name)) && !slices.Contains(d.hide, name)
}

// dartIndex holds every Dart declaration in the repository, keyed by file rather
// than QName because private names repeat between libraries.
type dartIndex struct {
	rc      *resolver.ResolutionContext
	files   map[string]bool
	names   map[string][]graph.Node          // every declared symbol
	types   map[string][]graph.Node          // classes, mixins, extensions, enums
	top     map[string]map[string]graph.Node // file -> top-level type, function, variable
	members map[string]map[string]graph.Node // file + "\x00" + type -> name
	fields  map[string]map[string]graph.Node // file + "\x00" + type -> name

	packagesOnce sync.Once
	packages     map[string][]string // pubspec name -> directories

	partsOnce sync.Once
	owners    map[string]string   // part file -> library file
	parts     map[string][]string // library file -> part files

	directives sync.Map // file -> []dartDirective
}

func dartIndexFor(rc *resolver.ResolutionContext) *dartIndex {
	build := func() any {
		x := &dartIndex{
			rc:      rc,
			files:   map[string]bool{},
			names:   map[string][]graph.Node{},
			types:   map[string][]graph.Node{},
			top:     map[string]map[string]graph.Node{},
			members: map[string]map[string]graph.Node{},
			fields:  map[string]map[string]graph.Node{},
		}
		if rc == nil || rc.View == nil {
			return x
		}
		nodes := rc.View.AllNodes()
		slices.SortFunc(nodes, func(a, b graph.Node) int {
			return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.StartLine, b.StartLine))
		})
		typeQNames := map[string]bool{} // file + "\x00" + QName
		for _, n := range nodes {
			if n.Language != dartLanguage {
				continue
			}
			switch {
			case n.Kind == graph.KindFile:
				x.files[n.File] = true
			case dartIsType(n):
				typeQNames[n.File+"\x00"+n.QName] = true
				x.types[n.Name] = append(x.types[n.Name], n)
				x.names[n.Name] = append(x.names[n.Name], n)
				dartPut(x.top, n.File, n)
			}
		}
		for _, n := range nodes {
			if n.Language != dartLanguage {
				continue
			}
			var table map[string]map[string]graph.Node
			switch n.Kind {
			case graph.KindFunction:
				table = x.members
			case graph.KindProperty:
				table = x.fields
			case graph.KindVariable:
				dartPut(x.top, n.File, n)
				continue
			default:
				continue
			}
			x.names[n.Name] = append(x.names[n.Name], n)
			parent := n.QName[:max(strings.LastIndex(n.QName, "::"), 0)]
			if typeQNames[n.File+"\x00"+parent] {
				dartPut(table, n.File+"\x00"+parent[strings.LastIndex(parent, "::")+2:], n)
			} else if n.Kind == graph.KindFunction {
				dartPut(x.top, n.File, n)
			}
		}
		return x
	}
	if rc == nil {
		return build().(*dartIndex)
	}
	return rc.GetOrComputeCache("dart:index", build).(*dartIndex)
}

// dartPut records n under its name, keeping a getter over its setter.
func dartPut(table map[string]map[string]graph.Node, key string, n graph.Node) {
	if table[key] == nil {
		table[key] = map[string]graph.Node{}
	}
	if old, ok := table[key][n.Name]; !ok || slices.Contains(old.Decorators, "dart:setter") {
		table[key][n.Name] = n
	}
}

func dartIsType(n graph.Node) bool {
	return n.Kind == graph.KindClass || n.Kind == graph.KindInterface || n.Kind == graph.KindEnum
}

var dartDirectivePattern = regexp.MustCompile(`^\s*(import|export|part)\s+['"]([^'"]+)['"]([^;]*)`)

// directivesOf returns the directives of a file. Files that are not being
// resolved in this run are not parsed, so their directives are read from disk.
func (x *dartIndex) directivesOf(file string) []dartDirective {
	if cached, ok := x.directives.Load(file); ok {
		return cached.([]dartDirective)
	}
	var out []dartDirective
	if pf := x.parsed(file); pf != nil {
		for _, imp := range pf.Imports {
			d := dartDirective{keyword: "import", uri: imp.Path, prefix: imp.Alias}
			switch {
			case imp.Alias == "part!":
				d.keyword, d.prefix = "part", ""
			case imp.Alias == "part of!":
				continue
			case imp.Exported:
				d.keyword = "export"
			}
			for _, name := range imp.Names {
				if hidden, ok := strings.CutPrefix(name, "-"); ok {
					d.hide = append(d.hide, hidden)
				} else {
					d.show = append(d.show, name)
				}
			}
			out = append(out, d)
		}
	} else {
		out = x.scanDirectives(file)
	}
	x.directives.Store(file, out)
	return out
}

func (x *dartIndex) parsed(file string) *parser.ParsedFile {
	if x.rc == nil {
		return nil
	}
	return x.rc.Files[file]
}

func (x *dartIndex) scanDirectives(file string) []dartDirective {
	if x.rc == nil || x.rc.RepoRoot == "" {
		return nil
	}
	handle, err := os.Open(filepath.Join(x.rc.RepoRoot, filepath.FromSlash(file)))
	if err != nil {
		return nil
	}
	defer handle.Close()

	var out []dartDirective
	var statement string
	lines := bufio.NewScanner(handle)
	for lines.Scan() {
		line, _, _ := strings.Cut(lines.Text(), " //")
		trimmed := strings.TrimSpace(line)
		if statement == "" && !strings.HasPrefix(trimmed, "import ") &&
			!strings.HasPrefix(trimmed, "export ") && !strings.HasPrefix(trimmed, "part ") {
			continue
		}
		statement += " " + trimmed
		if !strings.Contains(trimmed, ";") {
			continue
		}
		if m := dartDirectivePattern.FindStringSubmatch(statement); m != nil {
			d := dartDirective{keyword: m[1], uri: m[2]}
			var list *[]string
			words := strings.FieldsFunc(m[3], func(r rune) bool { return r == ' ' || r == ',' })
			for i := 0; i < len(words); i++ {
				switch words[i] {
				case "as":
					if i+1 < len(words) {
						d.prefix, list = words[i+1], nil
						i++
					}
				case "show":
					list = &d.show
				case "hide":
					list = &d.hide
				default:
					if list != nil {
						*list = append(*list, words[i])
					}
				}
			}
			out = append(out, d)
		}
		statement = ""
	}
	return out
}

// resolveURI returns the repository file that uri names when written in from, or
// "" for SDK libraries and packages outside the repository.
func (x *dartIndex) resolveURI(from, uri string) string {
	var target string
	if rest, ok := strings.CutPrefix(uri, "package:"); ok {
		name, file, _ := strings.Cut(rest, "/")
		// Repositories may hold several packages of one name, such as copies of
		// an example app; the one nearest to the importing file wins.
		dir, shared := "", -1
		for _, candidate := range x.pubspecs()[name] {
			if n := dartSharedSegments(from, candidate); n > shared {
				dir, shared = candidate, n
			}
		}
		if shared < 0 {
			return ""
		}
		target = path.Join(dir, "lib", file)
	} else if strings.Contains(uri, ":") {
		return ""
	} else {
		target = path.Join(path.Dir(from), uri)
	}
	if x.files[target] || x.parsed(target) != nil {
		return target
	}
	return ""
}

// pubspecs maps package names to their directories, found above Dart files.
func (x *dartIndex) pubspecs() map[string][]string {
	x.packagesOnce.Do(func() {
		x.packages = map[string][]string{}
		if x.rc == nil || x.rc.RepoRoot == "" {
			return
		}
		seen := map[string]bool{}
		for file := range x.files {
			for dir := path.Dir(file); !seen[dir]; dir = path.Dir(dir) {
				seen[dir] = true
				if name := dartPackageName(filepath.Join(x.rc.RepoRoot, filepath.FromSlash(dir), "pubspec.yaml")); name != "" {
					x.packages[name] = append(x.packages[name], dir)
				}
			}
		}
		for _, dirs := range x.packages {
			slices.Sort(dirs)
		}
	})
	return x.packages
}

// dartSharedSegments counts the leading path segments that file and dir share.
func dartSharedSegments(file, dir string) int {
	a, b := strings.Split(file, "/"), strings.Split(dir, "/")
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}

func dartPackageName(pubspec string) string {
	data, err := os.ReadFile(pubspec)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if value, ok := strings.CutPrefix(line, "name:"); ok {
			value, _, _ = strings.Cut(value, "#")
			return strings.Trim(strings.TrimSpace(value), `'"`)
		}
	}
	return ""
}

// library returns the files that make up the library containing file, the first
// being the one that declares its directives.
func (x *dartIndex) library(file string) []string {
	x.partsOnce.Do(func() {
		x.owners, x.parts = map[string]string{}, map[string][]string{}
		files := make([]string, 0, len(x.files))
		for f := range x.files {
			files = append(files, f)
		}
		slices.Sort(files)
		for _, owner := range files {
			for _, d := range x.directivesOf(owner) {
				if d.keyword != "part" {
					continue
				}
				if part := x.resolveURI(owner, d.uri); part != "" && x.owners[part] == "" {
					x.owners[part] = owner
					x.parts[owner] = append(x.parts[owner], part)
				}
			}
		}
	})
	if owner := x.owners[file]; owner != "" {
		file = owner
	}
	return append([]string{file}, x.parts[file]...)
}

// dartFound is a top-level declaration and the tier at which it was reached.
type dartFound struct {
	node graph.Node
	tier graph.ResolutionTier
}

// visible returns the top-level declarations named name that code in file can
// see. A prefix restricts the search to the imports declared with it.
func (x *dartIndex) visible(file, name, prefix string) []dartFound {
	library := x.library(file)
	var out []dartFound
	seen := map[graph.UID]bool{}
	add := func(n graph.Node, tier graph.ResolutionTier) {
		if !seen[n.UID] {
			seen[n.UID] = true
			out = append(out, dartFound{n, tier})
		}
	}
	if prefix == "" {
		for _, member := range library {
			if n, ok := x.top[member][name]; ok {
				tier := resolver.TierSamePackage
				if member == file {
					tier = resolver.TierLocal
				}
				add(n, tier)
			}
		}
		// A library's own declarations shadow imported ones.
		if len(out) > 0 {
			return out
		}
	}
	for _, d := range x.directivesOf(library[0]) {
		if d.keyword != "import" || d.prefix != prefix || !d.exposes(name) {
			continue
		}
		if target := x.resolveURI(library[0], d.uri); target != "" {
			for _, n := range x.exported(target, name, map[string]bool{}) {
				add(n, resolver.TierQualifiedImport)
			}
		}
	}
	return out
}

// exported returns the declarations that the library of file offers under name.
func (x *dartIndex) exported(file, name string, seen map[string]bool) []graph.Node {
	if strings.HasPrefix(name, "_") || seen[file] || len(seen) > dartMaxDepth*4 {
		return nil
	}
	seen[file] = true
	library := x.library(file)
	var out []graph.Node
	for _, member := range library {
		if n, ok := x.top[member][name]; ok {
			out = append(out, n)
		}
	}
	if len(out) > 0 {
		return out
	}
	for _, d := range x.directivesOf(library[0]) {
		if d.keyword != "export" || !d.exposes(name) {
			continue
		}
		if target := x.resolveURI(library[0], d.uri); target != "" {
			out = append(out, x.exported(target, name, seen)...)
		}
	}
	return out
}

// typeIn returns the single type that a type expression written in file names.
func (x *dartIndex) typeIn(file, expr string) (graph.Node, bool) {
	name := dartBaseType(expr)
	prefix := ""
	if i := strings.LastIndex(name, "."); i >= 0 {
		prefix, name = name[:i], name[i+1:]
	}
	var match []graph.Node
	for _, f := range x.visible(file, name, prefix) {
		if dartIsType(f.node) {
			match = append(match, f.node)
		}
	}
	if len(match) != 1 {
		return graph.Node{}, false
	}
	return match[0], true
}

// dartBaseType strips type arguments and nullability.
func dartBaseType(expr string) string {
	expr, _, _ = strings.Cut(expr, "<")
	return strings.TrimSpace(strings.TrimRight(expr, "?"))
}

// dartUnwrap returns T for Future<T>, List<T>, and other one-argument types.
func dartUnwrap(expr string) string {
	open := strings.Index(expr, "<")
	end := strings.LastIndex(expr, ">")
	if open < 0 || end < open {
		return ""
	}
	return strings.TrimSpace(expr[open+1 : end])
}

// mro returns the member lookup order of t: itself, then its mixins from last to
// first, then its superclass. Mixin `on` types are followed only when the lookup
// starts at the mixin; otherwise the applying class supplies them in order.
func (x *dartIndex) mro(t graph.Node) []graph.Node {
	var order []graph.Node
	seen := map[graph.UID]bool{}
	var visit func(n graph.Node, root bool)
	visit = func(n graph.Node, root bool) {
		if seen[n.UID] {
			return
		}
		seen[n.UID] = true
		order = append(order, n)
		if slices.Contains(n.Decorators, "dart:extension") ||
			(!root && slices.Contains(n.Decorators, "dart:mixin")) {
			return
		}
		for _, base := range slices.Backward(n.Bases) {
			if next, ok := x.typeIn(n.File, base); ok {
				visit(next, false)
			}
		}
	}
	visit(t, true)
	return order
}

// externalAncestor reports whether any supertype of t is outside the repository,
// so a missing member may be inherited from it.
func (x *dartIndex) externalAncestor(t graph.Node) bool {
	for _, n := range x.mro(t) {
		for _, base := range n.Bases {
			if _, ok := x.typeIn(n.File, base); !ok {
				return true
			}
		}
	}
	return false
}

// member looks name up on t and its supertypes. Constructors are not inherited.
func (x *dartIndex) member(order []graph.Node, t graph.Node, name string) (graph.Node, bool) {
	for _, owner := range order {
		n, ok := x.members[owner.File+"\x00"+owner.Name][name]
		if !ok || slices.Contains(n.Decorators, "dart:setter") {
			continue
		}
		if owner.UID != t.UID && slices.Contains(n.Decorators, "dart:constructor") {
			continue
		}
		return n, true
	}
	return graph.Node{}, false
}

func (x *dartIndex) constructor(t graph.Node, name string) (graph.Node, bool) {
	n, ok := x.members[t.File+"\x00"+t.Name][name]
	return n, ok && slices.Contains(n.Decorators, "dart:constructor")
}

// dartFile resolves the calls of one file.
type dartFile struct {
	index  *dartIndex
	file   *parser.ParsedFile
	locals map[string]parser.ParsedLocalVar // scope + "\x00" + name
	params map[string]string                // scope + "\x00" + name -> type
}

func newDartFile(index *dartIndex, file *parser.ParsedFile) *dartFile {
	f := &dartFile{index: index, file: file, locals: map[string]parser.ParsedLocalVar{}, params: map[string]string{}}
	for _, v := range file.LocalVars {
		key := v.ScopeQName + "\x00" + v.Name
		if _, ok := f.locals[key]; !ok {
			f.locals[key] = v
		}
	}
	for _, fn := range file.Functions {
		for _, p := range fn.Params {
			f.params[fn.QName+"\x00"+p.Name] = p.Type
		}
	}
	return f
}

type dartResult struct {
	matches  []graph.Node
	tier     graph.ResolutionTier
	dynamic  bool
	external bool
}

func dartOne(n graph.Node, tier graph.ResolutionTier) dartResult {
	return dartResult{matches: []graph.Node{n}, tier: tier}
}

// enclosing returns the type whose body holds line.
func (f *dartFile) enclosing(line uint32) (graph.Node, bool) {
	for _, cls := range f.file.Classes {
		if line < cls.StartLine || line > cls.EndLine {
			continue
		}
		for _, n := range f.index.types[cls.Name] {
			if n.File == f.file.Path && n.StartLine == cls.StartLine {
				return n, true
			}
		}
	}
	return graph.Node{}, false
}

func (f *dartFile) isLocal(scope, name string) bool {
	if _, ok := f.locals[scope+"\x00"+name]; ok {
		return true
	}
	_, ok := f.params[scope+"\x00"+name]
	return ok
}

func (f *dartFile) resolve(call parser.ParsedCall) dartResult {
	switch call.ReceiverName {
	case "":
		return f.bare(call)
	case "super":
		return f.super(call)
	case "this":
		if t, ok := f.enclosing(call.Line); ok {
			if call.CalleeName == "this" { // redirect to the unnamed constructor
				call.CalleeName = t.Name
			}
			return f.on(t, call.CalleeName, resolver.TierSelf)
		}
		return dartResult{}
	}
	return f.qualified(call)
}

func (f *dartFile) bare(call parser.ParsedCall) dartResult {
	name := call.CalleeName
	if f.isLocal(call.CallerQName, name) {
		return dartResult{dynamic: true}
	}
	t, inType := f.enclosing(call.Line)
	if inType && !call.IsConstructor {
		order := f.index.mro(t)
		// An extension body also sees the members of the type it extends.
		if slices.Contains(t.Decorators, "dart:extension") && len(t.Bases) == 1 {
			if on, ok := f.index.typeIn(t.File, t.Bases[0]); ok {
				order = append(order, f.index.mro(on)...)
			}
		}
		if n, ok := f.index.member(order, t, name); ok && !slices.Contains(n.Decorators, "dart:constructor") {
			return dartOne(n, resolver.TierSelf)
		}
	}
	return f.topLevel(f.index.visible(f.file.Path, name, ""), name)
}

// topLevel turns visible declarations into call targets: a type stands for its
// unnamed constructor, or for itself when it declares none.
func (f *dartFile) topLevel(found []dartFound, name string) dartResult {
	var res dartResult
	for _, d := range found {
		switch {
		case d.node.Kind == graph.KindFunction:
			res.matches = append(res.matches, d.node)
		case dartIsType(d.node):
			if ctor, ok := f.index.constructor(d.node, name); ok {
				res.matches = append(res.matches, ctor)
			} else {
				res.matches = append(res.matches, d.node)
			}
		default:
			continue
		}
		res.tier = d.tier
	}
	return res
}

// on resolves a member call on an instance of t.
func (f *dartFile) on(t graph.Node, name string, tier graph.ResolutionTier) dartResult {
	if n, ok := f.index.member(f.index.mro(t), t, name); ok {
		return dartOne(n, tier)
	}
	res := f.extension(t.Name, name)
	if len(res.matches) == 0 {
		res.external = f.index.externalAncestor(t)
	}
	return res
}

// extension finds name in the visible extensions of the type called typeName.
func (f *dartFile) extension(typeName, name string) dartResult {
	var res dartResult
	for _, candidate := range f.index.names[name] {
		parts := strings.Split(candidate.QName, "::")
		if len(parts) < 2 {
			continue
		}
		for _, found := range f.index.visible(f.file.Path, parts[len(parts)-2], "") {
			ext := found.node
			if ext.File == candidate.File && slices.Contains(ext.Decorators, "dart:extension") &&
				len(ext.Bases) == 1 && dartBaseType(ext.Bases[0]) == typeName {
				res.matches = append(res.matches, candidate)
				res.tier = resolver.TierReceiverType
			}
		}
	}
	return res
}

// super resolves super.name(...) and the super(...) constructor forms.
func (f *dartFile) super(call parser.ParsedCall) dartResult {
	t, ok := f.enclosing(call.Line)
	if !ok {
		return dartResult{}
	}
	if call.IsConstructor {
		if len(t.Bases) == 0 {
			return dartResult{external: true}
		}
		base, ok := f.index.typeIn(t.File, t.Bases[0])
		if !ok {
			return dartResult{external: true}
		}
		name := call.CalleeName
		if name == "super" {
			name = base.Name
		}
		if ctor, ok := f.index.constructor(base, name); ok {
			return dartOne(ctor, resolver.TierSelf)
		}
		if name == base.Name {
			return dartOne(base, resolver.TierSelf)
		}
		return dartResult{}
	}
	if n, ok := f.index.member(f.index.mro(t)[1:], t, call.CalleeName); ok {
		return dartOne(n, resolver.TierSelf)
	}
	return dartResult{external: f.index.externalAncestor(t)}
}

// dartValue is the static type of a receiver expression.
type dartValue struct {
	node     graph.Node // zero when the type is not in the repository
	expr     string     // type as written
	static   bool       // the expression names the type itself
	external bool
}

// qualified resolves a call with a dotted receiver.
func (f *dartFile) qualified(call parser.ParsedCall) dartResult {
	segments := strings.Split(call.ReceiverName, ".")
	prefix := ""
	if !f.isLocal(call.CallerQName, segments[0]) && f.isPrefix(segments[0]) {
		prefix, segments = segments[0], segments[1:]
		if len(segments) == 0 {
			res := f.topLevel(f.index.visible(f.file.Path, call.CalleeName, prefix), call.CalleeName)
			res.external = len(res.matches) == 0
			return res
		}
	}
	v, ok := f.eval(call.CallerQName, call.Line, prefix, segments, 0)
	switch {
	case !ok:
		return dartResult{}
	case v.static:
		if n, found := f.index.members[v.node.File+"\x00"+v.node.Name][call.CalleeName]; found {
			tier := resolver.TierQualifiedImport
			if v.node.File == f.file.Path {
				tier = resolver.TierLocal
			}
			return dartOne(n, tier)
		}
		return dartResult{}
	case v.node.UID.IsZero():
		if v.expr == "" {
			return dartResult{external: v.external}
		}
		res := f.extension(dartBaseType(v.expr), call.CalleeName)
		res.external = len(res.matches) == 0
		return res
	}
	return f.on(v.node, call.CalleeName, resolver.TierReceiverType)
}

func (f *dartFile) isPrefix(name string) bool {
	return slices.ContainsFunc(f.index.directivesOf(f.index.library(f.file.Path)[0]), func(d dartDirective) bool {
		return d.keyword == "import" && d.prefix == name
	})
}

// typed returns the value of an expression whose type is written as expr.
func (f *dartFile) typed(file, expr string) (dartValue, bool) {
	if expr == "" {
		return dartValue{}, false
	}
	if n, ok := f.index.typeIn(file, expr); ok {
		return dartValue{node: n, expr: expr}, true
	}
	// A type that no Dart declaration provides belongs to the SDK or a package.
	name := dartBaseType(expr)
	name = name[strings.LastIndex(name, ".")+1:]
	return dartValue{expr: expr, external: true}, len(f.index.types[name]) == 0
}

// eval returns the type of a receiver path such as repo.items() or Api().
func (f *dartFile) eval(scope string, line uint32, prefix string, segments []string, depth int) (dartValue, bool) {
	if depth > dartMaxDepth || len(segments) == 0 {
		return dartValue{}, false
	}
	head, called := strings.CutSuffix(segments[0], "()")
	cur, ok := f.head(scope, line, prefix, head, called, depth)
	if !ok {
		return dartValue{}, false
	}
	for _, segment := range segments[1:] {
		name, called := strings.CutSuffix(segment, "()")
		if cur.node.UID.IsZero() {
			// Nothing is known about what an external type returns.
			return dartValue{external: cur.external}, cur.external
		}
		cur, ok = f.step(cur, name, called)
		if !ok {
			return dartValue{}, false
		}
	}
	return cur, true
}

// head resolves the first segment of a receiver path.
func (f *dartFile) head(scope string, line uint32, prefix, name string, called bool, depth int) (dartValue, bool) {
	t, inType := f.enclosing(line)
	if prefix == "" {
		switch name {
		case "this", "super":
			// Fields reached through either keyword belong to this instance.
			return dartValue{node: t}, inType
		}
		if !called {
			if typ, ok := f.params[scope+"\x00"+name]; ok {
				// An initializing formal takes its type from the field.
				if typ == "" && inType {
					return f.step(dartValue{node: t}, name, false)
				}
				return f.typed(f.file.Path, typ)
			}
			if v, ok := f.locals[scope+"\x00"+name]; ok {
				return f.local(v, line, depth+1)
			}
		}
		if inType {
			if v, ok := f.step(dartValue{node: t}, name, called); ok {
				return v, true
			}
		}
	}
	found := f.index.visible(f.file.Path, name, prefix)
	if len(found) != 1 {
		// An undeclared capitalized name is an SDK or package type.
		capitalized := strings.IndexFunc(strings.TrimLeft(name, "_$"), unicode.IsUpper) == 0
		if len(found) == 0 && capitalized && len(f.index.names[name]) == 0 {
			return dartValue{external: true}, true
		}
		return dartValue{}, false
	}
	n := found[0].node
	switch {
	case dartIsType(n):
		return dartValue{node: n, expr: n.Name, static: !called}, true
	case n.Kind == graph.KindVariable && !called:
		return f.typed(n.File, n.Type)
	case n.Kind == graph.KindFunction && (called || slices.Contains(n.Decorators, "dart:getter")):
		return f.typed(n.File, n.ReturnType)
	}
	return dartValue{}, false
}

// step resolves a field, getter, method result, or named constructor on cur.
func (f *dartFile) step(cur dartValue, name string, called bool) (dartValue, bool) {
	order := f.index.mro(cur.node)
	if !called {
		for _, owner := range order {
			if field, ok := f.index.fields[owner.File+"\x00"+owner.Name][name]; ok {
				return f.typed(field.File, field.Type)
			}
		}
		// Enum values and other static members of the type itself.
		if cur.static && cur.node.Kind == graph.KindEnum {
			if _, ok := f.index.members[cur.node.File+"\x00"+cur.node.Name][name]; !ok {
				return dartValue{node: cur.node, expr: cur.node.Name}, true
			}
		}
	}
	n, ok := f.index.member(order, cur.node, name)
	if !ok || (!called && !slices.Contains(n.Decorators, "dart:getter")) {
		return dartValue{}, false
	}
	return f.typed(n.File, n.ReturnType)
}

// local infers the type of a local variable from its declaration.
func (f *dartFile) local(v parser.ParsedLocalVar, line uint32, depth int) (dartValue, bool) {
	if depth > dartMaxDepth {
		return dartValue{}, false
	}
	var out dartValue
	var ok bool
	switch {
	case v.ExplicitType != "":
		return f.typed(f.file.Path, v.ExplicitType)
	case v.InitAlias != "":
		if v.InitAlias == v.Name {
			return dartValue{}, false
		}
		out, ok = f.eval(v.ScopeQName, line, "", []string{v.InitAlias}, depth+1)
	case v.InitCallee != "":
		var segments []string
		if v.InitReceiver != "" {
			segments = strings.Split(v.InitReceiver, ".")
		}
		prefix := ""
		if len(segments) > 0 && f.isPrefix(segments[0]) {
			prefix, segments = segments[0], segments[1:]
		}
		out, ok = f.eval(v.ScopeQName, line, prefix, append(segments, v.InitCallee+"()"), depth+1)
	}
	if !ok || !v.UnwrapElement {
		return out, ok
	}
	inner := dartUnwrap(out.expr)
	if inner == "" {
		return dartValue{}, false
	}
	file := out.node.File
	if file == "" {
		file = f.file.Path
	}
	return f.typed(file, inner)
}

var (
	_ resolver.LanguageResolver = (*DartResolver)(nil)
	_ resolver.LinkResolver     = (*DartResolver)(nil)
)
