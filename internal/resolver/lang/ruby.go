package lang

import (
	"context"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	"github.com/roshankumar0036singh/gographctx/internal/resolver"
)

// RubyResolver resolves statically identifiable Ruby calls and class/module
// inheritance relationships.
type RubyResolver struct{}

// NewRubyResolver returns a Ruby LanguageResolver.
func NewRubyResolver() *RubyResolver {
	return &RubyResolver{}
}

// Language returns "ruby".
func (r *RubyResolver) Language() string {
	return "ruby"
}

// ResolveImports resolves require and require_relative paths against files
// already indexed in the resolution context.
func (r *RubyResolver) ResolveImports(ctx context.Context, file *parser.ParsedFile, rc *resolver.ResolutionContext) ([]resolver.ResolvedImport, error) {
	if err := rubyContextErr(ctx); err != nil {
		return nil, err
	}
	if file == nil {
		return nil, nil
	}

	imports := make([]resolver.ResolvedImport, 0, len(file.Imports))
	for _, imp := range file.Imports {
		ri := resolver.ResolvedImport{
			SourceFile:    file.Path,
			ImportPath:    imp.Path,
			Alias:         imp.Alias,
			ImportedNames: append([]string(nil), imp.Names...),
			Line:          imp.Line,
			IsWildcard:    imp.IsWildcard,
			IsTypeOnly:    imp.IsTypeOnly,
			IsRelative:    imp.IsRelative,
		}
		if target := rubyRequiredFile(rc, file.Path, imp.Path, imp.IsRelative); target != "" {
			ri.TargetFile = target
			if targetFile := rc.LookupFile(target); targetFile != nil {
				ri.TargetPackage = rubyPackageScope(targetFile)
			}
		} else {
			ri.IsExternal = true
		}
		imports = append(imports, ri)
	}
	return imports, nil
}

// InferTypes delegates conservative local type inference to the shared resolver
// and promotes Ruby instance variables (@field) to their enclosing class scope.
func (r *RubyResolver) InferTypes(ctx context.Context, file *parser.ParsedFile, rc *resolver.ResolutionContext) (map[string]resolver.TypeInfo, error) {
	if file == nil {
		return map[string]resolver.TypeInfo{}, nil
	}
	types, err := resolver.InferTypes(ctx, file, rc)
	if err != nil {
		return nil, err
	}
	for _, lv := range file.LocalVars {
		if !strings.HasPrefix(lv.Name, "@") || strings.HasPrefix(lv.Name, "@@") {
			continue
		}
		info, ok := types.Lookup(lv.ScopeQName, lv.Name)
		if !ok {
			continue
		}
		if idx := strings.LastIndex(lv.ScopeQName, "::"); idx > 0 {
			classScope := lv.ScopeQName[:idx]
			types.Set(classScope, lv.Name, info)
			types.SetField(classScope, lv.Name, info)
		}
	}
	return types.ToFlatMap(), nil
}

