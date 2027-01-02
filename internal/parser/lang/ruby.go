package lang

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/odvcencio/gotreesitter"
	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
)

const (
	rubyLanguage           = "ruby"
	rubyBareIdentQualifier = "<ruby-bare-ident>"
)

// RubyParser extracts modules, classes, methods, imports, mixins, and calls
// from Ruby source files.
type RubyParser struct {
	mgr *treesitter.Manager
}

// NewRubyParser constructs a Ruby LanguageParser backed by mgr.
func NewRubyParser(mgr *treesitter.Manager) (*RubyParser, error) {
	if mgr == nil {
		return nil, ErrNilTreeSitterManager
	}
	return &RubyParser{mgr: mgr}, nil
}

// RegisterRuby creates a RubyParser backed by mgr and registers it into reg.
func RegisterRuby(reg *parser.Registry, mgr *treesitter.Manager) (*RubyParser, error) {
	if reg == nil {
		return nil, fmt.Errorf("%w: nil registry", parser.ErrInvalidParser)
	}
	rp, err := NewRubyParser(mgr)
	if err != nil {
		return nil, err
	}
	if err := reg.Register(rp); err != nil {
		return nil, err
	}
	return rp, nil
}

// Language returns the canonical language name ("ruby").
func (p *RubyParser) Language() string {
	return rubyLanguage
}

// Extensions returns the file extensions handled by RubyParser.
func (p *RubyParser) Extensions() []string {
	return []string{".rb"}
}

