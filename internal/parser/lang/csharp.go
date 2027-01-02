package lang

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/odvcencio/gotreesitter"
	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
)

// CSharpParser extracts declarations and call sites from C# source.
type CSharpParser struct {
	mgr *treesitter.Manager
}

// NewCSharpParser constructs a CSharp LanguageParser backed by mgr.
func NewCSharpParser(mgr *treesitter.Manager) (*CSharpParser, error) {
	if mgr == nil {
		return nil, ErrNilTreeSitterManager
	}
	return &CSharpParser{mgr: mgr}, nil
}

// Language returns the canonical language name ("csharp").
func (p *CSharpParser) Language() string {
	return treesitter.LangCSharp
}

// Extensions returns the file extensions handled by CSharpParser ([".cs"]).
func (p *CSharpParser) Extensions() []string {
	return treesitter.ExtensionsForLanguage(treesitter.LangCSharp)
}

var (
	csDirectiveRe        = regexp.MustCompile(`(?m)^[ \t]*#(?:if|elif|else|endif|region|endregion|pragma|nullable)\b`)
	csFileScopedNSRe     = regexp.MustCompile(`(?m)^([ \t]*namespace[ \t]+[A-Za-z_][A-Za-z0-9_.]*)[ \t]*;[ \t]*(\r?(?://.*)?)?$`)
	csSwallowedClassNSRe = regexp.MustCompile(`(?s)^[ \t]*namespace[ \t]+([A-Za-z_][A-Za-z0-9_.]*)[ \t]*;.*?\b(class|struct|interface|record)\b`)
)

type csBranchVariant struct {
	buf      []byte
	lineCond []string // 1-indexed line -> canonical preprocessor guard (e.g. "NET", "!NET")
}

func csNegateGuard(g string) string {
	g = strings.TrimSpace(g)
	if g == "" {
		return ""
	}
	if strings.HasPrefix(g, "!") {
		return strings.TrimSpace(g[1:])
	}
	return "!" + g
}

func csJoinGuards(stack []string) string {
	for i := len(stack) - 1; i >= 0; i-- {
		if stack[i] != "" {
			return stack[i]
		}
	}
	return ""
}

// normalizeCSharpBranches produces up to 2 line-number-preserving source variants
// so `#if/#elif/#else` blocks parse cleanly without gotreesitter collapsing
// declarations or shifting line numbers.
func normalizeCSharpBranches(source []byte) []csBranchVariant {
	raw := string(source)
	var variants []csBranchVariant
	if !csDirectiveRe.MatchString(raw) {
		variants = []csBranchVariant{{buf: source}}
	} else {
		buildPass := func(targetArm int, hasOtherArms *bool) csBranchVariant {
			lines := strings.Split(raw, "\n")
			type frame struct {
				arm   int
				guard string
			}
			var stack []frame
			out := make([]string, len(lines))
			lineCond := make([]string, len(lines)+1)
			for i, line := range lines {
				trim := strings.TrimSpace(line)
				switch {
				case strings.HasPrefix(trim, "#if"):
					g := strings.TrimSpace(strings.TrimPrefix(trim, "#if"))
					if idx := strings.Index(g, "//"); idx >= 0 {
						g = strings.TrimSpace(g[:idx])
					}
					stack = append(stack, frame{arm: 0, guard: g})
					out[i] = ""
					continue
				case strings.HasPrefix(trim, "#elif"):
					if len(stack) > 0 {
						stack[len(stack)-1].arm++
						g := strings.TrimSpace(strings.TrimPrefix(trim, "#elif"))
						if idx := strings.Index(g, "//"); idx >= 0 {
							g = strings.TrimSpace(g[:idx])
						}
						stack[len(stack)-1].guard = g
						if stack[len(stack)-1].arm > 0 {
							*hasOtherArms = true
						}
					}
					out[i] = ""
					continue
				case strings.HasPrefix(trim, "#else"):
					if len(stack) > 0 {
						stack[len(stack)-1].arm++
						stack[len(stack)-1].guard = csNegateGuard(stack[len(stack)-1].guard)
						if stack[len(stack)-1].arm > 0 {
							*hasOtherArms = true
						}
					}
					out[i] = ""
					continue
				case strings.HasPrefix(trim, "#endif"):
					if len(stack) > 0 {
						stack = stack[:len(stack)-1]
					}
					out[i] = ""
					continue
				case strings.HasPrefix(trim, "#region"),
					strings.HasPrefix(trim, "#endregion"),
					strings.HasPrefix(trim, "#pragma"),
					strings.HasPrefix(trim, "#nullable"):
					out[i] = ""
					continue
				}

				skip := false
				var active []string
				for _, f := range stack {
					if targetArm == 0 {
						if f.arm != 0 {
							skip = true
							break
						}
					} else if f.arm != targetArm {
						skip = true
						break
					}
					active = append(active, f.guard)
				}
				if skip {
					out[i] = ""
				} else {
					out[i] = line
					lineCond[i+1] = csJoinGuards(active)
				}
			}
			return csBranchVariant{buf: []byte(strings.Join(out, "\n")), lineCond: lineCond}
		}

		hasOtherArms := false
		pass0 := buildPass(0, &hasOtherArms)
		if !hasOtherArms {
			variants = []csBranchVariant{pass0}
		} else {
			pass1 := buildCSharpAlternatePass(raw)
			variants = []csBranchVariant{pass0, pass1}
		}
	}
	// If the file uses a C# 10 file-scoped namespace, also parse a `{ ... }`-wrapped
	// variant so gotreesitter recovers declarations swallowed inside `namespace_declaration`.
	for _, v := range append([]csBranchVariant(nil), variants...) {
		s := string(v.buf)
		if csFileScopedNSRe.MatchString(s) {
			wrapped := csFileScopedNSRe.ReplaceAllString(s, "$1 {$2") + "\n}"
			variants = append(variants, csBranchVariant{buf: []byte(wrapped), lineCond: v.lineCond})
		}
	}
	return variants
}

func buildCSharpAlternatePass(raw string) csBranchVariant {
	lines := strings.Split(raw, "\n")
	type frame struct {
		arm      int
		selected int
		guard    string
	}
	pairAlt := make(map[int]int)
	var pre []int
	for idx, line := range lines {
		trim := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trim, "#if"):
			pre = append(pre, idx)
			pairAlt[idx] = 0
		case strings.HasPrefix(trim, "#elif"), strings.HasPrefix(trim, "#else"):
			if len(pre) > 0 {
				pairAlt[pre[len(pre)-1]]++
			}
		case strings.HasPrefix(trim, "#endif"):
			if len(pre) > 0 {
				pre = pre[:len(pre)-1]
			}
		}
	}

	var stack []frame
	out := make([]string, len(lines))
	lineCond := make([]string, len(lines)+1)
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trim, "#if"):
			sel := pairAlt[i]
			if sel > 1 {
				sel = 1
			}
			g := strings.TrimSpace(strings.TrimPrefix(trim, "#if"))
			if idx := strings.Index(g, "//"); idx >= 0 {
				g = strings.TrimSpace(g[:idx])
			}
			stack = append(stack, frame{arm: 0, selected: sel, guard: g})
			out[i] = ""
			continue
		case strings.HasPrefix(trim, "#elif"):
			if len(stack) > 0 {
				stack[len(stack)-1].arm++
				g := strings.TrimSpace(strings.TrimPrefix(trim, "#elif"))
				if idx := strings.Index(g, "//"); idx >= 0 {
					g = strings.TrimSpace(g[:idx])
				}
				stack[len(stack)-1].guard = g
			}
			out[i] = ""
			continue
		case strings.HasPrefix(trim, "#else"):
			if len(stack) > 0 {
				stack[len(stack)-1].arm++
				stack[len(stack)-1].guard = csNegateGuard(stack[len(stack)-1].guard)
			}
			out[i] = ""
			continue
		case strings.HasPrefix(trim, "#endif"):
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			out[i] = ""
			continue
		case strings.HasPrefix(trim, "#region"),
			strings.HasPrefix(trim, "#endregion"),
			strings.HasPrefix(trim, "#pragma"),
			strings.HasPrefix(trim, "#nullable"):
			out[i] = ""
			continue
		}
		skip := false
		var active []string
		for _, f := range stack {
			if f.arm != f.selected {
				skip = true
				break
			}
			active = append(active, f.guard)
		}
		if skip {
			out[i] = ""
		} else {
			out[i] = line
			lineCond[i+1] = csJoinGuards(active)
		}
	}
	return csBranchVariant{buf: []byte(strings.Join(out, "\n")), lineCond: lineCond}
}

