package lang

import (
	"cmp"
	"path"
	"slices"
	"strings"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	"github.com/roshankumar0036singh/gographctx/internal/resolver"
)

// ResolveCallerUID resolves the canonical UID for callerQName from rc.View when
// available, falling back deterministically to GenerateNodeUID(KindFunction, callerQName, 0).
func ResolveCallerUID(rc *resolver.ResolutionContext, callerQName string, line uint32) graph.UID {
	return ResolveCallerUIDForFile(rc, nil, callerQName, line)
}

// ResolveCallerUIDForFile resolves callerQName and maps synthetic top-level module
// callers (<module> / <package_init>) to the file's KindModule node ("mod:<file.Path>")
// so top-level calls and decorators materialize cleanly in the graph.
func ResolveCallerUIDForFile(rc *resolver.ResolutionContext, file *parser.ParsedFile, callerQName string, line uint32) graph.UID {
	if file != nil && file.Path != "" && isSyntheticModuleCaller(callerQName) {
		modQName := "mod:" + file.Path
		if rc != nil && rc.View != nil {
			for _, n := range rc.View.GetByQName(modQName) {
				if n.Kind == graph.KindModule {
					return n.UID
				}
			}
		}
		modName := file.Package
		if modName == "" {
			modName = strings.TrimSuffix(path.Base(file.Path), path.Ext(file.Path))
		}
		return graph.ComputeNodeUID(graph.Node{
			Kind:     graph.KindModule,
			Name:     modName,
			QName:    modQName,
			File:     file.Path,
			Language: file.Language,
		})
	}
	if rc != nil && rc.View != nil && callerQName != "" {
		nodes := rc.View.GetByQName(callerQName)
		if len(nodes) == 1 {
			return nodes[0].UID
		}
		if len(nodes) > 1 {
			// Match sibling functions (such as multiple Go init() functions) by closest span.
			var best graph.Node
			bestDist := uint32(0xffffffff)
			for _, n := range nodes {
				if line >= n.StartLine && (n.EndLine == 0 || line <= n.EndLine) {
					return n.UID
				}
				var dist uint32
				if line >= n.StartLine {
					dist = line - n.StartLine
				} else {
					dist = n.StartLine - line
				}
				if dist < bestDist {
					bestDist = dist
					best = n
				}
			}
			if !best.UID.IsZero() {
				return best.UID
			}
		}
	}
	return graph.GenerateNodeUID(graph.KindFunction, callerQName, 0)
}

func isSyntheticModuleCaller(callerQName string) bool {
	return callerQName == "<module>" ||
		callerQName == "<package_init>" ||
		strings.HasSuffix(callerQName, "::<module>") ||
		strings.HasSuffix(callerQName, "::<package_init>")
}

// FindSameFileFuncUID locates a function/method in file matching lexical scope
// (enclosing function scopes innermost-to-outermost, then module/package top-level,
// or receiver method when recvType != "") and returns its canonical node.
func FindSameFileFuncUID(rc *resolver.ResolutionContext, file *parser.ParsedFile, callerQName, fnName, recvType string) (graph.Node, bool) {
	if file == nil || fnName == "" {
		return graph.Node{}, false
	}
	if recvType != "" {
		for _, fn := range file.Functions {
			if fn.Name == fnName && fn.ReceiverType == recvType {
				return nodeForParsedFunc(rc, file.Path, file.Language, fn), true
			}
		}
		return graph.Node{}, false
	}

	var bestFn parser.ParsedFunction
	bestScore := -1
	for _, fn := range file.Functions {
		if fn.Name != fnName || fn.IsMethod {
			continue
		}
		parent := ""
		if idx := strings.LastIndex(fn.QName, "::"); idx > 0 {
			parent = fn.QName[:idx]
		}
		score := -1
		if callerQName != "" && parent != "" && (callerQName == parent || strings.HasPrefix(callerQName, parent+"::")) {
			score = 2 + len(parent)
		} else if file.Package != "" && parent == file.Package {
			score = 1
		} else if file.Package == "" && (parent == "" || parent == "<module>") {
			score = 1
		}
		if score > bestScore {
			bestScore = score
			bestFn = fn
		}
	}
	if bestScore >= 0 {
		return nodeForParsedFunc(rc, file.Path, file.Language, bestFn), true
	}
	return graph.Node{}, false
}

func nodeForParsedFunc(rc *resolver.ResolutionContext, filePath, language string, fn parser.ParsedFunction) graph.Node {
	if rc != nil && rc.View != nil {
		for _, n := range rc.View.GetByQName(fn.QName) {
			if n.File == "" || n.File == filePath {
				return n
			}
		}
	}
	return graph.Node{
		UID:        graph.GenerateNodeUID(fn.EffectiveKind(), fn.QName, 0),
		Kind:       fn.EffectiveKind(),
		Name:       fn.Name,
		QName:      fn.QName,
		File:       filePath,
		StartLine:  fn.StartLine,
		EndLine:    fn.EndLine,
		Language:   language,
		Receiver:   fn.Receiver,
		Exported:   fn.Exported,
		Params:     slices.Clone(fn.Params),
		ReturnType: fn.ReturnType,
	}
}

// PackageScopePrefix extracts the leading package/module prefix before "::" from a QName.
func PackageScopePrefix(qname string) string {
	idx := strings.Index(qname, "::")
	if idx < 0 {
		return ""
	}
	return qname[:idx]
}

