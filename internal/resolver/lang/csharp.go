package lang

import (
	"context"
	"slices"
	"strings"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	"github.com/roshankumar0036singh/gographctx/internal/resolver"
)

// CSharpResolver resolves calls against declarations in the workspace.
// An injected interface remains the target: a runtime container may choose
// a different implementation for each request.
type CSharpResolver struct{}

func NewCSharpResolver() *CSharpResolver { return &CSharpResolver{} }
func (*CSharpResolver) Language() string { return "csharp" }

type csMethodInfo struct {
	file string
	fn   parser.ParsedFunction
}

type csClassInfo struct {
	file string
	cls  parser.ParsedClass
}

type csIndex struct {
	bases      map[string][]string
	namespaces map[string]bool
	types      map[string]string
	classes    map[string]bool
	classMeta  map[string][]csClassInfo
	fields     map[string]string
	methods    map[string][]csMethodInfo
	extensions map[string][]parser.ParsedFunction
}

func csSymbols(rc *resolver.ResolutionContext) *csIndex {
	return rc.GetOrComputeCache("csharp.symbols", func() any {
		idx := &csIndex{
			bases:      map[string][]string{},
			namespaces: map[string]bool{},
			types:      map[string]string{},
			classes:    map[string]bool{},
			classMeta:  map[string][]csClassInfo{},
			fields:     map[string]string{},
			methods:    map[string][]csMethodInfo{},
			extensions: map[string][]parser.ParsedFunction{},
		}
		for _, f := range rc.Files {
			if f.Language != "csharp" {
				continue
			}
			idx.namespaces[f.Package] = true
			for _, c := range f.Classes {
				// Do not expose nested classes under a top level short name.
				key := strings.ReplaceAll(c.QName, "::", ".")
				idx.types[key] = c.QName
				idx.classes[c.QName] = true
				idx.classMeta[c.QName] = append(idx.classMeta[c.QName], csClassInfo{file: f.Path, cls: c})
				for _, fld := range c.Fields {
					if fld.Name != "" && fld.Type != "" {
						idx.fields[c.QName+"::"+fld.Name] = fld.Type
					}
				}
			}
			for _, fn := range f.Functions {
				idx.methods[fn.QName] = append(idx.methods[fn.QName], csMethodInfo{file: f.Path, fn: fn})
				if len(fn.Params) > 0 && strings.HasPrefix(fn.Params[0].Type, "this ") {
					key := csName(f.Package, fn.Name)
					idx.extensions[key] = append(idx.extensions[key], fn)
				}
			}
		}
		for _, f := range rc.Files {
			if f.Language != "csharp" {
				continue
			}
			for _, c := range f.Classes {
				for _, base := range c.Bases {
					q := idx.csType(f, base)
					if q != "" {
						idx.bases[c.QName] = append(idx.bases[c.QName], q)
					}
				}
			}
		}
		return idx
	}).(*csIndex)
}

func csName(ns, name string) string {
	if ns == "" {
		return name
	}
	return ns + "." + name
}

// stripCSTypeArgs removes balanced <...> generic argument clauses from each
// dot-separated type segment while preserving leading/trailing structure.
func stripCSTypeArgs(name string) string {
	name = strings.TrimSuffix(strings.TrimSpace(name), "?")
	if !strings.ContainsRune(name, '<') {
		return name
	}
	var b strings.Builder
	b.Grow(len(name))
	depth := 0
	for i := 0; i < len(name); i++ {
		ch := name[i]
		switch ch {
		case '<':
			depth++
		case '>':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 {
				b.WriteByte(ch)
			}
		}
	}
	return strings.TrimSpace(b.String())
}

func (idx *csIndex) enclosingClass(callerQName string) string {
	cur := callerQName
	for cur != "" {
		if idx.classes[cur] {
			return cur
		}
		last := strings.LastIndex(cur, "::")
		if last < 0 {
			break
		}
		cur = cur[:last]
	}
	// Fallback when class was declared without explicit Class entry in partial cache
	if last := strings.LastIndex(callerQName, "::"); last >= 0 {
		return callerQName[:last]
	}
	return ""
}

func (idx *csIndex) csTypeInScope(f *parser.ParsedFile, callerQName, name string) string {
	clean := stripCSTypeArgs(name)
	if clean == "" {
		return ""
	}
	// Search enclosing type chain first so nested classes/structs (e.g. MetaObject, On, Off) resolve cleanly.
	cur := idx.enclosingClass(callerQName)
	for cur != "" {
		dotPrefix := strings.ReplaceAll(cur, "::", ".")
		if q := idx.types[dotPrefix+"."+clean]; q != "" {
			return q
		}
		last := strings.LastIndex(cur, "::")
		if last < 0 {
			break
		}
		cur = cur[:last]
	}
	return idx.csType(f, clean)
}

func (idx *csIndex) fieldType(classQName, name string) string {
	if classQName == "" || name == "" {
		return ""
	}
	if typ := idx.fields[classQName+"::"+name]; typ != "" {
		return typ
	}
	seen := map[string]bool{classQName: true}
	level := idx.bases[classQName]
	for len(level) > 0 {
		var next []string
		for _, q := range level {
			if seen[q] {
				continue
			}
			seen[q] = true
			if typ := idx.fields[q+"::"+name]; typ != "" {
				return typ
			}
			next = append(next, idx.bases[q]...)
		}
		level = next
	}
	return ""
}

func (idx *csIndex) methodReturnType(classQName, methodName string) string {
	if classQName == "" || methodName == "" {
		return ""
	}
	check := func(q string) string {
		for _, m := range idx.methods[q+"::"+methodName] {
			if m.fn.ReturnType != "" {
				if m.fn.ReturnType == "TSelf" {
					return strings.ReplaceAll(q, "::", ".")
				}
				return m.fn.ReturnType
			}
		}
		return ""
	}
	if rt := check(classQName); rt != "" {
		return rt
	}
	seen := map[string]bool{classQName: true}
	level := idx.bases[classQName]
	for len(level) > 0 {
		var next []string
		for _, q := range level {
			if seen[q] {
				continue
			}
			seen[q] = true
			if rt := check(q); rt != "" {
				return rt
			}
			next = append(next, idx.bases[q]...)
		}
		level = next
	}
	return ""
}

func (*CSharpResolver) ResolveImports(ctx context.Context, f *parser.ParsedFile, rc *resolver.ResolutionContext) ([]resolver.ResolvedImport, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if f == nil {
		return nil, nil
	}
	if rc == nil {
		rc = &resolver.ResolutionContext{}
	}
	idx := csSymbols(rc)
	var out []resolver.ResolvedImport
	for _, imp := range f.Imports {
		ri := resolver.ResolvedImport{SourceFile: f.Path, ImportPath: imp.Path, Alias: imp.Alias, Line: imp.Line}
		if idx.namespaces[imp.Path] {
			ri.TargetPackage = imp.Path
		} else if idx.types[imp.Path] != "" {
			if i := strings.LastIndexByte(imp.Path, '.'); i >= 0 {
				ri.TargetPackage = imp.Path[:i]
			}
		} else {
			ri.IsExternal = true
		}
		out = append(out, ri)
	}
	return out, nil
}