// Parse parses a Ruby source file and returns its extracted symbols and calls.
func (p *RubyParser) Parse(ctx context.Context, path string, source []byte) (*parser.ParsedFile, error) {
	if p == nil || p.mgr == nil {
		return nil, ErrNilTreeSitterManager
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	pt, err := p.mgr.ParseContext(ctx, rubyLanguage, source)
	if err != nil {
		return nil, err
	}
	defer pt.Release()

	scope := DeriveModuleScope(path, "")
	out := &parser.ParsedFile{
		Path:        path,
		Language:    rubyLanguage,
		Package:     scope,
		ContentHash: ComputeContentHash(source),
		LineCount:   CountLines(source),
	}
	root := pt.RootNode()
	if root == nil {
		return out, nil
	}
	if pt.HasError() {
		out.HasSyntaxErrors = true
		out.ParseErrors = CollectSyntaxErrors(root, pt.Grammar, maxCollectedSyntaxErrors)
	}

	if scope == "" {
		scope = "<module>"
	}
	extractor := rubyExtractor{
		src:          source,
		lines:        strings.Split(string(source), "\n"),
		lang:         pt.Grammar,
		out:          out,
		moduleCaller: JoinQName(scope, "<module>"),
	}
	extractor.walk(root, scope, extractor.moduleCaller, -1, false, "")
	return out, nil
}

type rubyExtractor struct {
	src          []byte
	lines        []string
	lang         *gotreesitter.Language
	out          *parser.ParsedFile
	moduleCaller string
	localScopes  []map[string]bool
	declaredFns  map[string]bool
}

func (e *rubyExtractor) walk(node *gotreesitter.Node, scopeQName, callerQName string, classIndex int, classBody bool, singletonReceiver string) {
	if node == nil {
		return
	}

	switch node.Type(e.lang) {
	case "class", "module":
		e.extractType(node, scopeQName)
		return
	case "singleton_class":
		body := node.ChildByFieldName("body", e.lang)
		value := node.ChildByFieldName("value", e.lang)
		receiver := ""
		if value != nil {
			receiver = CollapseWhitespace(value.Text(e.src))
		}
		e.walk(body, scopeQName, callerQName, classIndex, true, receiver)
		return
	case "method", "singleton_method":
		e.extractMethod(node, scopeQName, classIndex, singletonReceiver)
		return
	case "do_block", "block":
		paramsNode := node.ChildByFieldName("parameters", e.lang)
		e.pushRubyScope(extractRubyParamNames(paramsNode, e.src, e.lang))
		for i := 0; i < node.NamedChildCount(); i++ {
			child := node.NamedChild(i)
			if paramsNode != nil && child == paramsNode {
				continue
			}
			e.walk(child, scopeQName, callerQName, classIndex, false, "")
		}
		e.popRubyScope()
		return
	case "assignment", "operator_assignment":
		e.recordAssignment(node, callerQName)
		e.recordAssignedLocalNames(node)
		left := node.ChildByFieldName("left", e.lang)
		right := node.ChildByFieldName("right", e.lang)
		isCompound := node.Type(e.lang) == "operator_assignment"
		if left != nil {
			switch left.Type(e.lang) {
			case "identifier":
				// Local variable assignment: skip LHS identifier so it is not treated as a call.
			case "call":
				e.recordSetterCall(left, callerQName, NodeStartLine(node))
				if isCompound {
					e.recordCall(left, scopeQName, callerQName, classIndex, classBody, singletonReceiver)
				}
				e.walkCallChildrenExceptMethod(left, scopeQName, callerQName, classIndex, classBody, singletonReceiver)
			case "element_reference":
				if isCompound {
					e.recordElementReferenceCall(left, callerQName, "[]")
				}
				e.recordElementReferenceCall(left, callerQName, "[]=")
				e.walkElementReferenceChildren(left, scopeQName, callerQName, classIndex, classBody, singletonReceiver)
			default:
				e.walk(left, scopeQName, callerQName, classIndex, classBody, singletonReceiver)
			}
		}
		if right != nil {
			e.walk(right, scopeQName, callerQName, classIndex, classBody, singletonReceiver)
		}
		return
	case "element_reference":
		e.recordElementReferenceCall(node, callerQName, "[]")
		e.walkElementReferenceChildren(node, scopeQName, callerQName, classIndex, classBody, singletonReceiver)
		return
	case "super", "zsuper":
		if methodName := rubyMethodNameFromQName(callerQName); methodName != "" && callerQName != e.moduleCaller {
			args := node.ChildByFieldName("arguments", e.lang)
			e.out.Calls = append(e.out.Calls, parser.ParsedCall{
				CallerQName:   callerQName,
				CalleeName:    methodName,
				ReceiverName:  "super",
				Line:          NodeStartLine(node),
				Col:           NodeStartCol(node),
				ArgumentCount: countRubyArguments(args),
				IsMethodCall:  true,
			})
			if args != nil {
				e.walk(args, scopeQName, callerQName, classIndex, false, "")
			}
		}
		return
	case "exception_variable":
		e.recordRubyPatternNames(node)
		return
	case "alias":
		if classIndex >= 0 {
			nameNode := node.ChildByFieldName("name", e.lang)
			if nameNode != nil {
				if aliasName := strings.TrimSpace(nameNode.Text(e.src)); aliasName != "" {
					e.addSyntheticMethod(scopeQName, classIndex, singletonReceiver, aliasName, NodeStartLine(node), NodeEndLine(node))
				}
			}
		}
		return
	case "call":
		e.recordCall(node, scopeQName, callerQName, classIndex, classBody, singletonReceiver)
		e.walkCallChildrenExceptMethod(node, scopeQName, callerQName, classIndex, classBody, singletonReceiver)
		return
	case "identifier":
		if callerQName != "" && callerQName != e.moduleCaller {
			name := strings.TrimSpace(node.Text(e.src))
			if name != "" && !e.isShadowed(name) {
				e.out.Calls = append(e.out.Calls, parser.ParsedCall{
					CallerQName: callerQName,
					CalleeName:  name,
					Qualifier:   rubyBareIdentQualifier,
					Line:        NodeStartLine(node),
					Col:         NodeStartCol(node),
				})
			}
		}
		return
	}

	for i := 0; i < node.NamedChildCount(); i++ {
		e.walk(node.NamedChild(i), scopeQName, callerQName, classIndex, classBody, singletonReceiver)
	}
}

func (e *rubyExtractor) extractType(node *gotreesitter.Node, scopeQName string) {
	nameNode := node.ChildByFieldName("name", e.lang)
	if nameNode == nil {
		return
	}
	name := rubyConstantName(nameNode, e.src, e.lang)
	if name == "" {
		return
	}

	qname := rubyTypeQName(scopeQName, name)
	kind := graph.KindClass
	if node.Type(e.lang) == "module" {
		kind = graph.KindModule
	}
	cls := parser.ParsedClass{
		Name:      lastRubyConstant(name),
		QName:     qname,
		Kind:      kind,
		StartLine: NodeStartLine(node),
		EndLine:   NodeEndLine(node),
		Exported:  true,
	}
	if superclass := node.ChildByFieldName("superclass", e.lang); superclass != nil {
		for i := 0; i < superclass.NamedChildCount(); i++ {
			if base := rubyConstantName(superclass.NamedChild(i), e.src, e.lang); base != "" {
				cls.Bases = append(cls.Bases, base)
			}
		}
	}
	e.out.Classes = append(e.out.Classes, cls)
	classIndex := len(e.out.Classes) - 1
	body := node.ChildByFieldName("body", e.lang)
	e.walk(body, qname, qname, classIndex, true, "")
}

func (e *rubyExtractor) extractMethod(node *gotreesitter.Node, scopeQName string, classIndex int, singletonReceiver string) {
	nameNode := node.ChildByFieldName("name", e.lang)
	if nameNode == nil {
		return
	}
	name := strings.TrimSpace(nameNode.Text(e.src))
	if name == "" {
		return
	}

	isSingletonMethod := node.Type(e.lang) == "singleton_method"
	receiver := ""
	if isSingletonMethod {
		if object := node.ChildByFieldName("object", e.lang); object != nil {
			receiver = CollapseWhitespace(object.Text(e.src))
		}
	} else if singletonReceiver != "" {
		receiver = singletonReceiver
	}

	isMethod := classIndex >= 0 || isSingletonMethod || singletonReceiver != ""
	receiverType := ""
	if classIndex >= 0 {
		receiverType = e.out.Classes[classIndex].Name
	}
	if receiver == "" && classIndex >= 0 {
		receiver = "self"
	}
	if receiver == "self" && receiverType == "" {
		receiverType = lastRubyConstant(scopeQName)
	}

	qname := JoinQName(scopeQName, name)
	if isSingletonMethod && receiver != "" && receiver != "self" {
		if lastRubyConstant(receiver) == lastRubyConstant(scopeQName) {
			qname = JoinQName(scopeQName, name)
		} else {
			qname = rubyTypeQName(scopeQName, receiver) + "::" + name
		}
	} else if singletonReceiver != "" && singletonReceiver != "self" {
		qname = rubyTypeQName(scopeQName, singletonReceiver) + "::" + name
	}
	// Singleton and instance methods with the same name currently share a QName.
	params := extractRubyParams(node.ChildByFieldName("parameters", e.lang), e.src, e.lang)
	var decorators []string
	if isSingletonMethod || singletonReceiver != "" {
		decorators = append(decorators, "ruby:singleton")
	}
	paramTypes, returnType := e.extractCommentTypes(NodeStartLine(node))
	for i := range params {
		if tName, ok := paramTypes[params[i].Name]; ok && params[i].Type == "" {
			params[i].Type = tName
		}
	}
	fn := parser.ParsedFunction{
		Name:          name,
		QName:         qname,
		Kind:          graph.KindFunction,
		Receiver:      receiver,
		ReceiverType:  receiverType,
		StartLine:     NodeStartLine(node),
		EndLine:       NodeEndLine(node),
		Params:        params,
		ReturnType:    returnType,
		Signature:     formatRubySignature(name, params),
		Exported:      !strings.HasPrefix(name, "_"),
		IsMethod:      isMethod,
		IsConstructor: isMethod && name == "initialize",
		Decorators:    decorators,
	}
	e.out.Functions = append(e.out.Functions, fn)
	if e.declaredFns == nil {
		e.declaredFns = make(map[string]bool)
	}
	e.declaredFns[qname] = true
	if body := node.ChildByFieldName("body", e.lang); body != nil {
		paramNames := make(map[string]bool, len(params))
		for _, p := range params {
			paramNames[p.Name] = true
		}
		e.pushRubyScope(paramNames)
		e.walk(body, scopeQName, qname, classIndex, false, "")
		e.popRubyScope()
	}
}

func extractRubyParams(node *gotreesitter.Node, src []byte, lang *gotreesitter.Language) []graph.Param {
	if node == nil {
		return nil
	}
	params := make([]graph.Param, 0, node.NamedChildCount())
	for i := 0; i < node.NamedChildCount(); i++ {
		child := node.NamedChild(i)
		if child == nil {
			continue
		}
		name := ""
		if nameNode := child.ChildByFieldName("name", lang); nameNode != nil {
			name = strings.TrimSpace(nameNode.Text(src))
		} else if child.Type(lang) == "identifier" {
			name = strings.TrimSpace(child.Text(src))
		}
		if name == "" {
			name = strings.TrimSpace(child.Text(src))
		}
		name = strings.TrimLeft(name, "*&")
		name = strings.TrimSuffix(name, ":")
		if colon := strings.IndexByte(name, ':'); colon >= 0 {
			name = strings.TrimSpace(name[:colon])
		}
		if name != "" {
			params = append(params, graph.Param{Name: name})
		}
	}
	return params
}

func formatRubySignature(name string, params []graph.Param) string {
	names := make([]string, 0, len(params))
	for _, param := range params {
		names = append(names, param.Name)
	}
	return "def " + name + "(" + strings.Join(names, ", ") + ")"
}

func (e *rubyExtractor) recordAssignment(node *gotreesitter.Node, callerQName string) {
	if node == nil || callerQName == "" {
		return
	}
	left := node.ChildByFieldName("left", e.lang)
	right := node.ChildByFieldName("right", e.lang)
	if left == nil || right == nil {
		return
	}
	varName := ""
	switch left.Type(e.lang) {
	case "identifier", "instance_variable", "class_variable":
		varName = strings.TrimSpace(left.Text(e.src))
	default:
		return
	}
	if varName == "" {
		return
	}

	lv := parser.ParsedLocalVar{
		ScopeQName: callerQName,
		Name:       varName,
		Line:       NodeStartLine(node),
	}
	if int(lv.Line) >= 1 && int(lv.Line) <= len(e.lines) {
		if idx := strings.Index(e.lines[lv.Line-1], "#:"); idx >= 0 {
			if t := normalizeRubyTypeExpr(e.lines[lv.Line-1][idx+2:]); t != "" {
				lv.ExplicitType = t
			}
		}
	}
	switch right.Type(e.lang) {
	case "call":
		methodNode := right.ChildByFieldName("method", e.lang)
		if methodNode == nil {
			return
		}
		method := strings.TrimSpace(methodNode.Text(e.src))
		if method == "" {
			return
		}
		receiver := ""
		if receiverNode := right.ChildByFieldName("receiver", e.lang); receiverNode != nil {
			receiver = CollapseWhitespace(receiverNode.Text(e.src))
		}
		lv.InitCallee = method
		lv.InitReceiver = receiver
		if method == "new" && receiver != "" {
			lv.IsConstructor = true
		}
	case "identifier", "instance_variable", "class_variable":
		lv.InitAlias = strings.TrimSpace(right.Text(e.src))
	default:
		return
	}
	e.out.LocalVars = append(e.out.LocalVars, lv)
}

func (e *rubyExtractor) pushRubyScope(names map[string]bool) {
	if names == nil {
		names = make(map[string]bool)
	}
	e.localScopes = append(e.localScopes, names)
}

func (e *rubyExtractor) popRubyScope() {
	if len(e.localScopes) > 0 {
		e.localScopes = e.localScopes[:len(e.localScopes)-1]
	}
}

func (e *rubyExtractor) isShadowed(name string) bool {
	for i := len(e.localScopes) - 1; i >= 0; i-- {
		if e.localScopes[i][name] {
			return true
		}
	}
	return false
}

func (e *rubyExtractor) addShadowed(name string) {
	if name == "" || len(e.localScopes) == 0 {
		return
	}
	e.localScopes[len(e.localScopes)-1][name] = true
}

func (e *rubyExtractor) recordAssignedLocalNames(node *gotreesitter.Node) {
	if node == nil || len(e.localScopes) == 0 {
		return
	}
	left := node.ChildByFieldName("left", e.lang)
	e.recordRubyPatternNames(left)
}

func (e *rubyExtractor) recordRubyPatternNames(node *gotreesitter.Node) {
	if node == nil {
		return
	}
	switch node.Type(e.lang) {
	case "identifier":
		e.addShadowed(strings.TrimSpace(node.Text(e.src)))
		return
	case "left_assignment_list", "destructured_left_assignment", "rest_assignment", "exception_variable":
		for i := 0; i < node.NamedChildCount(); i++ {
			e.recordRubyPatternNames(node.NamedChild(i))
		}
	}
}

func extractRubyParamNames(node *gotreesitter.Node, src []byte, lang *gotreesitter.Language) map[string]bool {
	params := extractRubyParams(node, src, lang)
	if len(params) == 0 {
		return nil
	}
	names := make(map[string]bool, len(params))
	for _, p := range params {
		names[p.Name] = true
	}
	return names
}

func (e *rubyExtractor) addSyntheticMethod(scopeQName string, classIndex int, singletonReceiver, name string, startLine, endLine uint32) {
	if name == "" || classIndex < 0 {
		return
	}
	receiverType := e.out.Classes[classIndex].Name
	receiver := "self"
	qname := JoinQName(scopeQName, name)
	if singletonReceiver != "" && singletonReceiver != "self" {
		receiver = singletonReceiver
		qname = rubyTypeQName(scopeQName, singletonReceiver) + "::" + name
	}
	if e.declaredFns == nil {
		e.declaredFns = make(map[string]bool)
	}
	if e.declaredFns[qname] {
		return
	}
	e.declaredFns[qname] = true
	var decorators []string
	if singletonReceiver != "" {
		decorators = append(decorators, "ruby:singleton")
	}
	_, returnType := e.extractCommentTypes(startLine)
	e.out.Functions = append(e.out.Functions, parser.ParsedFunction{
		Name:         name,
		QName:        qname,
		Kind:         graph.KindFunction,
		Receiver:     receiver,
		ReceiverType: receiverType,
		StartLine:    startLine,
		EndLine:      endLine,
		ReturnType:   returnType,
		Signature:    "def " + name + "()",
		Exported:     !strings.HasPrefix(name, "_"),
		IsMethod:     true,
		Decorators:   decorators,
	})
}

func (e *rubyExtractor) extractCommentTypes(defStartLine uint32) (map[string]string, string) {
	if defStartLine <= 1 || len(e.lines) == 0 {
		return nil, ""
	}
	var block []string
	for lineNo := int(defStartLine) - 1; lineNo >= 1; lineNo-- {
		if lineNo-1 >= len(e.lines) {
			continue
		}
		trimmed := strings.TrimSpace(e.lines[lineNo-1])
		if !strings.HasPrefix(trimmed, "#") {
			break
		}
		block = append(block, trimmed)
	}
	if len(block) == 0 {
		return nil, ""
	}
	// Reverse to top-down order and stitch RBS multiline comments (#| ...).
	for i, j := 0, len(block)-1; i < j; i, j = i+1, j-1 {
		block[i], block[j] = block[j], block[i]
	}
	var rbsLines []string
	paramTypes := make(map[string]string)
	returnType := ""
	for _, line := range block {
		switch {
		case strings.HasPrefix(line, "#:"):
			rbsLines = append(rbsLines, strings.TrimSpace(strings.TrimPrefix(line, "#:")))
		case strings.HasPrefix(line, "#|"):
			if len(rbsLines) > 0 {
				rbsLines[len(rbsLines)-1] += " " + strings.TrimSpace(strings.TrimPrefix(line, "#|"))
			}
		case strings.HasPrefix(line, "#"):
			body := strings.TrimSpace(strings.TrimPrefix(line, "#"))
			if strings.HasPrefix(body, "@param ") {
				fields := strings.Fields(strings.TrimPrefix(body, "@param "))
				if len(fields) >= 2 && strings.HasPrefix(fields[1], "[") {
					endBracket := strings.IndexByte(body, ']')
					startBracket := strings.IndexByte(body, '[')
					if endBracket > startBracket {
						if t := normalizeRubyTypeExpr(body[startBracket+1 : endBracket]); t != "" {
							paramTypes[fields[0]] = t
						}
					}
				}
			} else if strings.HasPrefix(body, "@return ") {
				if startBracket := strings.IndexByte(body, '['); startBracket >= 0 {
					if endBracket := strings.IndexByte(body[startBracket:], ']'); endBracket > 0 {
						if t := normalizeRubyTypeExpr(body[startBracket+1 : startBracket+endBracket]); t != "" && returnType == "" {
							returnType = t
						}
					}
				}
			}
		}
	}
	if len(rbsLines) > 0 {
		sig := strings.Join(rbsLines, " ")
		// Attribute / constant shorthand: `#: Env` or `#: Faraday::Env?`
		if !strings.Contains(sig, "->") && !strings.Contains(sig, "(") {
			if t := normalizeRubyTypeExpr(sig); t != "" && returnType == "" {
				returnType = t
			}
		} else {
			if arrow := rubyTopLevelArrow(sig); arrow >= 0 {
				if t := normalizeRubyTypeExpr(sig[arrow+2:]); t != "" && returnType == "" {
					returnType = t
				}
				left := strings.TrimSpace(sig[:arrow])
				if strings.HasPrefix(left, "(") && strings.HasSuffix(left, ")") {
					for _, part := range splitRubyTopLevelCommas(left[1 : len(left)-1]) {
						fields := strings.Fields(part)
						if len(fields) >= 2 {
							pname := strings.TrimLeft(fields[len(fields)-1], "*&")
							pname = strings.TrimSuffix(pname, ":")
							typeStr := strings.Join(fields[:len(fields)-1], " ")
							if t := normalizeRubyTypeExpr(typeStr); t != "" {
								paramTypes[pname] = t
							}
						}
					}
				}
			}
		}
	}
	if len(paramTypes) == 0 {
		paramTypes = nil
	}
	return paramTypes, returnType
}

func rubyTopLevelArrow(s string) int {
	depth := 0
	for i := 0; i < len(s)-1; i++ {
		switch s[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		case '-':
			if depth == 0 && s[i+1] == '>' {
				return i
			}
		}
	}
	return -1
}

func splitRubyTopLevelCommas(s string) []string {
	var parts []string
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				if p := strings.TrimSpace(s[start:i]); p != "" {
					parts = append(parts, p)
				}
				start = i + 1
			}
		}
	}
	if p := strings.TrimSpace(s[start:]); p != "" {
		parts = append(parts, p)
	}
	return parts
}