// Parse parses a CSharp source file (handling preprocessor branches cleanly) and returns a ParsedFile.
func (p *CSharpParser) Parse(ctx context.Context, path string, source []byte) (*parser.ParsedFile, error) {
	if p == nil || p.mgr == nil {
		return nil, ErrNilTreeSitterManager
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	variants := normalizeCSharpBranches(source)
	var files []*parser.ParsedFile
	for _, v := range variants {
		pf, err := p.parseSingle(ctx, path, v.buf, v.lineCond)
		if err != nil {
			return nil, err
		}
		files = append(files, pf)
	}

	out := files[0]
	if len(files) > 1 {
		out = mergeCSharpParsedFiles(files)
	}
	out.ContentHash = ComputeContentHash(source)
	out.LineCount = CountLines(source)
	return out, nil
}

func (p *CSharpParser) parseSingle(ctx context.Context, path string, source []byte, lineCond []string) (*parser.ParsedFile, error) {
	pt, err := p.mgr.ParseContext(ctx, treesitter.LangCSharp, source)
	if err != nil {
		return nil, err
	}
	defer pt.Release()

	root := pt.RootNode()
	lang := pt.Grammar

	out := &parser.ParsedFile{
		Path:        path,
		Language:    treesitter.LangCSharp,
		ContentHash: ComputeContentHash(source),
		LineCount:   CountLines(source),
	}
	if root == nil {
		return out, nil
	}

	if pt.HasError() {
		out.HasSyntaxErrors = true
		out.ParseErrors = CollectSyntaxErrors(root, lang, maxCollectedSyntaxErrors)
	}

	e := csExtractor{
		pt:            pt,
		out:           out,
		lineCond:      lineCond,
		callerReturns: make(map[string]string),
		fieldTypes:    make(map[string]string),
		localTypes:    make(map[string]map[string]string),
		fieldInitSeen: make(map[string]bool),
	}
	e.walk(root, "", -1, "")
	return out, nil
}

func mergeCSharpParsedFiles(files []*parser.ParsedFile) *parser.ParsedFile {
	base := &parser.ParsedFile{
		Path:     files[0].Path,
		Language: files[0].Language,
	}
	seenImp := make(map[string]bool)
	clsIdx := make(map[string]int)
	seenFn := make(map[string]bool)
	seenLV := make(map[string]bool)
	seenCall := make(map[string]bool)
	allHadErrors := true

	for _, f := range files {
		if f == nil {
			continue
		}
		if base.Package == "" && f.Package != "" {
			base.Package = f.Package
		}
		if !f.HasSyntaxErrors {
			allHadErrors = false
		}
		for _, imp := range f.Imports {
			k := fmt.Sprintf("%s|%s|%d", imp.Path, imp.Alias, imp.Line)
			if !seenImp[k] {
				seenImp[k] = true
				base.Imports = append(base.Imports, imp)
			}
		}
		for _, cls := range f.Classes {
			ck := fmt.Sprintf("%s|%d|%s", cls.QName, cls.Kind, cls.CondTag)
			if idx, ok := clsIdx[ck]; ok {
				existing := &base.Classes[idx]
				bSet := make(map[string]bool, len(existing.Bases))
				for _, b := range existing.Bases {
					bSet[b] = true
				}
				for _, b := range cls.Bases {
					if !bSet[b] {
						bSet[b] = true
						existing.Bases = append(existing.Bases, b)
					}
				}
				fSet := make(map[string]bool, len(existing.Fields))
				for _, fld := range existing.Fields {
					fSet[fld.QName+"|"+fld.Type] = true
				}
				for _, fld := range cls.Fields {
					fk := fld.QName + "|" + fld.Type
					if !fSet[fk] {
						fSet[fk] = true
						existing.Fields = append(existing.Fields, fld)
					}
				}
				if cls.EndLine > existing.EndLine {
					existing.EndLine = cls.EndLine
				}
				continue
			}
			clsIdx[ck] = len(base.Classes)
			base.Classes = append(base.Classes, cls)
		}
		for _, fn := range f.Functions {
			fk := fmt.Sprintf("%s|%d|%d|%s", fn.QName, fn.StartLine, len(fn.Params), fn.ReturnType)
			if !seenFn[fk] {
				seenFn[fk] = true
				base.Functions = append(base.Functions, fn)
			}
		}
		for _, lv := range f.LocalVars {
			lk := fmt.Sprintf("%s|%s|%d|%s|%s|%s", lv.ScopeQName, lv.Name, lv.Line, lv.ExplicitType, lv.InitReceiver, lv.InitCallee)
			if !seenLV[lk] {
				seenLV[lk] = true
				base.LocalVars = append(base.LocalVars, lv)
			}
		}
		for _, c := range f.Calls {
			ck := fmt.Sprintf("%s|%d|%d|%s|%s|%v|%d", c.CallerQName, c.Line, c.Col, c.ReceiverName, c.CalleeName, c.IsConstructor, c.ArgumentCount)
			if !seenCall[ck] {
				seenCall[ck] = true
				base.Calls = append(base.Calls, c)
			}
		}
	}
	if allHadErrors {
		base.HasSyntaxErrors = files[0].HasSyntaxErrors
		base.ParseErrors = files[0].ParseErrors
	}
	return base
}

// RegisterCSharp creates a CSharpParser backed by mgr and registers it into reg.
func RegisterCSharp(reg *parser.Registry, mgr *treesitter.Manager) (*CSharpParser, error) {
	if reg == nil {
		return nil, fmt.Errorf("%w: nil registry", parser.ErrInvalidParser)
	}
	cp, err := NewCSharpParser(mgr)
	if err != nil {
		return nil, err
	}
	if err := reg.Register(cp); err != nil {
		return nil, err
	}
	return cp, nil
}

type csExtractor struct {
	pt            *treesitter.ParsedTree
	out           *parser.ParsedFile
	lineCond      []string
	callerReturns map[string]string
	fieldTypes    map[string]string
	localTypes    map[string]map[string]string
	fieldInitSeen map[string]bool
}

func (e *csExtractor) condTag(line uint32) string {
	idx := int(line)
	if idx > 0 && idx < len(e.lineCond) {
		return e.lineCond[idx]
	}
	return ""
}

func (e *csExtractor) setLocalType(scope, name, typ string) {
	if scope == "" || name == "" || typ == "" || typ == "var" {
		return
	}
	m, ok := e.localTypes[scope]
	if !ok {
		m = make(map[string]string)
		e.localTypes[scope] = m
	}
	m[name] = typ
}

func (e *csExtractor) lookupLocalOrField(owner int, scope, name string) string {
	if name == "" {
		return ""
	}
	clean := strings.TrimPrefix(strings.TrimSpace(name), "this.")
	if m, ok := e.localTypes[scope]; ok {
		if typ := m[clean]; typ != "" {
			return typ
		}
	}
	if owner >= 0 {
		cq := e.out.Classes[owner].QName
		if typ := e.fieldTypes[cq+"::"+clean]; typ != "" {
			return typ
		}
	}
	return ""
}

func (e *csExtractor) field(n *gotreesitter.Node, key string) string {
	if n == nil {
		return ""
	}
	return e.pt.NodeText(n.ChildByFieldName(key, e.pt.Grammar))
}

func csQualified(scope, name string) string {
	if scope == "" {
		return name
	}
	return scope + "::" + name
}

func csStripGenericSuffix(s string) string {
	s = strings.TrimSpace(s)
	if base, _, ok := strings.Cut(s, "<"); ok {
		return strings.TrimSpace(base)
	}
	return s
}

func (e *csExtractor) params(n *gotreesitter.Node) []graph.Param {
	var params []graph.Param
	if n == nil {
		return nil
	}
	for i := 0; i < n.ChildCount(); i++ {
		p := n.Child(i)
		// The grammar places the params array directly under parameter_list.
		if p.Type(e.pt.Grammar) == "params" {
			if name := e.field(n, "name"); name != "" {
				params = append(params, graph.Param{Name: name, Type: e.field(n, "type"), Variadic: true})
			}
			break
		}
		if p.Type(e.pt.Grammar) == "implicit_parameter" {
			if name := strings.TrimSpace(e.pt.NodeText(p)); name != "" {
				params = append(params, graph.Param{Name: name})
			}
			continue
		}
		if p.Type(e.pt.Grammar) != "parameter" {
			continue
		}
		typ := e.field(p, "type")
		if strings.HasPrefix(e.pt.NodeText(p), "this ") {
			typ = "this " + typ
		}
		param := graph.Param{Name: e.declName(p), Type: typ}
		for j := 0; j < p.ChildCount(); j++ {
			switch p.Child(j).Type(e.pt.Grammar) {
			case "=":
				param.Optional = true
			case "params":
				param.Variadic = true
			}
		}
		if param.Name != "" {
			params = append(params, param)
		}
	}
	return params
}

func isCSKeyword(s string) bool {
	switch s {
	case "if", "else", "for", "foreach", "while", "do", "switch", "case", "default",
		"try", "catch", "finally", "using", "lock", "fixed", "checked", "unchecked",
		"unsafe", "return", "throw", "break", "continue", "goto", "yield", "await":
		return true
	}
	return false
}

// Field mappings can be missing after recovery around directives or interpolation.
func (e *csExtractor) declName(n *gotreesitter.Node) string {
	if name := strings.TrimSpace(e.field(n, "name")); name != "" {
		return name
	}
	for i := n.NamedChildCount() - 1; i >= 0; i-- {
		child := n.NamedChild(i)
		if child.Type(e.pt.Grammar) == "identifier" && child != n.ChildByFieldName("type", e.pt.Grammar) && child != n.ChildByFieldName("returns", e.pt.Grammar) {
			return strings.TrimSpace(e.pt.NodeText(child))
		}
	}
	return ""
}

func (e *csExtractor) argsNode(n *gotreesitter.Node) *gotreesitter.Node {
	if n == nil {
		return nil
	}
	lang := e.pt.Grammar
	if a := n.ChildByFieldName("arguments", lang); a != nil {
		return a
	}
	for i := 0; i < n.NamedChildCount(); i++ {
		ch := n.NamedChild(i)
		if ch.Type(lang) == "argument_list" {
			return ch
		}
	}
	return nil
}

func (e *csExtractor) recordParamsLocals(scope string, ps []graph.Param) {
	for _, p := range ps {
		e.setLocalType(scope, p.Name, strings.TrimPrefix(p.Type, "this "))
	}
}

// inferArgType classifies simple argument expressions (literals, variables, fields, casts)
// so same-arity C# overloads (e.g. WriteField(int) vs WriteField(string)) can narrow cleanly.
func (e *csExtractor) inferArgType(n *gotreesitter.Node, owner int, scope string) string {
	if n == nil {
		return ""
	}
	lang := e.pt.Grammar
	if n.Type(lang) == "argument" {
		hasOut := false
		var expr *gotreesitter.Node
		for i := 0; i < n.ChildCount(); i++ {
			ch := n.Child(i)
			switch ch.Type(lang) {
			case "out":
				hasOut = true
			case "ref":
				// preserve ref prefix if helpful
			default:
				if ch.IsNamed() {
					expr = ch
				}
			}
		}
		inner := ""
		if expr != nil {
			inner = e.inferArgExprType(expr, owner, scope)
		}
		if hasOut {
			if inner != "" {
				return "out " + inner
			}
			return "out"
		}
		return inner
	}
	return e.inferArgExprType(n, owner, scope)
}

func (e *csExtractor) inferArgExprType(n *gotreesitter.Node, owner int, scope string) string {
	if n == nil {
		return ""
	}
	lang := e.pt.Grammar
	switch n.Type(lang) {
	case "string_literal", "verbatim_string_literal", "interpolated_string_expression", "raw_string_literal":
		return "string"
	case "character_literal":
		return "char"
	case "boolean_literal":
		return "bool"
	case "integer_literal":
		txt := strings.ToLower(e.pt.NodeText(n))
		if strings.HasSuffix(txt, "ul") {
			return "ulong"
		}
		if strings.HasSuffix(txt, "l") {
			return "long"
		}
		if strings.HasSuffix(txt, "u") {
			return "uint"
		}
		return "int"
	case "real_literal":
		txt := strings.ToLower(e.pt.NodeText(n))
		if strings.HasSuffix(txt, "f") {
			return "float"
		}
		if strings.HasSuffix(txt, "m") {
			return "decimal"
		}
		return "double"
	case "null_literal":
		return "null"
	case "object_creation_expression":
		return e.field(n, "type")
	case "cast_expression":
		return e.field(n, "type")
	case "default_expression":
		if t := e.field(n, "type"); t != "" {
			return t
		}
		txt := strings.TrimSpace(e.pt.NodeText(n))
		if strings.HasPrefix(txt, "default(") && strings.HasSuffix(txt, ")") {
			return strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(txt, "default("), ")"))
		}
	case "parenthesized_expression":
		if n.NamedChildCount() > 0 {
			return e.inferArgExprType(n.NamedChild(0), owner, scope)
		}
	case "postfix_unary_expression":
		if n.NamedChildCount() > 0 {
			return e.inferArgExprType(n.NamedChild(0), owner, scope)
		}
	case "declaration_expression":
		if typ := e.field(n, "type"); typ != "" && typ != "var" {
			return typ
		}
	case "identifier", "member_access_expression":
		return e.lookupLocalOrField(owner, scope, e.pt.NodeText(n))
	case "this_expression":
		if owner >= 0 {
			return e.out.Classes[owner].Name
		}
	case "invocation_expression":
		recv, callee, _, typeArgs := e.extractInvocationTarget(n.ChildByFieldName("function", lang))
		if (callee == "As" || callee == "BitCast") && len(typeArgs) >= 2 {
			return typeArgs[len(typeArgs)-1]
		}
		if callee != "" && recv == "" && owner >= 0 {
			cq := e.out.Classes[owner].QName
			if rt := e.callerReturns[csQualified(cq, callee)]; rt != "" {
				return rt
			}
		}
		if callee != "" {
			if recv != "" {
				return "@ret:" + recv + "." + callee
			}
			return "@ret:" + callee
		}
	case "binary_expression":
		if fn, _, _, ok := e.matchGenericCallBinary(n); ok {
			recv, callee, _, typeArgs := e.extractInvocationTarget(fn)
			if len(typeArgs) == 0 {
				if left := n.ChildByFieldName("left", lang); left != nil {
					if targ := left.ChildByFieldName("right", lang); targ != nil {
						typeArgs = csSplitCommaList(e.pt.NodeText(targ))
					}
				}
			}
			if (callee == "As" || callee == "BitCast") && len(typeArgs) >= 1 {
				return typeArgs[len(typeArgs)-1]
			}
			if callee != "" {
				if recv != "" {
					return "@ret:" + recv + "." + callee
				}
				return "@ret:" + callee
			}
		}
		if op := n.ChildByFieldName("operator", lang); op != nil {
			switch strings.TrimSpace(e.pt.NodeText(op)) {
			case "==", "!=", "<", ">", "<=", ">=", "&&", "||":
				return "bool"
			case "+", "-", "*", "/", "%", "&", "|", "^", "<<", ">>", ">>>":
				return "int"
			}
		}
	case "conditional_expression":
		if cons := n.ChildByFieldName("consequence", lang); cons != nil {
			if t := e.inferArgExprType(cons, owner, scope); t != "" {
				return t
			}
		}
		if alt := n.ChildByFieldName("alternative", lang); alt != nil {
			return e.inferArgExprType(alt, owner, scope)
		}
	case "lambda_expression", "anonymous_method_expression", "simple_lambda_expression", "parenthesized_lambda_expression":
		return "lambda"
	}
	return ""
}

