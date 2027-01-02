package lang

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"unicode"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	"github.com/roshankumar0036singh/gographctx/internal/resolver"
)

const swiftLanguage = "swift"

// swiftGlobals lists Swift standard library functions that are always in scope.
var swiftGlobals = func() map[string]bool {
	set := make(map[string]bool)
	for _, name := range strings.Fields(`
		abs assert assertionFailure debugPrint dump fatalError max min numericCast
		precondition preconditionFailure print readLine repeatElement sequence
		stride swap type withExtendedLifetime withUnsafeBytes
		withUnsafeMutableBytes withUnsafeMutablePointer withUnsafePointer zip
		withCheckedContinuation withCheckedThrowingContinuation withTaskGroup
		withThrowingTaskGroup`) {
		set[name] = true
	}
	return set
}()

// SwiftResolver resolves Swift calls and type relationships.
//
// A type and all of its extensions are treated as one type, in the same file,
// across files, and across directories of the module. Superclasses and
// protocol conformances, including conformances added by an extension, become
// INHERITS links. Method lookup walks the type itself, then its superclass
// chain and conformed protocols, so a protocol-extension default method
// resolves on every conforming type unless the type overrides it. Overloads
// are narrowed by the argument labels of the call site.
type SwiftResolver struct{}

// NewSwiftResolver returns a Swift LanguageResolver.
func NewSwiftResolver() *SwiftResolver {
	return &SwiftResolver{}
}

// Language returns "swift".
func (r *SwiftResolver) Language() string {
	return swiftLanguage
}

// ResolveImports links `import Module` to a module of the repository, named by
// its directory (for example Sources/App), and marks the rest as external.
func (r *SwiftResolver) ResolveImports(ctx context.Context, file *parser.ParsedFile, rc *resolver.ResolutionContext) ([]resolver.ResolvedImport, error) {
	if err := ctx.Err(); err != nil || file == nil {
		return nil, err
	}
	index := swiftIndexFor(rc)
	imports := make([]resolver.ResolvedImport, 0, len(file.Imports))
	for _, imp := range file.Imports {
		ri := resolver.ResolvedImport{
			SourceFile:    file.Path,
			ImportPath:    imp.Path,
			Alias:         imp.Alias,
			ImportedNames: slices.Clone(imp.Names),
			Line:          imp.Line,
			IsWildcard:    imp.IsWildcard,
		}
		if scope, ok := index.modules[imp.Path]; ok {
			ri.TargetPackage = scope
		} else {
			ri.IsExternal = true
		}
		imports = append(imports, ri)
	}
	return imports, nil
}

// InferTypes returns no bindings; receivers are typed in ResolveCalls from
// locals, parameters, and stored properties.
func (r *SwiftResolver) InferTypes(ctx context.Context, _ *parser.ParsedFile, _ *resolver.ResolutionContext) (map[string]resolver.TypeInfo, error) {
	return map[string]resolver.TypeInfo{}, ctx.Err()
}

// ResolveCalls resolves self., super., bare, initializer, static, and typed
// receiver calls. Calls into types and functions outside the repository are
// reported as external.
func (r *SwiftResolver) ResolveCalls(
	ctx context.Context,
	file *parser.ParsedFile,
	rc *resolver.ResolutionContext,
	_ []resolver.ResolvedImport,
	_ map[string]resolver.TypeInfo,
) ([]resolver.ResolvedCall, []resolver.UnresolvedCall, error) {
	if err := ctx.Err(); err != nil || file == nil {
		return nil, nil, err
	}
	index := swiftIndexFor(rc)
	scope := swiftScope(file)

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
			Reason:      "unresolved Swift call",
		}
		if call.ReceiverName != "" {
			u.CalleeExpr = call.ReceiverName + "." + call.CalleeName
		}

		s := &swiftCallSite{index: index, file: file, scope: scope, call: call}
		s.enclosing = index.enclosingType(call.CallerQName)
		matches, tier, status, reason := s.resolve()

		if len(matches) == 1 {
			m := matches[0]
			resolved = append(resolved, resolver.ResolvedCall{
				CallerUID:   u.CallerUID,
				CallerQName: call.CallerQName,
				TargetUID:   m.UID,
				TargetQName: m.QName,
				Tier:        tier,
				EdgeKind:    resolver.EdgeKindForTier(tier),
				Line:        call.Line,
				Column:      u.Column,
				Method:      "Swift " + tier.String() + ": " + m.QName,
				LookupKey:   u.LookupKey,
			})
			continue
		}
		if len(matches) > 1 {
			status, reason = graph.CallStatusAmbiguous, "several Swift overloads match the argument labels"
			u.Tier = resolver.TierTypeNarrowed
			for _, m := range matches {
				u.Candidates = append(u.Candidates, m.UID)
			}
		}
		if status != 0 {
			u.Status = status
		}
		if reason != "" {
			u.Reason = reason
		}
		unresolved = append(unresolved, u)
	}
	return resolved, unresolved, nil
}