// ResolveCalls resolves local, namespace-qualified, self, and super calls.
// Dynamic calls remain call sites rather than being promoted to speculative edges.
func (r *RubyResolver) ResolveCalls(
	ctx context.Context,
	file *parser.ParsedFile,
	rc *resolver.ResolutionContext,
	imports []resolver.ResolvedImport,
	types map[string]resolver.TypeInfo,
) ([]resolver.ResolvedCall, []resolver.UnresolvedCall, error) {
	if err := rubyContextErr(ctx); err != nil {
		return nil, nil, err
	}
	if file == nil {
		return nil, nil, nil
	}

	localClasses := make(map[string]parser.ParsedClass, len(file.Classes))
	for _, cls := range file.Classes {
		localClasses[cls.QName] = cls
	}
	scope := rubyPackageScope(file)
	var resolved []resolver.ResolvedCall
	var unresolved []resolver.UnresolvedCall

	for _, call := range file.Calls {
		if err := rubyContextErr(ctx); err != nil {
			return nil, nil, err
		}
		callerUID := ResolveCallerUIDForFile(rc, file, call.CallerQName, call.Line)
		if call.IsDynamic {
			unresolved = append(unresolved, unresolvedRubyCall(file, callerUID, call, scope, "dynamic Ruby call cannot be resolved statically"))
			continue
		}

		enclosingClass := findRubyEnclosingClass(call.CallerQName, localClasses, rc)
		receiver := rubyCallReceiver(call)
		var target graph.Node
		var tier graph.ResolutionTier

		switch receiver {
		case "self":
			target, _ = resolveRubyMethod(rc, file, localClasses, enclosingClass, call.CalleeName, imports, make(map[string]bool))
			if !target.UID.IsZero() {
				tier = resolver.TierSelf
			}
		case "super", "super()":
			methodName := call.CalleeName
			if methodName == "super" || methodName == "" {
				methodName = rubyCallerMethod(file, call.CallerQName)
			}
			target, _ = resolveRubySuperMethod(rc, file, localClasses, enclosingClass, methodName, imports)
			if !target.UID.IsZero() {
				tier = resolver.TierSelf
			}
		default:
			if isRubyConstantPath(receiver) {
				if call.CalleeName == "new" {
					target, tier = resolveRubyConstructorCall(rc, file, localClasses, scope, receiver, imports)
				} else {
					target = resolveRubyQualifiedMethod(rc, file, localClasses, scope, receiver, call.CalleeName, imports)
					if !target.UID.IsZero() {
						tier = resolver.TierQualifiedImport
					}
				}
			} else if receiver != "" {
				target, tier = resolveRubyInstanceCall(rc, file, localClasses, enclosingClass, scope, receiver, call, imports, types)
			} else if receiver == "" {
				if enclosingClass.QName != "" {
					target, _ = resolveRubyMethod(rc, file, localClasses, enclosingClass, call.CalleeName, imports, make(map[string]bool))
					if !target.UID.IsZero() {
						tier = resolver.TierSelf
					}
				}
				if target.UID.IsZero() {
					target = resolveRubyDirectCall(rc, file, scope, call)
				}
				if !target.UID.IsZero() {
					if tier == resolver.TierStructural {
						tier = resolver.TierLocal
					}
				}
			}
		}

		if target.UID.IsZero() {
			uc := unresolvedRubyCall(file, callerUID, call, scope, "unresolved Ruby call")
			if !call.IsDynamic && isRubyExternalCall(rc, file, localClasses, scope, receiver, call, imports, types) {
				uc.Status = graph.CallStatusExternal
				uc.Reason = "external Ruby stdlib or gem call"
			}
			unresolved = append(unresolved, uc)
			continue
		}
		resolved = append(resolved, resolver.ResolvedCall{
			CallerUID:   callerUID,
			CallerQName: call.CallerQName,
			TargetUID:   target.UID,
			TargetQName: target.QName,
			Tier:        tier,
			EdgeKind:    resolver.EdgeKindForTier(tier),
			Line:        call.Line,
			Column:      uint16(call.Col),
			Method:      "Ruby " + tier.String() + ": " + target.QName,
			LookupKey:   resolver.BuildLookupKey(receiver, scope, call.CalleeName),
		})
	}
	return resolved, unresolved, nil
}

// ResolveLinks maps Ruby superclass and mixin references to INHERITS edges.
func (r *RubyResolver) ResolveLinks(ctx context.Context, file *parser.ParsedFile, rc *resolver.ResolutionContext, imports []resolver.ResolvedImport) ([]resolver.ResolvedLink, error) {
	if err := rubyContextErr(ctx); err != nil {
		return nil, err
	}
	if file == nil {
		return nil, nil
	}

	localClasses := make(map[string]parser.ParsedClass, len(file.Classes))
	for _, cls := range file.Classes {
		localClasses[cls.QName] = cls
	}
	scope := rubyPackageScope(file)
	var links []resolver.ResolvedLink
	for _, cls := range file.Classes {
		if err := rubyContextErr(ctx); err != nil {
			return nil, err
		}
		sourceUID := ResolveClassOrSymbolUID(rc, cls.EffectiveKind(), cls.QName)
		for _, base := range cls.Bases {
			target, targetScope, ok := resolveRubyBase(rc, file, localClasses, scope, cls, base, imports)
			if !ok {
				continue
			}
			tier := resolver.TierModuleUnique
			if targetScope == scope {
				tier = resolver.TierLocal
			} else if rubyBaseFromImport(base, imports) {
				tier = resolver.TierQualifiedImport
			}
			links = append(links, MakeResolvedLink(
				sourceUID,
				cls.QName,
				target,
				graph.EdgeInherits,
				tier,
				cls.StartLine,
				"includes/extends: "+strings.TrimSpace(base),
			))
		}
	}
	return DedupeResolvedLinks(links), nil
}

func rubyContextErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

func rubyPackageScope(file *parser.ParsedFile) string {
	if file == nil {
		return ""
	}
	if scope := strings.TrimSpace(file.Package); scope != "" {
		return strings.Trim(scope, ":")
	}
	for _, fn := range file.Functions {
		if scope := PackageScopePrefix(fn.QName); scope != "" {
			return scope
		}
	}
	for _, cls := range file.Classes {
		if scope := PackageScopePrefix(cls.QName); scope != "" {
			return scope
		}
	}
	name := strings.TrimSuffix(strings.ReplaceAll(file.Path, "\\", "/"), path.Ext(file.Path))
	return strings.Trim(name, "/")
}

func rubyRequiredFile(rc *resolver.ResolutionContext, sourcePath, importPath string, relative bool) string {
	if rc == nil || importPath == "" {
		return ""
	}
	importPath = strings.Trim(strings.TrimSpace(importPath), `"'`)
	importPath = strings.ReplaceAll(importPath, "\\", "/")
	if relative {
		importPath = path.Join(path.Dir(strings.ReplaceAll(sourcePath, "\\", "/")), importPath)
	}
	importPath = strings.TrimPrefix(path.Clean(importPath), "./")
	candidates := []string{importPath}
	if path.Ext(importPath) == "" {
		candidates = append(candidates, importPath+".rb")
	}
	for _, candidate := range candidates {
		if rc.LookupFile(candidate) != nil {
			return candidate
		}
	}
	return ""
}

func rubyCallReceiver(call parser.ParsedCall) string {
	receiver := strings.TrimSpace(call.ReceiverName)
	qualifier := strings.TrimSpace(call.Qualifier)
	if qualifier != "" && receiver != "" && receiver != qualifier && !strings.HasPrefix(receiver, qualifier+"::") {
		receiver = qualifier + "::" + receiver
	} else if receiver == "" {
		receiver = qualifier
	}
	return strings.Trim(strings.TrimSpace(receiver), ":")
}

func isRubyConstantPath(value string) bool {
	if value == "" {
		return false
	}
	for _, part := range strings.Split(strings.Trim(value, ":"), "::") {
		part = strings.TrimSpace(part)
		if part == "" || strings.ContainsAny(part, ".()[] ") {
			return false
		}
		r, _ := utf8.DecodeRuneInString(part)
		if !unicode.IsUpper(r) {
			return false
		}
	}
	return true
}

func resolveRubyQualifiedMethod(
	rc *resolver.ResolutionContext,
	file *parser.ParsedFile,
	localClasses map[string]parser.ParsedClass,
	scope, receiver, method string,
	imports []resolver.ResolvedImport,
) graph.Node {
	if method == "" {
		return graph.Node{}
	}
	receiver = strings.Trim(receiver, ":")
	candidates := make([]string, 0, 4+len(imports))
	if scope != "" && !strings.HasPrefix(receiver, scope+"::") {
		candidates = append(candidates, scope+"::"+receiver+"::"+method)
	}
	candidates = append(candidates, receiver+"::"+method)
	for _, imp := range imports {
		if imp.TargetPackage != "" && !strings.HasPrefix(receiver, imp.TargetPackage+"::") {
			candidates = append(candidates, imp.TargetPackage+"::"+receiver+"::"+method)
		}
	}
	for _, qname := range candidates {
		if rc != nil && rc.View != nil {
			if target, ok := rubyUniqueFunction(rc.View.GetByQName(qname)); ok {
				return target
			}
		}
		if file != nil {
			for _, fn := range file.Functions {
				if fn.QName == qname {
					return rubyFunctionNode(file, fn)
				}
			}
		}
	}
	if clsNode, ok := resolveRubyClassForReceiver(rc, file, localClasses, scope, receiver, imports); ok {
		if cls, ok := rubyParsedClass(rc, file, localClasses, clsNode); ok {
			if target, _ := resolveRubyMethod(rc, file, localClasses, cls, method, imports, make(map[string]bool)); !target.UID.IsZero() {
				return target
			}
		}
	}
	return graph.Node{}
}