func normalizeRubyTypeExpr(raw string) string {
	s := strings.TrimSpace(raw)
	for strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") && len(s) >= 2 {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	s = strings.TrimSuffix(s, "?")
	s = strings.TrimSpace(strings.TrimPrefix(s, "::"))
	if idx := strings.Index(s, "|"); idx >= 0 {
		var concrete []string
		for _, alt := range strings.Split(s, "|") {
			c := strings.TrimSpace(alt)
			if c == "nil" || c == "void" {
				continue
			}
			concrete = append(concrete, c)
		}
		if len(concrete) != 1 {
			return ""
		}
		s = concrete[0]
		s = strings.TrimSuffix(s, "?")
		s = strings.TrimSpace(strings.TrimPrefix(s, "::"))
	}
	if s == "" || strings.ContainsAny(s, "[]{}() \t,") {
		return ""
	}
	switch s {
	case "untyped", "void", "bool", "self", "instance", "class", "top", "bot", "nil",
		"Object", "BasicObject", "Kernel", "String", "Symbol", "Integer", "Float",
		"Numeric", "Array", "Hash", "Set", "Struct", "Module", "Class", "Proc",
		"Method", "TrueClass", "FalseClass", "NilClass", "Exception", "StandardError":
		return ""
	}
	for _, seg := range strings.Split(s, "::") {
		if seg == "" {
			return ""
		}
		r := rune(seg[0])
		if r < 'A' || r > 'Z' {
			return ""
		}
	}
	return s
}