func csArgInnerExpr(n *gotreesitter.Node, lang *gotreesitter.Language) (expr *gotreesitter.Node, hasOut bool) {
	if n == nil {
		return nil, false
	}
	if n.Type(lang) != "argument" {
		return n, false
	}
	for i := 0; i < n.ChildCount(); i++ {
		ch := n.Child(i)
		switch ch.Type(lang) {
		case "out":
			hasOut = true
		case "ref":
		default:
			if ch.IsNamed() {
				expr = ch
			}
		}
	}
	return expr, hasOut
}

func (e *csExtractor) collectArgs(argsNode *gotreesitter.Node, owner int, scope string) (uint16, []string) {
	if argsNode == nil {
		return 0, nil
	}
	lang := e.pt.Grammar
	var cnt uint16
	var types []string
	nChild := argsNode.NamedChildCount()
	for i := 0; i < nChild; i++ {
		ch := argsNode.NamedChild(i)
		switch ch.Type(lang) {
		case "argument":
			// Merge generic type-arg comma splits such as `out Unsafe.As<T, Guid>(ref value)`
			// that gotreesitter splits into `binary_expression(<)` ... `binary_expression(>)[T2, (...)]`.
			expr0, hasOut := csArgInnerExpr(ch, lang)
			if expr0 != nil && expr0.Type(lang) == "binary_expression" {
				if op := expr0.ChildByFieldName("operator", lang); op != nil && strings.TrimSpace(e.pt.NodeText(op)) == "<" {
					mergedIdx := -1
					lastType := ""
					for j := i + 1; j < nChild; j++ {
						nextExpr, _ := csArgInnerExpr(argsNode.NamedChild(j), lang)
						if nextExpr != nil && nextExpr.Type(lang) == "binary_expression" {
							if op2 := nextExpr.ChildByFieldName("operator", lang); op2 != nil && strings.TrimSpace(e.pt.NodeText(op2)) == ">" {
								r2 := nextExpr.ChildByFieldName("right", lang)
								if r2 != nil && (r2.Type(lang) == "parenthesized_expression" || r2.Type(lang) == "tuple_expression" || r2.Type(lang) == "argument_list") {
									mergedIdx = j
									lastType = strings.TrimSpace(e.pt.NodeText(nextExpr.ChildByFieldName("left", lang)))
									break
								}
							}
						}
					}
					if mergedIdx > i {
						cnt++
						// Determine if `As<..., LastType>` / `BitCast<..., LastType>` yields LastType directly.
						t := ""
						fnTxt := strings.TrimSpace(e.pt.NodeText(expr0.ChildByFieldName("left", lang)))
						if (fnTxt == "As" || strings.HasSuffix(fnTxt, ".As") || strings.HasSuffix(fnTxt, ".BitCast")) && lastType != "" {
							t = lastType
						}
						if hasOut {
							if t != "" {
								t = "out " + t
							} else {
								t = "out"
							}
						}
						types = append(types, t)
						i = mergedIdx
						continue
					}
				}
			}
			cnt++
			types = append(types, e.inferArgType(ch, owner, scope))
		default:
			// tuple_expression / parenthesized_expression recovery inside generic binary_expression
			if argsNode.Type(lang) == "tuple_expression" || argsNode.Type(lang) == "parenthesized_expression" {
				cnt++
				types = append(types, e.inferArgType(ch, owner, scope))
			}
		}
	}
	if cnt == 0 && argsNode.Type(lang) == "parenthesized_expression" {
		inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(e.pt.NodeText(argsNode)), "("), ")"))
		if inner != "" {
			cnt = 1
			if inner == "this" && owner >= 0 {
				types = append(types, e.out.Classes[owner].Name)
			} else if t := e.lookupLocalOrField(owner, scope, inner); t != "" {
				types = append(types, t)
			}
		}
	}
	return cnt, types
}

