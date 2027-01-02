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

const elixirLanguage = "elixir"

// ElixirParser extracts modules, functions, directives, and calls from Elixir
// source files.
//
// Imports are encoded by directive: alias (and require with :as) sets Alias;
// import sets IsWildcard, or Names when limited by :only; use sets neither and
// also records the module in the enclosing module's Bases. Calls made through
// the pipe operator count the piped value in ArgumentCount.
type ElixirParser struct {
	mgr *treesitter.Manager
}

// NewElixirParser constructs an Elixir LanguageParser backed by mgr.
func NewElixirParser(mgr *treesitter.Manager) (*ElixirParser, error) {
	if mgr == nil {
		return nil, ErrNilTreeSitterManager
	}
	return &ElixirParser{mgr: mgr}, nil
}

// RegisterElixir creates an ElixirParser backed by mgr and registers it into reg.
func RegisterElixir(reg *parser.Registry, mgr *treesitter.Manager) (*ElixirParser, error) {
	if reg == nil {
		return nil, fmt.Errorf("%w: nil registry", parser.ErrInvalidParser)
	}
	ep, err := NewElixirParser(mgr)
	if err != nil {
		return nil, err
	}
	if err := reg.Register(ep); err != nil {
		return nil, err
	}
	return ep, nil
}

// Language returns the canonical language name ("elixir").
func (p *ElixirParser) Language() string {
	return elixirLanguage
}

// Extensions returns the file extensions handled by ElixirParser.
func (p *ElixirParser) Extensions() []string {
	return []string{".ex", ".exs"}
}