func resolveRubyDirectCall(rc *resolver.ResolutionContext, file *parser.ParsedFile, scope string, call parser.ParsedCall) graph.Node {
	candidates := []string{}
	if call.CallerQName != "" {
		candidates = append(candidates, call.CallerQName+"::"+call.CalleeName)
	}
	if scope != "" {
		candidates = append(candidates, scope+"::"+call.CalleeName)
	}
	for _, qname := range candidates {
		if rc != nil && rc.View != nil {
			if target, ok := rubyUniqueFunction(rc.View.GetByQName(qname)); ok {
				return target
			}
		}
		if file != nil {
			for _, fn := range file.Functions {
				if fn.QName == qname && !fn.IsMethod {
					return rubyFunctionNode(file, fn)
				}
			}
		}
	}
	return graph.Node{}
}

func rubyUniqueFunction(nodes []graph.Node) (graph.Node, bool) {
	var target graph.Node
	for _, node := range nodes {
		if node.Kind != graph.KindFunction {
			continue
		}
		if !target.UID.IsZero() {
			return graph.Node{}, false
		}
		target = node
	}
	return target, !target.UID.IsZero()
}

func rubyFunctionNode(file *parser.ParsedFile, fn parser.ParsedFunction) graph.Node {
	return graph.Node{
		UID:        graph.GenerateNodeUID(fn.EffectiveKind(), fn.QName, 0),
		Kind:       fn.EffectiveKind(),
		Name:       fn.Name,
		QName:      fn.QName,
		File:       file.Path,
		StartLine:  fn.StartLine,
		EndLine:    fn.EndLine,
		Language:   file.Language,
		Receiver:   fn.ReceiverType,
		Exported:   fn.Exported,
		Params:     fn.Params,
		ReturnType: fn.ReturnType,
	}
}

func rubyCallerMethod(file *parser.ParsedFile, callerQName string) string {
	if file == nil {
		return ""
	}
	for _, fn := range file.Functions {
		if fn.QName == callerQName {
			return fn.Name
		}
	}
	return ""
}

func findRubyEnclosingClass(callerQName string, localClasses map[string]parser.ParsedClass, rc *resolver.ResolutionContext) parser.ParsedClass {
	for current := callerQName; current != ""; {
		separator := strings.LastIndex(current, "::")
		if separator <= 0 {
			break
		}
		current = current[:separator]
		if cls, ok := localClasses[current]; ok {
			return cls
		}
		if rc != nil && rc.View != nil {
			for _, node := range rc.View.GetByQName(current) {
				if isRubyClassKind(node.Kind) {
					return parser.ParsedClass{Name: node.Name, QName: node.QName, Kind: node.Kind, Bases: node.Bases}
				}
			}
		}
	}
	return parser.ParsedClass{}
}

func resolveRubyMethod(
	rc *resolver.ResolutionContext,
	file *parser.ParsedFile,
	localClasses map[string]parser.ParsedClass,
	class parser.ParsedClass,
	method string,
	imports []resolver.ResolvedImport,
	seen map[string]bool,
) (graph.Node, string) {
	if class.QName == "" || method == "" || seen[class.QName] {
		return graph.Node{}, ""
	}
	seen[class.QName] = true
	if target, ok := rubyMethodOnClass(rc, file, class, method); ok {
		return target, ""
	}
	scope := rubyPackageScope(file)
	for _, base := range class.Bases {
		baseNode, _, ok := resolveRubyBase(rc, file, localClasses, scope, class, base, imports)
		if !ok {
			continue
		}
		baseClass, ok := rubyParsedClass(rc, file, localClasses, baseNode)
		if !ok {
			continue
		}
		if target, via := resolveRubyMethod(rc, file, localClasses, baseClass, method, imports, seen); !target.UID.IsZero() {
			return target, baseNode.Name + qualifiedVia(via)
		}
	}
	return graph.Node{}, ""
}

func resolveRubySuperMethod(
	rc *resolver.ResolutionContext,
	file *parser.ParsedFile,
	localClasses map[string]parser.ParsedClass,
	class parser.ParsedClass,
	method string,
	imports []resolver.ResolvedImport,
) (graph.Node, string) {
	if class.QName == "" || method == "" {
		return graph.Node{}, ""
	}
	scope := rubyPackageScope(file)
	seen := map[string]bool{class.QName: true}
	for _, base := range class.Bases {
		baseNode, _, ok := resolveRubyBase(rc, file, localClasses, scope, class, base, imports)
		if !ok {
			continue
		}
		baseClass, ok := rubyParsedClass(rc, file, localClasses, baseNode)
		if !ok {
			continue
		}
		if target, via := resolveRubyMethod(rc, file, localClasses, baseClass, method, imports, seen); !target.UID.IsZero() {
			return target, baseNode.Name + qualifiedVia(via)
		}
	}
	return graph.Node{}, ""
}