func rubySymbolOrStringNames(args *gotreesitter.Node, src []byte, lang *gotreesitter.Language) []string {
	if args == nil {
		return nil
	}
	var names []string
	for i := 0; i < args.NamedChildCount(); i++ {
		child := args.NamedChild(i)
		if child == nil {
			continue
		}
		switch child.Type(lang) {
		case "simple_symbol":
			name := strings.TrimPrefix(strings.TrimSpace(child.Text(src)), ":")
			if name != "" {
				names = append(names, name)
			}
		case "string":
			if val, ok := rubyStringLiteral(child, src, lang); ok && val != "" {
				names = append(names, val)
			}
		}
	}
	return names
}

func (e *rubyExtractor) recordCall(node *gotreesitter.Node, scopeQName, callerQName string, classIndex int, classBody bool, singletonReceiver string) {
	methodNode := node.ChildByFieldName("method", e.lang)
	if methodNode == nil {
		return
	}
	method := strings.TrimSpace(methodNode.Text(e.src))
	if method == "" {
		return
	}
	receiverNode := node.ChildByFieldName("receiver", e.lang)
	receiver := ""
	if receiverNode != nil {
		receiver = CollapseWhitespace(receiverNode.Text(e.src))
	}
	if method == "super" && receiver == "" {
		if enclosing := rubyMethodNameFromQName(callerQName); enclosing != "" && callerQName != e.moduleCaller {
			method = enclosing
			receiver = "super"
		}
	}

	call := parser.ParsedCall{
		CallerQName:  callerQName,
		CalleeName:   method,
		ReceiverName: receiver,
		Line:         NodeStartLine(node),
		Col:          NodeStartCol(node),
		IsMethodCall: receiver != "",
		IsDynamic:    isRubyDynamicDispatch(method),
	}
	args := node.ChildByFieldName("arguments", e.lang)
	call.ArgumentCount = countRubyArguments(args)
	e.out.Calls = append(e.out.Calls, call)

	if receiver == "" && (method == "require" || method == "require_relative") {
		if path, ok := firstRubyStringArgument(args, e.src, e.lang); ok {
			e.out.Imports = append(e.out.Imports, parser.ParsedImport{
				Path:       path,
				Line:       NodeStartLine(node),
				IsRelative: method == "require_relative",
			})
		}
	}

	if classIndex >= 0 && classBody && receiver == "" {
		switch method {
		case "include", "prepend", "extend":
			for _, mixin := range rubyConstantArguments(args, e.src, e.lang) {
				if method == "extend" {
					appendRubyUnique(&e.out.Classes[classIndex].Decorators, "ruby:extend:"+mixin)
				} else {
					appendRubyUnique(&e.out.Classes[classIndex].Bases, mixin)
				}
			}
		case "attr_reader", "attr_writer", "attr_accessor":
			startLine, endLine := NodeStartLine(node), NodeEndLine(node)
			for _, name := range rubySymbolOrStringNames(args, e.src, e.lang) {
				if method == "attr_reader" || method == "attr_accessor" {
					e.addSyntheticMethod(scopeQName, classIndex, singletonReceiver, name, startLine, endLine)
				}
				if method == "attr_writer" || method == "attr_accessor" {
					e.addSyntheticMethod(scopeQName, classIndex, singletonReceiver, name+"=", startLine, endLine)
				}
			}
		case "alias_method":
			names := rubySymbolOrStringNames(args, e.src, e.lang)
			if len(names) >= 1 {
				e.addSyntheticMethod(scopeQName, classIndex, singletonReceiver, names[0], NodeStartLine(node), NodeEndLine(node))
			}
		case "delegate":
			e.recordRubyDelegate(node, args, scopeQName, classIndex, singletonReceiver)
		case "before_action", "after_action", "around_action",
			"append_before_action", "append_after_action", "append_around_action",
			"prepend_before_action", "prepend_after_action", "prepend_around_action",
			"before_filter", "after_filter", "around_filter":
			e.recordRubyFilterCallbacks(args, callerQName)
		}
	}
}

