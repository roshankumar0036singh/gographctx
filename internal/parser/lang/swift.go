package lang

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/odvcencio/gotreesitter"
	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
)

const swiftLanguage = "swift"

// The grammar cannot parse these, and recovery loses the surrounding
// declarations, so they are rewritten before parsing. Each rewrite keeps the
// length, and names and types are read from the original source.
var swiftRewrites = []struct {
	pattern *regexp.Regexp // group 1 is replaced
	fill    byte
}{
	// `@Sendable`, `@unknown default`, and attributes before a function type.
	{regexp.MustCompile(`(@Sendable|@unknown)\b`), ' '},
	{regexp.MustCompile(`(@[A-Za-z_]\w*)[ \t]+\(`), ' '},
	// An optional generic argument, as in `Box<Int?>`.
	{regexp.MustCompile(`[\w\])>](\?+)[ \t]*[>,]`), ' '},
	// An empty tuple passed as an argument, as in `.success(())`.
	{regexp.MustCompile(`[(:,][ \t]*(\(\))[ \t]*[),]`), '_'},
	// #error and #warning.
	{regexp.MustCompile(`(?m)^[ \t]*(#(?:error|warning)\(.*)$`), ' '},
}

func rewriteSwift(source []byte) []byte {
	out := source
	for _, r := range swiftRewrites {
		for _, m := range r.pattern.FindAllSubmatchIndex(out, -1) {
			if &out[0] == &source[0] {
				out = slices.Clone(source)
			}
			for i := m[2]; i < m[3]; i++ {
				out[i] = r.fill
			}
		}
	}
	return out
}

// SwiftParser extracts imports, types, extensions, functions, properties, and
// calls from Swift source files.
//
// QNames are scoped by directory. A file has one class entry per type: an
// extension adds to the type it names, and when that type is declared elsewhere
// the entry has "extension" in Decorators. Only a class or protocol has Bases;
// the inheritance clause of a struct, enum, actor, or extension is recorded in
// Implements. Argument labels are in ParsedCall.ArgLabels and in each
// function's Signature, with "_" for an unlabeled argument.
type SwiftParser struct {
	mgr *treesitter.Manager
}

// NewSwiftParser constructs a Swift LanguageParser backed by mgr.
func NewSwiftParser(mgr *treesitter.Manager) (*SwiftParser, error) {
	if mgr == nil {
		return nil, ErrNilTreeSitterManager
	}
	return &SwiftParser{mgr: mgr}, nil
}

// RegisterSwift creates a SwiftParser backed by mgr and registers it into reg.
func RegisterSwift(reg *parser.Registry, mgr *treesitter.Manager) (*SwiftParser, error) {
	if reg == nil {
		return nil, fmt.Errorf("%w: nil registry", parser.ErrInvalidParser)
	}
	sp, err := NewSwiftParser(mgr)
	if err != nil {
		return nil, err
	}
	if err := reg.Register(sp); err != nil {
		return nil, err
	}
	return sp, nil
}

// Language returns the canonical language name ("swift").
func (p *SwiftParser) Language() string {
	return swiftLanguage
}

// Extensions returns the file extensions handled by SwiftParser.
func (p *SwiftParser) Extensions() []string {
	return []string{".swift"}
}