func qualifiedVia(via string) string {
	if via == "" {
		return ""
	}
	return "::" + via
}

func rubyMethodOnClass(rc *resolver.ResolutionContext, file *parser.ParsedFile, class parser.ParsedClass, method string) (graph.Node, bool) {
	qname := class.QName + "::" + method
	if rc != nil && rc.View != nil {
		if target, ok := rubyUniqueFunction(rc.View.GetByQName(qname)); ok {
			return target, true
		}
	}
	if file != nil {
		for _, fn := range file.Functions {
			if fn.QName == qname {
				return rubyFunctionNode(file, fn), true
			}
		}
	}
	return graph.Node{}, false
}

func rubyParsedClass(rc *resolver.ResolutionContext, file *parser.ParsedFile, localClasses map[string]parser.ParsedClass, node graph.Node) (parser.ParsedClass, bool) {
	if cls, ok := localClasses[node.QName]; ok {
		return cls, true
	}
	if rc != nil {
		if source := rc.LookupFile(node.File); source != nil {
			for _, cls := range source.Classes {
				if cls.QName == node.QName {
					return cls, true
				}
			}
		}
	}
	if node.Kind == graph.KindClass || node.Kind == graph.KindModule || node.Kind == graph.KindStruct || node.Kind == graph.KindInterface {
		return parser.ParsedClass{Name: node.Name, QName: node.QName, Kind: node.Kind, Bases: node.Bases}, true
	}
	_ = file
	return parser.ParsedClass{}, false
}

func resolveRubyBase(
	rc *resolver.ResolutionContext,
	file *parser.ParsedFile,
	localClasses map[string]parser.ParsedClass,
	scope string,
	owner parser.ParsedClass,
	rawBase string,
	imports []resolver.ResolvedImport,
) (graph.Node, string, bool) {
	rawBase = strings.TrimSpace(rawBase)
	if rawBase == "" {
		return graph.Node{}, "", false
	}
	absolute := strings.HasPrefix(rawBase, "::")
	base := strings.TrimPrefix(rawBase, "::")
	baseName := base
	if idx := strings.LastIndex(base, "::"); idx >= 0 {
		baseName = base[idx+2:]
	}

	candidates := make([]string, 0, 5)
	if absolute {
		candidates = append(candidates, base)
	} else {
		if owner.QName != "" {
			ownerScope := strings.TrimSuffix(owner.QName, "::"+owner.Name)
			if ownerScope != "" {
				candidates = append(candidates, ownerScope+"::"+base)
			}
		}
		if scope != "" {
			candidates = append(candidates, scope+"::"+base)
		}
		candidates = append(candidates, base)
		for _, imp := range imports {
			if imp.TargetPackage == "" {
				continue
			}
			candidates = append(candidates, imp.TargetPackage+"::"+base)
			if rubyImportBindsBase(imp, baseName) {
				candidates = append(candidates, imp.TargetPackage+"::"+baseName)
			}
		}
	}
	seen := make(map[string]bool, len(candidates))
	for _, qname := range candidates {
		if qname == "" || seen[qname] {
			continue
		}
		seen[qname] = true
		if target, ok := rubyClassByQName(rc, file, localClasses, qname); ok {
			return target, PackageScopePrefix(target.QName), true
		}
	}

	if rc != nil && rc.View != nil {
		if target, ok := rubyUniqueClass(rc.View.GetByName(baseName)); ok {
			return target, PackageScopePrefix(target.QName), true
		}
	}
	return graph.Node{}, "", false
}

func rubyImportBindsBase(imp resolver.ResolvedImport, name string) bool {
	if imp.Alias == name {
		return true
	}
	for _, imported := range imp.ImportedNames {
		if imported == name {
			return true
		}
	}
	return false
}