func (*CSharpResolver) InferTypes(ctx context.Context, f *parser.ParsedFile, rc *resolver.ResolutionContext) (map[string]resolver.TypeInfo, error) {
	if f == nil {
		return nil, nil
	}
	if rc == nil {
		rc = &resolver.ResolutionContext{}
	}
	idx := csSymbols(rc)
	tm, err := resolver.InferTypes(ctx, f, rc)
	if err != nil {
		return nil, err
	}
	for _, c := range f.Classes {
		for _, field := range c.Fields {
			info := resolver.TypeInfo{Name: field.Type, Origin: resolver.OriginField, Confidence: 1}
			tm.Set(c.QName, field.Name, info)
			tm.Set(c.QName, "this."+field.Name, info)
		}
	}
	for _, fn := range f.Functions {
		for _, p := range fn.Params {
			tm.Set(fn.QName, p.Name, resolver.TypeInfo{Name: strings.TrimPrefix(p.Type, "this "), Origin: resolver.OriginParameter, Confidence: 1})
		}
	}
	// Resolve `var x = obj.Method(...)` or `var x = Method(...)` via cross-file C# method/field return types.
	flat := tm.ToFlatMap()
	for _, lv := range f.LocalVars {
		if lv.Name == "" || lv.ExplicitType != "" {
			continue
		}
		if prev, has := resolver.LookupFlat(flat, lv.ScopeQName, lv.Name); has {
			// The generic pass may already type `var u = await M()` with M's
			// declared Task<T> return type. Unwrap that awaited result to T.
			if lv.DestructuredProp == "await" && lv.ExplicitType == "" {
				declared := prev.Name
				if lv.InitCallee != "" {
					recvClass := idx.enclosingClass(lv.ScopeQName)
					if lv.InitReceiver != "" && lv.InitReceiver != "this" {
						recvClass = csResolveExprClass(f, lv.ScopeQName, lv.InitReceiver, flat, idx)
					}
					if rt := idx.methodReturnType(recvClass, lv.InitCallee); rt != "" {
						declared = rt
					}
				}
				if rt := csAwaitedLocalType(f, lv, declared, flat, idx); rt != "" && rt != prev.Name {
					tm.Set(lv.ScopeQName, lv.Name, resolver.TypeInfo{Name: rt, Origin: resolver.OriginReturnType, Confidence: 0.90})
					flat = tm.ToFlatMap()
				}
			}
			continue
		}
		if strings.HasPrefix(lv.DestructuredProp, "lambda:") && lv.InitCallee != "" {
			if rt := csResolveLambdaParamType(f, idx, lv, flat); rt != "" {
				info := resolver.TypeInfo{Name: rt, Origin: resolver.OriginParameter, Confidence: 0.90}
				tm.Set(lv.ScopeQName, lv.Name, info)
				flat = tm.ToFlatMap()
			}
		} else if lv.InitCallee != "" {
			recvClass := ""
			if lv.InitReceiver == "" || lv.InitReceiver == "this" {
				recvClass = idx.enclosingClass(lv.ScopeQName)
			} else {
				recvClass = csResolveExprClass(f, lv.ScopeQName, lv.InitReceiver, flat, idx)
			}
			if recvClass == "" && lv.DestructuredProp == "await" && lv.InitCallee == "ConfigureAwait" {
				// The receiver is a Task<T> value, which is not an indexed class.
				if rt := csAwaitedLocalType(f, lv, "", flat, idx); rt != "" {
					tm.Set(lv.ScopeQName, lv.Name, resolver.TypeInfo{Name: rt, Origin: resolver.OriginReturnType, Confidence: 0.90})
					flat = tm.ToFlatMap()
				}
			}
			if recvClass != "" {
				if rt := idx.methodReturnType(recvClass, lv.InitCallee); rt != "" {
					if lv.DestructuredProp == "await" {
						rt = csAwaitedLocalType(f, lv, rt, flat, idx)
					}
					if rt == "" {
						continue
					}
					info := resolver.TypeInfo{Name: rt, Origin: resolver.OriginReturnType, Confidence: 0.90}
					tm.Set(lv.ScopeQName, lv.Name, info)
					flat = tm.ToFlatMap()
				}
			}
		} else if lv.InitAlias != "" {
			if t := csResolveExprRawType(f, lv.ScopeQName, lv.InitAlias, flat, idx); t != "" {
				info := resolver.TypeInfo{Name: t, Origin: resolver.OriginAssignment, Confidence: 0.90}
				tm.Set(lv.ScopeQName, lv.Name, info)
				flat = tm.ToFlatMap()
			}
		}
	}
	return tm.ToFlatMap(), nil
}

// csType gives declarations in the current namespace precedence over imports.
// Two imported namespaces exposing the same short name are ambiguous.
func (idx *csIndex) csType(f *parser.ParsedFile, name string) string {
	name = stripCSTypeArgs(name)
	if name == "" {
		return ""
	}
	first, rest, qualified := strings.Cut(name, ".")
	for _, u := range f.Imports {
		if u.Alias == first {
			if qualified {
				return idx.types[csName(u.Path, rest)]
			}
			return idx.types[u.Path]
		}
	}
	if q := idx.types[csName(f.Package, name)]; q != "" {
		return q
	}
	if qualified {
		return idx.types[name]
	}
	var result string
	for _, u := range f.Imports {
		if u.Alias != "" {
			continue
		}
		if q := idx.types[csName(u.Path, name)]; q != "" {
			if result != "" && result != q {
				return ""
			}
			result = q
		}
	}
	return result
}

func splitCSDottedExpr(expr string) []string {
	var parts []string
	paren, angle := 0, 0
	start := 0
	for i := 0; i < len(expr); i++ {
		switch expr[i] {
		case '(':
			paren++
		case ')':
			if paren > 0 {
				paren--
			}
		case '<':
			angle++
		case '>':
			if angle > 0 {
				angle--
			}
		case '.':
			if paren == 0 && angle == 0 {
				parts = append(parts, strings.TrimSpace(expr[start:i]))
				start = i + 1
			}
		}
	}
	parts = append(parts, strings.TrimSpace(expr[start:]))
	return parts
}

func extractCSElemType(seq string) string {
	seq = strings.TrimSuffix(strings.TrimSpace(seq), "?")
	if strings.HasSuffix(seq, "[]") {
		return strings.TrimSuffix(seq, "[]")
	}
	if outer, inner, found := strings.Cut(seq, "<"); found && strings.HasSuffix(inner, ">") {
		switch strings.TrimSpace(outer) {
		case "IEnumerable", "List", "IList", "IQueryable", "IReadOnlyList", "ICollection", "IReadOnlyCollection",
			"Span", "ReadOnlySpan", "Memory", "ReadOnlyMemory", "IAsyncEnumerable":
			return strings.TrimSuffix(inner, ">")
		}
	}
	return ""
}