func (e *csExtractor) inferImplicitNewType(n *gotreesitter.Node, owner int, scope string) string {
	lang := e.pt.Grammar
	cur := n.Parent()
	for depth := 0; cur != nil && depth < 5; depth++ {
		switch cur.Type(lang) {
		case "variable_declarator":
			if p := cur.Parent(); p != nil && p.Type(lang) == "variable_declaration" {
				typ := e.field(p, "type")
				if typ != "" && typ != "var" {
					return csStripGenericSuffix(typ)
				}
			}
		case "assignment_expression":
			lhs := e.pt.NodeText(cur.ChildByFieldName("left", lang))
			if typ := e.lookupLocalOrField(owner, scope, lhs); typ != "" {
				return csStripGenericSuffix(typ)
			}
		case "cast_expression":
			if typ := e.field(cur, "type"); typ != "" {
				return csStripGenericSuffix(typ)
			}
		case "return_statement", "arrow_expression_clause":
			if typ := e.callerReturns[scope]; typ != "" {
				return csStripGenericSuffix(typ)
			}
		case "property_declaration":
			if typ := e.field(cur, "type"); typ != "" {
				return csStripGenericSuffix(typ)
			}
		}
		cur = cur.Parent()
	}
	return ""
}

func (e *csExtractor) hasCallsInside(n *gotreesitter.Node) bool {
	if n == nil {
		return false
	}
	lang := e.pt.Grammar
	switch n.Type(lang) {
	case "invocation_expression", "object_creation_expression", "implicit_object_creation_expression":
		return true
	case "binary_expression":
		if _, _, _, ok := e.matchGenericCallBinary(n); ok {
			return true
		}
	}
	for i := 0; i < n.NamedChildCount(); i++ {
		if e.hasCallsInside(n.NamedChild(i)) {
			return true
		}
	}
	return false
}

// matchGenericCallBinary recovers calls like `reader.Parse<DateTime>(ordinal)` or
// `CsvValue.Parse<T>(field, ...)` that gotreesitter's C# grammar parses as:
// binary_expression(>): [binary_expression(<)[fnExpr, typeArgs], parenthesized_expression/tuple_expression(args)]
func (e *csExtractor) matchGenericCallBinary(n *gotreesitter.Node) (fnNode, argsNode *gotreesitter.Node, hasTypeArgs bool, ok bool) {
	if n == nil || n.Type(e.pt.Grammar) != "binary_expression" {
		return nil, nil, false, false
	}
	lang := e.pt.Grammar
	op := n.ChildByFieldName("operator", lang)
	if op == nil || strings.TrimSpace(e.pt.NodeText(op)) != ">" {
		return nil, nil, false, false
	}
	left := n.ChildByFieldName("left", lang)
	right := n.ChildByFieldName("right", lang)
	if left == nil || right == nil || left.Type(lang) != "binary_expression" {
		return nil, nil, false, false
	}
	rt := right.Type(lang)
	if rt != "parenthesized_expression" && rt != "tuple_expression" && rt != "argument_list" {
		return nil, nil, false, false
	}
	leftOp := left.ChildByFieldName("operator", lang)
	if leftOp == nil || strings.TrimSpace(e.pt.NodeText(leftOp)) != "<" {
		return nil, nil, false, false
	}
	fn := left.ChildByFieldName("left", lang)
	typeArg := left.ChildByFieldName("right", lang)
	if fn == nil || typeArg == nil {
		return nil, nil, false, false
	}
	ft := fn.Type(lang)
	if ft != "identifier" && ft != "member_access_expression" && ft != "generic_name" {
		return nil, nil, false, false
	}
	typeTxt := strings.TrimSpace(e.pt.NodeText(typeArg))
	if typeTxt == "" || strings.ContainsAny(typeTxt, ";{}=\"") {
		return nil, nil, false, false
	}
	return fn, right, true, true
}