func rubyBaseFromImport(base string, imports []resolver.ResolvedImport) bool {
	name := strings.TrimPrefix(strings.TrimSpace(base), "::")
	if idx := strings.LastIndex(name, "::"); idx >= 0 {
		name = name[idx+2:]
	}
	for _, imp := range imports {
		if imp.TargetPackage != "" && rubyImportBindsBase(imp, name) {
			return true
		}
	}
	return false
}

func rubyClassByQName(rc *resolver.ResolutionContext, file *parser.ParsedFile, localClasses map[string]parser.ParsedClass, qname string) (graph.Node, bool) {
	if cls, ok := localClasses[qname]; ok {
		return rubyClassNode(file, cls), true
	}
	if rc != nil && rc.View != nil {
		for _, node := range rc.View.GetByQName(qname) {
			if isRubyClassKind(node.Kind) {
				return node, true
			}
		}
	}
	return graph.Node{}, false
}

func rubyClassNode(file *parser.ParsedFile, cls parser.ParsedClass) graph.Node {
	node := graph.Node{
		UID:       graph.GenerateNodeUID(cls.EffectiveKind(), cls.QName, 0),
		Kind:      cls.EffectiveKind(),
		Name:      cls.Name,
		QName:     cls.QName,
		Bases:     cls.Bases,
		StartLine: cls.StartLine,
		EndLine:   cls.EndLine,
	}
	if file != nil {
		node.File = file.Path
		node.Language = file.Language
	}
	return node
}

func rubyUniqueClass(nodes []graph.Node) (graph.Node, bool) {
	var target graph.Node
	for _, node := range nodes {
		if !isRubyClassKind(node.Kind) {
			continue
		}
		if !target.UID.IsZero() {
			return graph.Node{}, false
		}
		target = node
	}
	return target, !target.UID.IsZero()
}

func isRubyClassKind(kind graph.NodeKind) bool {
	return kind == graph.KindClass || kind == graph.KindModule || kind == graph.KindStruct || kind == graph.KindInterface
}

func unresolvedRubyCall(file *parser.ParsedFile, callerUID graph.UID, call parser.ParsedCall, scope, reason string) resolver.UnresolvedCall {
	expr := call.CalleeName
	receiver := rubyCallReceiver(call)
	if receiver != "" {
		expr = receiver + "." + call.CalleeName
	}
	return resolver.UnresolvedCall{
		CallerUID:   callerUID,
		CallerQName: call.CallerQName,
		File:        file.Path,
		Line:        call.Line,
		Column:      uint16(call.Col),
		CalleeExpr:  expr,
		LookupKey:   resolver.BuildLookupKey(receiver, scope, call.CalleeName),
		Status:      graph.CallStatusUnresolved,
		Tier:        resolver.TierUnresolved,
		Reason:      reason,
	}
}

func resolveRubyClassForReceiver(
	rc *resolver.ResolutionContext,
	file *parser.ParsedFile,
	localClasses map[string]parser.ParsedClass,
	scope, receiver string,
	imports []resolver.ResolvedImport,
) (graph.Node, bool) {
	receiver = strings.Trim(strings.TrimSpace(receiver), ":")
	if receiver == "" {
		return graph.Node{}, false
	}
	candidates := make([]string, 0, 4+len(imports))
	if scope != "" && !strings.HasPrefix(receiver, scope+"::") {
		candidates = append(candidates, scope+"::"+receiver)
	}
	candidates = append(candidates, receiver)
	for _, imp := range imports {
		if imp.TargetPackage != "" && !strings.HasPrefix(receiver, imp.TargetPackage+"::") {
			candidates = append(candidates, imp.TargetPackage+"::"+receiver)
		}
	}
	seen := make(map[string]bool, len(candidates))
	for _, qname := range candidates {
		if qname == "" || seen[qname] {
			continue
		}
		seen[qname] = true
		if target, ok := rubyClassByQName(rc, file, localClasses, qname); ok {
			return target, true
		}
	}

	// Cross-file namespace alignment: match classes whose QName ends with "::" + receiver
	// (e.g. file-path module scope "lib/sinatra/base::Sinatra::Base" for "Sinatra::Base").
	last := receiver
	if idx := strings.LastIndex(receiver, "::"); idx >= 0 {
		last = receiver[idx+2:]
	}
	suffix := "::" + receiver
	if rc != nil && rc.View != nil {
		var matches []graph.Node
		for _, node := range rc.View.GetByName(last) {
			if !isRubyClassKind(node.Kind) {
				continue
			}
			if node.QName == receiver || strings.HasSuffix(node.QName, suffix) {
				matches = append(matches, node)
			}
		}
		if len(matches) == 1 {
			return matches[0], true
		}
		// Disambiguate using imported files when multiple classes share the suffix.
		if len(matches) > 1 && len(imports) > 0 {
			importedFiles := make(map[string]bool, len(imports))
			for _, imp := range imports {
				if imp.TargetFile != "" {
					importedFiles[imp.TargetFile] = true
				}
			}
			var impMatches []graph.Node
			for _, m := range matches {
				if importedFiles[m.File] {
					impMatches = append(impMatches, m)
				}
			}
			if len(impMatches) == 1 {
				return impMatches[0], true
			}
		}
	}
	return graph.Node{}, false
}