// Parse parses a Swift source file and returns its extracted symbols and calls.
func (p *SwiftParser) Parse(ctx context.Context, path string, source []byte) (*parser.ParsedFile, error) {
	if p == nil || p.mgr == nil {
		return nil, ErrNilTreeSitterManager
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	parsed := rewriteSwift(source)
	pt, err := p.mgr.ParseContext(ctx, swiftLanguage, parsed)
	if err != nil {
		return nil, err
	}
	defer pt.Release()

	scope := DeriveModuleScope(path, "")
	out := &parser.ParsedFile{
		Path:        path,
		Language:    swiftLanguage,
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
	e := swiftExtractor{src: source, lang: pt.Grammar, out: out, types: make(map[string]int)}
	e.walk(root, swiftContext{scope: scope, caller: JoinQName(scope, "<module>"), class: -1})
	return out, nil
}

type swiftExtractor struct {
	src   []byte
	lang  *gotreesitter.Language
	out   *parser.ParsedFile
	types map[string]int // QName -> index in out.Classes
}

// swiftContext is the lexical position of the node being walked.
type swiftContext struct {
	scope     string // QName of the enclosing module or type
	caller    string // QName that calls are attributed to
	class     int    // index of the enclosing type in out.Classes, or -1
	local     bool   // inside a body: declarations here are not symbols
	extension bool   // directly inside an extension
	private   bool   // members are private unless stated otherwise
}

func (e *swiftExtractor) walk(node *gotreesitter.Node, c swiftContext) {
	if node == nil {
		return
	}
	switch node.Type(e.lang) {
	case "attribute":
		return
	case "import_declaration":
		e.importDeclaration(node)
		return
	case "class_declaration", "protocol_declaration":
		e.typeDeclaration(node, c)
		return
	case "function_declaration", "protocol_function_declaration", "init_declaration",
		"deinit_declaration", "subscript_declaration":
		e.function(node, c)
		return
	case "property_declaration", "protocol_property_declaration":
		e.property(node, c)
		return
	case "typealias_declaration":
		e.typeAlias(node, c)
		return
	case "enum_entry":
		e.enumEntry(node, c)
	case "lambda_literal":
		c.local = true
	case "call_expression":
		e.call(node, c)
		return
	}
	e.walkChildren(node, c)
}

func (e *swiftExtractor) walkChildren(node *gotreesitter.Node, c swiftContext) {
	for i := 0; i < node.NamedChildCount(); i++ {
		e.walk(node.NamedChild(i), c)
	}
}

// importDeclaration records `import Module` as a wildcard import and
// `import struct Module.Name` as an import of Name.
func (e *swiftExtractor) importDeclaration(node *gotreesitter.Node) {
	path := strings.Join(strings.Fields(e.text(e.child(node, "identifier"))), "")
	if path == "" {
		return
	}
	imp := parser.ParsedImport{Path: path, Line: NodeStartLine(node), IsWildcard: true}
	decorators, _ := e.modifiers(node)
	imp.Exported = slices.Contains(decorators, "@_exported")
	for i := 0; i < node.ChildCount(); i++ {
		switch node.Child(i).Type(e.lang) {
		case "typealias", "struct", "class", "enum", "protocol", "let", "var", "func":
			if dot := strings.LastIndexByte(path, '.'); dot >= 0 {
				imp.Path, imp.Names, imp.IsWildcard = path[:dot], []string{path[dot+1:]}, false
			}
		}
	}
	e.out.Imports = append(e.out.Imports, imp)
}

// typeDeclaration extracts class, struct, enum, actor, protocol, and extension.
func (e *swiftExtractor) typeDeclaration(node *gotreesitter.Node, c swiftContext) {
	keyword := "protocol"
	if k := node.ChildByFieldName("declaration_kind", e.lang); k != nil {
		keyword = e.text(k)
	}
	name := e.typeName(node.ChildByFieldName("name", e.lang))
	body := node.ChildByFieldName("body", e.lang)
	if name == "" || c.local {
		c.local = true
		e.walk(body, c)
		return
	}

	// `extension Outer.Inner` has the same QName as the nested declaration.
	parts := strings.Split(name, ".")
	qname := JoinQName(append([]string{c.scope}, parts...)...)
	decorators, visibility := e.modifiers(node)
	var supers []string
	for _, spec := range e.children(node, "inheritance_specifier") {
		if t := e.typeName(spec.NamedChild(0)); t != "" {
			supers = append(supers, t)
		}
	}

	cls := parser.ParsedClass{
		Name:       parts[len(parts)-1],
		QName:      qname,
		Kind:       graph.KindClass,
		StartLine:  NodeStartLine(node),
		EndLine:    NodeEndLine(node),
		Exported:   !isSwiftPrivate(visibility) && !(visibility == "" && c.private),
		TypeParams: e.typeParams(node),
		Decorators: decorators,
		Docstring:  LeadingDocComment(node, e.src, e.lang),
	}
	switch keyword {
	case "struct":
		cls.Kind = graph.KindStruct
	case "enum":
		cls.Kind = graph.KindEnum
	case "protocol":
		cls.Kind = graph.KindInterface
	case "actor", "extension":
		cls.Decorators = append(cls.Decorators, keyword)
	}
	if keyword == "class" || keyword == "protocol" {
		cls.Bases = supers
	} else {
		cls.Implements = supers
	}
	index := e.addType(cls)

	inner := swiftContext{
		scope:     qname,
		caller:    qname,
		class:     index,
		extension: keyword == "extension",
		private:   isSwiftPrivate(visibility),
	}
	if body != nil {
		e.walkChildren(body, inner)
	}
}

// addType appends a type, or merges it with the entry of the same QName. The
// declaration of a type takes precedence over its extensions.
func (e *swiftExtractor) addType(cls parser.ParsedClass) int {
	i, ok := e.types[cls.QName]
	if !ok {
		e.types[cls.QName] = len(e.out.Classes)
		e.out.Classes = append(e.out.Classes, cls)
		return len(e.out.Classes) - 1
	}
	old := e.out.Classes[i]
	switch {
	case slices.Contains(cls.Decorators, "extension"):
		old.Implements = append(old.Implements, cls.Bases...)
		old.Implements = append(old.Implements, cls.Implements...)
		e.out.Classes[i] = old
	case slices.Contains(old.Decorators, "extension"):
		cls.Implements = append(cls.Implements, old.Implements...)
		cls.Fields = old.Fields
		e.out.Classes[i] = cls
	}
	return i
}

// enumEntry records each case of `case a, b(T)` as a static field.
func (e *swiftExtractor) enumEntry(node *gotreesitter.Node, c swiftContext) {
	if c.class < 0 || c.local {
		return
	}
	cls := &e.out.Classes[c.class]
	for i := 0; i < node.ChildCount(); i++ {
		if node.FieldNameForChild(i, e.lang) != "name" {
			continue
		}
		name := e.text(node.Child(i))
		cls.Fields = append(cls.Fields, parser.ParsedField{
			Name:      name,
			QName:     JoinQName(c.scope, name),
			Type:      cls.Name,
			StartLine: NodeStartLine(node),
			EndLine:   NodeEndLine(node),
			Exported:  cls.Exported,
			IsStatic:  true,
		})
	}
}

// function extracts funcs, initializers, deinitializers, and subscripts.
func (e *swiftExtractor) function(node *gotreesitter.Node, c swiftContext) {
	var name, keyword string
	switch node.Type(e.lang) {
	case "init_declaration":
		name = "init"
	case "deinit_declaration":
		name = "deinit"
	case "subscript_declaration":
		name = "subscript"
	default:
		name, keyword = e.text(node.ChildByFieldName("name", e.lang)), "func "
	}
	if name == "" || c.local {
		// Local functions are not symbols; their calls belong to the caller.
		c.local = true
		e.walkBody(node, c)
		return
	}

	decorators, visibility := e.modifiers(node)
	params, labels := e.params(node)
	fn := parser.ParsedFunction{
		Name:          name,
		QName:         JoinQName(c.scope, name),
		Kind:          graph.KindFunction,
		StartLine:     NodeStartLine(node),
		EndLine:       NodeEndLine(node),
		Params:        params,
		TypeParams:    e.typeParams(node),
		Exported:      !isSwiftPrivate(visibility) && !(visibility == "" && c.private),
		IsConstructor: name == "init",
		IsAsync:       e.hasToken(node, "async"),
		Decorators:    decorators,
		Docstring:     LeadingDocComment(node, e.src, e.lang),
	}
	if c.class >= 0 {
		fn.Receiver = e.out.Classes[c.class].Name
		fn.ReceiverType = fn.Receiver
		fn.IsMethod = true
		if c.extension {
			fn.Decorators = append(fn.Decorators, "extension")
		}
	}

	var signature strings.Builder
	signature.WriteString(keyword + name + "(")
	for _, label := range labels {
		signature.WriteString(label + ":")
	}
	signature.WriteString(")")
	switch {
	case fn.IsConstructor:
		fn.ReturnType = fn.ReceiverType
	default:
		if fn.ReturnType = e.returnType(node); fn.ReturnType != "" {
			signature.WriteString(" -> " + fn.ReturnType)
		}
	}
	fn.Signature = signature.String()
	e.out.Functions = append(e.out.Functions, fn)

	c.caller, c.local, c.extension = fn.QName, true, false
	e.walkBody(node, c)
}

// walkBody walks a function's default values and body.
func (e *swiftExtractor) walkBody(node *gotreesitter.Node, c swiftContext) {
	for i := 0; i < node.ChildCount(); i++ {
		switch child := node.Child(i); {
		case node.FieldNameForChild(i, e.lang) == "default_value":
			e.walk(child, c)
		case child.Type(e.lang) == "function_body", child.Type(e.lang) == "computed_property":
			e.walk(child, c)
		}
	}
}

// params returns the parameters of a function and their argument labels.
func (e *swiftExtractor) params(node *gotreesitter.Node) (params []graph.Param, labels []string) {
	subscript := node.Type(e.lang) == "subscript_declaration"
	for i := 0; i < node.ChildCount(); i++ {
		child := node.Child(i)
		if child.Type(e.lang) == "=" && len(params) > 0 {
			params[len(params)-1].Optional = true
		}
		if child.Type(e.lang) != "parameter" {
			continue
		}
		p := graph.Param{
			Name:     e.text(e.child(child, "simple_identifier")),
			Variadic: e.hasToken(child, "..."),
		}
		colon := false
		for j := 0; j < child.ChildCount(); j++ {
			part := child.Child(j)
			if colon && part.IsNamed() && part.Type(e.lang) != "parameter_modifiers" {
				p.Type = CollapseWhitespace(e.text(part))
				break
			}
			colon = colon || part.Type(e.lang) == ":"
		}
		label := p.Name
		// A subscript parameter has no label unless one is written.
		if subscript {
			label = "_"
		}
		if external := child.ChildByFieldName("external_name", e.lang); external != nil {
			label = e.text(external)
			p.Name = e.text(child.ChildByFieldName("name", e.lang))
		}
		params = append(params, p)
		labels = append(labels, label)
	}
	return params, labels
}

func (e *swiftExtractor) returnType(node *gotreesitter.Node) string {
	arrow := false
	for i := 0; i < node.ChildCount(); i++ {
		child := node.Child(i)
		if arrow && child.IsNamed() {
			return CollapseWhitespace(e.text(child))
		}
		arrow = arrow || child.Type(e.lang) == "->"
	}
	return ""
}

// property records fields, top-level variables, and local bindings. One
// declaration can bind several names, as in `let x, y: Double`.
func (e *swiftExtractor) property(node *gotreesitter.Node, c swiftContext) {
	var names []string
	var typ string
	var value *gotreesitter.Node
	for i := 0; i < node.NamedChildCount(); i++ {
		switch child := node.NamedChild(i); child.Type(e.lang) {
		case "pattern":
			// A tuple pattern has no bound_identifier and names no symbol.
			if id := child.ChildByFieldName("bound_identifier", e.lang); id != nil {
				names = append(names, e.text(id))
			}
		case "type_annotation":
			typ = CollapseWhitespace(strings.TrimPrefix(e.text(child), ":"))
		case "call_expression", "try_expression", "await_expression":
			value = child
		}
	}

	decorators, visibility := e.modifiers(node)
	constant := strings.HasPrefix(strings.TrimSpace(e.text(e.child(node, "value_binding_pattern"))), "let")
	for i, name := range names {
		switch {
		case c.local:
			local := parser.ParsedLocalVar{ScopeQName: c.caller, Name: name, ExplicitType: typ, Line: NodeStartLine(node)}
			if i == len(names)-1 {
				local.InitReceiver, local.InitCallee = e.initializer(value)
			}
			if local.ExplicitType != "" || local.InitCallee != "" {
				e.out.LocalVars = append(e.out.LocalVars, local)
			}
		case c.class >= 0:
			cls := &e.out.Classes[c.class]
			cls.Fields = append(cls.Fields, parser.ParsedField{
				Name:       name,
				QName:      JoinQName(c.scope, name),
				Type:       typ,
				StartLine:  NodeStartLine(node),
				EndLine:    NodeEndLine(node),
				Exported:   !isSwiftPrivate(visibility) && !(visibility == "" && c.private),
				IsStatic:   slices.Contains(decorators, "static") || slices.Contains(decorators, "class"),
				Decorators: decorators,
				Docstring:  LeadingDocComment(node, e.src, e.lang),
			})
		default:
			e.out.Variables = append(e.out.Variables, parser.ParsedVariable{
				Name:      name,
				QName:     JoinQName(c.scope, name),
				Type:      typ,
				StartLine: NodeStartLine(node),
				EndLine:   NodeEndLine(node),
				Exported:  !isSwiftPrivate(visibility),
				IsConst:   constant,
				Docstring: LeadingDocComment(node, e.src, e.lang),
			})
		}
	}

	// Initializers, computed properties, and observers run as the property.
	if !c.local {
		if len(names) > 0 {
			c.caller = JoinQName(c.scope, names[0])
		}
		c.local, c.extension = true, false
	}
	e.walkChildren(node, c)
}

// initializer returns the call that produces value, looking through try and await.
func (e *swiftExtractor) initializer(value *gotreesitter.Node) (receiver, name string) {
	for value != nil && value.Type(e.lang) != "call_expression" {
		value = value.ChildByFieldName("expr", e.lang)
	}
	if value == nil || e.isSubscript(value) {
		return "", ""
	}
	receiver, name, _ = e.callee(value.NamedChild(0))
	return receiver, name
}

func (e *swiftExtractor) typeAlias(node *gotreesitter.Node, c swiftContext) {
	name := e.text(e.child(node, "type_identifier"))
	count := node.NamedChildCount()
	if name == "" || c.local || count < 2 {
		return
	}
	_, visibility := e.modifiers(node)
	e.out.TypeAliases = append(e.out.TypeAliases, parser.ParsedTypeAlias{
		Name:           name,
		QName:          JoinQName(c.scope, name),
		UnderlyingType: CollapseWhitespace(e.text(node.NamedChild(count - 1))),
		IsAlias:        true,
		StartLine:      NodeStartLine(node),
		EndLine:        NodeEndLine(node),
		Exported:       !isSwiftPrivate(visibility) && !(visibility == "" && c.private),
		TypeParams:     e.typeParams(node),
		Docstring:      LeadingDocComment(node, e.src, e.lang),
	})
}

// isSubscript reports whether a call_expression is `value[index]`.
func (e *swiftExtractor) isSubscript(node *gotreesitter.Node) bool {
	args := e.child(e.child(node, "call_suffix"), "value_arguments")
	return args != nil && args.ChildCount() > 0 && args.Child(0).Type(e.lang) == "["
}

func (e *swiftExtractor) call(node *gotreesitter.Node, c swiftContext) {
	target := node.NamedChild(0)
	suffix := e.child(node, "call_suffix")
	if target == nil || suffix == nil || e.isSubscript(node) {
		e.walkChildren(node, c)
		return
	}

	var labels []string
	label := "_"
	for i := 0; i < suffix.NamedChildCount(); i++ {
		switch part := suffix.NamedChild(i); part.Type(e.lang) {
		case "value_arguments":
			for _, arg := range e.children(part, "value_argument") {
				argLabel := "_"
				if l := e.child(arg, "value_argument_label"); l != nil {
					argLabel = e.text(l)
				}
				labels = append(labels, argLabel)
			}
		case "simple_identifier": // label of a further trailing closure
			label = e.text(part)
		case "lambda_literal":
			labels = append(labels, label)
			label = "_"
		}
	}

	receiver, name, dynamic := e.callee(target)
	if name != "" {
		e.out.Calls = append(e.out.Calls, parser.ParsedCall{
			CallerQName:   c.caller,
			CalleeName:    name,
			ReceiverName:  receiver,
			Line:          NodeStartLine(node),
			Col:           NodeStartCol(node),
			ArgumentCount: uint16(min(len(labels), 0xffff)),
			ArgLabels:     labels,
			IsMethodCall:  receiver != "",
			IsDynamic:     dynamic,
		})
	}

	// Walk the receiver and the arguments, but not the callee name again.
	switch target.Type(e.lang) {
	case "simple_identifier", "prefix_expression":
	case "navigation_expression":
		e.walk(target.ChildByFieldName("target", e.lang), c)
	default:
		e.walk(target, c)
	}
	e.walkChildren(suffix, c)
}

// callee splits a call target into receiver and name. dynamic is true for an
// implicit member such as `.init()`, whose type comes from the context. Name is
// empty when the target is not a named function.
func (e *swiftExtractor) callee(target *gotreesitter.Node) (receiver, name string, dynamic bool) {
	if target == nil {
		return "", "", false
	}
	switch target.Type(e.lang) {
	case "simple_identifier":
		return "", e.text(target), false
	case "navigation_expression":
		if suffix := target.ChildByFieldName("suffix", e.lang); suffix != nil {
			if id := e.child(suffix, "simple_identifier"); id != nil {
				return e.receiverText(target.ChildByFieldName("target", e.lang)), e.text(id), false
			}
		}
	case "prefix_expression":
		if op := target.ChildByFieldName("operation", e.lang); op != nil && e.text(op) == "." {
			return "", e.text(target.ChildByFieldName("target", e.lang)), true
		}
	}
	return "", "", false
}

// receiverText renders a receiver without `?`, `!`, or call arguments.
func (e *swiftExtractor) receiverText(node *gotreesitter.Node) string {
	if node == nil {
		return ""
	}
	switch node.Type(e.lang) {
	case "navigation_expression":
		if receiver, name, _ := e.callee(node); name != "" {
			return receiver + "." + name
		}
	case "call_expression":
		if !e.isSubscript(node) {
			if inner := e.receiverText(node.NamedChild(0)); inner != "" {
				return strings.TrimSuffix(inner, "()") + "()"
			}
		}
	case "postfix_expression":
		if strings.HasSuffix(e.text(node), "!") {
			return e.receiverText(node.NamedChild(0))
		}
	}
	return CollapseWhitespace(e.text(node))
}

// typeName returns the dotted name of a type without generic arguments.
func (e *swiftExtractor) typeName(node *gotreesitter.Node) string {
	if node == nil {
		return ""
	}
	switch node.Type(e.lang) {
	case "user_type":
		var parts []string
		for _, id := range e.children(node, "type_identifier") {
			parts = append(parts, e.text(id))
		}
		return strings.Join(parts, ".")
	}
	return CollapseWhitespace(e.text(node))
}

func (e *swiftExtractor) typeParams(node *gotreesitter.Node) []string {
	list := e.child(node, "type_parameters")
	if list == nil {
		return nil
	}
	var out []string
	for _, p := range e.children(list, "type_parameter") {
		out = append(out, e.text(e.child(p, "type_identifier")))
	}
	return out
}

// modifiers returns the keyword and attribute modifiers of a declaration, and
// its access level, or "" when none is written.
func (e *swiftExtractor) modifiers(node *gotreesitter.Node) (decorators []string, visibility string) {
	list := e.child(node, "modifiers")
	if list == nil {
		return nil, ""
	}
	for i := 0; i < list.NamedChildCount(); i++ {
		switch m := list.NamedChild(i); m.Type(e.lang) {
		case "visibility_modifier":
			// `private(set)` only restricts the setter.
			if text := e.text(m); !strings.Contains(text, "(") {
				visibility = text
			}
		case "comment", "multiline_comment":
		default:
			decorators = append(decorators, CollapseWhitespace(e.text(m)))
		}
	}
	return decorators, visibility
}

func isSwiftPrivate(visibility string) bool {
	return visibility == "private" || visibility == "fileprivate"
}

func (e *swiftExtractor) child(node *gotreesitter.Node, typ string) *gotreesitter.Node {
	if node == nil {
		return nil
	}
	for i := 0; i < node.NamedChildCount(); i++ {
		if c := node.NamedChild(i); c.Type(e.lang) == typ {
			return c
		}
	}
	return nil
}

func (e *swiftExtractor) children(node *gotreesitter.Node, typ string) []*gotreesitter.Node {
	if node == nil {
		return nil
	}
	var out []*gotreesitter.Node
	for i := 0; i < node.NamedChildCount(); i++ {
		if c := node.NamedChild(i); c.Type(e.lang) == typ {
			out = append(out, c)
		}
	}
	return out
}

func (e *swiftExtractor) hasToken(node *gotreesitter.Node, token string) bool {
	for i := 0; i < node.ChildCount(); i++ {
		if node.Child(i).Type(e.lang) == token {
			return true
		}
	}
	return false
}

func (e *swiftExtractor) text(node *gotreesitter.Node) string {
	if node == nil {
		return ""
	}
	return node.Text(e.src)
}

var _ parser.LanguageParser = (*SwiftParser)(nil)