func csDelegateParamTypesAt(typ string, pIdx int) string {
	outer, inner, ok := strings.Cut(strings.TrimSpace(typ), "<")
	if !ok {
		return ""
	}
	before, ok := strings.CutSuffix(strings.TrimSpace(inner), ">")
	if !ok {
		return ""
	}
	outer = stripCSTypeArgs(outer)
	if dot := strings.LastIndexByte(outer, '.'); dot >= 0 {
		outer = outer[dot+1:]
	}
	if outer != "Action" && outer != "Func" {
		return ""
	}
	var parts []string
	depth, start := 0, 0
	for i := 0; i < len(before); i++ {
		switch before[i] {
		case '<', '(', '[':
			depth++
		case '>', ')', ']':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				parts = append(parts, strings.TrimSpace(before[start:i]))
				start = i + 1
			}
		}
	}
	if p := strings.TrimSpace(before[start:]); p != "" {
		parts = append(parts, p)
	}
	if outer == "Func" && len(parts) > 0 {
		parts = parts[:len(parts)-1]
	}
	if pIdx >= 0 && pIdx < len(parts) {
		return parts[pIdx]
	}
	return ""
}

func csResolveLambdaParamType(f *parser.ParsedFile, idx *csIndex, lv parser.ParsedLocalVar, flat map[string]resolver.TypeInfo) string {
	// DestructuredProp is "lambda:<argIdx>:<paramIdx>"
	var argIdx, paramIdx int
	rest := strings.TrimPrefix(lv.DestructuredProp, "lambda:")
	aStr, pStr, ok := strings.Cut(rest, ":")
	if !ok {
		return ""
	}
	for i := 0; i < len(aStr); i++ {
		if aStr[i] < '0' || aStr[i] > '9' {
			return ""
		}
		argIdx = argIdx*10 + int(aStr[i]-'0')
	}
	for i := 0; i < len(pStr); i++ {
		if pStr[i] < '0' || pStr[i] > '9' {
			return ""
		}
		paramIdx = paramIdx*10 + int(pStr[i]-'0')
	}
	recvClass := idx.enclosingClass(lv.ScopeQName)
	if lv.InitReceiver != "" && lv.InitReceiver != "this" {
		recvClass = csResolveExprClass(f, lv.ScopeQName, lv.InitReceiver, flat, idx)
	}
	if recvClass == "" {
		return ""
	}
	for _, m := range idx.methods[recvClass+"::"+lv.InitCallee] {
		if argIdx < len(m.fn.Params) {
			if t := csDelegateParamTypesAt(m.fn.Params[argIdx].Type, paramIdx); t != "" {
				return t
			}
		}
	}
	return ""
}

func csUnwrapOuterParens(s string) string {
	s = strings.TrimSuffix(strings.TrimSpace(s), "!")
	for len(s) >= 2 && s[0] == '(' && s[len(s)-1] == ')' {
		depth := 0
		closesAtEnd := true
		for i := 0; i < len(s); i++ {
			switch s[i] {
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 && i < len(s)-1 {
					closesAtEnd = false
				}
			}
			if !closesAtEnd {
				break
			}
		}
		if !closesAtEnd {
			break
		}
		s = strings.TrimSuffix(strings.TrimSpace(s[1:len(s)-1]), "!")
	}
	return s
}

func csExtractCastType(s string) string {
	s = csUnwrapOuterParens(s)
	if len(s) < 3 || s[0] != '(' {
		return ""
	}
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				castType := strings.TrimSpace(s[1:i])
				after := strings.TrimSpace(s[i+1:])
				if castType != "" && after != "" && !strings.HasPrefix(after, ".") && !strings.HasPrefix(after, "(") {
					return castType
				}
				return ""
			}
		}
	}
	return ""
}