func resolveRubyConstructorCall(
	rc *resolver.ResolutionContext,
	file *parser.ParsedFile,
	localClasses map[string]parser.ParsedClass,
	scope, receiver string,
	imports []resolver.ResolvedImport,
) (graph.Node, graph.ResolutionTier) {
	clsNode, ok := resolveRubyClassForReceiver(rc, file, localClasses, scope, receiver, imports)
	if !ok {
		return graph.Node{}, resolver.TierUnresolved
	}
	cls, ok := rubyParsedClass(rc, file, localClasses, clsNode)
	if ok {
		if initNode, _ := resolveRubyMethod(rc, file, localClasses, cls, "initialize", imports, make(map[string]bool)); !initNode.UID.IsZero() {
			return initNode, resolver.TierQualifiedImport
		}
	}
	return clsNode, resolver.TierQualifiedImport
}

func resolveRubyInstanceCall(
	rc *resolver.ResolutionContext,
	file *parser.ParsedFile,
	localClasses map[string]parser.ParsedClass,
	enclosingClass parser.ParsedClass,
	scope, receiver string,
	call parser.ParsedCall,
	imports []resolver.ResolvedImport,
	types map[string]resolver.TypeInfo,
) (graph.Node, graph.ResolutionTier) {
	// Direct chained constructor call: Foo.new.bar
	if strings.HasSuffix(receiver, ".new") {
		classExpr := strings.TrimSuffix(receiver, ".new")
		if isRubyConstantPath(classExpr) {
			if clsNode, ok := resolveRubyClassForReceiver(rc, file, localClasses, scope, classExpr, imports); ok {
				if cls, ok := rubyParsedClass(rc, file, localClasses, clsNode); ok {
					if target, _ := resolveRubyMethod(rc, file, localClasses, cls, call.CalleeName, imports, make(map[string]bool)); !target.UID.IsZero() {
						return target, resolver.TierReceiverType
					}
				}
			}
		}
		return graph.Node{}, resolver.TierUnresolved
	}

	if types == nil {
		return graph.Node{}, resolver.TierUnresolved
	}
	var recvType resolver.TypeInfo
	var foundType bool
	lookupKeys := []string{call.CallerQName + "::" + receiver}
	if strings.HasPrefix(receiver, "@") && enclosingClass.QName != "" {
		lookupKeys = append(lookupKeys, enclosingClass.QName+"::"+receiver)
	}
	lookupKeys = append(lookupKeys, receiver)
	for _, key := range lookupKeys {
		if info, ok := types[key]; ok && info.Name != "" {
			recvType = info
			foundType = true
			break
		}
	}
	if !foundType {
		return graph.Node{}, resolver.TierUnresolved
	}

	clsNode, ok := resolveRubyClassForReceiver(rc, file, localClasses, scope, recvType.Name, imports)
	if !ok {
		return graph.Node{}, resolver.TierUnresolved
	}
	cls, ok := rubyParsedClass(rc, file, localClasses, clsNode)
	if !ok {
		return graph.Node{}, resolver.TierUnresolved
	}
	target, _ := resolveRubyMethod(rc, file, localClasses, cls, call.CalleeName, imports, make(map[string]bool))
	if target.UID.IsZero() {
		return graph.Node{}, resolver.TierUnresolved
	}
	if recvType.Origin == resolver.OriginReturnType || (recvType.Origin == resolver.OriginAssignment && recvType.Confidence < 0.85) {
		return target, resolver.TierTypeNarrowed
	}
	return target, resolver.TierReceiverType
}