// ResolveLinks emits INHERITS for superclasses, protocol inheritance, and
// protocol conformances, whether declared on the type or on an extension.
// Supertypes outside the repository, such as Codable, produce no link.
func (r *SwiftResolver) ResolveLinks(ctx context.Context, file *parser.ParsedFile, rc *resolver.ResolutionContext, _ []resolver.ResolvedImport) ([]resolver.ResolvedLink, error) {
	if err := ctx.Err(); err != nil || file == nil {
		return nil, err
	}
	index := swiftIndexFor(rc)
	scope := swiftScope(file)
	var links []resolver.ResolvedLink
	for _, cls := range file.Classes {
		t := index.byQName[cls.QName]
		if t == nil || !t.declared {
			continue
		}
		extension := slices.Contains(cls.Decorators, "extension")
		link := func(name, method string) {
			target := index.resolveType(name, scope, t.parent())
			if target == nil || target == t || !target.declared {
				return
			}
			tier := resolver.TierStructural
			links = append(links, MakeResolvedLink(t.node.UID, t.node.QName, target.node, graph.EdgeInherits, tier, cls.StartLine, method+" "+name))
		}
		for _, base := range cls.Bases {
			method := "swift_superclass"
			if cls.Kind == graph.KindInterface {
				method = "swift_protocol_inheritance"
			} else if target := index.resolveType(base, scope, t.parent()); target != nil && target.node.Kind == graph.KindInterface {
				method = "swift_protocol_conformance"
			}
			if extension {
				method = "swift_extension_conformance"
			}
			link(base, method)
		}
		for _, conformance := range cls.Implements {
			method := "swift_protocol_conformance"
			if extension {
				method = "swift_extension_conformance"
			}
			link(conformance, method)
		}
	}
	return DedupeResolvedLinks(links), nil
}

// ResolveReferences resolves non-call Swift symbol references.
func (r *SwiftResolver) ResolveReferences(
	ctx context.Context,
	file *parser.ParsedFile,
	rc *resolver.ResolutionContext,
	imports []resolver.ResolvedImport,
	types map[string]resolver.TypeInfo,
) ([]resolver.ResolvedReference, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return ResolveFileReferences(file, rc, imports, types), nil
}

// ---------------------------------------------------------------------------
// Call sites
// ---------------------------------------------------------------------------

type swiftCallSite struct {
	index     *swiftIndex
	file      *parser.ParsedFile
	scope     string
	call      parser.ParsedCall
	enclosing *swiftType
}

// swiftReceiver is what a receiver expression denotes.
type swiftReceiver struct {
	t        *swiftType
	static   bool // the receiver names the type itself
	self     bool // self, super, or Self
	external bool // a type that is not declared in the repository
}