func csResolveExprRawType(f *parser.ParsedFile, callerQName, expr string, types map[string]resolver.TypeInfo, idx *csIndex) string {
	expr = strings.TrimSuffix(strings.TrimSpace(expr), "!")
	if expr == "" {
		return ""
	}
	expr = csUnwrapOuterParens(expr)
	if castType := csExtractCastType(expr); castType != "" {
		return castType
	}
	if inner, ok := csAwaitOperand(expr); ok {
		return idx.csUnwrapAwaitedType(f, callerQName, csResolveExprRawType(f, callerQName, inner, types, idx))
	}
	enclosing := idx.enclosingClass(callerQName)
	if expr == "this" {
		return strings.ReplaceAll(enclosing, "::", ".")
	}
	if expr == "base" {
		if bases := idx.bases[enclosing]; len(bases) > 0 {
			return strings.ReplaceAll(bases[0], "::", ".")
		}
		return ""
	}
	if t, ok := resolver.LookupFlat(types, callerQName, expr); ok {
		return t.Name
	}
	if strings.HasPrefix(expr, "default(") && strings.HasSuffix(expr, ")") {
		inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(expr, "default("), ")"))
		if inner != "" {
			return inner
		}
	}
	if !strings.ContainsRune(expr, '.') && !strings.ContainsRune(expr, '(') {
		if ft := idx.fieldType(enclosing, expr); ft != "" {
			return ft
		}
		return expr
	}

	parts := splitCSDottedExpr(expr)
	if len(parts) == 0 {
		return ""
	}

	// Evaluate the head segment.
	var curRaw string
	var curClass string
	head := csUnwrapOuterParens(parts[0])
	if inner, ok := csAwaitOperand(head); ok {
		curRaw = idx.csUnwrapAwaitedType(f, callerQName, csResolveExprRawType(f, callerQName, inner, types, idx))
		if curRaw == "" {
			return ""
		}
		curClass = idx.csTypeInScope(f, callerQName, curRaw)
		for _, step := range parts[1:] {
			curRaw, curClass = idx.csStep(f, callerQName, curClass, step)
			if curRaw == "" {
				return ""
			}
		}
		return curRaw
	}
	switch {
	case head == "this":
		curClass = enclosing
		curRaw = strings.ReplaceAll(enclosing, "::", ".")
	case head == "base":
		if bases := idx.bases[enclosing]; len(bases) > 0 {
			curClass = bases[0]
			curRaw = strings.ReplaceAll(curClass, "::", ".")
		}
	case csExtractCastType(head) != "":
		curRaw = csExtractCastType(head)
		curClass = idx.csTypeInScope(f, callerQName, curRaw)
	case strings.HasPrefix(head, "new "):
		newType := strings.TrimSpace(strings.TrimPrefix(head, "new "))
		if idxCut := strings.IndexAny(newType, "({["); idxCut >= 0 {
			newType = strings.TrimSpace(newType[:idxCut])
		}
		curRaw = newType
		curClass = idx.csTypeInScope(f, callerQName, curRaw)
	case strings.HasPrefix(head, "default(") && strings.HasSuffix(head, ")"):
		if t, ok := resolver.LookupFlat(types, callerQName, head); ok {
			curRaw = t.Name
			curClass = idx.csTypeInScope(f, callerQName, curRaw)
		} else {
			curRaw = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(head, "default("), ")"))
			curClass = idx.csTypeInScope(f, callerQName, curRaw)
		}
	case strings.HasSuffix(head, ")"):
		mName, _, ok := strings.Cut(head, "(")
		if !ok {
			return ""
		}
		mName = stripCSTypeArgs(mName)
		curRaw = idx.methodReturnType(enclosing, mName)
		curClass = idx.csTypeInScope(f, callerQName, curRaw)
	default:
		if t, ok := resolver.LookupFlat(types, callerQName, head); ok {
			curRaw = t.Name
			curClass = idx.csTypeInScope(f, callerQName, curRaw)
		} else if ft := idx.fieldType(enclosing, head); ft != "" {
			curRaw = ft
			curClass = idx.csTypeInScope(f, callerQName, curRaw)
		} else if qt := idx.csTypeInScope(f, callerQName, head); qt != "" {
			curClass = qt
			curRaw = strings.ReplaceAll(qt, "::", ".")
		} else if len(parts) >= 2 && !strings.ContainsRune(expr, '(') {
			// Namespace-qualified static type, e.g. CsvHelper.CsvReaderOptions
			if qt := idx.csTypeInScope(f, callerQName, expr); qt != "" {
				return strings.ReplaceAll(qt, "::", ".")
			}
			return ""
		} else {
			return ""
		}
	}

	for _, step := range parts[1:] {
		step = strings.TrimSuffix(strings.TrimSpace(step), "!")
		if step == "" {
			return ""
		}
		if strings.HasSuffix(step, ")") {
			mName, _, ok := strings.Cut(step, "(")
			if !ok {
				return ""
			}
			mName = stripCSTypeArgs(mName)
			switch mName {
			case "Where", "OrderBy", "OrderByDescending", "Skip", "Take", "Distinct":
				if extractCSElemType(curRaw) != "" {
					continue
				}
			case "First", "FirstOrDefault", "Single", "SingleOrDefault", "Last", "LastOrDefault":
				if elem := extractCSElemType(curRaw); elem != "" {
					curRaw = elem
					curClass = idx.csTypeInScope(f, callerQName, elem)
					continue
				}
			}
			if curClass == "" {
				return ""
			}
			curRaw = idx.methodReturnType(curClass, mName)
			if curRaw == "" {
				return ""
			}
			curClass = idx.csTypeInScope(f, callerQName, curRaw)
			continue
		}
		if curClass == "" {
			// Allow nested type lookup under namespace.outer.Inner
			if qt := idx.csTypeInScope(f, callerQName, curRaw+"."+step); qt != "" {
				curClass = qt
				curRaw = strings.ReplaceAll(qt, "::", ".")
				continue
			}
			return ""
		}
		if nested := idx.types[strings.ReplaceAll(curClass, "::", ".")+"."+stripCSTypeArgs(step)]; nested != "" {
			curClass = nested
			curRaw = strings.ReplaceAll(nested, "::", ".")
			continue
		}
		ft := idx.fieldType(curClass, step)
		if ft == "" {
			ft = idx.methodReturnType(curClass, "get_"+step)
		}
		if ft == "" {
			return ""
		}
		curRaw = ft
		curClass = idx.csTypeInScope(f, callerQName, curRaw)
	}
	return curRaw
}

// csAwaitOperand reports whether expr is "await <operand>" and returns the operand.
func csAwaitOperand(expr string) (string, bool) {
	expr = csUnwrapOuterParens(expr)
	rest, ok := strings.CutPrefix(expr, "await ")
	if !ok {
		if rest, ok = strings.CutPrefix(expr, "await("); ok {
			rest = "(" + rest
		}
	}
	if !ok {
		return "", false
	}
	rest = csUnwrapOuterParens(rest)
	if rest == "" {
		return "", false
	}
	return rest, true
}

// csIsUserDeclaredTaskLookAlike reports whether a task-like type name resolves
// to a type declared in the indexed repository.
func (idx *csIndex) csIsUserDeclaredTaskLookAlike(f *parser.ParsedFile, callerQName, outer string) bool {
	if f == nil || outer == "" {
		return false
	}
	if q := idx.csTypeInScope(f, callerQName, outer); q != "" {
		return true
	}
	short := outer
	if dot := strings.LastIndexByte(short, '.'); dot >= 0 {
		short = short[dot+1:]
	}
	enclosing := idx.enclosingClass(callerQName)
	ns := ""
	if i := strings.LastIndex(enclosing, "::"); i >= 0 {
		ns = strings.ReplaceAll(enclosing[:i], "::", ".")
	}
	for ns != "" {
		if idx.types[ns+"."+short] != "" {
			return true
		}
		i := strings.LastIndexByte(ns, '.')
		if i < 0 {
			break
		}
		ns = ns[:i]
	}
	return idx.types[short] != ""
}

// csUnwrapAwaitedType maps the static type of an awaited expression to the type
// the await expression produces: Task<T>, ValueTask<T> and
// ConfiguredTaskAwaitable<T> (including Task<T>.ConfiguredTaskAwaitable) yield T.
// Non-generic Task and ValueTask produce no value, and other generic types are
// not unwrapped, so an unknown awaitable never produces a guessed receiver.
func (idx *csIndex) csUnwrapAwaitedType(f *parser.ParsedFile, callerQName, t string) string {
	t = strings.TrimSuffix(strings.TrimSpace(t), "?")
	if t == "" {
		return ""
	}
	outer, inner, generic := strings.Cut(t, "<")
	name := strings.TrimSpace(outer)
	if dot := strings.LastIndexByte(name, '.'); dot >= 0 {
		name = name[dot+1:]
	}
	switch name {
	case "Task", "ValueTask", "ConfiguredTaskAwaitable", "ConfiguredValueTaskAwaitable":
		// A user-declared type with the same short name (for example a
		// repository's own Task<T>) is not the BCL task and is not unwrapped.
		if idx.csIsUserDeclaredTaskLookAlike(f, callerQName, strings.TrimSpace(outer)) {
			return t
		}
		if !generic || !strings.HasSuffix(inner, ">") {
			return ""
		}
		return strings.TrimSpace(strings.TrimSuffix(inner, ">"))
	}
	if generic {
		return ""
	}
	return t
}

