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

const rubyLanguage = "ruby"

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
		lang:         pt.Grammar,
		out:          out,
		moduleCaller: JoinQName(scope, "<module>"),
	}
	extractor.walk(root, scope, extractor.moduleCaller, -1, false, "")
	return out, nil
}

type rubyExtractor struct {
	src          []byte
	lang         *gotreesitter.Language
	out          *parser.ParsedFile
	moduleCaller string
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
	case "assignment":
		e.recordAssignment(node, callerQName)
	case "call":
		e.recordCall(node, callerQName, classIndex, classBody)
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
	fn := parser.ParsedFunction{
		Name:          name,
		QName:         qname,
		Kind:          graph.KindFunction,
		Receiver:      receiver,
		ReceiverType:  receiverType,
		StartLine:     NodeStartLine(node),
		EndLine:       NodeEndLine(node),
		Params:        params,
		Signature:     formatRubySignature(name, params),
		Exported:      !strings.HasPrefix(name, "_"),
		IsMethod:      isMethod,
		IsConstructor: isMethod && name == "initialize",
	}
	e.out.Functions = append(e.out.Functions, fn)
	if body := node.ChildByFieldName("body", e.lang); body != nil {
		e.walk(body, scopeQName, qname, classIndex, false, "")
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

func (e *rubyExtractor) recordCall(node *gotreesitter.Node, callerQName string, classIndex int, classBody bool) {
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

	if classIndex >= 0 && classBody && receiver == "" && (method == "include" || method == "prepend" || method == "extend") {
		for _, mixin := range rubyConstantArguments(args, e.src, e.lang) {
			if method == "extend" {
				appendRubyUnique(&e.out.Classes[classIndex].Decorators, "ruby:extend:"+mixin)
			} else {
				appendRubyUnique(&e.out.Classes[classIndex].Bases, mixin)
			}
		}
	}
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