func (s *swiftCallSite) resolve() (matches []graph.Node, tier graph.ResolutionTier, status graph.CallStatus, reason string) {
	call := s.call
	name := call.CalleeName
	if call.IsDynamic {
		return nil, 0, 0, "implicit member call depends on the contextual type"
	}

	if call.ReceiverName == "" {
		// Type(...) calls an initializer.
		if t := s.index.resolveType(name, s.scope, s.enclosing); t != nil {
			return s.initializer(t)
		}
		if s.enclosing != nil {
			if methods := s.index.lookupMethods(s.enclosing, name, false); len(methods) > 0 {
				return s.pick(methods, resolver.TierSelf)
			}
		}
		if funcs := s.index.funcs[name]; len(funcs) > 0 {
			matches, tier, status, reason = s.pick(funcs, 0)
			if len(matches) == 1 {
				tier = s.localityTier(matches[0])
			}
			return matches, tier, status, reason
		}
		if swiftGlobals[name] {
			return nil, 0, graph.CallStatusExternal, "Swift standard library function"
		}
		if s.enclosing != nil && !s.enclosing.declared {
			return nil, 0, graph.CallStatusExternal, "method of a type that is not defined in the repository"
		}
		if swiftIsTypeName(name) {
			return nil, 0, graph.CallStatusExternal, "type is not defined in the repository"
		}
		return nil, 0, 0, ""
	}

	recv := s.receiver(call.ReceiverName)
	switch {
	case recv.t != nil:
		if name == "init" {
			return s.initializer(recv.t)
		}
		methods := s.index.lookupMethods(recv.t, name, recv.t.node.Kind == graph.KindInterface && !recv.static)
		if len(methods) == 0 {
			if !recv.t.declared {
				return nil, 0, graph.CallStatusExternal, "method of a type that is not defined in the repository"
			}
			return nil, 0, 0, "no method " + name + " on " + recv.t.key
		}
		tier := resolver.TierReceiverType
		switch {
		case recv.self:
			tier = resolver.TierSelf
		case recv.static:
			tier = 0
		}
		matches, tier, status, reason = s.pick(methods, tier)
		if len(matches) == 1 && tier == 0 {
			tier = s.localityTier(matches[0])
		}
		return matches, tier, status, reason
	case recv.external:
		return nil, 0, graph.CallStatusExternal, "receiver type is not defined in the repository"
	}
	return nil, 0, 0, ""
}

// initializer resolves Type(...) and Type.init(...) to an init of the type,
// or to the type itself when it declares none (memberwise or default init).
func (s *swiftCallSite) initializer(t *swiftType) ([]graph.Node, graph.ResolutionTier, graph.CallStatus, string) {
	if inits := t.methods["init"]; len(inits) > 0 {
		matches, tier, status, reason := s.pick(inits, 0)
		if len(matches) == 1 {
			tier = s.localityTier(matches[0])
		}
		return matches, tier, status, reason
	}
	if !t.declared {
		return nil, 0, graph.CallStatusExternal, "initializer of a type that is not defined in the repository"
	}
	// A class without initializers inherits those of its superclass.
	for _, super := range s.index.supertypes(t) {
		if super.node.Kind == graph.KindClass {
			if inits := super.methods["init"]; len(inits) > 0 {
				matches, _, status, reason := s.pick(inits, 0)
				return matches, resolver.TierTypeNarrowed, status, reason
			}
		}
	}
	return []graph.Node{t.node}, s.localityTier(t.node), 0, ""
}

// pick narrows methods by the argument labels of the call. A zero tier is left
// for the caller to fill in.
func (s *swiftCallSite) pick(methods []swiftMethod, tier graph.ResolutionTier) ([]graph.Node, graph.ResolutionTier, graph.CallStatus, string) {
	var matches []graph.Node
	for _, m := range methods {
		if swiftArgumentsMatch(m, s.call.ArgLabels, int(s.call.ArgumentCount)) {
			matches = append(matches, m.node)
		}
	}
	if len(matches) == 0 {
		return nil, tier, 0, "no overload of " + s.call.CalleeName + " matches the argument labels"
	}
	return matches, tier, 0, ""
}

func (s *swiftCallSite) localityTier(target graph.Node) graph.ResolutionTier {
	switch {
	case target.File == s.file.Path:
		return resolver.TierLocal
	case swiftScopeOf(target.QName) == s.scope:
		return resolver.TierSamePackage
	default:
		return resolver.TierModuleUnique
	}
}