// csAwaitedLocalType computes the type of "var x = await ...". rt is the declared
// return type of the awaited invocation. For
// "await GetUserAsync().ConfigureAwait(false)" the awaited type is the
// receiver's task type rather than ConfigureAwait's own return type.
func csAwaitedLocalType(f *parser.ParsedFile, lv parser.ParsedLocalVar, rt string, types map[string]resolver.TypeInfo, idx *csIndex) string {
	if lv.InitCallee == "ConfigureAwait" && lv.InitReceiver != "" {
		recvRaw := csResolveExprRawType(f, lv.ScopeQName, lv.InitReceiver, types, idx)
		if recvRaw == "" {
			return ""
		}
		return idx.csUnwrapAwaitedType(f, lv.ScopeQName, recvRaw)
	}
	return idx.csUnwrapAwaitedType(f, lv.ScopeQName, rt)
}

// csStep advances dotted-expression type resolution by one member or call step.
func (idx *csIndex) csStep(f *parser.ParsedFile, callerQName, curClass, step string) (string, string) {
	step = strings.TrimSuffix(strings.TrimSpace(step), "!")
	if step == "" {
		return "", ""
	}
	if strings.HasSuffix(step, ")") {
		mName, _, ok := strings.Cut(step, "(")
		if !ok || curClass == "" {
			return "", ""
		}
		mName = stripCSTypeArgs(mName)
		nextRaw := idx.methodReturnType(curClass, mName)
		if nextRaw == "" {
			return "", ""
		}
		return nextRaw, idx.csTypeInScope(f, callerQName, nextRaw)
	}
	if curClass == "" {
		return "", ""
	}
	ft := idx.fieldType(curClass, step)
	if ft == "" {
		ft = idx.methodReturnType(curClass, "get_"+step)
	}
	if ft == "" {
		return "", ""
	}
	return ft, idx.csTypeInScope(f, callerQName, ft)
}

func csResolveExprClass(f *parser.ParsedFile, callerQName, expr string, types map[string]resolver.TypeInfo, idx *csIndex) string {
	raw := csResolveExprRawType(f, callerQName, expr, types, idx)
	if raw == "" {
		return ""
	}
	return idx.csTypeInScope(f, callerQName, raw)
}

// Only follow LINQ operations that preserve the element type. In particular
// Select can change it, so no inference is safe without the lambda's type.
func csReceiver(f *parser.ParsedFile, call parser.ParsedCall, types map[string]resolver.TypeInfo, idx *csIndex) string {
	recv := strings.TrimSpace(call.ReceiverName)
	if recv == "" || recv == "this" {
		return idx.enclosingClass(call.CallerQName)
	}
	if recv == "base" {
		enclosing := idx.enclosingClass(call.CallerQName)
		if bases := idx.bases[enclosing]; len(bases) > 0 {
			return bases[0]
		}
		return ""
	}
	if t, ok := resolver.LookupFlat(types, call.CallerQName, recv); ok {
		return idx.csTypeInScope(f, call.CallerQName, t.Name)
	}
	if !strings.ContainsAny(recv, "().![") {
		return idx.csTypeInScope(f, call.CallerQName, recv)
	}
	return csResolveExprClass(f, call.CallerQName, recv, types, idx)
}

func csAccepts(params []graph.Param, arity int) bool {
	for i, p := range params {
		if p.Variadic {
			return i == len(params)-1
		}
		if i >= arity && !p.Optional {
			return false
		}
	}
	return arity <= len(params)
}

func normalizeCSParamType(t string) string {
	t = strings.TrimPrefix(strings.TrimSpace(t), "this ")
	for _, mod := range []string{"scoped ", "readonly ", "in ", "ref ", "out "} {
		t = strings.TrimPrefix(t, mod)
	}
	return stripCSTypeArgs(strings.TrimSpace(t))
}

func isCSNumericPrimitive(t string) bool {
	switch t {
	case "byte", "sbyte", "short", "ushort", "int", "uint", "long", "ulong", "nint", "nuint", "float", "double", "decimal":
		return true
	}
	return false
}

func isCSNonNullableValue(t string) bool {
	return isCSNumericPrimitive(t) || t == "bool" || t == "char"
}

func isCSGenericTypeParamName(t string) bool {
	return t == "T" || (len(t) >= 2 && t[0] == 'T' && t[1] >= 'A' && t[1] <= 'Z' && !strings.ContainsAny(t, ".<[]"))
}

// csArgScore returns -1 on definite mismatch, 0 on neutral, 1 on widening match, 2 on exact match.
func csArgScore(argType, rawParamType string) int {
	if argType == "" || rawParamType == "" {
		return 0
	}
	argOut := strings.HasPrefix(argType, "out ")
	paramOut := strings.HasPrefix(strings.TrimSpace(rawParamType), "out ")
	if argOut != paramOut {
		return -1
	}
	a := strings.TrimPrefix(argType, "out ")
	a = stripCSTypeArgs(strings.TrimSpace(a))
	p := normalizeCSParamType(rawParamType)
	if a == "" || p == "" {
		return 0
	}
	if a == "null" {
		if isCSNonNullableValue(p) {
			return -1
		}
		return 1
	}
	if isCSGenericTypeParamName(p) || p == "object" || a == "object" || a == "dynamic" {
		return 0
	}
	if a == "lambda" {
		if isCSNonNullableValue(p) || p == "string" {
			return -1
		}
		if strings.HasPrefix(p, "Func") || strings.HasPrefix(p, "Action") || strings.HasPrefix(p, "Csv") {
			return 2
		}
		return 1
	}
	if strings.EqualFold(a, p) {
		return 2
	}
	// Strip namespace qualifiers for comparison when one side is short
	aShort := a[strings.LastIndexByte(a, '.')+1:]
	pShort := p[strings.LastIndexByte(p, '.')+1:]
	if strings.EqualFold(aShort, pShort) {
		return 2
	}
	if aShort == "ReadOnlySpan" && pShort == "ReadOnlySpan" || aShort == "Span" && (pShort == "ReadOnlySpan" || pShort == "Span") {
		return 1
	}
	if aShort == "string" && (pShort == "ReadOnlySpan" || pShort == "IEnumerable" || pShort == "IConvertible") {
		return 1
	}
	if aShort == "int" && isCSNumericPrimitive(pShort) {
		return 1
	}
	if isCSNumericPrimitive(aShort) && isCSNumericPrimitive(pShort) {
		return 1
	}
	// Definite incompatibilities across primitive/string/span/bool categories
	if (isCSNumericPrimitive(aShort) || aShort == "bool" || aShort == "char") &&
		(pShort == "string" || pShort == "ReadOnlySpan" || pShort == "Span") {
		return -1
	}
	if aShort == "string" && (isCSNumericPrimitive(pShort) || pShort == "bool" || pShort == "char" || pShort == "DateTime" || pShort == "Guid" || pShort == "TimeSpan") {
		return -1
	}
	if aShort == "bool" && (isCSNumericPrimitive(pShort) || pShort == "string" || pShort == "char") {
		return -1
	}
	if (isCSNonNullableValue(pShort) || pShort == "string") &&
		!isCSNonNullableValue(aShort) && aShort != "string" && aShort != "ReadOnlySpan" && aShort != "Span" &&
		!strings.Contains(aShort, "String") {
		// Typed class/struct arg passed to unrelated primitive parameter
		return -1
	}
	return 0
}