// rubyArgName returns the name of a positional symbol or plain string argument.
func rubyArgName(node *gotreesitter.Node, src []byte, lang *gotreesitter.Language) (string, bool) {
	if node == nil {
		return "", false
	}
	switch node.Type(lang) {
	case "simple_symbol":
		name := strings.TrimPrefix(strings.TrimSpace(node.Text(src)), ":")
		return name, name != ""
	case "string":
		return rubyStringLiteral(node, src, lang)
	}
	return "", false
}

// recordRubyDelegate synthesizes the methods declared by a Rails
// "delegate :a, :b, to: :target[, prefix: ...]" macro and records, for each
// synthesized method, the call it forwards to the delegation target.
func (e *rubyExtractor) recordRubyDelegate(node, args *gotreesitter.Node, scopeQName string, classIndex int, singletonReceiver string) {
	if args == nil || classIndex < 0 {
		return
	}
	var names []string
	target := ""
	prefix := ""
	for i := 0; i < args.NamedChildCount(); i++ {
		child := args.NamedChild(i)
		if child == nil {
			continue
		}
		if child.Type(e.lang) != "pair" {
			if name, ok := rubyArgName(child, e.src, e.lang); ok {
				names = append(names, name)
			}
			continue
		}
		keyNode := child.ChildByFieldName("key", e.lang)
		valNode := child.ChildByFieldName("value", e.lang)
		if keyNode == nil || valNode == nil {
			continue
		}
		key := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(keyNode.Text(e.src)), ":"), ":")
		switch key {
		case "to":
			if t, ok := rubyArgName(valNode, e.src, e.lang); ok {
				target = t
			} else if valNode.Type(e.lang) == "instance_variable" {
				target = strings.TrimSpace(valNode.Text(e.src))
			}
		case "prefix":
			switch valNode.Type(e.lang) {
			case "true":
				prefix = "true"
			case "false", "nil":
				prefix = ""
			default:
				if pfx, ok := rubyArgName(valNode, e.src, e.lang); ok {
					prefix = pfx
				}
			}
		}
	}
	if target == "" || len(names) == 0 {
		return
	}
	if prefix == "true" {
		prefix = strings.TrimPrefix(target, "@")
	}
	startLine, endLine := NodeStartLine(node), NodeEndLine(node)
	for _, name := range names {
		synth := name
		if prefix != "" {
			synth = prefix + "_" + name
		}
		e.addSyntheticMethod(scopeQName, classIndex, singletonReceiver, synth, startLine, endLine)
		synthQName := JoinQName(scopeQName, synth)
		if singletonReceiver != "" && singletonReceiver != "self" {
			synthQName = rubyTypeQName(scopeQName, singletonReceiver) + "::" + synth
		}
		e.out.Calls = append(e.out.Calls, parser.ParsedCall{
			CallerQName:   synthQName,
			CalleeName:    name,
			ReceiverName:  target,
			Line:          startLine,
			Col:           NodeStartCol(node),
			ArgumentCount: 0,
			IsMethodCall:  true,
		})
		// Also record the synthesized method's read of the delegation target
		// itself (profile / @svc), which links it to the target accessor.
		if target != "self" && target != "class" {
			e.out.Calls = append(e.out.Calls, parser.ParsedCall{
				CallerQName: synthQName,
				CalleeName:  target,
				Qualifier:   rubyBareIdentQualifier,
				Line:        startLine,
				Col:         NodeStartCol(node),
			})
		}
	}
}