func csSplitCommaList(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	var out []string
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '<', '(', '[':
			depth++
		case '>', ')', ']':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				if part := strings.TrimSpace(s[start:i]); part != "" {
					out = append(out, part)
				}
				start = i + 1
			}
		}
	}
	if part := strings.TrimSpace(s[start:]); part != "" {
		out = append(out, part)
	}
	return out
}

func (e *csExtractor) extractInvocationTarget(fn *gotreesitter.Node) (recv, callee string, hasTypeArgs bool, typeArgs []string) {
	if fn == nil {
		return "", "", false, nil
	}
	lang := e.pt.Grammar
	switch fn.Type(lang) {
	case "member_access_expression":
		recv = e.receiver(fn.ChildByFieldName("expression", lang))
		nameNode := fn.ChildByFieldName("name", lang)
		if nameNode != nil && nameNode.Type(lang) == "generic_name" {
			hasTypeArgs = true
		}
		callee = e.pt.NodeText(nameNode)
		if callee == "" {
			callee = e.pt.NodeText(fn)
		}
	case "conditional_access_expression":
		if fn.NamedChildCount() >= 2 {
			recv = e.receiver(fn.NamedChild(0))
			callee = strings.TrimPrefix(strings.TrimSpace(e.pt.NodeText(fn.NamedChild(1))), ".")
		} else {
			callee = e.pt.NodeText(fn)
		}
	default:
		if fn.Type(lang) == "generic_name" {
			hasTypeArgs = true
		}
		callee = e.field(fn, "name")
		if callee == "" {
			callee = e.pt.NodeText(fn)
		}
	}
	if recv == "" {
		if qidx := strings.LastIndex(callee, "?."); qidx >= 0 {
			recv = strings.TrimSpace(callee[:qidx])
			callee = strings.TrimSpace(callee[qidx+2:])
		}
	}
	if base, rest, cut := strings.Cut(callee, "<"); cut {
		callee = base
		hasTypeArgs = true
		if before, ok := strings.CutSuffix(strings.TrimSpace(rest), ">"); ok {
			typeArgs = csSplitCommaList(before)
		}
	}
	callee = strings.TrimSpace(callee)
	return recv, callee, hasTypeArgs, typeArgs
}

func extractCSharpElementType(seqType string) string {
	seqType = strings.TrimSuffix(strings.TrimSpace(seqType), "?")
	if strings.HasSuffix(seqType, "[]") {
		return strings.TrimSuffix(seqType, "[]")
	}
	if outer, inner, ok := strings.Cut(seqType, "<"); ok && strings.HasSuffix(inner, ">") {
		switch strings.TrimSpace(outer) {
		case "IEnumerable", "IReadOnlyList", "IList", "List", "ICollection", "IReadOnlyCollection",
			"Span", "ReadOnlySpan", "Memory", "ReadOnlyMemory", "IAsyncEnumerable":
			return strings.TrimSpace(strings.TrimSuffix(inner, ">"))
		}
	}
	return ""
}