// receiver works out the type of a receiver expression such as self, super,
// Self, a type name, a local, a parameter, or a chain of stored properties.
func (s *swiftCallSite) receiver(expr string) swiftReceiver {
	// try and await do not change the type of the receiver.
	for trimmed := ""; trimmed != expr; {
		trimmed = expr
		for _, prefix := range []string{"try? ", "try! ", "try ", "await "} {
			expr = strings.TrimSpace(strings.TrimPrefix(expr, prefix))
		}
	}
	parts := strings.Split(expr, ".")
	var cur swiftReceiver
	switch head := parts[0]; head {
	case "self":
		if s.enclosing == nil {
			return swiftReceiver{}
		}
		cur = swiftReceiver{t: s.enclosing, self: true, static: s.inStaticContext()}
	case "Self":
		if s.enclosing == nil {
			return swiftReceiver{}
		}
		cur = swiftReceiver{t: s.enclosing, self: true, static: true}
	case "super":
		if s.enclosing == nil {
			return swiftReceiver{}
		}
		cur = swiftReceiver{self: true}
		for _, super := range s.index.supertypes(s.enclosing) {
			if super.node.Kind == graph.KindClass {
				cur.t = super
				break
			}
		}
		if cur.t == nil {
			return swiftReceiver{external: true}
		}
	default:
		if name, ok := strings.CutSuffix(head, "()"); ok && !strings.ContainsAny(name, "()[]") {
			// A call result, as in JSONEncoder().encode(x) or makeRepo().find().
			cur = s.callResult(name)
			if cur.t == nil {
				return cur
			}
		} else if strings.ContainsAny(head, "()[]") {
			return swiftReceiver{}
		} else if typ := s.variableType(head); typ != "" {
			cur = s.typeReceiver(typ)
			if cur.t != nil {
				cur.static = false
			}
		} else if t := s.index.resolveType(head, s.scope, s.enclosing); t != nil {
			cur = swiftReceiver{t: t, static: true}
		} else if swiftIsTypeName(head) {
			return swiftReceiver{external: true}
		} else {
			return swiftReceiver{}
		}
	}

	for _, part := range parts[1:] {
		if cur.t == nil {
			return swiftReceiver{external: cur.external}
		}
		if name, ok := strings.CutSuffix(part, "()"); ok && !strings.ContainsAny(name, "()[]") {
			if name == "init" {
				cur = swiftReceiver{t: cur.t}
				continue
			}
			methods := s.index.lookupMethods(cur.t, name, false)
			if len(methods) != 1 {
				return swiftReceiver{external: !cur.t.declared}
			}
			cur = s.typeReceiverIn(swiftReturnType(methods[0].node, cur.t), cur.t)
			continue
		}
		if strings.ContainsAny(part, "()[]") {
			return swiftReceiver{}
		}
		// A nested type, as in Outer.Inner.make().
		if cur.static {
			if t := s.index.resolveType(cur.t.key+"."+part, s.scope, nil); t != nil {
				cur = swiftReceiver{t: t, static: true}
				continue
			}
		}
		typ := s.index.fieldType(cur.t, part)
		if typ == "" {
			return swiftReceiver{external: !cur.t.declared}
		}
		cur = s.typeReceiver(typ)
		cur.static = false
	}
	return cur
}

// callResult types the result of a bare call: an initializer of a type, or a
// function or method with a declared return type.
func (s *swiftCallSite) callResult(name string) swiftReceiver {
	if t := s.index.resolveType(name, s.scope, s.enclosing); t != nil {
		return swiftReceiver{t: t}
	}
	if swiftIsTypeName(name) {
		return swiftReceiver{external: true}
	}
	if typ := s.initializerType("", name); typ != "" {
		return s.typeReceiver(typ)
	}
	return swiftReceiver{}
}

func (s *swiftCallSite) typeReceiver(typ string) swiftReceiver {
	return s.typeReceiverIn(typ, s.enclosing)
}

// typeReceiverIn types a value of typ, a type name written inside context.
func (s *swiftCallSite) typeReceiverIn(typ string, context *swiftType) swiftReceiver {
	name := swiftCleanType(typ)
	if name == "" {
		return swiftReceiver{external: true}
	}
	if name == "Self" && context != nil {
		return swiftReceiver{t: context}
	}
	if t := s.index.resolveType(name, s.scope, context); t != nil {
		return swiftReceiver{t: t}
	}
	return swiftReceiver{external: true}
}

// inStaticContext reports whether the call is written in a static or class method.
func (s *swiftCallSite) inStaticContext() bool {
	fn := s.callerFunction()
	return fn != nil && (slices.Contains(fn.Decorators, "static") || slices.Contains(fn.Decorators, "class"))
}

