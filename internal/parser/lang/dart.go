package lang

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/odvcencio/gotreesitter"
	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
)

const dartLanguage = "dart"

var (
	// dartLineComment matches a // comment that starts a line or follows an
	// opening bracket or comma. The grammar fails on one before an argument.
	dartLineComment = regexp.MustCompile(`(?m)(^|[(\[{,])([ \t]*)(//[^\r\n]*)`)
	// dartEmptyClass matches a class declaration that ends in ";" instead of a
	// body, which the grammar requires. A mixin application (class A = B with C;)
	// has "=" and is not matched.
	dartEmptyClass = regexp.MustCompile(`(?m)^([ \t]*(?:(?:abstract|final|base|interface|sealed|mixin)\s+)*class\s+[^={};()]*);`)
)

// dartWorkaround rewrites valid Dart that the grammar rejects, keeping every
// line number. It is applied only to files that failed to parse.
func dartWorkaround(source []byte) []byte {
	out := bytes.Clone(source)
	for _, m := range dartLineComment.FindAllSubmatchIndex(out, -1) {
		copy(out[m[6]:m[7]], bytes.Repeat([]byte(" "), m[7]-m[6]))
	}
	return dartEmptyClass.ReplaceAll(out, []byte("${1}{}"))
}

// DartParser extracts classes, mixins, extensions, functions, directives, and
// calls from Dart source files.
//
// Directives are encoded as imports: a prefix sets Alias, show names fill Names,
// hide names are added to Names with a "-" prefix, export sets Exported, and
// part and part of set Alias to "part!" and "part of!".
//
// A class lists its superclass then its mixins, in source order, in Bases, which
// is the reverse of Dart's member lookup order. A mixin lists its `on` types and
// an extension the type it extends. Decorators prefixed "dart:" record the
// declaration form.
type DartParser struct {
	mgr *treesitter.Manager
}

// NewDartParser constructs a Dart LanguageParser backed by mgr.
func NewDartParser(mgr *treesitter.Manager) (*DartParser, error) {
	if mgr == nil {
		return nil, ErrNilTreeSitterManager
	}
	return &DartParser{mgr: mgr}, nil
}

// RegisterDart creates a DartParser backed by mgr and registers it into reg.
func RegisterDart(reg *parser.Registry, mgr *treesitter.Manager) (*DartParser, error) {
	if reg == nil {
		return nil, fmt.Errorf("%w: nil registry", parser.ErrInvalidParser)
	}
	dp, err := NewDartParser(mgr)
	if err != nil {
		return nil, err
	}
	if err := reg.Register(dp); err != nil {
		return nil, err
	}
	return dp, nil
}

// Language returns the canonical language name ("dart").
func (p *DartParser) Language() string { return dartLanguage }

// Extensions returns the file extensions handled by DartParser.
func (p *DartParser) Extensions() []string { return []string{".dart"} }