// recordRubyFilterCallbacks links positional symbol/string callback names of
// Rails controller filters (before_action, after_action, around_action and
// their append_/prepend_ variants) from the controller class to the callback
// methods. Keyword options (only:, except:, if:, unless:) are ignored.
func (e *rubyExtractor) recordRubyFilterCallbacks(args *gotreesitter.Node, callerQName string) {
	if args == nil || callerQName == "" {
		return
	}
	for i := 0; i < args.NamedChildCount(); i++ {
		child := args.NamedChild(i)
		if child == nil || child.Type(e.lang) == "pair" {
			continue
		}
		name, ok := rubyArgName(child, e.src, e.lang)
		if !ok {
			continue
		}
		e.out.Calls = append(e.out.Calls, parser.ParsedCall{
			CallerQName: callerQName,
			CalleeName:  name,
			Line:        NodeStartLine(child),
			Col:         NodeStartCol(child),
		})
	}
}

func (e *rubyExtractor) walkCallChildrenExceptMethod(node *gotreesitter.Node, scopeQName, callerQName string, classIndex int, classBody bool, singletonReceiver string) {
	if node == nil {
		return
	}
	methodNode := node.ChildByFieldName("method", e.lang)
	for i := 0; i < node.NamedChildCount(); i++ {
		child := node.NamedChild(i)
		if methodNode != nil && child != nil && child.StartByte() == methodNode.StartByte() && child.EndByte() == methodNode.EndByte() {
			continue
		}
		e.walk(child, scopeQName, callerQName, classIndex, classBody, singletonReceiver)
	}
}