// FilterUniqueFunctionMatches filters nodes to KindFunction (excluding interface/trait signatures
// when concreteOnly is true) matching an optional predicate.
func FilterUniqueFunctionMatches(nodes []graph.Node, concreteOnly bool, pred func(graph.Node) bool) (graph.Node, bool, []graph.UID) {
	return resolver.MatchUniqueNode(nodes, func(n graph.Node) bool {
		if n.Kind != graph.KindFunction {
			return false
		}
		if concreteOnly && hasInterfaceMethodDecorator(n.Decorators) {
			return false
		}
		if pred != nil && !pred(n) {
			return false
		}
		return true
	})
}

func hasInterfaceMethodDecorator(decs []string) bool {
	for _, d := range decs {
		if strings.HasSuffix(d, ":interface_method") || d == "rust:trait_method" {
			return true
		}
	}
	return false
}

// FindEnclosingClass walks parent "::" segments from callerQName to locate the
// innermost enclosing class/struct/interface definition locally or in rc.View.
func FindEnclosingClass(callerQName string, localClassesByQName map[string]parser.ParsedClass, rc *resolver.ResolutionContext) parser.ParsedClass {
	cur := callerQName
	for cur != "" {
		idx := strings.LastIndex(cur, "::")
		if idx <= 0 {
			break
		}
		parent := cur[:idx]
		if localClassesByQName != nil {
			if cls, ok := localClassesByQName[parent]; ok {
				return cls
			}
		}
		if rc != nil && rc.View != nil {
			for _, n := range rc.View.GetByQName(parent) {
				if n.Kind == graph.KindClass || n.Kind == graph.KindStruct || n.Kind == graph.KindInterface {
					return parser.ParsedClass{Name: n.Name, QName: n.QName, Kind: n.Kind, Bases: n.Bases}
				}
			}
		}
		cur = parent
	}
	return parser.ParsedClass{}
}

// LookupScopedReceiverType resolves direct, dotted, or chained-call receiver
// expressions (such as `self.attr`, `app.config`, `app.test_client()`, or `svc.Repo()`).
func LookupScopedReceiverType(
	rc *resolver.ResolutionContext,
	callerQName, enclosingClsQName, recv string,
	types map[string]resolver.TypeInfo,
	localClassesByQName map[string]parser.ParsedClass,
) (resolver.TypeInfo, bool) {
	if info, ok := resolver.LookupFlat(types, callerQName, recv); ok {
		return info, true
	}
	if enclosingClsQName != "" {
		if info, ok := resolver.LookupFlat(types, enclosingClsQName, recv); ok {
			return info, true
		}
	}

	parts := splitReceiverChain(recv)
	if len(parts) == 0 {
		return resolver.TypeInfo{}, false
	}
	if len(parts) == 1 && !strings.HasSuffix(parts[0], ")") {
		return resolver.TypeInfo{}, false
	}

	startIdx := 1
	var cur resolver.TypeInfo
	var ok bool

	first := strings.TrimSpace(parts[0])
	if callName, isCall := stripCallSuffix(first); isCall {
		cur, ok = resolveInitialCallSegmentType(rc, callerQName, callName, types, localClassesByQName)
	} else {
		if (first == "self" || first == "cls" || first == "this") && len(parts) >= 2 {
			twoPart := first + "." + strings.TrimSpace(parts[1])
			if cur, ok = resolver.LookupFlat(types, callerQName, twoPart); ok {
				startIdx = 2
			} else if enclosingClsQName != "" {
				if cur, ok = resolver.LookupFlat(types, enclosingClsQName, strings.TrimSpace(parts[1])); ok {
					startIdx = 2
				}
			}
		}
		if !ok {
			cur, ok = resolver.LookupFlat(types, callerQName, first)
		}
		if !ok && len(parts) >= 2 && rc != nil {
			// Static/class chain starter, e.g. `Client.builder().build()`.
			for _, cls := range localClassesByQName {
				if cls.Name == first {
					cur = resolver.TypeInfo{Name: cls.Name, QName: cls.QName, Package: PackageScopePrefix(cls.QName)}
					ok = true
					break
				}
			}
			if !ok {
				if clsNode, unique, _ := resolver.MatchUniqueNode(rc.LookupByName(first), func(n graph.Node) bool {
					return n.Kind == graph.KindClass || n.Kind == graph.KindStruct
				}); unique {
					cur = resolver.TypeInfo{Name: clsNode.Name, QName: clsNode.QName, Package: PackageScopePrefix(clsNode.QName)}
					ok = true
				}
			}
		}
	}
	if !ok {
		return resolver.TypeInfo{}, false
	}

	for _, seg := range parts[startIdx:] {
		fieldOrCall := strings.TrimSpace(seg)
		if fieldOrCall == "" {
			return resolver.TypeInfo{}, false
		}
		cleanedSeg := strings.TrimRight(fieldOrCall, "?!")
		if cleanedSeg == "await" {
			continue
		}
		if methodName, isCall := stripCallSuffix(fieldOrCall); isCall {
			if methodName == "clone" || methodName == "as_ref" || methodName == "as_mut" || methodName == "stream" {
				continue
			}
			if methodName == "unwrap" || methodName == "expect" {
				inner := extractPrimaryInnerType(cur.Name)
				if inner != "" {
					cur.Name = inner
				}
				continue
			}
			next, matched := lookupChainedMethodReturnType(rc, cur, methodName)
			if !matched {
				return resolver.TypeInfo{}, false
			}
			cur = next
			continue
		}
		if info, found := resolver.LookupFlat(types, cur.QName, fieldOrCall); found {
			cur = info
			continue
		}
		if info, found := resolver.LookupFlat(types, cur.Name, fieldOrCall); found {
			cur = info
			continue
		}
		if localClassesByQName != nil {
			if cls, found := localClassesByQName[cur.QName]; found {
				if next, matched := lookupFieldOnParsedClass(cls, fieldOrCall, cur.Package); matched {
					cur = next
					continue
				}
			}
		}
		if next, matched := lookupCrossFileFieldType(rc, cur, fieldOrCall); matched {
			cur = next
			continue
		}
		return resolver.TypeInfo{}, false
	}

	return cur, true
}