// Keep the enclosing class index rather than a pointer into the growing slice.
func (e *csExtractor) walk(n *gotreesitter.Node, ns string, owner int, caller string) {
	lang := e.pt.Grammar
	kind := n.Type(lang)
	name := e.field(n, "name")
	skipDecl := false
	switch kind {
	case "class_declaration", "struct_declaration", "interface_declaration", "record_declaration", "property_declaration", "method_declaration", "constructor_declaration", "local_function_statement":
		name = e.declName(n)
		if name == "" {
			return
		}
		if isCSKeyword(name) {
			skipDecl = true
		}
	case "indexer_declaration":
		name = "Item"
	case "operator_declaration":
		op := e.field(n, "operator")
		if op == "" {
			return
		}
		name = "operator " + op
	case "accessor_declaration":
		if caller == "" || name == "" {
			return
		}
		name = name + "_" + caller
	}
	start, end := NodeStartLine(n), NodeEndLine(n)
	if !skipDecl {
		switch kind {
		case "using_directive":
			if count := n.NamedChildCount(); count > 0 {
				e.out.Imports = append(e.out.Imports, parser.ParsedImport{Path: e.pt.NodeText(n.NamedChild(count - 1)), Alias: name, Line: start})
			}
			return
		case "namespace_declaration":
			// gotreesitter can parse `namespace X; ... class Y { ... }` natively as a
			// namespace_declaration whose name is `Y` and whose header contains `namespace X;`.
			header := e.pt.NodeText(n)
			if brace := strings.IndexByte(header, '{'); brace >= 0 {
				header = header[:brace]
			}
			if m := csSwallowedClassNSRe.FindStringSubmatch(header); m != nil && name != "" {
				ns = m[1]
				if e.out.Package == "" {
					e.out.Package = ns
				}
				clsKind := graph.KindClass
				switch m[2] {
				case "interface":
					clsKind = graph.KindInterface
				case "struct":
					clsKind = graph.KindStruct
				}
				cls := parser.ParsedClass{Name: name, QName: csQualified(ns, name), Kind: clsKind, StartLine: start, EndLine: end, CondTag: e.condTag(start)}
				var primaryParams []graph.Param
				for i := 0; i < n.NamedChildCount(); i++ {
					child := n.NamedChild(i)
					switch child.Type(lang) {
					case "base_list":
						for j := 0; j < child.NamedChildCount(); j++ {
							base := child.NamedChild(j)
							if base.Type(lang) != "comment" {
								cls.Bases = append(cls.Bases, e.pt.NodeText(base))
							}
						}
					case "parameter_list":
						primaryParams = e.params(child)
						for _, param := range primaryParams {
							cls.Fields = append(cls.Fields, parser.ParsedField{Name: param.Name, QName: csQualified(cls.QName, param.Name), Type: param.Type, StartLine: start})
							e.fieldTypes[csQualified(cls.QName, param.Name)] = param.Type
						}
					}
				}
				owner = len(e.out.Classes)
				e.out.Classes = append(e.out.Classes, cls)
				if len(primaryParams) > 0 {
					ctorQ := csQualified(cls.QName, name)
					e.callerReturns[ctorQ] = name
					e.recordParamsLocals(ctorQ, primaryParams)
					e.out.Functions = append(e.out.Functions, parser.ParsedFunction{
						Name:          name,
						QName:         ctorQ,
						Kind:          graph.KindFunction,
						ReceiverType:  name,
						IsMethod:      true,
						IsConstructor: true,
						StartLine:     start,
						EndLine:       end,
						Params:        primaryParams,
						ReturnType:    name,
						CondTag:       e.condTag(start),
					})
				}
				caller = ""
				break
			}
			if ns != name && !strings.HasSuffix(ns, "."+name) {
				if ns != "" {
					ns += "."
				}
				ns += name
			}
			if e.out.Package == "" {
				e.out.Package = ns
			}
		case "class_declaration", "struct_declaration", "interface_declaration", "record_declaration":
			scope := ns
			if owner >= 0 {
				scope = e.out.Classes[owner].QName
			}
			cls := parser.ParsedClass{Name: name, QName: csQualified(scope, name), Kind: graph.KindClass, StartLine: start, EndLine: end, CondTag: e.condTag(start)}
			if kind == "interface_declaration" {
				cls.Kind = graph.KindInterface
			}
			if kind == "struct_declaration" {
				cls.Kind = graph.KindStruct
			}
			var primaryParams []graph.Param
			for i := 0; i < n.NamedChildCount(); i++ {
				child := n.NamedChild(i)
				switch child.Type(lang) {
				case "base_list":
					for j := 0; j < child.NamedChildCount(); j++ {
						base := child.NamedChild(j)
						if base.Type(lang) != "comment" {
							cls.Bases = append(cls.Bases, e.pt.NodeText(base))
						}
					}
				case "parameter_list":
					primaryParams = e.params(child)
					for _, param := range primaryParams {
						cls.Fields = append(cls.Fields, parser.ParsedField{Name: param.Name, QName: csQualified(cls.QName, param.Name), Type: param.Type, StartLine: start})
						e.fieldTypes[csQualified(cls.QName, param.Name)] = param.Type
					}
				}
			}
			owner = len(e.out.Classes)
			e.out.Classes = append(e.out.Classes, cls)
			if len(primaryParams) > 0 {
				ctorQ := csQualified(cls.QName, name)
				e.callerReturns[ctorQ] = name
				e.recordParamsLocals(ctorQ, primaryParams)
				e.out.Functions = append(e.out.Functions, parser.ParsedFunction{
					Name:          name,
					QName:         ctorQ,
					Kind:          graph.KindFunction,
					ReceiverType:  name,
					IsMethod:      true,
					IsConstructor: true,
					StartLine:     start,
					EndLine:       end,
					Params:        primaryParams,
					ReturnType:    name,
					CondTag:       e.condTag(start),
				})
			}
			caller = ""
		case "property_declaration", "indexer_declaration":
			propType := e.field(n, "type")
			var idxParams []graph.Param
			if kind == "indexer_declaration" {
				for i := 0; i < n.NamedChildCount(); i++ {
					ch := n.NamedChild(i)
					if ch.Type(lang) == "bracketed_parameter_list" {
						idxParams = e.params(ch)
						break
					}
				}
			}
			if owner >= 0 && kind == "property_declaration" {
				c := &e.out.Classes[owner]
				c.Fields = append(c.Fields, parser.ParsedField{Name: name, QName: csQualified(c.QName, name), Type: propType, StartLine: start, EndLine: end})
				e.fieldTypes[csQualified(c.QName, name)] = propType
			}
			for i := 0; i < n.NamedChildCount(); i++ {
				child := n.NamedChild(i)
				switch child.Type(lang) {
				case "accessor_list":
					if owner >= 0 {
						getterQ := csQualified(e.out.Classes[owner].QName, "get_"+name)
						e.callerReturns[getterQ] = propType
						e.recordParamsLocals(getterQ, idxParams)
					}
					e.walk(child, ns, owner, name)
				case "arrow_expression_clause":
					if owner >= 0 {
						c := e.out.Classes[owner]
						getterName := "get_" + name
						getterQName := csQualified(c.QName, getterName)
						e.out.Functions = append(e.out.Functions, parser.ParsedFunction{
							Name:         getterName,
							QName:        getterQName,
							Kind:         graph.KindFunction,
							ReceiverType: c.Name,
							IsMethod:     true,
							StartLine:    start,
							EndLine:      end,
							Params:       idxParams,
							ReturnType:   propType,
							CondTag:      e.condTag(start),
						})
						e.callerReturns[getterQName] = propType
						e.recordParamsLocals(getterQName, idxParams)
						e.walk(child, ns, owner, getterQName)
					}
				case "equals_value_clause", "implicit_object_creation_expression", "object_creation_expression", "invocation_expression":
					if owner >= 0 && e.hasCallsInside(child) {
						c := e.out.Classes[owner]
						initQName := csQualified(c.QName, ".init_"+name)
						seenKey := fmt.Sprintf("%s|%d", initQName, start)
						if !e.fieldInitSeen[seenKey] {
							e.fieldInitSeen[seenKey] = true
							e.out.Functions = append(e.out.Functions, parser.ParsedFunction{
								Name:          c.Name,
								QName:         initQName,
								Kind:          graph.KindFunction,
								ReceiverType:  c.Name,
								IsMethod:      true,
								IsConstructor: true,
								StartLine:     start,
								EndLine:       end,
								ReturnType:    c.Name,
								CondTag:       e.condTag(start),
							})
						}
						e.walk(child, ns, owner, initQName)
					}
				}
			}
			return
		case "variable_declaration":
			typ := e.field(n, "type")
			for i := 0; i < n.NamedChildCount(); i++ {
				v := n.NamedChild(i)
				if v.Type(lang) != "variable_declarator" {
					continue
				}
				id := e.declName(v)
				if id == "" {
					continue
				}
				if caller != "" {
					local := parser.ParsedLocalVar{Name: id, ScopeQName: caller, ExplicitType: typ, Line: NodeStartLine(v)}
					if typ == "var" {
						local.ExplicitType = ""
						if v.NamedChildCount() > 1 {
							rhs := v.NamedChild(v.NamedChildCount() - 1)
							awaited := false
							for rhs != nil && rhs.NamedChildCount() > 0 && (rhs.Type(lang) == "parenthesized_expression" || rhs.Type(lang) == "postfix_unary_expression" || rhs.Type(lang) == "await_expression") {
								if rhs.Type(lang) == "await_expression" {
									awaited = true
								}
								rhs = rhs.NamedChild(rhs.NamedChildCount() - 1)
							}
							if awaited {
								// Mark an awaited initializer so the resolver can unwrap
								// Task<T>/ValueTask<T> to T (#144 Track A).
								local.DestructuredProp = "await"
							}
							if rhs != nil {
								switch rhs.Type(lang) {
								case "object_creation_expression":
									local.ExplicitType = e.field(rhs, "type")
								case "cast_expression":
									local.ExplicitType = e.field(rhs, "type")
								case "as_expression":
									local.ExplicitType = e.pt.NodeText(rhs.ChildByFieldName("right", lang))
								case "invocation_expression":
									recv, callee, _, typeArgs := e.extractInvocationTarget(rhs.ChildByFieldName("function", lang))
									if (callee == "As" || callee == "BitCast") && len(typeArgs) >= 1 {
										local.ExplicitType = typeArgs[len(typeArgs)-1]
									} else {
										local.InitReceiver = recv
										local.InitCallee = callee
									}
								case "conditional_expression":
									// Look through `cond ? expr : default` for an invocation/new/cast.
									for _, side := range []*gotreesitter.Node{rhs.ChildByFieldName("consequence", lang), rhs.ChildByFieldName("alternative", lang)} {
										if side != nil && side.Type(lang) == "invocation_expression" {
											recv, callee, _, _ := e.extractInvocationTarget(side.ChildByFieldName("function", lang))
											local.InitReceiver = recv
											local.InitCallee = callee
											break
										} else if side != nil && side.Type(lang) == "object_creation_expression" {
											local.ExplicitType = e.field(side, "type")
											break
										}
									}
								case "member_access_expression", "identifier":
									if resolved := e.lookupLocalOrField(owner, caller, e.pt.NodeText(rhs)); resolved != "" {
										local.ExplicitType = resolved
									} else {
										local.InitAlias = e.pt.NodeText(rhs)
									}
								default:
									if t := e.inferArgExprType(rhs, owner, caller); t != "" && !strings.HasPrefix(t, "@") {
										local.ExplicitType = t
									}
								}
							}
						}
					}
					e.setLocalType(caller, id, local.ExplicitType)
					e.out.LocalVars = append(e.out.LocalVars, local)
				} else if owner >= 0 {
					c := &e.out.Classes[owner]
					c.Fields = append(c.Fields, parser.ParsedField{Name: id, QName: csQualified(c.QName, id), Type: typ, StartLine: start, EndLine: end})
					e.fieldTypes[csQualified(c.QName, id)] = typ
					if e.hasCallsInside(v) {
						initQName := csQualified(c.QName, ".init_"+id)
						seenKey := fmt.Sprintf("%s|%d", initQName, start)
						if !e.fieldInitSeen[seenKey] {
							e.fieldInitSeen[seenKey] = true
							e.out.Functions = append(e.out.Functions, parser.ParsedFunction{
								Name:          c.Name,
								QName:         initQName,
								Kind:          graph.KindFunction,
								ReceiverType:  c.Name,
								IsMethod:      true,
								IsConstructor: true,
								StartLine:     start,
								EndLine:       end,
								ReturnType:    c.Name,
							})
						}
						e.walk(v, ns, owner, initQName)
					}
				}
			}
			if caller == "" && owner >= 0 {
				return
			}
		case "foreach_statement", "for_each_statement":
			if caller != "" {
				varName := e.field(n, "left")
				if varName == "" {
					varName = e.declName(n)
				}
				typ := e.field(n, "type")
				right := n.ChildByFieldName("right", lang)
				if n.NamedChildCount() >= 3 {
					if typ == "" {
						typ = strings.TrimSpace(e.pt.NodeText(n.NamedChild(0)))
					}
					if varName == "" && n.NamedChild(1).Type(lang) == "identifier" {
						varName = strings.TrimSpace(e.pt.NodeText(n.NamedChild(1)))
					}
					if right == nil && n.NamedChildCount() >= 4 {
						right = n.NamedChild(n.NamedChildCount() - 2)
					}
				}
				if varName != "" {
					if typ == "var" || typ == "" {
						if right != nil {
							if seqTyp := e.lookupLocalOrField(owner, caller, e.pt.NodeText(right)); seqTyp != "" {
								typ = extractCSharpElementType(seqTyp)
							}
						}
					}
					if typ != "" && typ != "var" {
						e.setLocalType(caller, varName, typ)
						e.out.LocalVars = append(e.out.LocalVars, parser.ParsedLocalVar{
							Name:         varName,
							ScopeQName:   caller,
							ExplicitType: typ,
							Line:         start,
						})
					}
				}
			}
		case "declaration_expression", "declaration_pattern":
			if caller != "" {
				typ := e.field(n, "type")
				id := e.declName(n)
				if id == "" {
					for i := 0; i < n.NamedChildCount(); i++ {
						ch := n.NamedChild(i)
						if ch.Type(lang) == "single_variable_designation" {
							id = strings.TrimSpace(e.pt.NodeText(ch))
							break
						}
					}
				}
				if id != "" && typ != "" && typ != "var" {
					e.setLocalType(caller, id, typ)
					e.out.LocalVars = append(e.out.LocalVars, parser.ParsedLocalVar{
						Name:         id,
						ScopeQName:   caller,
						ExplicitType: typ,
						Line:         start,
					})
				}
			}
		case "is_pattern_expression":
			if caller != "" {
				exprNode := n.ChildByFieldName("expression", lang)
				patNode := n.ChildByFieldName("pattern", lang)
				if exprNode == nil && n.NamedChildCount() >= 2 {
					exprNode = n.NamedChild(0)
				}
				if patNode == nil && n.NamedChildCount() >= 2 {
					patNode = n.NamedChild(1)
				}
				if exprNode != nil && patNode != nil {
					exprTxt := e.pt.NodeText(exprNode)
					exprTyp := e.lookupLocalOrField(owner, caller, exprTxt)
					var id string
					for i := patNode.NamedChildCount() - 1; i >= 0; i-- {
						ch := patNode.NamedChild(i)
						if ch.Type(lang) == "identifier" || ch.Type(lang) == "single_variable_designation" {
							id = strings.TrimSpace(e.pt.NodeText(ch))
							break
						}
					}
					if id != "" {
						if exprTyp != "" {
							e.setLocalType(caller, id, exprTyp)
							e.out.LocalVars = append(e.out.LocalVars, parser.ParsedLocalVar{
								Name:         id,
								ScopeQName:   caller,
								ExplicitType: exprTyp,
								Line:         start,
							})
						} else if exprTxt != "" {
							e.out.LocalVars = append(e.out.LocalVars, parser.ParsedLocalVar{
								Name:       id,
								ScopeQName: caller,
								InitAlias:  exprTxt,
								Line:       start,
							})
						}
					}
				}
			}
		case "method_declaration", "constructor_declaration", "accessor_declaration", "operator_declaration", "local_function_statement":
			if owner < 0 {
				return
			}
			c := e.out.Classes[owner]
			scope := c.QName
			if kind == "local_function_statement" && caller != "" {
				scope = caller
			}
			caller = csQualified(scope, name)
			ps := e.params(n.ChildByFieldName("parameters", lang))
			retType := e.field(n, "returns")
			if kind == "constructor_declaration" && retType == "" {
				retType = c.Name
			}
			e.callerReturns[caller] = retType
			e.recordParamsLocals(caller, ps)
			var typeParams, typeConstraints []string
			for i := 0; i < n.NamedChildCount(); i++ {
				ch := n.NamedChild(i)
				switch ch.Type(lang) {
				case "type_parameter_list":
					for j := 0; j < ch.NamedChildCount(); j++ {
						tp := strings.TrimSpace(e.pt.NodeText(ch.NamedChild(j)))
						if tp != "" {
							typeParams = append(typeParams, tp)
						}
					}
				case "type_parameter_constraints_clause", "type_parameter_constraint_clause":
					typeConstraints = append(typeConstraints, e.extractConstraints(ch, caller, start)...)
				}
			}
			e.out.Functions = append(e.out.Functions, parser.ParsedFunction{
				Name:                 name,
				QName:                caller,
				Kind:                 graph.KindFunction,
				ReceiverType:         c.Name,
				IsMethod:             true,
				IsConstructor:        kind == "constructor_declaration",
				StartLine:            start,
				EndLine:              end,
				Params:               ps,
				ReturnType:           retType,
				TypeParams:           typeParams,
				TypeParamConstraints: typeConstraints,
				CondTag:              e.condTag(start),
			})
		case "lambda_expression", "simple_lambda_expression", "parenthesized_lambda_expression":
			if caller != "" {
				e.extractLambdaParams(n, owner, caller, start)
			}
		case "invocation_expression", "object_creation_expression":
			if caller != "" {
				call := parser.ParsedCall{
					CallerQName:   caller,
					Line:          start,
					Col:           NodeStartCol(n),
					IsConstructor: kind == "object_creation_expression",
					CondTag:       e.condTag(start),
				}
				if call.IsConstructor {
					rawType := e.field(n, "type")
					call.CalleeName = csStripGenericSuffix(rawType)
					if _, rest, ok := strings.Cut(rawType, "<"); ok {
						if before, ok2 := strings.CutSuffix(strings.TrimSpace(rest), ">"); ok2 {
							ta := csSplitCommaList(before)
							call.TypeArgCount = uint8(len(ta))
							call.TypeArgNames = ta
							call.HasTypeArgs = len(ta) > 0
						}
					}
				} else if fn := n.ChildByFieldName("function", lang); fn != nil {
					var typeArgs []string
					call.ReceiverName, call.CalleeName, call.HasTypeArgs, typeArgs = e.extractInvocationTarget(fn)
					call.IsMethodCall = call.ReceiverName != ""
					call.TypeArgCount = uint8(len(typeArgs))
					call.TypeArgNames = typeArgs
				}
				call.ArgumentCount, call.ArgTypes = e.collectArgs(e.argsNode(n), owner, caller)
				if !call.IsConstructor && call.ReceiverName == "" && call.CalleeName == "nameof" {
					return
				}
				if call.CalleeName != "" {
					e.out.Calls = append(e.out.Calls, call)
				}
			}
		case "implicit_object_creation_expression":
			if caller != "" {
				if targetType := e.inferImplicitNewType(n, owner, caller); targetType != "" {
					cnt, argTypes := e.collectArgs(e.argsNode(n), owner, caller)
					e.out.Calls = append(e.out.Calls, parser.ParsedCall{
						CallerQName:   caller,
						CalleeName:    targetType,
						Line:          start,
						Col:           NodeStartCol(n),
						ArgumentCount: cnt,
						ArgTypes:      argTypes,
						IsConstructor: true,
						CondTag:       e.condTag(start),
					})
				}
			}
		case "binary_expression":
			if caller != "" {
				if fn, argsNode, hasTypeArgs, ok := e.matchGenericCallBinary(n); ok {
					recv, callee, _, typeArgs := e.extractInvocationTarget(fn)
					if len(typeArgs) == 0 {
						if left := n.ChildByFieldName("left", lang); left != nil {
							if targ := left.ChildByFieldName("right", lang); targ != nil {
								typeArgs = csSplitCommaList(e.pt.NodeText(targ))
							}
						}
					}
					if callee != "" && !(recv == "" && callee == "nameof") {
						cnt, argTypes := e.collectArgs(argsNode, owner, caller)
						e.out.Calls = append(e.out.Calls, parser.ParsedCall{
							CallerQName:   caller,
							ReceiverName:  recv,
							CalleeName:    callee,
							IsMethodCall:  recv != "",
							HasTypeArgs:   hasTypeArgs,
							TypeArgCount:  uint8(len(typeArgs)),
							TypeArgNames:  typeArgs,
							Line:          start,
							Col:           NodeStartCol(n),
							ArgumentCount: cnt,
							ArgTypes:      argTypes,
							CondTag:       e.condTag(start),
						})
						// Walk arguments inside right side so nested calls inside args are also extracted.
						e.walk(argsNode, ns, owner, caller)
						return
					}
				}
			}
		}
	}
	for i := 0; i < n.NamedChildCount(); i++ {
		child := n.NamedChild(i)
		if child.Type(lang) == "file_scoped_namespace_declaration" {
			ns = e.field(child, "name")
			e.out.Package = ns
			continue
		}
		e.walk(child, ns, owner, caller)
	}
}