func csCondCompatible(callTag, targetTag string) bool {
	if callTag == "" || targetTag == "" || callTag == targetTag {
		return true
	}
	return callTag != "!"+targetTag && targetTag != "!"+callTag
}

func (idx *csIndex) nodeCondTag(n graph.Node) string {
	for _, m := range idx.methods[n.QName] {
		if m.file == n.File && m.fn.StartLine == n.StartLine {
			return m.fn.CondTag
		}
	}
	for _, c := range idx.classMeta[n.QName] {
		if c.file == n.File && c.cls.StartLine == n.StartLine {
			return c.cls.CondTag
		}
	}
	return ""
}

func (idx *csIndex) filterCondCompatible(callTag string, candidates []graph.Node) []graph.Node {
	if callTag == "" || len(candidates) == 0 {
		return candidates
	}
	var out []graph.Node
	for _, n := range candidates {
		tTag := idx.nodeCondTag(n)
		if !csCondCompatible(callTag, tTag) {
			continue
		}
		// Check enclosing class condTag as well (e.g. Polyfills/MemoryMarshal inside `#if !NET`).
		// Accept if at least one class declaration in that file is compatible with callTag.
		if enc := idx.enclosingClass(n.QName); enc != "" {
			hasFileClass := false
			classCompat := false
			for _, c := range idx.classMeta[enc] {
				if c.file == n.File {
					hasFileClass = true
					if csCondCompatible(callTag, c.cls.CondTag) {
						classCompat = true
						break
					}
				}
			}
			if hasFileClass && !classCompat {
				continue
			}
		}
		out = append(out, n)
	}
	return out
}

func (idx *csIndex) filterTypeParamConstraints(call parser.ParsedCall, candidates []graph.Node) []graph.Node {
	if len(candidates) == 0 || !call.HasTypeArgs {
		return candidates
	}
	var callerHasEnumConstraint bool
	for _, m := range idx.methods[call.CallerQName] {
		if slices.Contains(m.fn.TypeParamConstraints, "Enum") {
			callerHasEnumConstraint = true
			break
		}
	}
	if !callerHasEnumConstraint {
		return candidates
	}
	var out []graph.Node
	for _, n := range candidates {
		incompatible := false
		for _, m := range idx.methods[n.QName] {
			if m.file == n.File && m.fn.StartLine == n.StartLine {
				if slices.Contains(m.fn.TypeParamConstraints, "ISpanParsable") && !slices.Contains(m.fn.TypeParamConstraints, "Enum") {
					incompatible = true
				}
				break
			}
		}
		if !incompatible {
			out = append(out, n)
		}
	}
	return out
}

func csResolveArgType(f *parser.ParsedFile, call parser.ParsedCall, rawArg string, types map[string]resolver.TypeInfo, idx *csIndex) string {
	if !strings.HasPrefix(rawArg, "@ret:") {
		return rawArg
	}
	spec := strings.TrimPrefix(rawArg, "@ret:")
	if recv, callee, hasRecv := strings.Cut(spec, "."); hasRecv {
		if callee == "AsSpan" {
			rawRecv := csResolveExprRawType(f, call.CallerQName, recv, types, idx)
			base := stripCSTypeArgs(rawRecv)
			if base == "string" {
				return "ReadOnlySpan<char>"
			}
			if elem, ok := strings.CutSuffix(base, "[]"); ok && elem != "" {
				return "Span<" + elem + ">"
			}
		}
		rc := csResolveExprClass(f, call.CallerQName, recv, types, idx)
		if rc != "" {
			return idx.methodReturnType(rc, callee)
		}
		return ""
	}
	return idx.methodReturnType(idx.enclosingClass(call.CallerQName), spec)
}

func csSameParamSig(a, b []graph.Param) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if normalizeCSParamType(a[i].Type) != normalizeCSParamType(b[i].Type) {
			return false
		}
	}
	return true
}

func (idx *csIndex) narrowCandidates(f *parser.ParsedFile, call parser.ParsedCall, candidates []graph.Node, argOffset int, types map[string]resolver.TypeInfo) []graph.Node {
	if len(candidates) <= 1 {
		return candidates
	}
	// If duplicate declarations across conditional files share QName (e.g. CsvStringPool.cs vs .Portable.cs),
	// prefer declarations in the caller's own file.
	if f != nil && f.Path != "" {
		var sameFile []graph.Node
		for _, n := range candidates {
			if n.File == f.Path {
				sameFile = append(sameFile, n)
			}
		}
		if len(sameFile) > 0 && len(sameFile) < len(candidates) {
			candidates = sameFile
			if len(candidates) == 1 {
				return candidates
			}
		}
	}

	// 1. Prefer generic methods matching explicit type arguments (or non-generic when none passed).
	if call.HasTypeArgs {
		var gen, exactTP []graph.Node
		for _, n := range candidates {
			for _, m := range idx.methods[n.QName] {
				if m.file == n.File && m.fn.StartLine == n.StartLine && len(m.fn.TypeParams) > 0 {
					gen = append(gen, n)
					if call.TypeArgCount > 0 && len(m.fn.TypeParams) == int(call.TypeArgCount) {
						exactTP = append(exactTP, n)
					}
					break
				}
			}
		}
		if len(exactTP) > 0 && len(exactTP) < len(candidates) {
			candidates = exactTP
			if len(candidates) == 1 {
				return candidates
			}
		} else if len(gen) > 0 && len(gen) < len(candidates) {
			candidates = gen
			if len(candidates) == 1 {
				return candidates
			}
		}
	} else {
		var nonGen []graph.Node
		for _, n := range candidates {
			hasTP := false
			for _, m := range idx.methods[n.QName] {
				if m.file == n.File && m.fn.StartLine == n.StartLine && len(m.fn.TypeParams) > 0 {
					hasTP = true
					break
				}
			}
			if !hasTP {
				nonGen = append(nonGen, n)
			}
		}
		if len(nonGen) > 0 && len(nonGen) < len(candidates) {
			candidates = nonGen
			if len(candidates) == 1 {
				return candidates
			}
		}
	}

	// 2. Score by argument type compatibility & exact arity.
	type scored struct {
		node     graph.Node
		score    int
		exactLen bool
	}
	var compatible []scored
	maxScore := -1
	hasExactLen := false
	for _, n := range candidates {
		mismatch := false
		totalScore := 0
		for i, rawArg := range call.ArgTypes {
			argT := csResolveArgType(f, call, rawArg, types, idx)
			pIdx := i + argOffset
			if pIdx >= len(n.Params) {
				if len(n.Params) > 0 && n.Params[len(n.Params)-1].Variadic {
					pIdx = len(n.Params) - 1
				} else {
					mismatch = true
					break
				}
			}
			s := csArgScore(argT, n.Params[pIdx].Type)
			if s < 0 {
				mismatch = true
				break
			}
			totalScore += s
		}
		if mismatch {
			continue
		}
		exact := len(n.Params) == int(call.ArgumentCount)+argOffset
		if exact {
			hasExactLen = true
		}
		if totalScore > maxScore {
			maxScore = totalScore
		}
		compatible = append(compatible, scored{node: n, score: totalScore, exactLen: exact})
	}
	if len(compatible) > 0 {
		var out []graph.Node
		for _, item := range compatible {
			if item.score == maxScore {
				out = append(out, item.node)
			}
		}
		if len(out) > 1 && hasExactLen {
			var exactOnly []graph.Node
			for _, item := range compatible {
				if item.score == maxScore && item.exactLen {
					exactOnly = append(exactOnly, item.node)
				}
			}
			if len(exactOnly) > 0 {
				out = exactOnly
			}
		}
		candidates = out
	}

	// 3. Deduplicate `#if`/`#else` clones in the same file that share identical parameter signatures.
	if len(candidates) > 1 {
		var dedup []graph.Node
		for _, cand := range candidates {
			dup := false
			for _, kept := range dedup {
				if kept.File == cand.File && kept.QName == cand.QName && csSameParamSig(kept.Params, cand.Params) {
					dup = true
					break
				}
			}
			if !dup {
				dedup = append(dedup, cand)
			}
		}
		candidates = dedup
	}
	return candidates
}