// Parse parses a Dart source file and returns its extracted symbols and calls.
func (p *DartParser) Parse(ctx context.Context, path string, source []byte) (*parser.ParsedFile, error) {
	if p == nil || p.mgr == nil {
		return nil, ErrNilTreeSitterManager
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	hash := ComputeContentHash(source)
	pt, err := p.mgr.ParseContext(ctx, dartLanguage, source)
	if err != nil {
		return nil, err
	}
	if pt.HasError() {
		if rewritten := dartWorkaround(source); !bytes.Equal(rewritten, source) {
			pt.Release()
			source = rewritten
			if pt, err = p.mgr.ParseContext(ctx, dartLanguage, source); err != nil {
				return nil, err
			}
		}
	}
	defer pt.Release()

	scope := DeriveModuleScope(path, "")
	out := &parser.ParsedFile{
		Path:        path,
		Language:    dartLanguage,
		Package:     scope,
		ContentHash: hash,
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
	e := dartExtractor{src: source, lang: pt.Grammar, out: out, scope: scope}
	e.members(root, dartContext{caller: JoinQName(scope, "<module>"), class: -1})
	return out, nil
}

type dartExtractor struct {
	src   []byte
	lang  *gotreesitter.Language
	out   *parser.ParsedFile
	scope string
}

// dartContext is the lexical position of the node being walked.
type dartContext struct {
	caller string // QName that calls are attributed to
	class  int    // index of the enclosing type in out.Classes, or -1
}

// members walks the declarations of a program or type body. A signature and the
// body that follows it are sibling nodes.
func (e *dartExtractor) members(body *gotreesitter.Node, c dartContext) {
	var annotations []string
	current := c // context of the most recent signature
	fn := -1     // its index in out.Functions
	for _, n := range e.named(body) {
		switch n.Type(e.lang) {
		case "annotation":
			if name := n.ChildByFieldName("name", e.lang); name != nil {
				annotations = append(annotations, e.text(name))
			}
			continue
		case "comment", "documentation_comment":
			continue
		case "function_body":
			e.walk(n, current)
			if fn >= 0 {
				e.out.Functions[fn].EndLine = NodeEndLine(n)
			}
		case "method_signature", "declaration":
			current, fn = e.member(n, c, annotations)
		case "function_signature", "getter_signature", "setter_signature":
			current, fn = e.function(n, n, c, annotations)
		case "import_or_export":
			e.importOrExport(n)
		case "part_directive":
			e.part(n, "part!")
		case "part_of_directive":
			e.part(n, "part of!")
		case "class_definition":
			e.class(n, annotations)
		case "mixin_declaration", "extension_declaration", "extension_type_declaration", "enum_declaration":
			e.typeDecl(n, annotations)
		case "type_alias":
			e.typeAlias(n)
		case "initialized_identifier_list", "static_final_declaration_list":
			e.topVariables(body, n)
			e.walk(n, c)
		default:
			e.walk(n, c)
		}
		annotations = nil
	}
}

// member handles one class member and returns the context and function index
// that a following function_body belongs to.
func (e *dartExtractor) member(node *gotreesitter.Node, c dartContext, annotations []string) (dartContext, int) {
	current, fn := c, -1
	for _, n := range e.named(node) {
		switch n.Type(e.lang) {
		case "function_signature", "getter_signature", "setter_signature", "operator_signature",
			"constructor_signature", "constant_constructor_signature",
			"factory_constructor_signature", "redirecting_factory_constructor_signature":
			current, fn = e.function(n, node, c, annotations)
		case "initializers", "redirection":
			e.initializers(n, current)
		case "initialized_identifier_list", "static_final_declaration_list":
			e.fields(node, n, c)
			e.walk(n, c)
		}
	}
	return current, fn
}

// function records a function, method, accessor, operator, or constructor.
func (e *dartExtractor) function(sig, decl *gotreesitter.Node, c dartContext, annotations []string) (dartContext, int) {
	kind := sig.Type(e.lang)
	ctor := strings.Contains(kind, "constructor")

	var names []*gotreesitter.Node
	var params *gotreesitter.Node
	for _, n := range e.named(sig) {
		if n.Type(e.lang) == "formal_parameter_list" {
			params = n
			break // identifiers after the list are redirect targets
		}
		if n.Type(e.lang) == "identifier" {
			names = append(names, n)
		}
	}

	var name string
	switch {
	case kind == "operator_signature":
		for _, n := range e.named(sig) {
			if n.Type(e.lang) == "binary_operator" || strings.HasSuffix(n.Type(e.lang), "_operator") {
				name = "operator " + e.text(n)
				break
			}
		}
		if name == "" {
			name = "operator []"
		}
	case len(names) > 0:
		name = e.text(names[len(names)-1])
	default:
		return c, -1
	}

	f := parser.ParsedFunction{
		Name:      name,
		Kind:      graph.KindFunction,
		StartLine: NodeStartLine(decl),
		EndLine:   NodeEndLine(decl),
		Params:    e.params(params),
		Exported:  !strings.HasPrefix(name, "_"),
	}
	if c.class >= 0 {
		cls := e.out.Classes[c.class]
		f.ReceiverType = cls.Name
		f.IsMethod = !ctor
		f.QName = JoinQName(cls.QName, name)
	} else {
		f.QName = JoinQName(e.scope, name)
	}
	if !ctor && kind != "operator_signature" && len(names) > 0 {
		head := string(e.src[sig.StartByte():names[len(names)-1].StartByte()])
		f.ReturnType = dartReturnType(head)
	}
	f.Signature = CollapseWhitespace(e.text(sig))
	f.Decorators = append([]string(nil), annotations...)
	switch {
	case ctor:
		f.IsConstructor = true
		f.Decorators = append(f.Decorators, "dart:constructor")
		f.ReturnType = f.ReceiverType
	case kind == "setter_signature":
		f.Decorators = append(f.Decorators, "dart:setter")
	case kind == "getter_signature":
		f.Decorators = append(f.Decorators, "dart:getter")
	}
	for i := 0; i < decl.ChildCount(); i++ {
		if e.text(decl.Child(i)) == "static" {
			f.Decorators = append(f.Decorators, "dart:static")
		}
	}

	e.out.Functions = append(e.out.Functions, f)
	inner := dartContext{caller: f.QName, class: c.class}
	if params != nil {
		e.walk(params, inner) // default values
	}
	return inner, len(e.out.Functions) - 1
}

// dartReturnType strips modifiers from the text preceding a function name.
func dartReturnType(head string) string {
	var out []string
	for _, word := range strings.Fields(head) {
		switch word {
		case "static", "external", "abstract", "covariant", "get", "set":
		default:
			out = append(out, word)
		}
	}
	return strings.Join(out, " ")
}

func (e *dartExtractor) params(list *gotreesitter.Node) []graph.Param {
	var out []graph.Param
	var visit func(node *gotreesitter.Node, optional, named bool)
	visit = func(node *gotreesitter.Node, optional, named bool) {
		required := false
		for i := 0; i < node.ChildCount(); i++ {
			n := node.Child(i)
			switch n.Type(e.lang) {
			case "required":
				required = true
			case "optional_formal_parameters":
				visit(n, true, strings.HasPrefix(e.text(n), "{"))
			case "formal_parameter":
				p := graph.Param{Optional: optional && !(named && required)}
				required = strings.HasPrefix(e.text(n), "required ")
				if required {
					p.Optional = false
				}
				inner := n
				for _, child := range e.named(n) {
					if t := child.Type(e.lang); t == "constructor_param" || t == "super_formal_parameter" {
						inner = child
					}
				}
				var name *gotreesitter.Node
				for _, child := range e.named(inner) {
					if child.Type(e.lang) == "identifier" {
						name = child
					}
				}
				if name != nil {
					p.Name = e.text(name)
				}
				p.Type = e.typeOf(inner)
				out = append(out, p)
				required = false
			}
		}
	}
	if list != nil {
		visit(list, false, false)
	}
	return out
}

// typeOf returns the type written among the direct children of node.
func (e *dartExtractor) typeOf(node *gotreesitter.Node) string {
	var b strings.Builder
	for _, n := range e.named(node) {
		switch n.Type(e.lang) {
		case "type_identifier":
			if b.Len() > 0 {
				b.WriteByte('.')
			}
			b.WriteString(e.text(n))
		case "type_arguments", "nullable_type":
			b.WriteString(CollapseWhitespace(e.text(n)))
		case "function_type":
			return "Function"
		}
	}
	return b.String()
}

func (e *dartExtractor) class(node *gotreesitter.Node, annotations []string) {
	name := node.ChildByFieldName("name", e.lang)
	var bases, implements []string
	if super := node.ChildByFieldName("superclass", e.lang); super != nil {
		for _, n := range e.named(super) {
			switch n.Type(e.lang) {
			case "type_identifier":
				bases = append(bases, e.text(n))
			case "mixins":
				bases = append(bases, e.typeNames(n)...)
			}
		}
	}
	if in := node.ChildByFieldName("interfaces", e.lang); in != nil {
		implements = e.typeNames(in)
	}
	body := node.ChildByFieldName("body", e.lang)
	if name == nil {
		// class C = Base with M;
		for _, n := range e.named(node) {
			if n.Type(e.lang) != "mixin_application_class" {
				continue
			}
			for _, part := range e.named(n) {
				switch part.Type(e.lang) {
				case "identifier":
					name = part
				case "mixin_application":
					for _, m := range e.named(part) {
						switch m.Type(e.lang) {
						case "type_identifier":
							bases = append(bases, e.text(m))
						case "mixins":
							bases = append(bases, e.typeNames(m)...)
						case "interfaces":
							implements = e.typeNames(m)
						}
					}
				}
			}
		}
	}
	e.declare(node, name, body, graph.KindClass, bases, implements, annotations, "")
}

func (e *dartExtractor) typeDecl(node *gotreesitter.Node, annotations []string) {
	name := node.ChildByFieldName("name", e.lang)
	body := node.ChildByFieldName("body", e.lang)
	var bases, implements []string
	kind, form := graph.KindClass, ""
	switch node.Type(e.lang) {
	case "mixin_declaration":
		kind, form = graph.KindInterface, "dart:mixin"
		for _, n := range e.named(node) {
			switch n.Type(e.lang) {
			case "identifier":
				name = n
			case "type_identifier":
				bases = append(bases, e.text(n))
			case "interfaces":
				implements = e.typeNames(n)
			case "class_body":
				body = n
			}
		}
	case "extension_declaration":
		form = "dart:extension"
		if on := node.ChildByFieldName("class", e.lang); on != nil {
			bases = []string{e.text(on)}
		}
	case "extension_type_declaration":
		form = "dart:extension_type"
	case "enum_declaration":
		kind = graph.KindEnum
		for _, n := range e.named(node) {
			switch n.Type(e.lang) {
			case "mixins":
				bases = e.typeNames(n)
			case "interfaces":
				implements = e.typeNames(n)
			}
		}
	}
	e.declare(node, name, body, kind, bases, implements, annotations, form)
}

func (e *dartExtractor) declare(node, nameNode, body *gotreesitter.Node, kind graph.NodeKind, bases, implements, annotations []string, form string) {
	name := e.text(nameNode)
	if name == "" {
		// An unnamed extension still needs a node to hold its members.
		if form != "dart:extension" {
			return
		}
		name = fmt.Sprintf("<extension@%d>", NodeStartLine(node))
	}
	cls := parser.ParsedClass{
		Name:       name,
		QName:      JoinQName(e.scope, name),
		Kind:       kind,
		StartLine:  NodeStartLine(node),
		EndLine:    NodeEndLine(node),
		Exported:   !strings.HasPrefix(name, "_") && !strings.HasPrefix(name, "<"),
		Bases:      bases,
		Implements: implements,
		Decorators: append([]string(nil), annotations...),
	}
	if form != "" {
		cls.Decorators = append(cls.Decorators, form)
	}
	if rep := e.childOfType(node, "representation_declaration"); rep != nil {
		if t, n := rep.ChildByFieldName("type", e.lang), rep.ChildByFieldName("name", e.lang); t != nil && n != nil {
			cls.Fields = append(cls.Fields, e.field(cls.QName, e.text(n), e.text(t), rep, false))
		}
	}
	e.out.Classes = append(e.out.Classes, cls)
	idx := len(e.out.Classes) - 1
	if body == nil {
		return
	}
	c := dartContext{caller: cls.QName, class: idx}
	if body.Type(e.lang) == "enum_body" {
		for _, n := range e.named(body) {
			if n.Type(e.lang) == "enum_constant" {
				e.walk(n, c)
			}
		}
	}
	e.members(body, c)
}

func (e *dartExtractor) field(owner, name, typ string, decl *gotreesitter.Node, static bool) parser.ParsedField {
	return parser.ParsedField{
		Name:      name,
		QName:     JoinQName(owner, name),
		Type:      typ,
		StartLine: NodeStartLine(decl),
		EndLine:   NodeEndLine(decl),
		Exported:  !strings.HasPrefix(name, "_"),
		IsStatic:  static,
	}
}

func (e *dartExtractor) fields(decl, list *gotreesitter.Node, c dartContext) {
	if c.class < 0 {
		return
	}
	declared := e.typeOf(decl)
	static := false
	for i := 0; i < decl.ChildCount(); i++ {
		static = static || e.text(decl.Child(i)) == "static"
	}
	for _, item := range e.named(list) {
		name, typ := e.declared(item, declared)
		if name == "" {
			continue
		}
		cls := &e.out.Classes[c.class]
		cls.Fields = append(cls.Fields, e.field(cls.QName, name, typ, decl, static))
	}
}

func (e *dartExtractor) topVariables(program, list *gotreesitter.Node) {
	// The type of a top-level variable is a sibling preceding the list.
	var declared string
	var isConst bool
	prev := list.PrevSibling()
	for ; prev != nil && prev.Type(e.lang) != ";"; prev = prev.PrevSibling() {
		switch prev.Type(e.lang) {
		case "type_identifier":
			declared = e.text(prev) + declared
		case "type_arguments", "nullable_type":
			declared = e.text(prev) + declared
		case "const_builtin":
			isConst = true
		}
	}
	for _, item := range e.named(list) {
		name, typ := e.declared(item, declared)
		if name == "" {
			continue
		}
		e.out.Variables = append(e.out.Variables, parser.ParsedVariable{
			Name:      name,
			QName:     JoinQName(e.scope, name),
			Type:      typ,
			StartLine: NodeStartLine(item),
			EndLine:   NodeEndLine(item),
			Exported:  !strings.HasPrefix(name, "_"),
			IsConst:   isConst,
		})
	}
}

// declared returns the name of one declared variable and its type: the written
// one, or else the class that its initializer constructs.
func (e *dartExtractor) declared(item *gotreesitter.Node, typ string) (string, string) {
	parts := e.named(item)
	if len(parts) == 0 || parts[0].Type(e.lang) != "identifier" {
		return "", ""
	}
	if typ == "" && len(parts) > 1 {
		receiver, callee := e.initializer(parts[1:])
		switch {
		case dartIsTypeName(callee):
			typ = callee
		case dartIsTypeName(receiver) && !strings.Contains(receiver, "."):
			typ = receiver // named constructor
		}
	}
	return e.text(parts[0]), typ
}

// initializer describes the call that produces a value, if it is one call.
func (e *dartExtractor) initializer(value []*gotreesitter.Node) (receiver, callee string) {
	if len(value) == 0 {
		return "", ""
	}
	switch value[0].Type(e.lang) {
	case "unary_expression", "await_expression":
		return e.initializer(e.named(value[0]))
	case "new_expression", "const_object_expression":
		return e.constructed(value[0])
	case "identifier", "this", "super":
		var last dartCall
		end := e.chain(value, 0, func(call dartCall) { last = call }, nil)
		if end == len(value) && last.end == end {
			return last.receiver, last.callee
		}
	}
	return "", ""
}

func (e *dartExtractor) typeNames(node *gotreesitter.Node) []string {
	var out []string
	for _, n := range e.named(node) {
		if n.Type(e.lang) == "type_identifier" {
			out = append(out, e.text(n))
		}
	}
	return out
}

func (e *dartExtractor) typeAlias(node *gotreesitter.Node) {
	var name *gotreesitter.Node
	for _, n := range e.named(node) {
		if n.Type(e.lang) == "type_identifier" {
			name = n
			break
		}
	}
	if name == nil {
		return
	}
	e.out.TypeAliases = append(e.out.TypeAliases, parser.ParsedTypeAlias{
		Name:      e.text(name),
		QName:     JoinQName(e.scope, e.text(name)),
		IsAlias:   true,
		StartLine: NodeStartLine(node),
		EndLine:   NodeEndLine(node),
		Exported:  !strings.HasPrefix(e.text(name), "_"),
	})
}

func (e *dartExtractor) importOrExport(node *gotreesitter.Node) {
	imp := parser.ParsedImport{Line: NodeStartLine(node)}
	var visit func(n *gotreesitter.Node)
	visit = func(n *gotreesitter.Node) {
		switch n.Type(e.lang) {
		case "library_export":
			imp.Exported = true
		case "uri":
			// A conditional import lists alternatives; the first is the default.
			if imp.Path == "" {
				imp.Path = strings.Trim(e.text(n), `r'"`)
			}
			return
		case "combinator":
			hide := strings.HasPrefix(e.text(n), "hide")
			for _, id := range e.named(n) {
				if hide {
					imp.Names = append(imp.Names, "-"+e.text(id))
				} else {
					imp.Names = append(imp.Names, e.text(id))
				}
			}
			return
		case "identifier":
			imp.Alias = e.text(n)
			return
		case "configuration_uri":
			return
		}
		for _, child := range e.named(n) {
			visit(child)
		}
	}
	visit(node)
	if imp.Path == "" {
		return
	}
	imp.IsWildcard = len(imp.Names) == 0 || strings.HasPrefix(imp.Names[0], "-")
	imp.IsRelative = !strings.Contains(imp.Path, ":")
	e.out.Imports = append(e.out.Imports, imp)
}

func (e *dartExtractor) part(node *gotreesitter.Node, marker string) {
	uri := e.childOfType(node, "uri")
	if uri == nil {
		return // `part of library.name;` is covered by the owner's `part`.
	}
	path := strings.Trim(e.text(uri), `r'"`)
	e.out.Imports = append(e.out.Imports, parser.ParsedImport{
		Path:       path,
		Alias:      marker,
		Line:       NodeStartLine(node),
		IsRelative: !strings.Contains(path, ":"),
	})
}

// initializers records the constructor calls in an initializer list or a
// redirecting constructor.
func (e *dartExtractor) initializers(node *gotreesitter.Node, c dartContext) {
	entries := e.named(node)
	if node.Type(e.lang) == "redirection" {
		entries = []*gotreesitter.Node{node}
	}
	for _, entry := range entries {
		parts := e.named(entry)
		if len(parts) == 0 {
			continue
		}
		if kind := parts[0].Type(e.lang); kind != "super" && kind != "this" {
			e.walk(entry, c)
			continue
		}
		receiver := e.text(parts[0])
		name := receiver // unnamed constructor
		var args *gotreesitter.Node
		for _, n := range parts[1:] {
			switch n.Type(e.lang) {
			case "identifier":
				name = e.text(n)
			case "arguments":
				args = n
			}
		}
		if args == nil {
			e.walk(entry, c)
			continue
		}
		e.addCall(parts[0], c, receiver, name, args, true)
		e.walk(args, c)
	}
}

// dartCall is a call found in a selector chain. end is the index of the sibling
// following its arguments.
type dartCall struct {
	node             *gotreesitter.Node
	args             *gotreesitter.Node
	receiver, callee string
	end              int
}

// chain reads a primary expression and its selectors from siblings, reporting
// each call, and returns the index of the first sibling outside the chain. The
// receiver of a call is its dotted path, in which "()" marks an earlier call and
// "?" an expression without a name.
func (e *dartExtractor) chain(siblings []*gotreesitter.Node, i int, call func(dartCall), other func(*gotreesitter.Node)) int {
	start := siblings[i]
	path := []string{e.text(start)}
	i++
	emit := func(args *gotreesitter.Node, prefix []string, name string) {
		call(dartCall{node: start, args: args, receiver: strings.Join(prefix, "."), callee: name, end: i + 1})
	}
	visit := func(n *gotreesitter.Node) {
		if other != nil && n != nil {
			other(n)
		}
	}
	for ; i < len(siblings); i++ {
		n := siblings[i]
		switch n.Type(e.lang) {
		case "selector", "unconditional_assignable_selector", "conditional_assignable_selector":
			inner := n
			if n.Type(e.lang) == "selector" {
				parts := e.named(n)
				if len(parts) == 0 {
					continue // null assertion: x!
				}
				inner = parts[0]
			}
			if inner.Type(e.lang) == "argument_part" {
				args := e.childOfType(inner, "arguments")
				last := len(path) - 1
				switch {
				case strings.HasSuffix(path[last], "()") || path[last] == "?":
					// A returned function: f()() has no static name.
				default:
					emit(args, path[:last], path[last])
					path[last] += "()"
				}
				visit(args)
				continue
			}
			if name := e.childOfType(inner, "identifier"); name != nil {
				path = append(path, e.text(name))
			} else {
				path = append(path, "?")
				visit(inner)
			}
		case "cascade_section":
			e.cascade(n, start, strings.Join(path, "."), call, other)
		default:
			return i
		}
	}
	return i
}

// cascade reads `..name(...)`, whose receiver is the cascade target.
func (e *dartExtractor) cascade(node, start *gotreesitter.Node, receiver string, call func(dartCall), other func(*gotreesitter.Node)) {
	name := ""
	for _, n := range e.named(node) {
		switch n.Type(e.lang) {
		case "cascade_selector":
			if id := e.childOfType(n, "identifier"); id != nil {
				name = e.text(id)
			}
		case "argument_part":
			args := e.childOfType(n, "arguments")
			if name != "" {
				call(dartCall{node: start, args: args, receiver: receiver, callee: name})
				name = ""
			}
			if other != nil && args != nil {
				other(args)
			}
		default:
			if other != nil {
				other(n)
			}
		}
	}
}

// constructed names the class and constructor of `new X()` or `const X()`.
func (e *dartExtractor) constructed(node *gotreesitter.Node) (receiver, callee string) {
	var names []string
	for _, n := range e.named(node) {
		if t := n.Type(e.lang); t == "type_identifier" || t == "identifier" {
			names = append(names, e.text(n))
		}
	}
	if len(names) == 0 {
		return "", ""
	}
	return strings.Join(names[:len(names)-1], "."), names[len(names)-1]
}

// walk records the calls and local variables below node.
func (e *dartExtractor) walk(node *gotreesitter.Node, c dartContext) {
	if node == nil {
		return
	}
	switch node.Type(e.lang) {
	case "new_expression", "const_object_expression":
		receiver, callee := e.constructed(node)
		args := e.childOfType(node, "arguments")
		if callee != "" {
			e.addCall(node, c, receiver, callee, args, true)
		}
		e.walk(args, c)
		return
	case "local_variable_declaration":
		e.locals(node, c)
	case "for_loop_parts":
		e.loopVariable(node, c)
	case "local_function_declaration":
		if sig := e.find(node, "function_signature"); sig != nil {
			if name := sig.ChildByFieldName("name", e.lang); name != nil {
				e.addLocal(c, parser.ParsedLocalVar{Name: e.text(name), ExplicitType: "Function", Line: NodeStartLine(node)})
			}
		}
	case "relational_expression":
		if e.genericConstructor(node, c) {
			return
		}
	}
	children := e.named(node)
	for i := 0; i < len(children); {
		switch children[i].Type(e.lang) {
		case "identifier", "this", "super":
			i = e.chain(children, i,
				func(call dartCall) {
					e.addCall(call.node, c, call.receiver, call.callee, call.args, false)
				},
				func(n *gotreesitter.Node) { e.walk(n, c) })
		default:
			e.walk(children[i], c)
			i++
		}
	}
}

// genericConstructor handles `List<int>.filled(3)`, which the grammar reads as
// two comparisons followed by a shorthand access.
func (e *dartExtractor) genericConstructor(node *gotreesitter.Node, c dartContext) bool {
	parts := e.named(node)
	if len(parts) < 4 || parts[0].Type(e.lang) != "relational_expression" ||
		parts[2].Type(e.lang) != "dot_shorthand" || parts[3].Type(e.lang) != "selector" {
		return false
	}
	head := e.named(parts[0])
	name := e.childOfType(parts[2], "identifier")
	part := e.childOfType(parts[3], "argument_part")
	if len(head) == 0 || head[0].Type(e.lang) != "identifier" || name == nil || part == nil {
		return false
	}
	args := e.childOfType(part, "arguments")
	e.addCall(node, c, e.text(head[0]), e.text(name), args, true)
	e.walk(args, c)
	return true
}

func (e *dartExtractor) addCall(node *gotreesitter.Node, c dartContext, receiver, name string, args *gotreesitter.Node, constructor bool) {
	argc := 0
	if args != nil {
		for _, n := range e.named(args) {
			if t := n.Type(e.lang); t == "argument" || t == "named_argument" {
				argc++
			}
		}
	}
	e.out.Calls = append(e.out.Calls, parser.ParsedCall{
		CallerQName:   c.caller,
		CalleeName:    name,
		ReceiverName:  receiver,
		Line:          NodeStartLine(node),
		Col:           NodeStartCol(node),
		ArgumentCount: uint16(min(argc, 0xffff)),
		IsMethodCall:  receiver != "",
		IsConstructor: constructor || (receiver == "" && dartIsTypeName(name)),
	})
}

func (e *dartExtractor) addLocal(c dartContext, v parser.ParsedLocalVar) {
	v.ScopeQName = c.caller
	e.out.LocalVars = append(e.out.LocalVars, v)
}

func (e *dartExtractor) locals(node *gotreesitter.Node, c dartContext) {
	def := e.childOfType(node, "initialized_variable_definition")
	if def == nil {
		return
	}
	name := def.ChildByFieldName("name", e.lang)
	if name == nil {
		return
	}
	v := parser.ParsedLocalVar{Name: e.text(name), ExplicitType: e.typeOf(def), Line: NodeStartLine(node)}
	value := ChildrenByField(def, "value", e.lang)
	if v.ExplicitType == "" && len(value) > 0 {
		if t := value[0].Type(e.lang); t == "unary_expression" {
			v.UnwrapElement = strings.HasPrefix(e.text(value[0]), "await ")
		}
		v.InitReceiver, v.InitCallee = e.initializer(value)
		switch {
		case v.InitCallee != "":
		case len(value) == 1 && value[0].Type(e.lang) == "identifier":
			v.InitAlias = e.text(value[0])
		}
	}
	e.addLocal(c, v)
	// Further names in the same statement share the written type.
	for _, extra := range e.named(def) {
		if extra.Type(e.lang) == "initialized_identifier" {
			if name, typ := e.declared(extra, v.ExplicitType); name != "" {
				e.addLocal(c, parser.ParsedLocalVar{Name: name, ExplicitType: typ, Line: v.Line})
			}
		}
	}
}

func (e *dartExtractor) loopVariable(node *gotreesitter.Node, c dartContext) {
	name := node.ChildByFieldName("name", e.lang)
	if name == nil {
		return
	}
	v := parser.ParsedLocalVar{Name: e.text(name), ExplicitType: e.typeOf(node), Line: NodeStartLine(node)}
	if value := node.ChildByFieldName("value", e.lang); v.ExplicitType == "" && value != nil && value.Type(e.lang) == "identifier" {
		v.InitAlias, v.UnwrapElement = e.text(value), true
	}
	e.addLocal(c, v)
}

// named returns the named children of node, skipping comments.
func (e *dartExtractor) named(node *gotreesitter.Node) []*gotreesitter.Node {
	if node == nil {
		return nil
	}
	var out []*gotreesitter.Node
	for i := 0; i < node.NamedChildCount(); i++ {
		if child := node.NamedChild(i); child.Type(e.lang) != "comment" {
			out = append(out, child)
		}
	}
	return out
}

func (e *dartExtractor) childOfType(node *gotreesitter.Node, typ string) *gotreesitter.Node {
	for _, n := range e.named(node) {
		if n.Type(e.lang) == typ {
			return n
		}
	}
	return nil
}

func (e *dartExtractor) find(node *gotreesitter.Node, typ string) *gotreesitter.Node {
	for _, n := range e.named(node) {
		if n.Type(e.lang) == typ {
			return n
		}
		if found := e.find(n, typ); found != nil {
			return found
		}
	}
	return nil
}

func (e *dartExtractor) text(node *gotreesitter.Node) string {
	if node == nil {
		return ""
	}
	return node.Text(e.src)
}

// dartIsTypeName reports whether name follows the UpperCamelCase type naming
// convention.
func dartIsTypeName(name string) bool {
	name = strings.TrimLeft(name, "_$")
	return name != "" && unicode.IsUpper([]rune(name)[0])
}

var _ parser.LanguageParser = (*DartParser)(nil)