// Normalize chained invocations using the syntax tree. A dot inside a LINQ
// predicate (e.g. x.Id) is not a separator in the receiver chain.
func (e *csExtractor) receiver(n *gotreesitter.Node) string {
	if n == nil {
		return ""
	}
	lang := e.pt.Grammar
	if n.Type(lang) == "invocation_expression" {
		fn := n.ChildByFieldName("function", lang)
		if fn != nil && fn.Type(lang) == "member_access_expression" {
			return e.receiver(fn.ChildByFieldName("expression", lang)) + "." + e.field(fn, "name") + "()"
		}
	}
	return e.pt.NodeText(n)
}

func csDelegateParamTypes(retType string) []string {
	retType = strings.TrimSpace(retType)
	outer, inner, ok := strings.Cut(retType, "<")
	if !ok {
		return nil
	}
	before, ok := strings.CutSuffix(strings.TrimSpace(inner), ">")
	if !ok {
		return nil
	}
	parts := csSplitCommaList(before)
	outer = strings.TrimSpace(outer)
	if idx := strings.LastIndexByte(outer, '.'); idx >= 0 {
		outer = outer[idx+1:]
	}
	switch outer {
	case "Action":
		return parts
	case "Func":
		if len(parts) > 1 {
			return parts[:len(parts)-1]
		}
	}
	return nil
}