// Search one inheritance level at a time so a nearer declaration wins.
func (idx *csIndex) inherited(rc *resolver.ResolutionContext, receiver, name string, arity int) []graph.Node {
	seen := map[string]bool{receiver: true}
	level := idx.bases[receiver]
	for len(level) > 0 {
		var next []string
		var matches []graph.Node
		for _, q := range level {
			if seen[q] {
				continue
			}
			seen[q] = true
			base, err := rc.View.GetUniqueByQName(q)
			if err != nil || base.Kind == graph.KindInterface {
				continue
			}
			matches = append(matches, csMethods(rc, q+"::"+name, arity)...)
			next = append(next, idx.bases[q]...)
		}
		if len(matches) > 0 {
			return matches
		}
		level = next
	}
	return nil
}

func csMethods(rc *resolver.ResolutionContext, q string, arity int) []graph.Node {
	var out []graph.Node
	for _, n := range rc.View.GetByQName(q) {
		if n.Language == "csharp" && n.Kind == graph.KindFunction && csAccepts(n.Params, arity) {
			out = append(out, n)
		}
	}
	return out
}

func (idx *csIndex) extensionsIn(rc *resolver.ResolutionContext, ns, receiver string, call parser.ParsedCall) []graph.Node {
	var out []graph.Node
	for _, fn := range idx.extensions[csName(ns, call.CalleeName)] {
		if !csAccepts(fn.Params, int(call.ArgumentCount)+1) {
			continue
		}
		for _, n := range csMethods(rc, fn.QName, int(call.ArgumentCount)+1) {
			decl := rc.LookupFile(n.File)
			if decl != nil && len(n.Params) > 0 && strings.HasPrefix(n.Params[0].Type, "this ") &&
				idx.csTypeInScope(decl, fn.QName, strings.TrimPrefix(n.Params[0].Type, "this ")) == receiver {
				out = append(out, n)
			}
		}
	}
	return out
}

func (*CSharpResolver) ResolveCalls(ctx context.Context, f *parser.ParsedFile, rc *resolver.ResolutionContext, imports []resolver.ResolvedImport, types map[string]resolver.TypeInfo) ([]resolver.ResolvedCall, []resolver.UnresolvedCall, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	if f == nil {
		return nil, nil, nil
	}
	if rc == nil {
		rc = &resolver.ResolutionContext{}
	}
	idx := csSymbols(rc)
	var resolved []resolver.ResolvedCall
	var unresolved []resolver.UnresolvedCall
	for _, call := range f.Calls {
		if ctx != nil && ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		uid := ResolveCallerUIDForFile(rc, f, call.CallerQName, call.Line)
		key := resolver.BuildLookupKey(call.ReceiverName, f.Package, call.CalleeName)
		var candidates []graph.Node
		receiver := csReceiver(f, call, types, idx)
		tier := resolver.TierReceiverType
		methodLabel := "C# receiver " + receiver
		argOffset := 0

		if rc.View != nil && call.IsConstructor {
			class := idx.csTypeInScope(f, call.CallerQName, call.CalleeName)
			if class != "" {
				short := stripCSTypeArgs(call.CalleeName)
				name := short[strings.LastIndexByte(short, '.')+1:]
				candidates = csMethods(rc, class+"::"+name, int(call.ArgumentCount))
				if len(candidates) == 0 && call.ArgumentCount == 0 && len(idx.methods[class+"::"+name]) == 0 {
					for _, clsNode := range rc.View.GetByQName(class) {
						if clsNode.Language == "csharp" {
							candidates = append(candidates, clsNode)
						}
					}
				}
				tier = resolver.TierQualifiedImport
				methodLabel = "C# constructor " + class
			}
		} else if rc.View != nil && !call.IsDynamic && receiver != "" {
			if call.ReceiverName == "" {
				candidates = csMethods(rc, call.CallerQName+"::"+call.CalleeName, int(call.ArgumentCount))
				if len(candidates) > 0 {
					tier = resolver.TierLocal
					methodLabel = "C# local function " + call.CalleeName
				}
			}
			if len(candidates) == 0 {
				if call.ReceiverName == "" || call.ReceiverName == "this" {
					tier = resolver.TierSelf
					methodLabel = "C# self " + receiver
				} else if _, hasLocal := resolver.LookupFlat(types, call.CallerQName, call.ReceiverName); !hasLocal && !strings.ContainsAny(call.ReceiverName, "(.") {
					tier = resolver.TierQualifiedImport
					methodLabel = "C# qualified " + receiver
				}
				candidates = csMethods(rc, receiver+"::"+call.CalleeName, int(call.ArgumentCount))
			}
			if len(candidates) == 0 {
				candidates = idx.inherited(rc, receiver, call.CalleeName, int(call.ArgumentCount))
			}
			candidates = idx.filterTypeParamConstraints(call, candidates)
			candidates = idx.filterCondCompatible(call.CondTag, candidates)
			if len(candidates) == 0 {
				tier = resolver.TierReceiverType
				methodLabel = "C# extension " + receiver
				argOffset = 1
				candidates = idx.extensionsIn(rc, f.Package, receiver, call)
				if len(candidates) == 0 {
					for _, u := range imports {
						if !u.IsExternal && u.Alias == "" {
							candidates = append(candidates, idx.extensionsIn(rc, u.TargetPackage, receiver, call)...)
						}
					}
				}
			}
		}
		slices.SortFunc(candidates, func(a, b graph.Node) int { return strings.Compare(a.UID.String(), b.UID.String()) })
		candidates = slices.CompactFunc(candidates, func(a, b graph.Node) bool { return a.UID == b.UID })
		candidates = idx.filterCondCompatible(call.CondTag, candidates)
		candidates = idx.narrowCandidates(f, call, candidates, argOffset, types)
		if len(candidates) == 1 {
			n := candidates[0]
			resolved = append(resolved, resolver.ResolvedCall{
				CallerUID:   uid,
				CallerQName: call.CallerQName,
				TargetUID:   n.UID,
				TargetQName: n.QName,
				Tier:        tier,
				EdgeKind:    graph.EdgeCalls,
				Line:        call.Line,
				Column:      uint16(call.Col),
				Method:      methodLabel,
				LookupKey:   key,
			})
			continue
		}
		u := resolver.UnresolvedCall{
			CallerUID:   uid,
			CallerQName: call.CallerQName,
			File:        f.Path,
			Line:        call.Line,
			Column:      uint16(call.Col),
			CalleeExpr:  csName(call.ReceiverName, call.CalleeName),
			LookupKey:   key,
			Status:      graph.CallStatusUnresolved,
			Tier:        resolver.TierUnresolved,
			Reason:      "no unique C# receiver or method",
		}
		if len(candidates) > 1 {
			u.Status = graph.CallStatusAmbiguous
			u.Reason = "ambiguous C# method overload"
			for _, n := range candidates {
				u.Candidates = append(u.Candidates, n.UID)
			}
		} else if isExternalCSharpCall(f, imports, idx, call, types) {
			u.Status = graph.CallStatusExternal
			u.Reason = "external C#/.NET symbol"
		}
		unresolved = append(unresolved, u)
	}
	return resolved, unresolved, nil
}

