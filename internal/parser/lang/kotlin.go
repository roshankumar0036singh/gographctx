package lang

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/odvcencio/gotreesitter"
	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
)

const kotlinLanguage = "kotlin"

// kotlinTypeAnnotation matches an annotation on a function type, as in
// `content: @Composable () -> Unit`.
var kotlinTypeAnnotation = regexp.MustCompile(`:\s*(@[A-Za-z_][\w.]*)[ \t]+\(`)

// blankKotlinTypeAnnotations replaces those annotations with spaces. The
// grammar reads them as `@Composable()` and loses the declarations around them.
// Offsets, lines, and columns are unchanged.
func blankKotlinTypeAnnotations(source []byte) []byte {
	matches := kotlinTypeAnnotation.FindAllSubmatchIndex(source, -1)
	if len(matches) == 0 {
		return source
	}
	out := slices.Clone(source)
	for _, m := range matches {
		for i := m[2]; i < m[3]; i++ {
			out[i] = ' '
		}
	}
	return out
}

// KotlinParser extracts packages, imports, types, functions, properties, and
// calls from Kotlin source files.
//
// QNames are scoped by the declared package, falling back to the directory.
// Objects, companion objects, data classes, and similar forms are classes with
// the keyword in Decorators. An extension function or property is recorded
// under its receiver type (Receiver and ReceiverType, without type arguments).
// Kotlin has no `new`, so constructor calls are recorded as plain calls.
// Annotations on function types are dropped.
// Imports follow the Java parser: Path is the parent and Names the imported
// symbol, with Alias set for `import ... as`.
type KotlinParser struct {
	mgr *treesitter.Manager
}

// NewKotlinParser constructs a Kotlin LanguageParser backed by mgr.
func NewKotlinParser(mgr *treesitter.Manager) (*KotlinParser, error) {
	if mgr == nil {
		return nil, ErrNilTreeSitterManager
	}
	return &KotlinParser{mgr: mgr}, nil
}

// RegisterKotlin creates a KotlinParser backed by mgr and registers it into reg.
func RegisterKotlin(reg *parser.Registry, mgr *treesitter.Manager) (*KotlinParser, error) {
	if reg == nil {
		return nil, fmt.Errorf("%w: nil registry", parser.ErrInvalidParser)
	}
	kp, err := NewKotlinParser(mgr)
	if err != nil {
		return nil, err
	}
	if err := reg.Register(kp); err != nil {
		return nil, err
	}
	return kp, nil
}

// Language returns the canonical language name ("kotlin").
func (p *KotlinParser) Language() string {
	return kotlinLanguage
}

// Extensions returns the file extensions handled by KotlinParser.
func (p *KotlinParser) Extensions() []string {
	return []string{".kt", ".kts"}
}