func splitReceiverChain(recv string) []string {
	s := strings.TrimSpace(recv)
	if s == "" {
		return nil
	}
	var parts []string
	paren, bracket, angle := 0, 0, 0
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			paren++
		case ')':
			if paren > 0 {
				paren--
			}
		case '[':
			bracket++
		case ']':
			if bracket > 0 {
				bracket--
			}
		case '<':
			angle++
		case '>':
			if angle > 0 {
				angle--
			}
		case '.':
			if paren == 0 && bracket == 0 && angle == 0 {
				if seg := strings.TrimSpace(s[start:i]); seg != "" {
					parts = append(parts, seg)
				}
				start = i + 1
			}
		}
	}
	if tail := strings.TrimSpace(s[start:]); tail != "" {
		parts = append(parts, tail)
	}
	return parts
}

func stripCallSuffix(seg string) (string, bool) {
	s := strings.TrimSpace(strings.TrimRight(seg, "?!"))
	if !strings.HasSuffix(s, ")") {
		return s, false
	}
	depth := 0
	for i := len(s) - 1; i >= 0; i-- {
		switch s[i] {
		case ')':
			depth++
		case '(':
			depth--
			if depth == 0 {
				name := strings.TrimSpace(s[:i])
				if gIdx := strings.Index(name, "::"); gIdx >= 0 && strings.Contains(name, "<") {
					// Keep Turbofish base like parse::<Order> -> parse
					if lt := strings.IndexByte(name, '<'); lt >= 0 {
						name = strings.TrimSuffix(name[:lt], "::")
					}
				}
				return name, name != ""
			}
		}
	}
	return s, false
}

func resolveInitialCallSegmentType(
	rc *resolver.ResolutionContext,
	callerQName, callName string,
	types map[string]resolver.TypeInfo,
	localClassesByQName map[string]parser.ParsedClass,
) (resolver.TypeInfo, bool) {
	if callName == "" {
		return resolver.TypeInfo{}, false
	}
	if info, ok := resolver.LookupFlat(types, callerQName, callName); ok && info.CallableQName == "" {
		return info, true
	}
	for _, cls := range localClassesByQName {
		if cls.Name == callName {
			return resolver.TypeInfo{Name: cls.Name, QName: cls.QName, Package: PackageScopePrefix(cls.QName)}, true
		}
	}
	if rc == nil {
		return resolver.TypeInfo{}, false
	}
	var retType string
	var srcPkg string
	lookupSym := callName
	assocHint := ""
	if idx := strings.LastIndex(callName, "::"); idx >= 0 {
		assocHint = callName[:idx]
		lookupSym = callName[idx+2:]
		if sep := strings.LastIndex(assocHint, "::"); sep >= 0 {
			assocHint = assocHint[sep+2:]
		}
	}
	for _, n := range rc.LookupByName(lookupSym) {
		if assocHint == "" && (n.Kind == graph.KindClass || n.Kind == graph.KindStruct) {
			return resolver.TypeInfo{Name: n.Name, QName: n.QName, Package: PackageScopePrefix(n.QName)}, true
		}
		if n.Kind == graph.KindFunction {
			if assocHint != "" && !strings.HasSuffix(n.QName, "::"+callName) && resolver.StripTypeDecorations(n.Receiver) != assocHint {
				continue
			}
			candRet := n.ReturnType
			if candRet == "" {
				candRet = InferUnannotatedReturnType(rc, n, 0)
			}
			if candRet == "" {
				continue
			}
			if retType == "" {
				retType = candRet
				srcPkg = PackageScopePrefix(n.QName)
			} else if retType != candRet {
				return resolver.TypeInfo{}, false
			}
		}
	}
	base := extractPrimaryInnerType(retType)
	if base == "" {
		return resolver.TypeInfo{}, false
	}
	return resolver.TypeInfo{Name: base, Package: srcPkg}, true
}