func (e *csExtractor) extractLambdaParams(n *gotreesitter.Node, owner int, caller string, start uint32) {
	if n == nil || caller == "" {
		return
	}
	lang := e.pt.Grammar
	var params []graph.Param
	if pl := n.ChildByFieldName("parameters", lang); pl != nil {
		if pl.Type(lang) == "parameter_list" {
			params = e.params(pl)
		} else if pl.Type(lang) == "identifier" {
			params = []graph.Param{{Name: strings.TrimSpace(e.pt.NodeText(pl))}}
		}
	}
	if len(params) == 0 {
		for i := 0; i < n.NamedChildCount(); i++ {
			ch := n.NamedChild(i)
			switch ch.Type(lang) {
			case "parameter_list":
				params = e.params(ch)
			case "parameter":
				params = append(params, graph.Param{Name: e.declName(ch), Type: e.field(ch, "type")})
			case "implicit_parameter", "identifier":
				if len(params) == 0 {
					params = append(params, graph.Param{Name: strings.TrimSpace(e.pt.NodeText(ch))})
				}
			}
			if len(params) > 0 {
				break
			}
		}
	}
	if len(params) == 0 {
		return
	}

	// Explicit parameter types win immediately.
	var retDel []string
	var invRecv, invCallee string
	var invArgIdx = -1
	var siblingThisType string
	cur := n.Parent()
	for depth := 0; cur != nil && depth < 4; depth++ {
		switch cur.Type(lang) {
		case "arrow_expression_clause", "return_statement":
			retDel = csDelegateParamTypes(e.callerReturns[caller])
		case "argument":
			argList := cur.Parent()
			if argList != nil && argList.Type(lang) == "argument_list" {
				argPos := 0
				hasThisSibling := false
				for i := 0; i < argList.NamedChildCount(); i++ {
					a := argList.NamedChild(i)
					if a == cur {
						invArgIdx = argPos
					} else if strings.TrimSpace(e.pt.NodeText(a)) == "this" {
						hasThisSibling = true
					}
					if a.Type(lang) == "argument" {
						argPos++
					}
				}
				if hasThisSibling && owner >= 0 {
					siblingThisType = e.out.Classes[owner].Name
				}
				if inv := argList.Parent(); inv != nil && inv.Type(lang) == "invocation_expression" {
					invRecv, invCallee, _, _ = e.extractInvocationTarget(inv.ChildByFieldName("function", lang))
				}
			}
		}
		if len(retDel) > 0 || invArgIdx >= 0 {
			break
		}
		cur = cur.Parent()
	}

	for pIdx, p := range params {
		if p.Name == "" {
			continue
		}
		typ := strings.TrimSpace(p.Type)
		if typ == "" && pIdx < len(retDel) {
			typ = retDel[pIdx]
		}
		if typ == "" && siblingThisType != "" && pIdx == 0 {
			typ = siblingThisType
		}
		if typ != "" {
			e.setLocalType(caller, p.Name, typ)
			e.out.LocalVars = append(e.out.LocalVars, parser.ParsedLocalVar{
				Name:         p.Name,
				ScopeQName:   caller,
				ExplicitType: typ,
				Line:         start,
			})
		} else if invCallee != "" && invArgIdx >= 0 {
			e.out.LocalVars = append(e.out.LocalVars, parser.ParsedLocalVar{
				Name:             p.Name,
				ScopeQName:       caller,
				InitReceiver:     invRecv,
				InitCallee:       invCallee,
				DestructuredProp: fmt.Sprintf("lambda:%d:%d", invArgIdx, pIdx),
				Line:             start,
			})
		}
	}
}

func (e *csExtractor) extractConstraints(n *gotreesitter.Node, caller string, start uint32) []string {
	if n == nil || caller == "" {
		return nil
	}
	lang := e.pt.Grammar
	var tp string
	var out []string
	for i := 0; i < n.NamedChildCount(); i++ {
		ch := n.NamedChild(i)
		switch ch.Type(lang) {
		case "identifier":
			if tp == "" {
				tp = strings.TrimSpace(e.pt.NodeText(ch))
			}
		case "type_constraint", "type_parameter_constraint":
			ct := strings.TrimSpace(e.pt.NodeText(ch))
			switch ct {
			case "", "struct", "class", "notnull", "unmanaged", "new()", "class?", "default":
				continue
			}
			ct = csStripGenericSuffix(ct)
			if tp != "" && ct != "" {
				out = append(out, ct)
				e.setLocalType(caller, tp, ct)
				e.setLocalType(caller, "default("+tp+")", ct)
				e.out.LocalVars = append(e.out.LocalVars, parser.ParsedLocalVar{
					Name:         "default(" + tp + ")",
					ScopeQName:   caller,
					ExplicitType: ct,
					Line:         start,
				})
				if m, ok := e.localTypes[caller]; ok {
					for pName, pType := range m {
						if pType == tp {
							e.setLocalType(caller, pName, ct)
							e.out.LocalVars = append(e.out.LocalVars, parser.ParsedLocalVar{
								Name:         pName,
								ScopeQName:   caller,
								ExplicitType: ct,
								Line:         start,
							})
						}
					}
				}
			}
		}
	}
	return out
}