// callerFunction returns the function that contains the call.
func (s *swiftCallSite) callerFunction() *parser.ParsedFunction {
	for i := range s.file.Functions {
		fn := &s.file.Functions[i]
		if fn.QName == s.call.CallerQName && fn.StartLine <= s.call.Line && s.call.Line <= fn.EndLine {
			return fn
		}
	}
	return nil
}

// variableType returns the declared or inferred type of a local, a parameter,
// or a stored property of the enclosing type, or "".
func (s *swiftCallSite) variableType(name string) string {
	var local *parser.ParsedLocalVar
	for i := range s.file.LocalVars {
		lv := &s.file.LocalVars[i]
		if lv.ScopeQName == s.call.CallerQName && lv.Name == name && lv.Line <= s.call.Line {
			if local == nil || lv.Line >= local.Line {
				local = lv
			}
		}
	}
	if local != nil {
		if local.ExplicitType != "" {
			return local.ExplicitType
		}
		return s.initializerType(local.InitReceiver, local.InitCallee)
	}
	if fn := s.callerFunction(); fn != nil {
		for _, p := range fn.Params {
			if p.Name == name {
				return p.Type
			}
		}
	}
	if s.enclosing != nil {
		return s.index.fieldType(s.enclosing, name)
	}
	return ""
}

// initializerType infers the type produced by receiver.callee(...).
func (s *swiftCallSite) initializerType(receiver, callee string) string {
	if callee == "" {
		return ""
	}
	if receiver == "" {
		if t := s.index.resolveType(callee, s.scope, s.enclosing); t != nil {
			return t.key
		}
		if s.enclosing != nil {
			if methods := s.index.lookupMethods(s.enclosing, callee, false); len(methods) == 1 {
				return swiftReturnType(methods[0].node, s.enclosing)
			}
		}
		if funcs := s.index.funcs[callee]; len(funcs) == 1 {
			return funcs[0].node.ReturnType
		}
		return ""
	}
	recv := s.receiver(receiver)
	if recv.t == nil {
		return ""
	}
	if callee == "init" {
		return recv.t.key
	}
	if methods := s.index.lookupMethods(recv.t, callee, false); len(methods) == 1 {
		return swiftReturnType(methods[0].node, recv.t)
	}
	return ""
}

func swiftReturnType(fn graph.Node, owner *swiftType) string {
	if ret := swiftCleanType(fn.ReturnType); ret == "Self" {
		return owner.key
	}
	return fn.ReturnType
}