func lookupChainedMethodReturnType(rc *resolver.ResolutionContext, cur resolver.TypeInfo, methodName string) (resolver.TypeInfo, bool) {
	if methodName == "" || rc == nil {
		return resolver.TypeInfo{}, false
	}
	recvBase := resolver.StripTypeDecorations(cur.Name)
	var retType string
	var pkgScope string
	if cur.QName != "" && rc.View != nil {
		for _, n := range rc.View.GetByQName(cur.QName + "::" + methodName) {
			if n.Kind == graph.KindFunction {
				candRet := n.ReturnType
				if candRet == "" {
					candRet = InferUnannotatedReturnType(rc, n, 0)
				}
				if candRet != "" {
					retType = candRet
					pkgScope = PackageScopePrefix(n.QName)
					break
				}
			}
		}
	}
	if retType == "" && recvBase != "" {
		// Prefer methods in cur.Package before cross-package fallback to prevent homonym collisions.
		var crossPkgRet, crossPkgScope string
		var crossAmbiguous bool
		for _, n := range rc.LookupByName(methodName) {
			if n.Kind != graph.KindFunction || resolver.StripTypeDecorations(n.Receiver) != recvBase {
				continue
			}
			candRet := n.ReturnType
			if candRet == "" {
				candRet = InferUnannotatedReturnType(rc, n, 0)
			}
			if candRet == "" {
				continue
			}
			nPkg := PackageScopePrefix(n.QName)
			if cur.Package != "" && nPkg == cur.Package {
				if retType == "" {
					retType = candRet
					pkgScope = nPkg
				} else if retType != candRet {
					retType = ""
					break
				}
			} else if !crossAmbiguous {
				if crossPkgRet == "" {
					crossPkgRet = candRet
					crossPkgScope = nPkg
				} else if crossPkgRet != candRet {
					crossAmbiguous = true
				}
			}
		}
		if retType == "" && !crossAmbiguous && crossPkgRet != "" {
			retType = crossPkgRet
			pkgScope = crossPkgScope
		}
	}
	base := extractPrimaryInnerType(retType)
	if base == "" {
		return resolver.TypeInfo{}, false
	}
	outPkg := pkgScope
	if outPkg == "" {
		outPkg = cur.Package
	}
	qname := ""
	if rc.View != nil && outPkg != "" {
		for _, n := range rc.View.GetByQName(outPkg + "::" + base) {
			if n.Kind == graph.KindClass || n.Kind == graph.KindStruct {
				qname = n.QName
				break
			}
		}
	}
	return resolver.TypeInfo{Name: base, QName: qname, Package: outPkg}, true
}

func unwrapCommonWrapperType(s string) string {
	s = strings.TrimSpace(s)
	if strings.EqualFold(s, "Result") || strings.EqualFold(s, "Option") || strings.EqualFold(s, "Optional") {
		return ""
	}
	return s
}

func extractPrimaryInnerType(retType string) string {
	trimmed := strings.TrimSpace(retType)
	for _, prefix := range []string{"Result<", "Option<", "Optional[", "Box<", "Arc<", "Rc<"} {
		if strings.HasPrefix(trimmed, prefix) {
			openCh := prefix[len(prefix)-1]
			closeCh := byte('>')
			if openCh == '[' {
				closeCh = ']'
			}
			if end := strings.LastIndexByte(trimmed, closeCh); end > len(prefix) {
				inner := trimmed[len(prefix):end]
				if prefix == "Result<" {
					if comma := strings.IndexByte(inner, ','); comma > 0 {
						inner = inner[:comma]
					}
				}
				return resolver.StripTypeDecorations(inner)
			}
		}
	}
	return unwrapCommonWrapperType(resolver.StripTypeDecorations(trimmed))
}

// ResolveCallableAlias checks whether calleeName inside callerQName is bound in types
// to a callable function/symbol (e.g., `fn = helper; fn()`).
func ResolveCallableAlias(
	rc *resolver.ResolutionContext,
	callerQName, calleeName string,
	types map[string]resolver.TypeInfo,
) (graph.Node, bool) {
	if calleeName == "" {
		return graph.Node{}, false
	}
	info, ok := resolver.LookupFlat(types, callerQName, calleeName)
	if !ok || info.CallableQName == "" {
		return graph.Node{}, false
	}
	if rc != nil && rc.View != nil {
		if n, unique, _ := FilterUniqueFunctionMatches(rc.View.GetByQName(info.CallableQName), false, nil); unique {
			return n, true
		}
	}
	return graph.Node{}, false
}

// InferUnannotatedReturnType infers a unanimous return type from an unannotated function's
// extracted ReturnExprs when all return sites resolve to a single class/struct type.
func InferUnannotatedReturnType(rc *resolver.ResolutionContext, fnNode graph.Node, depth int) string {
	if rc == nil || depth > 2 || fnNode.File == "" || fnNode.QName == "" {
		return ""
	}
	pf := rc.LookupFile(fnNode.File)
	if pf == nil {
		return ""
	}
	var targetFn *parser.ParsedFunction
	for i := range pf.Functions {
		if pf.Functions[i].QName == fnNode.QName {
			targetFn = &pf.Functions[i]
			break
		}
	}
	if targetFn == nil {
		return ""
	}
	if targetFn.ReturnType != "" {
		return targetFn.ReturnType
	}
	if len(targetFn.ReturnExprs) == 0 {
		return ""
	}

	var unanimous string
	for _, re := range targetFn.ReturnExprs {
		cand := resolveParsedReturnExpr(rc, pf, *targetFn, re, depth)
		if cand == "" {
			return ""
		}
		if unanimous == "" {
			unanimous = cand
		} else if unanimous != cand {
			return ""
		}
	}
	return unanimous
}