var rubyExternalConstants = map[string]bool{
	"File": true, "Dir": true, "IO": true, "Kernel": true, "ObjectSpace": true,
	"GC": true, "Process": true, "Signal": true, "Thread": true, "Mutex": true,
	"Fiber": true, "Marshal": true, "ENV": true, "STDIN": true, "STDOUT": true,
	"STDERR": true, "ARGF": true, "ARGV": true, "JSON": true, "YAML": true,
	"Psych": true, "CSV": true, "CGI": true, "ERB": true, "URI": true, "Net": true,
	"OpenURI": true, "Socket": true, "TCPSocket": true, "UDPSocket": true,
	"OpenSSL": true, "Digest": true, "Base64": true, "Math": true, "Random": true, "SecureRandom": true,
	"Pathname": true, "FileUtils": true, "Tempfile": true, "StringIO": true,
	"Logger": true, "Time": true, "Date": true, "DateTime": true,
	"Benchmark": true, "Timeout": true, "OpenStruct": true, "Struct": true,
	"Set": true, "SortedSet": true, "RbConfig": true, "OptionParser": true,
	"Shellwords": true, "Zlib": true, "Gem": true, "Bundler": true, "Rake": true,
	"Rack": true, "Sinatra": true, "ActiveRecord": true, "ActiveSupport": true,
	"ActionController": true, "Minitest": true, "RSpec": true,
}

var rubyExternalKernelMethods = map[string]bool{
	"puts": true, "print": true, "p": true, "warn": true, "raise": true, "fail": true,
	"require": true, "require_relative": true, "load": true, "autoload": true,
	"attr_reader": true, "attr_writer": true, "attr_accessor": true,
	"private": true, "protected": true, "public": true, "module_function": true,
	"alias_method": true, "include": true, "prepend": true, "extend": true,
	"loop": true, "sleep": true, "exit": true, "abort": true,
	"system": true, "exec": true, "spawn": true, "rand": true, "srand": true,
	"sprintf": true, "format": true, "caller": true, "binding": true,
}

func isRubyExternalCall(
	rc *resolver.ResolutionContext,
	file *parser.ParsedFile,
	localClasses map[string]parser.ParsedClass,
	scope, receiver string,
	call parser.ParsedCall,
	imports []resolver.ResolvedImport,
	types map[string]resolver.TypeInfo,
) bool {
	if receiver == "" {
		return rubyExternalKernelMethods[call.CalleeName]
	}

	constName := receiver
	if strings.HasSuffix(constName, ".new") {
		constName = strings.TrimSuffix(constName, ".new")
	} else if !isRubyConstantPath(constName) && types != nil {
		// Check inferred receiver type (e.g. logger = Logger.new; logger.info(...)).
		for _, key := range []string{call.CallerQName + "::" + receiver, receiver} {
			if info, ok := types[key]; ok && info.Name != "" {
				constName = info.Name
				break
			}
		}
	}
	constName = strings.TrimLeft(constName, ":")
	if !isRubyConstantPath(constName) {
		return false
	}
	// Never classify as external if the constant exists in the local repository.
	if _, ok := resolveRubyClassForReceiver(rc, file, localClasses, scope, constName, imports); ok {
		return false
	}
	// Lexical parent scopes: a constant defined on an enclosing scope of the
	// caller (Outer::File for a caller already inside Outer::Inner) is local too.
	if scope != "" {
		parts := strings.Split(scope, "::")
		for i := len(parts) - 1; i >= 1; i-- {
			candidate := strings.Join(parts[:i], "::") + "::" + constName
			if _, ok := rubyClassByQName(rc, file, localClasses, candidate); ok {
				return false
			}
		}
	}
	top := constName
	if idx := strings.Index(top, "::"); idx >= 0 {
		top = top[:idx]
	}
	if rubyExternalConstants[top] {
		return true
	}
	// Also treat constants matching an external require path (e.g. require "nokogiri" -> Nokogiri::HTML).
	lowerTop := strings.ToLower(top)
	for _, imp := range imports {
		if !imp.IsExternal {
			continue
		}
		impBase := strings.ToLower(path.Base(strings.TrimSuffix(imp.ImportPath, path.Ext(imp.ImportPath))))
		impClean := strings.ReplaceAll(strings.ReplaceAll(impBase, "-", ""), "_", "")
		if impBase == lowerTop || impClean == lowerTop {
			return true
		}
	}
	return false
}