var externalCSTypes = map[string]bool{
	"System": true, "Math": true, "MathF": true, "Convert": true,
	"BitConverter": true, "BitOperations": true, "Encoding": true,
	"Unsafe": true, "MemoryMarshal": true, "Vector": true,
	"Vector64": true, "Vector128": true, "Vector256": true, "Vector512": true,
	"Span": true, "ReadOnlySpan": true, "Memory": true, "ReadOnlyMemory": true,
	"Array": true, "Buffer": true, "Enumerable": true, "Queryable": true,
	"String": true, "Char": true, "Object": true, "Type": true, "Activator": true,
	"GC": true, "Environment": true, "Interlocked": true, "Volatile": true,
	"Monitor": true, "Thread": true, "Task": true, "ValueTask": true,
	"CancellationToken": true, "Path": true, "File": true, "Directory": true,
	"Stream": true, "StreamReader": true, "StreamWriter": true,
	"TextReader": true, "TextWriter": true, "StringBuilder": true,
	"Console": true, "Debug": true, "Trace": true, "Stopwatch": true,
	"Guid": true, "DateTime": true, "TimeSpan": true, "Regex": true,
	"List": true, "Dictionary": true, "HashSet": true, "Queue": true, "Stack": true,
	"IEnumerable": true, "IList": true, "IDictionary": true, "ICollection": true, "IReadOnlyList": true,
	"ArgumentNullException": true, "ArgumentException": true, "ArgumentOutOfRangeException": true,
	"InvalidOperationException": true, "NotSupportedException": true, "NotImplementedException": true,
	"FormatException": true, "IOException": true, "ObjectDisposedException": true, "Exception": true,
	"string": true, "object": true, "bool": true, "char": true,
	"byte": true, "sbyte": true, "short": true, "ushort": true,
	"int": true, "uint": true, "long": true, "ulong": true,
	"float": true, "double": true, "decimal": true, "nint": true, "nuint": true,
}

func isExternalCSharpCall(f *parser.ParsedFile, imports []resolver.ResolvedImport, idx *csIndex, call parser.ParsedCall, types map[string]resolver.TypeInfo) bool {
	if call.IsDynamic {
		return false
	}
	target := call.ReceiverName
	if call.IsConstructor || target == "" {
		target = call.CalleeName
	}
	if !call.IsConstructor && call.ReceiverName == "" {
		return false
	}
	root := strings.TrimSpace(target)
	if dot := strings.IndexByte(root, '.'); dot >= 0 {
		root = root[:dot]
	}
	root = stripCSTypeArgs(root)
	for _, u := range imports {
		if u.IsExternal && u.Alias != "" && u.Alias == root {
			return true
		}
	}
	if root != "" && externalCSTypes[root] {
		qt := idx.csTypeInScope(f, call.CallerQName, root)
		if qt == "" {
			return true
		}
		if call.CondTag != "" {
			hasCompat := false
			for _, c := range idx.classMeta[qt] {
				if csCondCompatible(call.CondTag, c.cls.CondTag) {
					hasCompat = true
					break
				}
			}
			if !hasCompat {
				return true
			}
		}
	}
	if call.ReceiverName != "" {
		if t, ok := resolver.LookupFlat(types, call.CallerQName, call.ReceiverName); ok {
			base := stripCSTypeArgs(t.Name)
			if idx.csTypeInScope(f, call.CallerQName, base) == "" && (strings.HasSuffix(base, "[]") || externalCSTypes[base]) {
				return true
			}
		}
	}
	return false
}

// ResolveLinks uses the declared target kind, since C# uses the same syntax
// for base classes and implemented interfaces.
func (*CSharpResolver) ResolveLinks(ctx context.Context, f *parser.ParsedFile, rc *resolver.ResolutionContext, _ []resolver.ResolvedImport) ([]resolver.ResolvedLink, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if f == nil || rc == nil || rc.View == nil {
		return nil, nil
	}
	idx := csSymbols(rc)
	var links []resolver.ResolvedLink
	for _, c := range f.Classes {
		src, err := rc.View.GetUniqueByQName(c.QName)
		if err != nil {
			continue
		}
		for _, base := range c.Bases {
			q := idx.csTypeInScope(f, c.QName, base)
			if q == "" {
				continue
			}
			dst, err := rc.View.GetUniqueByQName(q)
			if err != nil || dst.Language != "csharp" {
				continue
			}
			kind := graph.EdgeInherits
			if dst.Kind == graph.KindInterface && c.Kind != graph.KindInterface {
				kind = graph.EdgeImplements
			}
			links = append(links, MakeResolvedLink(src.UID, c.QName, dst, kind, resolver.TierQualifiedImport, c.StartLine, "C# base "+base))
		}
	}
	return links, nil
}