// Parse parses an Elixir source file and returns its extracted symbols and calls.
func (p *ElixirParser) Parse(ctx context.Context, path string, source []byte) (*parser.ParsedFile, error) {
	if p == nil || p.mgr == nil {
		return nil, ErrNilTreeSitterManager
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	pt, err := p.mgr.ParseContext(ctx, elixirLanguage, source)
	if err != nil {
		return nil, err
	}
	defer pt.Release()

	scope := DeriveModuleScope(path, "")
	out := &parser.ParsedFile{
		Path:        path,
		Language:    elixirLanguage,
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
	e := elixirExtractor{
		src:     source,
		lang:    pt.Grammar,
		out:     out,
		scope:   scope,
		clauses: make(map[string]int),
	}
	e.walk(root, elixirContext{caller: JoinQName(scope, "<module>"), class: -1})
	return out, nil
}

type elixirExtractor struct {
	src     []byte
	lang    *gotreesitter.Language
	out     *parser.ParsedFile
	scope   string
	clauses map[string]int // "qname/arity" -> index in out.Functions
}

// elixirContext is the lexical position of the node being walked.
type elixirContext struct {
	module string // dotted name of the enclosing module
	caller string // QName that calls are attributed to
	class  int    // index of the enclosing module in out.Classes, or -1
	quoted bool   // inside quote: definitions belong to the expansion site
}

func (e *elixirExtractor) walk(node *gotreesitter.Node, c elixirContext) {
	if node == nil {
		return
	}
	switch node.Type(e.lang) {
	case "call":
		e.call(node, c, 0)
		return
	case "unary_operator":
		switch e.operator(node) {
		case "@":
			// Attributes, including typespecs, are not runtime calls.
			return
		case "&":
			if e.capture(node, c) {
				return
			}
		}
	case "binary_operator":
		if e.operator(node) == "|>" {
			e.walk(node.ChildByFieldName("left", e.lang), c)
			e.pipeStage(node.ChildByFieldName("right", e.lang), c)
			return
		}
	}
	e.walkChildren(node, c)
}

func (e *elixirExtractor) walkChildren(node *gotreesitter.Node, c elixirContext) {
	for i := 0; i < node.NamedChildCount(); i++ {
		e.walk(node.NamedChild(i), c)
	}
}

// pipeStage records the right side of `|>`, which receives the piped value as
// an extra first argument. A stage may omit parentheses and arguments.
func (e *elixirExtractor) pipeStage(node *gotreesitter.Node, c elixirContext) {
	if node == nil {
		return
	}
	switch node.Type(e.lang) {
	case "call":
		e.call(node, c, 1)
	case "identifier":
		e.addCall(node, c, "", e.text(node), 1, false)
	default:
		e.walk(node, c)
	}
}

// call handles a call node. piped is 1 when the node is a pipe stage.
func (e *elixirExtractor) call(node *gotreesitter.Node, c elixirContext, piped int) {
	target := node.ChildByFieldName("target", e.lang)
	if target == nil {
		e.walkChildren(node, c)
		return
	}
	args, block := e.argumentsOf(node)
	argc := piped + len(e.named(args))
	if block != nil {
		argc++
	}

	switch target.Type(e.lang) {
	case "identifier":
		name := e.text(target)
		switch name {
		case "defmodule", "defprotocol", "defimpl":
			if e.module(name, node, c) {
				return
			}
		case "def", "defp", "defmacro", "defmacrop", "defguard", "defguardp", "defdelegate":
			if e.definition(name, node, c) {
				return
			}
		case "alias", "import", "use", "require":
			if e.directive(name, node, c) {
				return
			}
		case "quote":
			c.quoted = true
		case "case", "cond", "if", "unless", "with", "for", "receive", "try",
			"unquote", "unquote_splicing", "defstruct", "defexception", "defoverridable":
			// Special forms and declarations: only their contents matter.
		default:
			e.addCall(node, c, "", name, argc, false)
		}
	case "dot":
		left := target.ChildByFieldName("left", e.lang)
		right := target.ChildByFieldName("right", e.lang)
		if left == nil {
			break
		}
		static := e.isStaticReceiver(left)
		if right == nil { // anonymous function call: fun.(x)
			if left.Type(e.lang) == "identifier" {
				e.addCall(node, c, "", e.text(left), argc, true)
			} else {
				e.walk(left, c)
			}
		} else {
			// Without parentheses or arguments, `value.name` is a field read.
			if static || args != nil || block != nil || piped > 0 {
				e.addCall(node, c, e.expand(left, c), e.text(right), argc, !static)
			}
			e.walk(left, c)
		}
	default:
		e.walk(target, c)
	}
	if args != nil {
		e.walk(args, c)
	}
	if block != nil {
		e.walk(block, c)
	}
}

func (e *elixirExtractor) addCall(node *gotreesitter.Node, c elixirContext, receiver, name string, argc int, dynamic bool) {
	e.out.Calls = append(e.out.Calls, parser.ParsedCall{
		CallerQName:   c.caller,
		CalleeName:    name,
		ReceiverName:  receiver,
		Line:          NodeStartLine(node),
		Col:           NodeStartCol(node),
		ArgumentCount: uint16(min(argc, 0xffff)),
		IsMethodCall:  receiver != "",
		IsDynamic:     dynamic,
	})
}

// capture records `&name/arity` and `&Mod.name/arity`. It reports false for
// other captures, such as `&Mod.name(&1)`, which are walked normally.
func (e *elixirExtractor) capture(node *gotreesitter.Node, c elixirContext) bool {
	op := node.ChildByFieldName("operand", e.lang)
	if op == nil || op.Type(e.lang) != "binary_operator" || e.operator(op) != "/" {
		return false
	}
	fn := op.ChildByFieldName("left", e.lang)
	arity := op.ChildByFieldName("right", e.lang)
	if fn == nil || arity == nil || arity.Type(e.lang) != "integer" {
		return false
	}
	n, err := strconv.Atoi(e.text(arity))
	if err != nil {
		return false
	}
	switch fn.Type(e.lang) {
	case "identifier":
		e.addCall(fn, c, "", e.text(fn), n, false)
		return true
	case "call":
		target := fn.ChildByFieldName("target", e.lang)
		if target == nil || target.Type(e.lang) != "dot" {
			return false
		}
		left := target.ChildByFieldName("left", e.lang)
		right := target.ChildByFieldName("right", e.lang)
		if left == nil || right == nil {
			return false
		}
		e.addCall(fn, c, e.expand(left, c), e.text(right), n, !e.isStaticReceiver(left))
		return true
	}
	return false
}

// module extracts defmodule, defprotocol, and defimpl.
func (e *elixirExtractor) module(keyword string, node *gotreesitter.Node, c elixirContext) bool {
	args, block := e.argumentsOf(node)
	items := e.named(args)
	if len(items) == 0 {
		return false
	}
	name := e.moduleName(items[0], c)
	if name == "" {
		return false
	}

	var implements []string
	kind := graph.KindModule
	switch keyword {
	case "defmodule":
		// A nested module is namespaced under its parent.
		if c.module != "" && !strings.HasPrefix(e.text(items[0]), "__MODULE__") {
			name = c.module + "." + name
		}
	case "defprotocol":
		kind = graph.KindInterface
	case "defimpl":
		// The implementation module is Protocol.Type; Type defaults to the
		// enclosing module.
		implements = []string{name}
		forType := c.module
		if node := e.option(items, "for"); node != nil {
			forType = e.moduleName(node, c)
		}
		if forType != "" {
			name += "." + forType
		}
	}

	c.module = name
	c.caller = JoinQName(e.scope, name)
	e.out.Classes = append(e.out.Classes, parser.ParsedClass{
		Name:       name[strings.LastIndex(name, ".")+1:],
		QName:      c.caller,
		Kind:       kind,
		StartLine:  NodeStartLine(node),
		EndLine:    NodeEndLine(node),
		Exported:   true,
		Implements: implements,
	})
	c.class = len(e.out.Classes) - 1
	if block != nil {
		e.walk(block, c)
	}
	// Keyword form: defmodule Foo, do: ...
	for _, item := range items[1:] {
		e.walk(item, c)
	}
	return true
}

// definition extracts one def-like clause. Clauses sharing a name and arity
// are one function; different arities are distinct functions.
func (e *elixirExtractor) definition(keyword string, node *gotreesitter.Node, c elixirContext) bool {
	args, block := e.argumentsOf(node)
	items := e.named(args)
	if len(items) == 0 {
		return false
	}
	head := items[0]
	var guard *gotreesitter.Node
	if head.Type(e.lang) == "binary_operator" && e.operator(head) == "when" {
		guard = head.ChildByFieldName("right", e.lang)
		head = head.ChildByFieldName("left", e.lang)
	}
	if head == nil {
		return false
	}

	var name string
	var paramNodes []*gotreesitter.Node
	switch head.Type(e.lang) {
	case "identifier":
		name = e.text(head)
	case "call":
		// Names built with unquote(...) are not statically known.
		target := head.ChildByFieldName("target", e.lang)
		if target == nil || target.Type(e.lang) != "identifier" || e.text(target) == "unquote" {
			return false
		}
		name = e.text(target)
		headArgs, _ := e.argumentsOf(head)
		paramNodes = e.named(headArgs)
	default:
		return false
	}

	var params []graph.Param
	for _, n := range paramNodes {
		params = append(params, e.param(n))
	}

	// A definition inside quote belongs to whichever module expands it, so only
	// its calls are kept, attributed to the enclosing macro.
	if !c.quoted {
		c.caller = JoinQName(e.scope, c.module, name)
		e.addFunction(keyword, name, node, c, params)
	}

	// defdelegate name(args), to: Mod, as: :other
	if keyword == "defdelegate" {
		if to := e.option(items, "to"); to != nil {
			callee := name
			if as := e.option(items, "as"); as != nil {
				callee = strings.TrimPrefix(e.text(as), ":")
			}
			e.addCall(node, c, e.expand(to, c), callee, len(params), false)
		}
		return true
	}

	for _, n := range paramNodes {
		e.walk(n, c)
	}
	e.walk(guard, c)
	for _, item := range items[1:] {
		e.walk(item, c)
	}
	e.walk(block, c)
	return true
}

// addFunction appends a function, or merges the clause into an earlier one.
func (e *elixirExtractor) addFunction(keyword, name string, node *gotreesitter.Node, c elixirContext, params []graph.Param) {
	key := c.caller + "/" + strconv.Itoa(len(params))
	if i, ok := e.clauses[key]; ok {
		fn := &e.out.Functions[i]
		fn.EndLine = NodeEndLine(node)
		for j := range params {
			fn.Params[j].Optional = fn.Params[j].Optional || params[j].Optional
		}
	} else {
		receiverType := ""
		if c.class >= 0 {
			receiverType = e.out.Classes[c.class].Name
		}
		e.clauses[key] = len(e.out.Functions)
		e.out.Functions = append(e.out.Functions, parser.ParsedFunction{
			Name:         name,
			QName:        c.caller,
			Kind:         graph.KindFunction,
			ReceiverType: receiverType,
			StartLine:    NodeStartLine(node),
			EndLine:      NodeEndLine(node),
			Params:       params,
			Signature:    keyword + " " + name + "/" + strconv.Itoa(len(params)),
			Exported:     !strings.HasSuffix(keyword, "p"),
		})
	}
}

func (e *elixirExtractor) param(node *gotreesitter.Node) graph.Param {
	var p graph.Param
	if node.Type(e.lang) == "binary_operator" {
		left := node.ChildByFieldName("left", e.lang)
		right := node.ChildByFieldName("right", e.lang)
		switch e.operator(node) {
		case `\\`:
			p.Optional = true
			node = left
		case "=": // pattern = name, or name = pattern
			node = left
			if right != nil && right.Type(e.lang) == "identifier" {
				node = right
			}
		}
	}
	if node != nil {
		p.Name = CollapseWhitespace(e.text(node))
	}
	return p
}

// directive extracts alias, import, use, and require.
func (e *elixirExtractor) directive(keyword string, node *gotreesitter.Node, c elixirContext) bool {
	args, _ := e.argumentsOf(node)
	items := e.named(args)
	if len(items) == 0 {
		return false
	}

	var paths []string
	first := items[0]
	if tuple := first.ChildByFieldName("right", e.lang); first.Type(e.lang) == "dot" && tuple != nil && tuple.Type(e.lang) == "tuple" {
		// alias Foo.{Bar, Baz}
		if left := first.ChildByFieldName("left", e.lang); left != nil {
			base := e.expand(left, c)
			for _, item := range e.named(tuple) {
				paths = append(paths, base+"."+e.text(item))
			}
		}
	} else if name := e.moduleName(first, c); name != "" {
		paths = []string{name}
	}
	if len(paths) == 0 {
		return false
	}

	as := ""
	if n := e.option(items, "as"); n != nil {
		as = e.text(n)
	}
	// A plain require only makes macros available; it binds no name.
	if keyword == "require" && as == "" {
		return true
	}

	for _, path := range paths {
		imp := parser.ParsedImport{Path: path, Line: NodeStartLine(node)}
		switch keyword {
		case "alias", "require":
			imp.Alias = as
			if imp.Alias == "" {
				imp.Alias = path[strings.LastIndex(path, ".")+1:]
			}
		case "import":
			if only := e.option(items, "only"); only != nil && only.Type(e.lang) == "list" {
				imp.Names = e.keywordNames(only)
			}
			imp.IsWildcard = len(imp.Names) == 0
		case "use":
			if c.class >= 0 {
				cls := &e.out.Classes[c.class]
				cls.Bases = append(cls.Bases, path)
			}
		}
		e.out.Imports = append(e.out.Imports, imp)
	}
	return true
}

// keywordNames returns the distinct keys of a list such as [from: 2, where: 3].
func (e *elixirExtractor) keywordNames(list *gotreesitter.Node) []string {
	var names []string
	seen := make(map[string]bool)
	for _, kw := range e.named(list) {
		for _, pair := range e.named(kw) {
			key := pair.ChildByFieldName("key", e.lang)
			if key == nil {
				continue
			}
			name := strings.TrimSuffix(strings.TrimSpace(e.text(key)), ":")
			if !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	return names
}

// option returns the value of the trailing keyword argument `name:`.
func (e *elixirExtractor) option(items []*gotreesitter.Node, name string) *gotreesitter.Node {
	for _, item := range items {
		if item.Type(e.lang) != "keywords" {
			continue
		}
		for _, pair := range e.named(item) {
			key := pair.ChildByFieldName("key", e.lang)
			if key != nil && strings.TrimSpace(e.text(key)) == name+":" {
				return pair.ChildByFieldName("value", e.lang)
			}
		}
	}
	return nil
}

func (e *elixirExtractor) argumentsOf(call *gotreesitter.Node) (args, block *gotreesitter.Node) {
	for i := 0; i < call.NamedChildCount(); i++ {
		switch child := call.NamedChild(i); child.Type(e.lang) {
		case "arguments":
			args = child
		case "do_block":
			block = child
		}
	}
	return args, block
}

// named returns the named children of node, skipping comments.
func (e *elixirExtractor) named(node *gotreesitter.Node) []*gotreesitter.Node {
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

// isStaticReceiver reports whether node names a module at compile time.
func (e *elixirExtractor) isStaticReceiver(node *gotreesitter.Node) bool {
	switch node.Type(e.lang) {
	case "alias", "atom":
		return true
	}
	return e.text(node) == "__MODULE__"
}

// expand returns the text of node with a leading __MODULE__ replaced by the
// enclosing module name.
func (e *elixirExtractor) expand(node *gotreesitter.Node, c elixirContext) string {
	text := CollapseWhitespace(e.text(node))
	if rest, ok := strings.CutPrefix(text, "__MODULE__"); ok && c.module != "" {
		return c.module + rest
	}
	return text
}

func (e *elixirExtractor) moduleName(node *gotreesitter.Node, c elixirContext) string {
	switch node.Type(e.lang) {
	case "alias", "atom", "dot":
		return e.expand(node, c)
	case "identifier":
		if e.text(node) == "__MODULE__" {
			return c.module
		}
	}
	return ""
}

func (e *elixirExtractor) operator(node *gotreesitter.Node) string {
	return strings.TrimSpace(e.text(node.ChildByFieldName("operator", e.lang)))
}

func (e *elixirExtractor) text(node *gotreesitter.Node) string {
	if node == nil {
		return ""
	}
	return node.Text(e.src)
}

var _ parser.LanguageParser = (*ElixirParser)(nil)