// swiftArgumentsMatch reports whether the argument labels of a call fit the
// parameters of m. Defaulted parameters may be left out, a variadic parameter
// takes any number of unlabeled arguments, and an unlabeled trailing closure
// fits a labeled function-typed parameter. Without a signature only the
// argument count is checked.
func swiftArgumentsMatch(m swiftMethod, callLabels []string, argCount int) bool {
	params := m.node.Params
	if m.labels == nil || len(m.labels) != len(params) || len(callLabels) != argCount {
		required, variadic := 0, false
		for _, p := range params {
			if !p.Optional && !p.Variadic {
				required++
			}
			variadic = variadic || p.Variadic
		}
		return argCount >= required && (variadic || argCount <= len(params))
	}

	i := 0
	matched := false // params[i] already took an argument
	for _, label := range callLabels {
		for {
			if i == len(params) {
				return false
			}
			fits := m.labels[i] == label || (label == "_" && strings.Contains(params[i].Type, "->"))
			if fits && !(matched && !params[i].Variadic) {
				break
			}
			if !matched && !params[i].Optional && !params[i].Variadic {
				return false
			}
			i, matched = i+1, false
		}
		matched = true
	}
	for ; i < len(params); i, matched = i+1, false {
		if !matched && !params[i].Optional && !params[i].Variadic {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// Index
// ---------------------------------------------------------------------------

type swiftMethod struct {
	node   graph.Node
	labels []string // argument labels, or nil when the signature is unknown
	static bool
	// requirement is true for a method declared in a protocol body, as
	// opposed to a default implementation in a protocol extension.
	requirement bool
}

// swiftType is a declared type merged with all of its extensions. A type that
// is only extended, such as String, has declared == false.
type swiftType struct {
	key      string     // dotted name without the directory scope, e.g. "Outer.Inner"
	scope    string     // directory scope of the declaration
	node     graph.Node // the declaration, or the first extension
	declared bool
	supers   []swiftSuper
	methods  map[string][]swiftMethod
	fields   map[string]string // stored property -> type
}

type swiftSuper struct {
	name  string
	scope string // scope the name was written in
}

// parent returns a placeholder for the type enclosing t, used to look up
// sibling nested types; nil at the top level.
func (t *swiftType) parent() *swiftType {
	if dot := strings.LastIndexByte(t.key, '.'); dot >= 0 {
		return &swiftType{key: t.key[:dot], scope: t.scope}
	}
	return nil
}

type swiftIndex struct {
	types   map[string][]*swiftType // dotted name -> types of that name
	byQName map[string]*swiftType   // QName of a declaration or extension -> type
	funcs   map[string][]swiftMethod
	modules map[string]string // module name -> directory scope
}

func swiftIndexFor(rc *resolver.ResolutionContext) *swiftIndex {
	build := func() any { return buildSwiftIndex(rc) }
	if rc == nil {
		return build().(*swiftIndex)
	}
	return rc.GetOrComputeCache("swift:index", build).(*swiftIndex)
}

func buildSwiftIndex(rc *resolver.ResolutionContext) *swiftIndex {
	index := &swiftIndex{
		types:   map[string][]*swiftType{},
		byQName: map[string]*swiftType{},
		funcs:   map[string][]swiftMethod{},
		modules: map[string]string{},
	}
	if rc == nil || rc.View == nil {
		return index
	}
	var nodes []graph.Node
	for _, n := range rc.View.AllNodes() {
		if n.Language == swiftLanguage && n.Kind != graph.KindFile {
			nodes = append(nodes, n)
		}
	}
	slices.SortFunc(nodes, func(a, b graph.Node) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.StartLine, b.StartLine))
	})

	isType := func(n graph.Node) bool {
		switch n.Kind {
		case graph.KindClass, graph.KindStruct, graph.KindInterface, graph.KindEnum:
			return true
		}
		return false
	}
	addSupers := func(t *swiftType, n graph.Node) {
		scope := swiftScopeOf(n.QName)
		names := slices.Clone(n.Bases)
		if cls := swiftParsedClass(rc, n); cls != nil {
			names = append(slices.Clone(cls.Bases), cls.Implements...)
			for _, f := range cls.Fields {
				if f.Type != "" && !f.IsStatic {
					t.fields[f.Name] = f.Type
				}
			}
		}
		for _, name := range names {
			super := swiftSuper{name: name, scope: scope}
			if !slices.Contains(t.supers, super) {
				t.supers = append(t.supers, super)
			}
		}
	}

	// Declarations first, so extensions can find the type they extend.
	for _, n := range nodes {
		if !isType(n) || slices.Contains(n.Decorators, "extension") {
			continue
		}
		if t := index.byQName[n.QName]; t != nil {
			addSupers(t, n)
			continue
		}
		t := &swiftType{
			key:      swiftTypeKey(n.QName),
			scope:    swiftScopeOf(n.QName),
			node:     n,
			declared: true,
			methods:  map[string][]swiftMethod{},
			fields:   map[string]string{},
		}
		index.types[t.key] = append(index.types[t.key], t)
		index.byQName[n.QName] = t
		addSupers(t, n)
		index.addModule(t.scope)
	}
	for _, n := range nodes {
		if !isType(n) || !slices.Contains(n.Decorators, "extension") {
			continue
		}
		t := index.byQName[n.QName]
		if t == nil {
			key := swiftTypeKey(n.QName)
			t = swiftPick(index.types[key], swiftScopeOf(n.QName))
			if t == nil && len(index.types[key]) == 0 {
				t = &swiftType{key: key, scope: swiftScopeOf(n.QName), node: n, methods: map[string][]swiftMethod{}, fields: map[string]string{}}
				index.types[key] = append(index.types[key], t)
			}
			if t == nil {
				continue
			}
			index.byQName[n.QName] = t
		}
		addSupers(t, n)
	}

	for _, n := range nodes {
		if n.Kind != graph.KindFunction {
			continue
		}
		owner := n.QName[:max(strings.LastIndex(n.QName, "::"), 0)]
		m := swiftMethod{node: n}
		if fn := swiftParsedFunction(rc, n); fn != nil {
			m.labels = swiftSignatureLabels(fn.Signature)
		}
		m.static = slices.Contains(n.Decorators, "static") || slices.Contains(n.Decorators, "class")
		if t := index.byQName[owner]; t != nil {
			m.requirement = t.node.Kind == graph.KindInterface && !slices.Contains(n.Decorators, "extension")
			t.methods[n.Name] = append(t.methods[n.Name], m)
			continue
		}
		if !strings.Contains(owner, "::") && owner != "" {
			index.funcs[n.Name] = append(index.funcs[n.Name], m)
			index.addModule(owner)
		}
	}
	return index
}