func resolveParsedReturnExpr(rc *resolver.ResolutionContext, pf *parser.ParsedFile, fn parser.ParsedFunction, re parser.ParsedLocalVar, depth int) string {
	if re.ExplicitType != "" {
		return resolver.StripTypeDecorations(re.ExplicitType)
	}
	if re.InitAlias != "" {
		if re.InitAlias == "self" || re.InitAlias == "this" {
			return resolver.StripTypeDecorations(fn.ReceiverType)
		}
		for _, p := range fn.Params {
			if p.Name == re.InitAlias {
				if p.Type != "" {
					return resolver.StripTypeDecorations(p.Type)
				}
				if fixType := inferPytestFixtureReturnTypeByName(rc, pf.Path, fn.QName, p.Name, depth+1); fixType != "" {
					return fixType
				}
			}
		}
		for _, lv := range pf.LocalVars {
			if (lv.ScopeQName == fn.QName || lv.ScopeQName == "") && lv.Name == re.InitAlias {
				if lv.ExplicitType != "" {
					return resolver.StripTypeDecorations(lv.ExplicitType)
				}
				if lv.InitCallee != "" || lv.IsConstructor {
					return resolveParsedReturnExpr(rc, pf, fn, lv, depth+1)
				}
			}
		}
		return ""
	}
	if re.InitCallee == "" {
		return ""
	}
	if re.IsConstructor {
		if re.InitCallee == "new" && re.InitReceiver != "" {
			return resolver.StripTypeDecorations(re.InitReceiver)
		}
		return resolver.StripTypeDecorations(re.InitCallee)
	}
	// Check local/package classes matching constructor name.
	for _, cls := range pf.Classes {
		if cls.Name == re.InitCallee {
			return cls.Name
		}
	}
	if re.InitReceiver == "" {
		if rc.View != nil && pf.Package != "" {
			for _, n := range rc.View.GetByQName(pf.Package + "::" + re.InitCallee) {
				if n.Kind == graph.KindClass || n.Kind == graph.KindStruct {
					return n.Name
				}
				if n.Kind == graph.KindFunction {
					if n.ReturnType != "" {
						return resolver.StripTypeDecorations(n.ReturnType)
					}
					if nested := InferUnannotatedReturnType(rc, n, depth+1); nested != "" {
						return nested
					}
				}
			}
		}
		// Check single imported symbol in pf matching re.InitCallee.
		for _, imp := range pf.Imports {
			for _, orig := range imp.Names {
				bound := orig
				if imp.Alias != "" && len(imp.Names) == 1 {
					bound = imp.Alias
				}
				if bound != re.InitCallee {
					continue
				}
				if nodes := rc.LookupByName(orig); len(nodes) > 0 {
					var cand string
					for _, n := range nodes {
						if n.Kind == graph.KindClass || n.Kind == graph.KindStruct {
							if cand == "" {
								cand = n.Name
							} else if cand != n.Name {
								cand = ""
								break
							}
						} else if n.Kind == graph.KindFunction {
							ret := n.ReturnType
							if ret == "" {
								ret = InferUnannotatedReturnType(rc, n, depth+1)
							}
							if ret != "" {
								if cand == "" {
									cand = resolver.StripTypeDecorations(ret)
								} else if cand != resolver.StripTypeDecorations(ret) {
									cand = ""
									break
								}
							}
						}
					}
					if cand != "" {
						return cand
					}
				}
			}
		}
		return ""
	}

	// Method call on receiver (`app.test_client()`, `self.factory()`).
	recvType := ""
	if re.InitReceiver == "self" || re.InitReceiver == "this" {
		recvType = resolver.StripTypeDecorations(fn.ReceiverType)
	} else {
		for _, p := range fn.Params {
			if p.Name == re.InitReceiver && p.Type != "" {
				recvType = resolver.StripTypeDecorations(p.Type)
				break
			}
		}
		if recvType == "" {
			for _, p := range fn.Params {
				if p.Name == re.InitReceiver {
					if fixType := inferPytestFixtureReturnTypeByName(rc, pf.Path, fn.QName, p.Name, depth); fixType != "" {
						recvType = fixType
						break
					}
				}
			}
		}
		if recvType == "" {
			for _, lv := range pf.LocalVars {
				if (lv.ScopeQName == fn.QName || lv.ScopeQName == "") && lv.Name == re.InitReceiver {
					recvType = resolveParsedReturnExpr(rc, pf, fn, lv, depth+1)
					break
				}
			}
		}
	}
	if recvType != "" {
		for _, n := range rc.LookupByName(re.InitCallee) {
			if n.Kind == graph.KindFunction && resolver.StripTypeDecorations(n.Receiver) == recvType {
				if n.ReturnType != "" {
					return resolver.StripTypeDecorations(n.ReturnType)
				}
				if nested := InferUnannotatedReturnType(rc, n, depth+1); nested != "" {
					return nested
				}
			}
		}
	}
	return ""
}