// Parse parses a Kotlin source file and returns its extracted symbols and calls.
func (p *KotlinParser) Parse(ctx context.Context, path string, source []byte) (*parser.ParsedFile, error) {
	if p == nil || p.mgr == nil {
		return nil, ErrNilTreeSitterManager
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	parsed := blankKotlinTypeAnnotations(source)
	pt, err := p.mgr.ParseContext(ctx, kotlinLanguage, parsed)
	if err != nil {
		return nil, err
	}
	defer pt.Release()

	out := &parser.ParsedFile{
		Path:        path,
		Language:    kotlinLanguage,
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

	e := kotlinExtractor{src: parsed, lang: pt.Grammar, out: out}
	if header := e.child(root, "package_header"); header != nil {
		out.Package = e.dotted(e.child(header, "identifier"))
	}
	scope := out.Package
	if scope == "" {
		scope = DeriveModuleScope(path, "")
		out.Package = scope
	}
	if scope == "" {
		scope = "<module>"
	}
	e.walk(root, kotlinContext{scope: scope, caller: JoinQName(scope, "<module>"), class: -1})
	return out, nil
}

type kotlinExtractor struct {
	src  []byte
	lang *gotreesitter.Language
	out  *parser.ParsedFile
}

// kotlinContext is the lexical position of the node being walked.
type kotlinContext struct {
	scope  string // QName of the enclosing package or type
	caller string // QName that calls are attributed to
	class  int    // index of the enclosing type in out.Classes, or -1
	local  bool   // inside a body: declarations here are not symbols
}

func (e *kotlinExtractor) walk(node *gotreesitter.Node, c kotlinContext) {
	if node == nil {
		return
	}
	switch node.Type(e.lang) {
	case "package_header", "file_annotation", "annotation":
		return
	case "import_header":
		e.importHeader(node)
		return
	case "class_declaration", "object_declaration", "companion_object":
		e.typeDeclaration(node, c)
		return
	case "function_declaration":
		e.function(node, c)
		return
	case "secondary_constructor":
		e.constructor(node, c)
		return
	case "property_declaration":
		e.property(node, c)
		return
	case "type_alias":
		e.typeAlias(node, c)
		return
	case "anonymous_initializer", "lambda_literal", "object_literal":
		c.local = true
	case "constructor_invocation":
		// `: Base(args)` on a type or anonymous object.
		e.superConstructor(node, c)
	case "call_expression":
		e.call(node, c)
		return
	case "callable_reference":
		e.reference(node, c)
		return
	case "infix_expression":
		if e.misparsedObject(node, c) {
			return
		}
		e.infix(node, c)
	}
	e.walkChildren(node, c)
}

// walkChildren walks the named children. A getter or setter on its own line
// can be a sibling of its property, so its calls are attributed to it.
func (e *kotlinExtractor) walkChildren(node *gotreesitter.Node, c kotlinContext) {
	property := ""
	for i := 0; i < node.NamedChildCount(); i++ {
		child := node.NamedChild(i)
		cc := c
		switch child.Type(e.lang) {
		case "property_declaration":
			if name := e.propertyName(child); name != "" {
				property = JoinQName(c.scope, e.receiverOf(child), name)
			}
		case "getter", "setter":
			if property != "" && !c.local {
				cc.caller, cc.local = property, true
			}
		case "line_comment", "multiline_comment":
		default:
			property = ""
		}
		e.walk(child, cc)
	}
}

func (e *kotlinExtractor) importHeader(node *gotreesitter.Node) {
	target := e.dotted(e.child(node, "identifier"))
	if target == "" {
		return
	}
	imp := parser.ParsedImport{Path: target, Line: NodeStartLine(node)}
	if alias := e.child(node, "import_alias"); alias != nil {
		imp.Alias = e.text(alias.NamedChild(0))
	}
	if e.child(node, "wildcard_import") != nil {
		imp.IsWildcard = true
	} else if i := strings.LastIndexByte(target, '.'); i >= 0 {
		imp.Path, imp.Names = target[:i], []string{target[i+1:]}
	}
	e.out.Imports = append(e.out.Imports, imp)
}

// typeDeclaration extracts classes, interfaces, enums, objects, and companions.
func (e *kotlinExtractor) typeDeclaration(node *gotreesitter.Node, c kotlinContext) {
	name := e.text(e.child(node, "type_identifier"))
	companion := node.Type(e.lang) == "companion_object"
	if companion && name == "" {
		name = "Companion"
	}
	if name == "" || c.local {
		c.local = true
		e.walkChildren(node, c)
		return
	}

	kind := graph.KindClass
	decorators, exported := e.modifiers(node)
	switch {
	case companion:
		decorators = append(decorators, "companion")
	case node.Type(e.lang) == "object_declaration":
		decorators = append(decorators, "object")
	case e.hasToken(node, "interface"):
		kind = graph.KindInterface
	case e.hasToken(node, "enum"):
		kind = graph.KindEnum
	}

	cls := parser.ParsedClass{
		Name:       name,
		QName:      JoinQName(c.scope, name),
		Kind:       kind,
		StartLine:  NodeStartLine(node),
		EndLine:    NodeEndLine(node),
		Exported:   exported,
		TypeParams: e.typeParams(node),
		Decorators: decorators,
		Docstring:  LeadingDocComment(node, e.src, e.lang),
	}
	// A superclass is called with a constructor; interfaces are not.
	for _, spec := range e.children(node, "delegation_specifier") {
		if spec.NamedChildCount() == 0 {
			continue
		}
		super := spec.NamedChild(0)
		isClass := super.Type(e.lang) == "constructor_invocation"
		if (isClass || super.Type(e.lang) == "explicit_delegation") && super.NamedChildCount() > 0 {
			super = super.NamedChild(0)
		}
		if t := e.typeName(super); t == "" {
			continue
		} else if isClass || kind == graph.KindInterface {
			cls.Bases = append(cls.Bases, t)
		} else {
			cls.Implements = append(cls.Implements, t)
		}
	}

	index := len(e.out.Classes)
	e.out.Classes = append(e.out.Classes, cls)
	inner := kotlinContext{scope: cls.QName, caller: cls.QName, class: index}

	if ctor := e.child(node, "primary_constructor"); ctor != nil {
		for _, param := range e.children(ctor, "class_parameter") {
			if e.child(param, "binding_pattern_kind") != nil {
				e.addField(index, e.text(e.child(param, "simple_identifier")), e.declaredType(param), param, false)
			}
		}
	}
	for i := 0; i < node.NamedChildCount(); i++ {
		switch child := node.NamedChild(i); child.Type(e.lang) {
		case "modifiers", "type_identifier", "type_parameters":
		case "enum_class_body":
			for _, entry := range e.children(child, "enum_entry") {
				e.addField(index, e.text(e.child(entry, "simple_identifier")), name, entry, true)
			}
			e.walkChildren(child, inner)
		default:
			e.walk(child, inner)
		}
	}
}

// misparsedObject handles `object Name { ... }`, which the grammar reads as an
// infix expression when it is the first thing in a file or follows some
// declarations.
func (e *kotlinExtractor) misparsedObject(node *gotreesitter.Node, c kotlinContext) bool {
	if node.NamedChildCount() != 3 || c.local {
		return false
	}
	keyword, name, body := node.NamedChild(0), node.NamedChild(1), node.NamedChild(2)
	if keyword.Type(e.lang) != "object_literal" || e.text(keyword) != "object" ||
		name.Type(e.lang) != "simple_identifier" || body.Type(e.lang) != "lambda_literal" {
		return false
	}
	cls := parser.ParsedClass{
		Name:       e.text(name),
		QName:      JoinQName(c.scope, e.text(name)),
		Kind:       graph.KindClass,
		StartLine:  NodeStartLine(node),
		EndLine:    NodeEndLine(node),
		Exported:   true,
		Decorators: []string{"object"},
		Docstring:  LeadingDocComment(node, e.src, e.lang),
	}
	e.out.Classes = append(e.out.Classes, cls)
	inner := kotlinContext{scope: cls.QName, caller: cls.QName, class: len(e.out.Classes) - 1}
	for _, statements := range e.children(body, "statements") {
		e.walkChildren(statements, inner)
	}
	return true
}

func (e *kotlinExtractor) function(node *gotreesitter.Node, c kotlinContext) {
	name := e.text(e.child(node, "simple_identifier"))
	if name == "" || c.local {
		// Local functions are not symbols; their calls belong to the caller.
		c.local = true
		e.walkChildren(node, c)
		return
	}

	decorators, exported := e.modifiers(node)
	receiver := e.receiverOf(node)
	params := e.params(e.child(node, "function_value_parameters"))
	returnType := e.declaredType(node)

	fn := parser.ParsedFunction{
		Name:       name,
		QName:      JoinQName(c.scope, receiver, name),
		Kind:       graph.KindFunction,
		StartLine:  NodeStartLine(node),
		EndLine:    NodeEndLine(node),
		Params:     params,
		ReturnType: returnType,
		TypeParams: e.typeParams(node),
		Exported:   exported,
		Decorators: decorators,
		Docstring:  LeadingDocComment(node, e.src, e.lang),
	}
	for _, d := range decorators {
		fn.IsAsync = fn.IsAsync || d == "suspend"
	}
	signature := "fun "
	switch {
	case receiver != "":
		fn.Receiver, fn.ReceiverType = receiver, receiver
		fn.Decorators = append(fn.Decorators, "extension")
		signature += receiver + "."
	case c.class >= 0:
		fn.Receiver = e.out.Classes[c.class].Name
		fn.ReceiverType = fn.Receiver
	}
	fn.IsMethod = fn.Receiver != ""
	signature += name + "(" + formatKotlinParams(params) + ")"
	if returnType != "" {
		signature += ": " + returnType
	}
	fn.Signature = signature
	e.out.Functions = append(e.out.Functions, fn)

	c.caller, c.local = fn.QName, true
	for _, child := range []string{"function_value_parameters", "function_body"} {
		if n := e.child(node, child); n != nil {
			e.walkChildren(n, c)
		}
	}
}

// constructor extracts a secondary constructor, named after its class.
func (e *kotlinExtractor) constructor(node *gotreesitter.Node, c kotlinContext) {
	if c.class >= 0 && !c.local {
		name := e.out.Classes[c.class].Name
		decorators, exported := e.modifiers(node)
		params := e.params(node)
		c.caller = JoinQName(c.scope, name)
		e.out.Functions = append(e.out.Functions, parser.ParsedFunction{
			Name:          name,
			QName:         c.caller,
			Kind:          graph.KindFunction,
			Receiver:      name,
			ReceiverType:  name,
			ReturnType:    name,
			StartLine:     NodeStartLine(node),
			EndLine:       NodeEndLine(node),
			Params:        params,
			Signature:     "constructor(" + formatKotlinParams(params) + ")",
			Exported:      exported,
			IsMethod:      true,
			IsConstructor: true,
			Decorators:    decorators,
			Docstring:     LeadingDocComment(node, e.src, e.lang),
		})
	}
	c.local = true
	e.walkChildren(node, c)
}

// property records a field, a top-level variable, or a local binding.
func (e *kotlinExtractor) property(node *gotreesitter.Node, c kotlinContext) {
	name := e.propertyName(node)
	receiver := e.receiverOf(node)
	var typ string
	if decl := e.child(node, "variable_declaration"); decl != nil {
		typ = e.declaredType(decl)
	}

	switch {
	case name == "": // destructuring: only the initializer matters
	case c.local:
		local := parser.ParsedLocalVar{
			ScopeQName:   c.caller,
			Name:         name,
			ExplicitType: typ,
			Line:         NodeStartLine(node),
		}
		if init := e.child(node, "call_expression"); init != nil {
			local.InitReceiver, local.InitCallee = e.callee(init.NamedChild(0))
		}
		if local.ExplicitType != "" || local.InitCallee != "" {
			e.out.LocalVars = append(e.out.LocalVars, local)
		}
	default:
		c.caller = JoinQName(c.scope, receiver, name)
		if receiver == "" && c.class >= 0 {
			e.addField(c.class, name, typ, node, false)
		} else {
			_, exported := e.modifiers(node)
			e.out.Variables = append(e.out.Variables, parser.ParsedVariable{
				Name:      name,
				QName:     c.caller,
				Type:      typ,
				StartLine: NodeStartLine(node),
				EndLine:   NodeEndLine(node),
				Exported:  exported,
				IsConst:   e.text(e.child(node, "binding_pattern_kind")) == "val",
				Docstring: LeadingDocComment(node, e.src, e.lang),
			})
		}
		c.local = true
	}
	e.walkChildren(node, c)
}

func (e *kotlinExtractor) addField(class int, name, typ string, node *gotreesitter.Node, static bool) {
	if name == "" {
		return
	}
	cls := &e.out.Classes[class]
	decorators, exported := e.modifiers(node)
	cls.Fields = append(cls.Fields, parser.ParsedField{
		Name:       name,
		QName:      JoinQName(cls.QName, name),
		Type:       typ,
		StartLine:  NodeStartLine(node),
		EndLine:    NodeEndLine(node),
		Exported:   exported,
		IsStatic:   static,
		Decorators: decorators,
		Docstring:  LeadingDocComment(node, e.src, e.lang),
	})
}

func (e *kotlinExtractor) typeAlias(node *gotreesitter.Node, c kotlinContext) {
	name := e.text(e.child(node, "type_identifier"))
	count := node.NamedChildCount()
	if name == "" || c.local || count < 2 {
		return
	}
	_, exported := e.modifiers(node)
	e.out.TypeAliases = append(e.out.TypeAliases, parser.ParsedTypeAlias{
		Name:           name,
		QName:          JoinQName(c.scope, name),
		UnderlyingType: CollapseWhitespace(e.text(node.NamedChild(count - 1))),
		IsAlias:        true,
		StartLine:      NodeStartLine(node),
		EndLine:        NodeEndLine(node),
		Exported:       exported,
		TypeParams:     e.typeParams(node),
		Docstring:      LeadingDocComment(node, e.src, e.lang),
	})
}

func (e *kotlinExtractor) call(node *gotreesitter.Node, c kotlinContext) {
	target := node.NamedChild(0)
	suffixes := e.children(node, "call_suffix")
	// `f(a) { }` may nest as call(call(f, (a)), { }); record it once.
	for target != nil && target.Type(e.lang) == "call_expression" && len(suffixes) > 0 &&
		e.child(suffixes[0], "value_arguments") == nil {
		suffixes = append(e.children(target, "call_suffix"), suffixes...)
		target = target.NamedChild(0)
	}
	if target == nil {
		return
	}

	call := parser.ParsedCall{
		CallerQName: c.caller,
		Line:        NodeStartLine(node),
		Col:         NodeStartCol(node),
	}
	call.ReceiverName, call.CalleeName = e.callee(target)
	var argc int
	for _, suffix := range suffixes {
		if args := e.child(suffix, "value_arguments"); args != nil {
			argc += len(e.children(args, "value_argument"))
		}
		argc += len(e.children(suffix, "annotated_lambda"))
		if typeArgs := e.child(suffix, "type_arguments"); typeArgs != nil {
			call.HasTypeArgs = true
			for _, t := range e.children(typeArgs, "type_projection") {
				call.TypeArgNames = append(call.TypeArgNames, CollapseWhitespace(e.text(t)))
			}
			call.TypeArgCount = uint8(min(len(call.TypeArgNames), 0xff))
		}
	}
	if call.CalleeName != "" {
		call.ArgumentCount = uint16(min(argc, 0xffff))
		call.IsMethodCall = call.ReceiverName != ""
		e.out.Calls = append(e.out.Calls, call)
	}

	// Walk the receiver and the arguments, but not the callee name again.
	switch target.Type(e.lang) {
	case "simple_identifier":
	case "navigation_expression":
		e.walk(target.NamedChild(0), c)
	default:
		e.walk(target, c)
	}
	for _, suffix := range suffixes {
		e.walkChildren(suffix, c)
	}
}

// callee splits a call target into receiver and name. Both are empty when the
// target is not a named function, as in `handlers[0]()`.
func (e *kotlinExtractor) callee(target *gotreesitter.Node) (receiver, name string) {
	if target == nil {
		return "", ""
	}
	switch target.Type(e.lang) {
	case "simple_identifier":
		return "", e.text(target)
	case "navigation_expression":
		if suffix := e.child(target, "navigation_suffix"); suffix != nil {
			if id := e.child(suffix, "simple_identifier"); id != nil {
				return e.receiverText(target.NamedChild(0)), e.text(id)
			}
		}
	}
	return "", ""
}

// receiverText renders a receiver without `?.`, `!!`, or call arguments.
func (e *kotlinExtractor) receiverText(node *gotreesitter.Node) string {
	if node == nil {
		return ""
	}
	switch node.Type(e.lang) {
	case "navigation_expression":
		if receiver, name := e.callee(node); name != "" {
			return receiver + "." + name
		}
	case "call_expression":
		if inner := e.receiverText(node.NamedChild(0)); inner != "" {
			if strings.HasSuffix(inner, "()") {
				return inner
			}
			return inner + "()"
		}
	case "postfix_expression":
		if strings.HasSuffix(e.text(node), "!!") {
			return e.receiverText(node.NamedChild(0))
		}
	}
	return CollapseWhitespace(e.text(node))
}

// infix records `a shl b`, which calls a.shl(b).
func (e *kotlinExtractor) infix(node *gotreesitter.Node, c kotlinContext) {
	if node.NamedChildCount() != 3 || node.NamedChild(1).Type(e.lang) != "simple_identifier" {
		return
	}
	e.out.Calls = append(e.out.Calls, parser.ParsedCall{
		CallerQName:   c.caller,
		CalleeName:    e.text(node.NamedChild(1)),
		ReceiverName:  e.receiverText(node.NamedChild(0)),
		Line:          NodeStartLine(node),
		Col:           NodeStartCol(node),
		ArgumentCount: 1,
		IsMethodCall:  true,
	})
}

// reference records `::name` and `Type::name`. The arity is not known.
func (e *kotlinExtractor) reference(node *gotreesitter.Node, c kotlinContext) {
	name := e.child(node, "simple_identifier")
	if name == nil {
		return
	}
	receiver := e.text(e.child(node, "type_identifier"))
	e.out.Calls = append(e.out.Calls, parser.ParsedCall{
		CallerQName:  c.caller,
		CalleeName:   e.text(name),
		ReceiverName: receiver,
		Line:         NodeStartLine(node),
		Col:          NodeStartCol(node),
		IsMethodCall: receiver != "",
		IsDynamic:    true,
	})
}

func (e *kotlinExtractor) superConstructor(node *gotreesitter.Node, c kotlinContext) {
	name := e.typeName(e.child(node, "user_type"))
	if name == "" {
		return
	}
	argc := 0
	if args := e.child(node, "value_arguments"); args != nil {
		argc = len(e.children(args, "value_argument"))
	}
	e.out.Calls = append(e.out.Calls, parser.ParsedCall{
		CallerQName:   c.caller,
		CalleeName:    name,
		Line:          NodeStartLine(node),
		Col:           NodeStartCol(node),
		ArgumentCount: uint16(min(argc, 0xffff)),
		IsConstructor: true,
	})
}

// params reads the parameters of a function or secondary constructor. Default
// values and `vararg` are siblings of the parameter they belong to.
func (e *kotlinExtractor) params(node *gotreesitter.Node) []graph.Param {
	if node == nil {
		return nil
	}
	if list := e.child(node, "function_value_parameters"); list != nil {
		node = list
	}
	var params []graph.Param
	variadic := false
	for i := 0; i < node.ChildCount(); i++ {
		switch child := node.Child(i); child.Type(e.lang) {
		case "parameter_modifiers", "modifiers":
			variadic = strings.Contains(e.text(child), "vararg")
		case "parameter":
			params = append(params, graph.Param{
				Name:     e.text(e.child(child, "simple_identifier")),
				Type:     e.declaredType(child),
				Variadic: variadic,
			})
			variadic = false
		case "=":
			if len(params) > 0 {
				params[len(params)-1].Optional = true
			}
		}
	}
	return params
}

func formatKotlinParams(params []graph.Param) string {
	parts := make([]string, len(params))
	for i, p := range params {
		parts[i] = p.Name + ": " + p.Type
		if p.Variadic {
			parts[i] = "vararg " + parts[i]
		}
	}
	return strings.Join(parts, ", ")
}

// declaredType returns the type written after a `:` directly under node.
func (e *kotlinExtractor) declaredType(node *gotreesitter.Node) string {
	colon := false
	for i := 0; i < node.ChildCount(); i++ {
		child := node.Child(i)
		if colon && child.IsNamed() {
			return CollapseWhitespace(e.text(child))
		}
		colon = colon || child.Type(e.lang) == ":"
	}
	return ""
}

// receiverOf returns the extension receiver type name, or "".
func (e *kotlinExtractor) receiverOf(node *gotreesitter.Node) string {
	receiver := e.child(node, "receiver_type")
	if receiver == nil || receiver.NamedChildCount() == 0 {
		return ""
	}
	t := receiver.NamedChild(receiver.NamedChildCount() - 1)
	if t.Type(e.lang) == "nullable_type" && t.NamedChildCount() > 0 {
		t = t.NamedChild(0)
	}
	return e.typeName(t)
}

// typeName returns the dotted name of a type without type arguments.
func (e *kotlinExtractor) typeName(node *gotreesitter.Node) string {
	if node == nil {
		return ""
	}
	if node.Type(e.lang) != "user_type" {
		return CollapseWhitespace(e.text(node))
	}
	var parts []string
	for _, id := range e.children(node, "type_identifier") {
		parts = append(parts, e.text(id))
	}
	return strings.Join(parts, ".")
}

func (e *kotlinExtractor) typeParams(node *gotreesitter.Node) []string {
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

// modifiers returns the keyword and annotation modifiers of a declaration, and
// whether it is visible outside its file and module.
func (e *kotlinExtractor) modifiers(node *gotreesitter.Node) (decorators []string, exported bool) {
	exported = true
	list := e.child(node, "modifiers")
	if list == nil {
		return nil, exported
	}
	for i := 0; i < list.NamedChildCount(); i++ {
		switch m := list.NamedChild(i); m.Type(e.lang) {
		case "visibility_modifier":
			text := e.text(m)
			exported = text == "public" || text == "protected"
		case "annotation":
			decorators = append(decorators, CollapseWhitespace(e.text(m)))
		case "line_comment", "multiline_comment":
		default:
			decorators = append(decorators, e.text(m))
		}
	}
	return decorators, exported
}

func (e *kotlinExtractor) propertyName(node *gotreesitter.Node) string {
	decl := e.child(node, "variable_declaration")
	if decl == nil {
		return ""
	}
	name := e.text(e.child(decl, "simple_identifier"))
	if r, _ := utf8.DecodeRuneInString(name); r != '_' && r != '`' && !unicode.IsLetter(r) {
		return ""
	}
	return name
}

// dotted returns a package or import path without interior whitespace.
func (e *kotlinExtractor) dotted(node *gotreesitter.Node) string {
	return strings.Join(strings.Fields(e.text(node)), "")
}

func (e *kotlinExtractor) child(node *gotreesitter.Node, typ string) *gotreesitter.Node {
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

func (e *kotlinExtractor) children(node *gotreesitter.Node, typ string) []*gotreesitter.Node {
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

func (e *kotlinExtractor) hasToken(node *gotreesitter.Node, token string) bool {
	for i := 0; i < node.ChildCount(); i++ {
		if node.Child(i).Type(e.lang) == token {
			return true
		}
	}
	return false
}

func (e *kotlinExtractor) text(node *gotreesitter.Node) string {
	if node == nil {
		return ""
	}
	return node.Text(e.src)
}

var _ parser.LanguageParser = (*KotlinParser)(nil)