// addModule registers the module names a directory scope can be imported as:
// its last path element, and the target under Sources or Tests.
func (idx *swiftIndex) addModule(scope string) {
	parts := strings.Split(scope, "/")
	names := []string{parts[len(parts)-1]}
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "Sources" || parts[i] == "Tests" {
			names = append(names, parts[i+1])
		}
	}
	for _, name := range names {
		if _, ok := idx.modules[name]; !ok && name != "" {
			idx.modules[name] = scope
		}
	}
}

// resolveType finds the type a name written in scope refers to, looking first
// for a type nested in enclosing and its outer types.
func (idx *swiftIndex) resolveType(name, scope string, enclosing *swiftType) *swiftType {
	name = swiftCleanType(name)
	if name == "" {
		return nil
	}
	for t := enclosing; t != nil; t = t.parent() {
		if found := swiftPick(idx.types[t.key+"."+name], scope); found != nil {
			return found
		}
	}
	return swiftPick(idx.types[name], scope)
}

// swiftPick chooses among same-named types: the only one, else the one
// declared in scope.
func swiftPick(types []*swiftType, scope string) *swiftType {
	if len(types) == 1 {
		return types[0]
	}
	var found *swiftType
	for _, t := range types {
		if t.scope == scope {
			if found != nil {
				return nil
			}
			found = t
		}
	}
	return found
}

// supertypes returns the direct superclass and protocols of t that are in the
// repository.
func (idx *swiftIndex) supertypes(t *swiftType) []*swiftType {
	var out []*swiftType
	for _, super := range t.supers {
		if st := idx.resolveType(super.name, super.scope, t.parent()); st != nil && st != t && !slices.Contains(out, st) {
			out = append(out, st)
		}
	}
	return out
}

// lookupMethods finds the methods named name on t, or on the nearest
// supertypes that have one: the type and its extensions first, then its
// superclass chain and protocols, level by level. When both a protocol
// requirement and its protocol-extension default match, the default is kept,
// unless preferRequirements is set (a call through a protocol-typed value).
func (idx *swiftIndex) lookupMethods(t *swiftType, name string, preferRequirements bool) []swiftMethod {
	seen := map[*swiftType]bool{}
	level := []*swiftType{t}
	for len(level) > 0 {
		var found []swiftMethod
		var next []*swiftType
		for _, cur := range level {
			if seen[cur] {
				continue
			}
			seen[cur] = true
			found = append(found, swiftPreferImplementations(cur.methods[name], preferRequirements)...)
			next = append(next, idx.supertypes(cur)...)
		}
		if len(found) > 0 {
			return found
		}
		level = next
	}
	return nil
}

// swiftPreferImplementations drops protocol requirements that a default
// implementation with the same labels covers, or the reverse when
// preferRequirements is set.
func swiftPreferImplementations(methods []swiftMethod, preferRequirements bool) []swiftMethod {
	signature := func(m swiftMethod) string {
		return strings.Join(m.labels, ":") + "/" + strings.Repeat("_", len(m.node.Params))
	}
	covered := map[string]bool{}
	for _, m := range methods {
		if m.requirement == preferRequirements {
			covered[signature(m)] = true
		}
	}
	var out []swiftMethod
	for _, m := range methods {
		if m.requirement != preferRequirements && covered[signature(m)] {
			continue
		}
		out = append(out, m)
	}
	return out
}