func (e *rubyExtractor) walkElementReferenceChildren(node *gotreesitter.Node, scopeQName, callerQName string, classIndex int, classBody bool, singletonReceiver string) {
	if node == nil {
		return
	}
	for i := 0; i < node.NamedChildCount(); i++ {
		e.walk(node.NamedChild(i), scopeQName, callerQName, classIndex, classBody, singletonReceiver)
	}
}

func (e *rubyExtractor) recordSetterCall(callNode *gotreesitter.Node, callerQName string, line uint32) {
	if callNode == nil || callerQName == "" {
		return
	}
	methodNode := callNode.ChildByFieldName("method", e.lang)
	if methodNode == nil {
		return
	}
	method := strings.TrimSpace(methodNode.Text(e.src))
	if method == "" {
		return
	}
	if !strings.HasSuffix(method, "=") {
		method += "="
	}
	receiver := ""
	if receiverNode := callNode.ChildByFieldName("receiver", e.lang); receiverNode != nil {
		receiver = CollapseWhitespace(receiverNode.Text(e.src))
	}
	e.out.Calls = append(e.out.Calls, parser.ParsedCall{
		CallerQName:   callerQName,
		CalleeName:    method,
		ReceiverName:  receiver,
		Line:          line,
		Col:           NodeStartCol(callNode),
		ArgumentCount: 1,
		IsMethodCall:  receiver != "",
	})
}