// FindPytestFixtureNode resolves a pytest fixture by name following pytest scoping:
// enclosing class first, then same file module-level, then nearest ancestor conftest.py,
// then unique repo-wide fallback. Excludes callerQName so fixture overrides (`def app(self, app):`)
// delegate cleanly to the outer fixture instead of self-recursing.
func FindPytestFixtureNode(rc *resolver.ResolutionContext, callerFilePath, callerQName, fixtureName string) (graph.Node, bool) {
	if rc == nil || fixtureName == "" {
		return graph.Node{}, false
	}

	callerClass := ""
	if lastSep := strings.LastIndex(callerQName, "::"); lastSep > 0 {
		parent := callerQName[:lastSep]
		if rc.View != nil {
			for _, n := range rc.View.GetByQName(parent) {
				if n.Kind == graph.KindClass {
					callerClass = parent
					break
				}
			}
		}
	}

	var candidates []graph.Node
	seen := make(map[graph.UID]struct{})
	addIfFixtureMatch := func(n graph.Node) {
		if n.Kind != graph.KindFunction || n.UID.IsZero() {
			return
		}
		if callerQName != "" && n.QName == callerQName {
			return
		}
		// Class-scoped fixture methods (`class TestX: @pytest.fixture def app(self):`) only apply inside that class.
		if n.Receiver != "" {
			clsQName := ""
			if lastSep := strings.LastIndex(n.QName, "::"); lastSep > 0 {
				clsQName = n.QName[:lastSep]
			}
			if callerClass == "" || clsQName != callerClass {
				return
			}
		}
		if _, dup := seen[n.UID]; dup {
			return
		}
		if matchesPytestFixture(n.Name, n.Decorators, fixtureName) {
			seen[n.UID] = struct{}{}
			candidates = append(candidates, n)
		}
	}

	// Fast lookup by symbol name across repo.
	for _, n := range rc.LookupByName(fixtureName) {
		addIfFixtureMatch(n)
	}

	// Scan caller file and ancestor conftest.py files so renamed fixtures like
	// `@pytest.fixture(name="async_app") def _async_app()` are discovered accurately.
	ancestorConftests := pytestAncestorConftestPaths(callerFilePath)
	scanFileFixtures := func(fpath string) {
		pf := rc.LookupFile(fpath)
		if pf == nil {
			return
		}
		for _, fn := range pf.Functions {
			if matchesPytestFixture(fn.Name, fn.Decorators, fixtureName) {
				addIfFixtureMatch(nodeForParsedFunc(rc, pf.Path, pf.Language, fn))
			}
		}
	}
	if callerFilePath != "" {
		scanFileFixtures(callerFilePath)
	}
	for _, cf := range ancestorConftests {
		scanFileFixtures(cf)
	}

	if len(candidates) == 0 {
		return graph.Node{}, false
	}
	if len(candidates) == 1 {
		return candidates[0], true
	}

	// Prefer fixture defined in the caller's own file (class-scoped method over module-level).
	if callerFilePath != "" {
		callerSlash := filepathToSlash(callerFilePath)
		if callerClass != "" {
			for _, c := range candidates {
				if filepathToSlash(c.File) == callerSlash && c.Receiver != "" {
					return c, true
				}
			}
		}
		for _, c := range candidates {
			if filepathToSlash(c.File) == callerSlash {
				return c, true
			}
		}
		// Walk nearest ancestor conftest.py directory in order.
		for _, cf := range ancestorConftests {
			for _, c := range candidates {
				if filepathToSlash(c.File) == cf {
					return c, true
				}
			}
		}
	}
	return graph.Node{}, false
}

func matchesPytestFixture(fnName string, decorators []string, fixtureName string) bool {
	hasFixtureDec := false
	aliasMatched := false
	for _, d := range decorators {
		if !strings.Contains(strings.ToLower(d), "fixture") {
			continue
		}
		hasFixtureDec = true
		if alias := extractPytestFixtureAlias(d); alias == fixtureName {
			aliasMatched = true
			break
		}
	}
	if !hasFixtureDec {
		return false
	}
	return aliasMatched || fnName == fixtureName
}

func extractPytestFixtureAlias(dec string) string {
	idx := strings.Index(dec, "name=")
	if idx < 0 {
		// Also check `name = "..."` with spaces around `=`.
		trimmed := strings.ReplaceAll(dec, " ", "")
		idx = strings.Index(trimmed, "name=")
		if idx < 0 {
			return ""
		}
		dec = trimmed
	}
	rest := strings.TrimSpace(dec[idx+len("name="):])
	if len(rest) < 2 {
		return ""
	}
	quote := rest[0]
	if quote != '"' && quote != '\'' {
		return ""
	}
	if end := strings.IndexByte(rest[1:], quote); end >= 0 {
		return rest[1 : 1+end]
	}
	return ""
}

func pytestAncestorConftestPaths(callerFilePath string) []string {
	if callerFilePath == "" {
		return nil
	}
	slash := filepathToSlash(callerFilePath)
	dir := path.Dir(slash)
	var out []string
	for {
		if dir == "." || dir == "" {
			out = append(out, "conftest.py")
			break
		}
		out = append(out, dir+"/conftest.py")
		next := path.Dir(dir)
		if next == dir {
			break
		}
		dir = next
	}
	return out
}

func filepathToSlash(p string) string {
	return strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(p), "\\", "/"), "./")
}

func inferPytestFixtureReturnTypeByName(rc *resolver.ResolutionContext, callerFilePath, callerQName, name string, depth int) string {
	if rc == nil || name == "" || depth > 2 {
		return ""
	}
	match, ok := FindPytestFixtureNode(rc, callerFilePath, callerQName, name)
	if !ok {
		return ""
	}
	if match.ReturnType != "" {
		return resolver.StripTypeDecorations(match.ReturnType)
	}
	return InferUnannotatedReturnType(rc, match, depth+1)
}

// IsArityCompatible checks whether call.ArgumentCount can plausibly match fn.Params
// on fallback resolution (suppressing clear arity mismatches in duck-typed languages).
func IsArityCompatible(fn graph.Node, argCount uint16, hasSelf bool) bool {
	if len(fn.Params) == 0 {
		return argCount == 0
	}
	params := fn.Params
	if hasSelf && len(params) > 0 {
		first := strings.TrimSpace(strings.TrimLeft(params[0].Name, "&*"))
		if first == "self" || first == "cls" || first == "mut self" || strings.HasPrefix(first, "mut ") {
			params = params[1:]
		}
	}
	maxArgs := 0
	for _, p := range params {
		nm := strings.TrimSpace(p.Name)
		tp := strings.TrimSpace(p.Type)
		if strings.HasPrefix(nm, "*") || strings.HasPrefix(nm, "...") || strings.HasPrefix(tp, "...") {
			return true // Variadic function accepts arbitrary extra args
		}
		maxArgs++
	}
	return int(argCount) <= maxArgs
}