// fieldType returns the declared type of a stored property of t or of its
// supertypes.
func (idx *swiftIndex) fieldType(t *swiftType, name string) string {
	seen := map[*swiftType]bool{}
	queue := []*swiftType{t}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if seen[cur] {
			continue
		}
		seen[cur] = true
		if typ := cur.fields[name]; typ != "" {
			return typ
		}
		queue = append(queue, idx.supertypes(cur)...)
	}
	return ""
}

// enclosingType returns the type a caller QName belongs to, or nil for
// top-level code.
func (idx *swiftIndex) enclosingType(caller string) *swiftType {
	for q := caller; strings.Contains(q, "::"); q = q[:strings.LastIndex(q, "::")] {
		if t := idx.byQName[q]; t != nil {
			return t
		}
	}
	return nil
}

// swiftParsedClass returns the parsed entry behind a type node, when the
// parsed files are indexed on rc.
func swiftParsedClass(rc *resolver.ResolutionContext, n graph.Node) *parser.ParsedClass {
	pf := rc.LookupFile(n.File)
	if pf == nil {
		return nil
	}
	for i := range pf.Classes {
		if pf.Classes[i].QName == n.QName && pf.Classes[i].StartLine == n.StartLine {
			return &pf.Classes[i]
		}
	}
	return nil
}

func swiftParsedFunction(rc *resolver.ResolutionContext, n graph.Node) *parser.ParsedFunction {
	pf := rc.LookupFile(n.File)
	if pf == nil {
		return nil
	}
	for i := range pf.Functions {
		if pf.Functions[i].QName == n.QName && pf.Functions[i].StartLine == n.StartLine {
			return &pf.Functions[i]
		}
	}
	return nil
}

// swiftSignatureLabels reads the argument labels of a signature such as
// "func move(to:_:) -> Bool"; "_" marks an unlabeled argument.
func swiftSignatureLabels(signature string) []string {
	open := strings.IndexByte(signature, '(')
	end := strings.IndexByte(signature, ')')
	if open < 0 || end < open {
		return nil
	}
	labels := []string{}
	for _, label := range strings.Split(signature[open+1:end], ":") {
		if label != "" {
			labels = append(labels, label)
		}
	}
	return labels
}

func swiftScope(file *parser.ParsedFile) string {
	if file.Package != "" {
		return file.Package
	}
	return "<module>"
}

// swiftScopeOf returns the directory scope of a QName.
func swiftScopeOf(qname string) string {
	scope, _, _ := strings.Cut(qname, "::")
	return scope
}

// swiftTypeKey turns "Sources/App::Outer::Inner" into "Outer.Inner".
func swiftTypeKey(qname string) string {
	_, rest, ok := strings.Cut(qname, "::")
	if !ok {
		return qname
	}
	return strings.ReplaceAll(rest, "::", ".")
}

// swiftCleanType reduces a type expression to a type name: optionals,
// generic arguments, and ownership or existential keywords are dropped.
// Collection, tuple, and function types give "".
func swiftCleanType(typ string) string {
	typ = strings.TrimSpace(typ)
	for _, prefix := range []string{"inout ", "some ", "any ", "borrowing ", "consuming ", "@escaping "} {
		typ = strings.TrimSpace(strings.TrimPrefix(typ, prefix))
	}
	typ = strings.TrimRight(typ, "?!")
	if i := strings.IndexByte(typ, '<'); i >= 0 {
		typ = typ[:i]
	}
	typ = strings.TrimSuffix(typ, ".Type")
	if typ == "" || strings.ContainsAny(typ, "[]()-> ,&") {
		return ""
	}
	return typ
}

// swiftIsTypeName reports whether name is spelled like a type.
func swiftIsTypeName(name string) bool {
	for _, r := range name {
		return unicode.IsUpper(r)
	}
	return false
}

var (
	_ resolver.LanguageResolver  = (*SwiftResolver)(nil)
	_ resolver.LinkResolver      = (*SwiftResolver)(nil)
	_ resolver.ReferenceResolver = (*SwiftResolver)(nil)
)