func (e *rubyExtractor) recordElementReferenceCall(node *gotreesitter.Node, callerQName, opName string) {
	if node == nil || callerQName == "" {
		return
	}
	objNode := node.ChildByFieldName("object", e.lang)
	if objNode == nil && node.NamedChildCount() > 0 {
		objNode = node.NamedChild(0)
	}
	if objNode == nil {
		return
	}
	receiver := CollapseWhitespace(objNode.Text(e.src))
	if receiver == "" {
		return
	}
	argCount := uint16(0)
	if node.NamedChildCount() > 1 {
		n := node.NamedChildCount() - 1
		if n > 0xffff {
			n = 0xffff
		}
		argCount = uint16(n)
	}
	e.out.Calls = append(e.out.Calls, parser.ParsedCall{
		CallerQName:   callerQName,
		CalleeName:    opName,
		ReceiverName:  receiver,
		Line:          NodeStartLine(node),
		Col:           NodeStartCol(node),
		ArgumentCount: argCount,
		IsMethodCall:  true,
	})
}

func rubyMethodNameFromQName(qname string) string {
	if idx := strings.LastIndex(qname, "::"); idx >= 0 {
		return qname[idx+2:]
	}
	return qname
}

func countRubyArguments(node *gotreesitter.Node) uint16 {
	if node == nil {
		return 0
	}
	count := node.NamedChildCount()
	if count > 0xffff {
		return 0xffff
	}
	return uint16(count)
}

func firstRubyStringArgument(node *gotreesitter.Node, src []byte, lang *gotreesitter.Language) (string, bool) {
	if node == nil || node.NamedChildCount() == 0 {
		return "", false
	}
	return rubyStringLiteral(node.NamedChild(0), src, lang)
}

func rubyStringLiteral(node *gotreesitter.Node, src []byte, lang *gotreesitter.Language) (string, bool) {
	if node == nil || node.Type(lang) != "string" {
		return "", false
	}
	raw := strings.TrimSpace(node.Text(src))
	if strings.Contains(raw, "#{") || strings.Contains(raw, "`") || len(raw) < 2 {
		return "", false
	}
	if raw[0] == '"' {
		value, err := strconv.Unquote(raw)
		return value, err == nil
	}
	if raw[0] != '\'' || raw[len(raw)-1] != '\'' {
		return "", false
	}
	value := raw[1 : len(raw)-1]
	value = strings.ReplaceAll(value, `\'`, `'`)
	value = strings.ReplaceAll(value, `\\`, `\`)
	return value, true
}

func rubyConstantArguments(node *gotreesitter.Node, src []byte, lang *gotreesitter.Language) []string {
	if node == nil {
		return nil
	}
	var names []string
	for i := 0; i < node.NamedChildCount(); i++ {
		if name := rubyConstantName(node.NamedChild(i), src, lang); name != "" {
			names = append(names, name)
		}
	}
	return names
}

func rubyConstantName(node *gotreesitter.Node, src []byte, lang *gotreesitter.Language) string {
	if node == nil {
		return ""
	}
	switch node.Type(lang) {
	case "constant", "scope_resolution":
		return strings.TrimPrefix(CollapseWhitespace(node.Text(src)), "::")
	}
	return ""
}

func rubyTypeQName(scopeQName, name string) string {
	name = strings.TrimPrefix(name, "::")
	return JoinQName(scopeQName, name)
}

func lastRubyConstant(name string) string {
	name = strings.TrimSuffix(name, "::")
	if i := strings.LastIndex(name, "::"); i >= 0 {
		return name[i+2:]
	}
	return name
}

func appendRubyUnique(items *[]string, value string) {
	for _, item := range *items {
		if item == value {
			return
		}
	}
	*items = append(*items, value)
}

func isRubyDynamicDispatch(method string) bool {
	switch method {
	case "send", "__send__", "public_send", "method_missing", "eval",
		"class_eval", "class_exec", "instance_eval", "instance_exec",
		"define_method", "define_singleton_method":
		return true
	default:
		return false
	}
}

var _ parser.LanguageParser = (*RubyParser)(nil)