// IsBuiltinOrExternalReceiver suppresses repo-wide method-name fallback when the
// receiver expression or inferred type clearly denotes a stdlib/builtin/mock container.
func IsBuiltinOrExternalReceiver(language, recv string) bool {
	base := strings.ToLower(strings.TrimSpace(resolver.StripTypeDecorations(recv)))
	if base == "" {
		return false
	}
	switch language {
	case "python":
		switch base {
		case "dict", "list", "set", "str", "bytes", "tuple", "frozenset", "int", "float", "bool",
			"object", "any", "kwargs", "mock", "magicmock", "asyncmock", "noncallablemock",
			"simplenamespace", "environ":
			return true
		}
		return strings.HasSuffix(base, "mock") || base == "self.kwargs" || base == "cls.kwargs"
	case "typescript", "javascript":
		switch base {
		case "array", "map", "set", "promise", "console", "math", "json", "date", "regexp", "error", "jest", "vi",
			"object", "string", "number", "boolean":
			return true
		}
	case "rust":
		switch base {
		case "vec", "string", "option", "result", "hashmap", "hashset", "btreemap", "btreeset",
			"box", "rc", "arc", "slice":
			return true
		}
	}
	return false
}

func lookupFieldOnParsedClass(cls parser.ParsedClass, fieldName, fallbackPkg string) (resolver.TypeInfo, bool) {
	for _, f := range cls.Fields {
		if f.Name == fieldName && f.Type != "" {
			return resolver.TypeInfo{Name: resolver.StripTypeDecorations(f.Type), Package: fallbackPkg}, true
		}
	}
	return resolver.TypeInfo{}, false
}

func lookupCrossFileFieldType(rc *resolver.ResolutionContext, cur resolver.TypeInfo, fieldName string) (resolver.TypeInfo, bool) {
	if rc == nil || rc.View == nil {
		return resolver.TypeInfo{}, false
	}
	var classQNames []string
	if cur.QName != "" {
		classQNames = append(classQNames, cur.QName)
	} else if cur.Package != "" && cur.Name != "" {
		classQNames = append(classQNames, cur.Package+"::"+resolver.StripTypeDecorations(cur.Name))
	}
	for _, cq := range classQNames {
		for _, n := range rc.View.GetByQName(cq) {
			if pf := rc.LookupFile(n.File); pf != nil {
				for _, pc := range pf.Classes {
					if pc.QName == n.QName {
						if info, ok := lookupFieldOnParsedClass(pc, fieldName, PackageScopePrefix(n.QName)); ok {
							return info, true
						}
					}
				}
			}
		}
	}
	return resolver.TypeInfo{}, false
}

// AddParsedFileToGraph materializes nodes from pf into g cleanly (useful for
// multi-file resolver tests and standalone resolution pipelines prior to Phase 21).
func AddParsedFileToGraph(g *graph.Graph, pf *parser.ParsedFile) error {
	if g == nil || pf == nil {
		return nil
	}
	var frag graph.FileFragment
	frag.File = pf.Path

	frag.Nodes = append(frag.Nodes, graph.Node{
		Kind:     graph.KindFile,
		Name:     pf.Path,
		QName:    pf.Path,
		File:     pf.Path,
		Language: pf.Language,
	})

	counts := make(map[string]uint16)
	nextOcc := func(kind graph.NodeKind, qname string) uint16 {
		key := kind.String() + "|" + qname
		occ := counts[key]
		counts[key] = occ + 1
		return occ
	}

	for _, cls := range pf.Classes {
		k := cls.EffectiveKind()
		occ := nextOcc(k, cls.QName)
		frag.Nodes = append(frag.Nodes, graph.Node{
			Kind:       k,
			Name:       cls.Name,
			QName:      cls.QName,
			Occurrence: occ,
			File:       pf.Path,
			StartLine:  cls.StartLine,
			EndLine:    cls.EndLine,
			Language:   pf.Language,
			Exported:   cls.Exported,
			Decorators: slices.Clone(cls.Decorators),
			Docstring:  cls.Docstring,
			Bases:      slices.Clone(cls.Bases),
		})
	}
	for _, fn := range pf.Functions {
		k := fn.EffectiveKind()
		occ := nextOcc(k, fn.QName)
		recv := fn.ReceiverType
		if recv == "" {
			recv = fn.Receiver
		}
		frag.Nodes = append(frag.Nodes, graph.Node{
			Kind:          k,
			Name:          fn.Name,
			QName:         fn.QName,
			Occurrence:    occ,
			SignatureHash: graph.ComputeSignatureHash(fn.Params, fn.ReturnType),
			File:          pf.Path,
			StartLine:     fn.StartLine,
			EndLine:       fn.EndLine,
			Language:      pf.Language,
			Receiver:      recv,
			Exported:      fn.Exported,
			Params:        slices.Clone(fn.Params),
			ReturnType:    fn.ReturnType,
			Decorators:    slices.Clone(fn.Decorators),
			Docstring:     fn.Docstring,
			Complexity:    fn.Complexity,
		})
	}
	for _, v := range pf.Variables {
		occ := nextOcc(graph.KindVariable, v.QName)
		frag.Nodes = append(frag.Nodes, graph.Node{
			Kind:       graph.KindVariable,
			Name:       v.Name,
			QName:      v.QName,
			Occurrence: occ,
			File:       pf.Path,
			StartLine:  v.StartLine,
			EndLine:    v.EndLine,
			Language:   pf.Language,
			Type:       v.Type,
			Exported:   v.Exported,
			Docstring:  v.Docstring,
		})
	}
	for _, ta := range pf.TypeAliases {
		occ := nextOcc(graph.KindTypeAlias, ta.QName)
		frag.Nodes = append(frag.Nodes, graph.Node{
			Kind:       graph.KindTypeAlias,
			Name:       ta.Name,
			QName:      ta.QName,
			Occurrence: occ,
			File:       pf.Path,
			StartLine:  ta.StartLine,
			EndLine:    ta.EndLine,
			Language:   pf.Language,
			Type:       ta.UnderlyingType,
			Exported:   ta.Exported,
			Docstring:  ta.Docstring,
		})
	}

	return g.MergeFragments([]graph.FileFragment{frag})
}

// ResolveClassOrSymbolUID looks up the UID for qname in rc.View matching allowed kinds,
// falling back deterministically to GenerateNodeUID when View is unavailable or unindexed.
func ResolveClassOrSymbolUID(rc *resolver.ResolutionContext, fallbackKind graph.NodeKind, qname string) graph.UID {
	if rc != nil && rc.View != nil && qname != "" {
		for _, n := range rc.View.GetByQName(qname) {
			if n.Kind == fallbackKind || n.Kind == graph.KindClass || n.Kind == graph.KindStruct || n.Kind == graph.KindInterface {
				return n.UID
			}
		}
		if nodes := rc.View.GetByQName(qname); len(nodes) > 0 {
			return nodes[0].UID
		}
	}
	return graph.GenerateNodeUID(fallbackKind, qname, 0)
}

// MakeResolvedLink constructs a ResolvedLink targeting target with kind and tier metadata.
func MakeResolvedLink(
	srcUID graph.UID,
	srcQName string,
	target graph.Node,
	kind graph.EdgeKind,
	tier graph.ResolutionTier,
	line uint32,
	method string,
) resolver.ResolvedLink {
	return resolver.ResolvedLink{
		SourceUID:   srcUID,
		SourceQName: srcQName,
		TargetUID:   target.UID,
		TargetQName: target.QName,
		Kind:        kind,
		Tier:        tier,
		Line:        line,
		Method:      method,
	}
}

// NormalizeDecoratorTarget strips leading '@', trailing call argument lists '(...)',
// and generic parameters '<...>' from decorator/annotation text, returning "" for
// internal parser tag markers (such as "ts:", "js:", "rust:", "java:", "go:", "metaclass:").
func NormalizeDecoratorTarget(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	for _, prefix := range []string{"ts:", "js:", "rust:", "java:", "go:", "metaclass:"} {
		if strings.HasPrefix(s, prefix) {
			return ""
		}
	}
	s = strings.TrimSpace(strings.TrimPrefix(s, "@"))
	if idx := strings.IndexByte(s, '('); idx > 0 {
		s = strings.TrimSpace(s[:idx])
	}
	if idx := strings.IndexByte(s, '<'); idx > 0 {
		s = strings.TrimSpace(s[:idx])
	}
	return s
}

// ResolveTransitiveChain walks multi-level inheritance or implementation chains
// from startQName using nextTargets (with cycle prevention) and returns all
// reachable ancestor nodes in breadth-first discovery order.
func ResolveTransitiveChain(rc *resolver.ResolutionContext, startQName string) []graph.Node {
	if rc == nil || rc.View == nil || startQName == "" {
		return nil
	}
	visited := map[string]struct{}{startQName: {}}
	queue := []string{startQName}
	var chain []graph.Node

	for len(queue) > 0 {
		curQName := queue[0]
		queue = queue[1:]

		for _, srcNode := range rc.View.GetByQName(curQName) {
			for _, edge := range rc.View.GetOutgoingEdges(srcNode.UID, graph.EdgeInherits, graph.EdgeImplements) {
				target, ok := rc.View.GetNode(edge.Target)
				if !ok || target.QName == "" {
					continue
				}
				if _, seen := visited[target.QName]; seen {
					continue
				}
				visited[target.QName] = struct{}{}
				chain = append(chain, target)
				queue = append(queue, target.QName)
			}
		}
	}
	return chain
}

// DedupeResolvedLinks deduplicates links by (SourceUID, TargetUID, Kind) and sorts
// them deterministically by (Line, Kind, SourceQName, TargetQName).
func DedupeResolvedLinks(links []resolver.ResolvedLink) []resolver.ResolvedLink {
	if len(links) == 0 {
		return nil
	}
	type key struct {
		src  graph.UID
		tgt  graph.UID
		kind graph.EdgeKind
	}
	seen := make(map[key]struct{}, len(links))
	out := make([]resolver.ResolvedLink, 0, len(links))
	for _, l := range links {
		if err := l.Validate(); err != nil {
			continue
		}
		k := key{src: l.SourceUID, tgt: l.TargetUID, kind: l.Kind}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, l)
	}
	slices.SortFunc(out, func(a, b resolver.ResolvedLink) int {
		if c := cmp.Compare(a.Line, b.Line); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		if c := cmp.Compare(a.SourceQName, b.SourceQName); c != 0 {
			return c
		}
		return cmp.Compare(a.TargetQName, b.TargetQName)
	})
	return out
}
