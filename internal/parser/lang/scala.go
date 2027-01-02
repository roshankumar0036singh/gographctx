package lang

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/odvcencio/gotreesitter"
	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
)

// ScalaParser extracts packages, imports, classes, case classes, traits,
// objects (including companion objects), enums, type aliases, methods,
// local variable bindings, and call sites from Scala (.scala, .sc) files.
type ScalaParser struct {
	mgr *treesitter.Manager
}

// NewScalaParser constructs a Scala LanguageParser backed by mgr.
func NewScalaParser(mgr *treesitter.Manager) (*ScalaParser, error) {
	if mgr == nil {
		return nil, ErrNilTreeSitterManager
	}
	return &ScalaParser{mgr: mgr}, nil
}

// RegisterScala creates a ScalaParser backed by mgr and registers it into reg.
func RegisterScala(reg *parser.Registry, mgr *treesitter.Manager) (*ScalaParser, error) {
	if reg == nil {
		return nil, fmt.Errorf("%w: nil registry", parser.ErrInvalidParser)
	}
	sp, err := NewScalaParser(mgr)
	if err != nil {
		return nil, err
	}
	if err := reg.Register(sp); err != nil {
		return nil, err
	}
	return sp, nil
}

// Language returns the canonical language name ("scala").
func (p *ScalaParser) Language() string {
	return treesitter.LangScala
}

// Extensions returns the file extensions handled by ScalaParser ([".scala", ".sc"]).
func (p *ScalaParser) Extensions() []string {
	return treesitter.ExtensionsForLanguage(treesitter.LangScala)
}

// Parse parses a Scala source file in a single AST pass and returns a ParsedFile.
func (p *ScalaParser) Parse(ctx context.Context, path string, source []byte) (*parser.ParsedFile, error) {
	if p == nil || p.mgr == nil {
		return nil, ErrNilTreeSitterManager
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	pt, err := p.mgr.ParseContext(ctx, treesitter.LangScala, source)
	if err != nil {
		return nil, err
	}
	defer pt.Release()

	root := pt.RootNode()
	lang := pt.Grammar

	out := &parser.ParsedFile{
		Path:        path,
		Language:    treesitter.LangScala,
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

	pkg := extractScalaTopLevelPackage(root, source, lang)
	out.Package = pkg
	scope := pkg
	if scope == "" {
		scope = deriveScalaFallbackScope(path)
	}

	ext := &scalaExtractor{
		src:         source,
		lang:        lang,
		out:         out,
		typeByScope: make(map[string]map[string]bool),
	}
	ext.prescanTypeNames(root, scope)
	ext.walkBlock(root, scalaContext{scope: scope, caller: scope})
	ext.sortOutputs()

	return out, nil
}

// extractScalaTopLevelPackage joins consecutive top-level package clauses
// (e.g., "package com.example\npackage sub" -> "com.example.sub").
func extractScalaTopLevelPackage(root *gotreesitter.Node, src []byte, lang *gotreesitter.Language) string {
	var parts []string
	for i := 0; i < root.NamedChildCount(); i++ {
		ch := root.NamedChild(i)
		if ch == nil || ch.Type(lang) != "package_clause" {
			continue
		}
		// Skip scoped package blocks (package foo { ... }); they scope their body only.
		if ch.ChildByFieldName("body", lang) != nil {
			continue
		}
		if nameNode := ch.ChildByFieldName("name", lang); nameNode != nil {
			if name := cleanScalaDotted(nameNode.Text(src)); name != "" {
				parts = append(parts, name)
			}
		}
	}
	return strings.Join(parts, ".")
}

func deriveScalaFallbackScope(path string) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return ""
	}
	slash := filepath.ToSlash(filepath.Clean(trimmed))
	dir := filepath.ToSlash(filepath.Dir(slash))
	if dir == "." || dir == "/" || filepath.IsAbs(trimmed) || strings.HasPrefix(slash, "/") || strings.HasPrefix(dir, "..") {
		return strings.TrimSuffix(filepath.Base(slash), filepath.Ext(slash))
	}
	return strings.ReplaceAll(dir, "/", ".")
}

type scalaContext struct {
	scope       string // enclosing package or type QName (using "::" inside types)
	caller      string // QName that call sites are attributed to
	enclosingTy string // simple name of enclosing class/trait/object/enum, if any
	inFunction  bool   // true when walking a function/method body
}

type scalaExtractor struct {
	src         []byte
	lang        *gotreesitter.Language
	out         *parser.ParsedFile
	typeByScope map[string]map[string]bool // scope -> set of class/trait/enum simple names
}

// prescanTypeNames records class/trait/enum names per scope so that companion
// objects declared either before or after their companion type receive the
// canonical "<scope>::<Name>$" QName and "companion" decorator.
func (e *scalaExtractor) prescanTypeNames(node *gotreesitter.Node, scope string) {
	if node == nil {
		return
	}
	for i := 0; i < node.NamedChildCount(); i++ {
		ch := node.NamedChild(i)
		if ch == nil {
			continue
		}
		switch ch.Type(e.lang) {
		case "package_clause":
			if body := ch.ChildByFieldName("body", e.lang); body != nil {
				subScope := scope
				if nameNode := ch.ChildByFieldName("name", e.lang); nameNode != nil {
					if pkgName := cleanScalaDotted(e.text(nameNode)); pkgName != "" {
						if subScope == "" {
							subScope = pkgName
						} else {
							subScope = subScope + "." + pkgName
						}
					}
				}
				e.prescanTypeNames(body, subScope)
			}
		case "class_definition", "trait_definition", "enum_definition":
			if name := e.nameOf(ch); name != "" {
				if e.typeByScope[scope] == nil {
					e.typeByScope[scope] = make(map[string]bool)
				}
				e.typeByScope[scope][name] = true
				if body := ch.ChildByFieldName("body", e.lang); body != nil {
					e.prescanTypeNames(body, JoinQName(scope, name))
				}
			}
		case "object_definition":
			if name := e.nameOf(ch); name != "" {
				if body := ch.ChildByFieldName("body", e.lang); body != nil {
					e.prescanTypeNames(body, JoinQName(scope, name))
				}
			}
		case "package_object":
			if name := e.nameOf(ch); name != "" {
				if body := ch.ChildByFieldName("body", e.lang); body != nil {
					subScope := name
					if scope != "" {
						subScope = scope + "." + name
					}
					e.prescanTypeNames(body, subScope)
				}
			}
		}
	}
}

func (e *scalaExtractor) walkBlock(node *gotreesitter.Node, c scalaContext) {
	if node == nil {
		return
	}
	for i := 0; i < node.NamedChildCount(); i++ {
		e.walkNode(node.NamedChild(i), c)
	}
}

func (e *scalaExtractor) walkNode(node *gotreesitter.Node, c scalaContext) {
	if node == nil {
		return
	}
	switch node.Type(e.lang) {
	case "package_clause":
		if body := node.ChildByFieldName("body", e.lang); body != nil {
			subScope := c.scope
			if nameNode := node.ChildByFieldName("name", e.lang); nameNode != nil {
				if pkgName := cleanScalaDotted(e.text(nameNode)); pkgName != "" {
					if subScope == "" {
						subScope = pkgName
					} else {
						subScope = subScope + "." + pkgName
					}
				}
			}
			e.walkBlock(body, scalaContext{scope: subScope, caller: subScope})
		}
		return
	case "import_declaration":
		e.extractImport(node)
		return
	case "class_definition":
		e.extractType(node, graph.KindClass, c)
		return
	case "trait_definition":
		e.extractType(node, graph.KindInterface, c)
		return
	case "object_definition":
		e.extractObject(node, false, c)
		return
	case "package_object":
		e.extractObject(node, true, c)
		return
	case "enum_definition":
		e.extractEnum(node, c)
		return
	case "type_definition", "type_declaration":
		e.extractTypeAlias(node, c)
		return
	case "function_definition", "function_declaration":
		e.extractFunction(node, c)
		return
	case "val_definition", "var_definition", "val_declaration", "var_declaration":
		e.extractValOrVar(node, c)
		return
	case "call_expression":
		e.extractCall(node, c)
		return
	case "instance_expression":
		e.extractInstance(node, c)
		return
	case "infix_expression":
		e.extractInfix(node, c)
		return
	}

	for i := 0; i < node.NamedChildCount(); i++ {
		e.walkNode(node.NamedChild(i), c)
	}
}

func (e *scalaExtractor) extractImport(node *gotreesitter.Node) {
	line := NodeStartLine(node)
	var pathParts []string
	var selectorNode *gotreesitter.Node
	hasWildcard := false

	for i := 0; i < node.NamedChildCount(); i++ {
		ch := node.NamedChild(i)
		if ch == nil {
			continue
		}
		switch ch.Type(e.lang) {
		case "identifier", "stable_identifier":
			if part := cleanScalaDotted(e.text(ch)); part != "" {
				pathParts = append(pathParts, part)
			}
		case "namespace_wildcard", "wildcard":
			hasWildcard = true
		case "namespace_selectors":
			selectorNode = ch
		}
	}

	basePath := strings.Join(pathParts, ".")
	if basePath == "" {
		return
	}

	if selectorNode == nil {
		e.out.Imports = append(e.out.Imports, parser.ParsedImport{
			Path:       basePath,
			Line:       line,
			IsWildcard: hasWildcard,
		})
		return
	}

	var names []string
	groupWildcard := false
	for i := 0; i < selectorNode.NamedChildCount(); i++ {
		sel := selectorNode.NamedChild(i)
		if sel == nil {
			continue
		}
		switch sel.Type(e.lang) {
		case "identifier":
			if name := strings.TrimSpace(e.text(sel)); name != "" {
				if name == "_" || name == "*" {
					groupWildcard = true
				} else {
					names = append(names, name)
				}
			}
		case "namespace_wildcard", "wildcard":
			groupWildcard = true
		case "arrow_renamed_identifier", "as_renamed_identifier":
			origNode := sel.ChildByFieldName("name", e.lang)
			aliasNode := sel.ChildByFieldName("alias", e.lang)
			orig := strings.TrimSpace(e.text(origNode))
			alias := strings.TrimSpace(e.text(aliasNode))
			// In Scala, "import a.{Foo => _}" hides Foo rather than importing it.
			if orig == "" || alias == "_" {
				continue
			}
			e.out.Imports = append(e.out.Imports, parser.ParsedImport{
				Path:  basePath + "." + orig,
				Alias: alias,
				Line:  line,
			})
		}
	}

	if len(names) > 0 || groupWildcard {
		sort.Strings(names)
		e.out.Imports = append(e.out.Imports, parser.ParsedImport{
			Path:       basePath,
			Names:      names,
			Line:       line,
			IsWildcard: groupWildcard,
		})
	}
}

func (e *scalaExtractor) extractType(node *gotreesitter.Node, kind graph.NodeKind, c scalaContext) {
	name := e.nameOf(node)
	if name == "" {
		return
	}
	qname := JoinQName(c.scope, name)
	decorators := e.extractAnnotations(node)
	if e.hasKeyword(node, "case") {
		decorators = append(decorators, "case")
	}
	if e.hasModifier(node, "sealed") {
		decorators = append(decorators, "sealed")
	}
	if e.hasModifier(node, "abstract") {
		decorators = append(decorators, "abstract")
	}

	cls := parser.ParsedClass{
		Name:       name,
		QName:      qname,
		Kind:       kind,
		StartLine:  NodeStartLine(node),
		EndLine:    NodeEndLine(node),
		Exported:   e.isExported(node),
		Bases:      e.extractExtendsBases(node),
		TypeParams: e.extractTypeParams(node),
		Decorators: decorators,
		Docstring:  LeadingDocComment(node, e.src, e.lang),
	}

	// Primary constructor parameters (class_parameters) become fields.
	for i := 0; i < node.NamedChildCount(); i++ {
		ch := node.NamedChild(i)
		if ch != nil && ch.Type(e.lang) == "class_parameters" {
			cls.Fields = append(cls.Fields, e.extractClassParamFields(ch, qname)...)
		}
	}

	body := node.ChildByFieldName("body", e.lang)
	if body != nil {
		cls.Fields = append(cls.Fields, e.extractTemplateFields(body, qname, false)...)
	}

	e.out.Classes = append(e.out.Classes, cls)

	// Walk constructor arguments inside extends_clause (e.g., extends BaseWorker(id)).
	if extClause := node.ChildByFieldName("extend", e.lang); extClause != nil {
		for i := 0; i < extClause.NamedChildCount(); i++ {
			ch := extClause.NamedChild(i)
			if ch != nil && ch.Type(e.lang) == "arguments" {
				e.walkNode(ch, scalaContext{scope: qname, caller: qname, enclosingTy: name})
			}
		}
	}

	if body != nil {
		e.walkTemplateBody(body, scalaContext{
			scope:       qname,
			caller:      qname,
			enclosingTy: name,
		})
	}
}

func (e *scalaExtractor) extractObject(node *gotreesitter.Node, isPkgObj bool, c scalaContext) {
	name := e.nameOf(node)
	if name == "" {
		return
	}

	isCompanion := !isPkgObj && e.typeByScope[c.scope] != nil && e.typeByScope[c.scope][name]
	var qname string
	if isPkgObj {
		if c.scope == "" {
			qname = name
		} else {
			qname = c.scope + "." + name
		}
	} else if isCompanion {
		// Distinguish companion object QName from its companion class/trait/enum
		// using Scala/JVM's canonical "$" suffix while keeping Name == name.
		qname = JoinQName(c.scope, name+"$")
	} else {
		qname = JoinQName(c.scope, name)
	}

	decorators := e.extractAnnotations(node)
	if isPkgObj {
		decorators = append(decorators, "package_object")
	} else {
		decorators = append(decorators, "object")
		if isCompanion {
			decorators = append(decorators, "companion")
		}
	}
	if e.hasKeyword(node, "case") {
		decorators = append(decorators, "case")
	}

	cls := parser.ParsedClass{
		Name:       name,
		QName:      qname,
		Kind:       graph.KindModule,
		StartLine:  NodeStartLine(node),
		EndLine:    NodeEndLine(node),
		Exported:   e.isExported(node),
		Bases:      e.extractExtendsBases(node),
		Decorators: decorators,
		Docstring:  LeadingDocComment(node, e.src, e.lang),
	}

	body := node.ChildByFieldName("body", e.lang)
	if body != nil {
		cls.Fields = append(cls.Fields, e.extractTemplateFields(body, qname, true)...)
	}
	e.out.Classes = append(e.out.Classes, cls)

	if body != nil {
		e.walkTemplateBody(body, scalaContext{
			scope:       qname,
			caller:      qname,
			enclosingTy: name,
		})
	}
}

func (e *scalaExtractor) extractEnum(node *gotreesitter.Node, c scalaContext) {
	name := e.nameOf(node)
	if name == "" {
		return
	}
	qname := JoinQName(c.scope, name)
	cls := parser.ParsedClass{
		Name:       name,
		QName:      qname,
		Kind:       graph.KindEnum,
		StartLine:  NodeStartLine(node),
		EndLine:    NodeEndLine(node),
		Exported:   e.isExported(node),
		Bases:      e.extractExtendsBases(node),
		TypeParams: e.extractTypeParams(node),
		Decorators: e.extractAnnotations(node),
		Docstring:  LeadingDocComment(node, e.src, e.lang),
	}

	body := node.ChildByFieldName("body", e.lang)
	if body != nil {
		cls.Fields = append(cls.Fields, e.extractEnumCases(body, qname)...)
		cls.Fields = append(cls.Fields, e.extractTemplateFields(body, qname, false)...)
	}
	e.out.Classes = append(e.out.Classes, cls)

	if body != nil {
		e.walkTemplateBody(body, scalaContext{
			scope:       qname,
			caller:      qname,
			enclosingTy: name,
		})
	}
}

func (e *scalaExtractor) extractEnumCases(body *gotreesitter.Node, ownerQName string) []parser.ParsedField {
	var fields []parser.ParsedField
	for i := 0; i < body.NamedChildCount(); i++ {
		ch := body.NamedChild(i)
		if ch == nil || ch.Type(e.lang) != "enum_case_definitions" {
			continue
		}
		for j := 0; j < ch.NamedChildCount(); j++ {
			ec := ch.NamedChild(j)
			if ec == nil {
				continue
			}
			typ := ec.Type(e.lang)
			if typ != "simple_enum_case" && typ != "full_enum_case" {
				continue
			}
			caseName := e.nameOf(ec)
			if caseName == "" {
				continue
			}
			fields = append(fields, parser.ParsedField{
				Name:      caseName,
				QName:     JoinQName(ownerQName, caseName),
				StartLine: NodeStartLine(ec),
				EndLine:   NodeEndLine(ec),
				Exported:  true,
				IsStatic:  true,
			})
		}
	}
	return fields
}

func (e *scalaExtractor) walkTemplateBody(body *gotreesitter.Node, c scalaContext) {
	for i := 0; i < body.NamedChildCount(); i++ {
		ch := body.NamedChild(i)
		if ch == nil {
			continue
		}
		// Template-level val/var definitions were already recorded as ParsedField on
		// the enclosing ParsedClass; still walk their RHS expressions for call sites.
		switch ch.Type(e.lang) {
		case "val_definition", "var_definition":
			if valNode := ch.ChildByFieldName("value", e.lang); valNode != nil {
				e.walkNode(valNode, c)
			}
		case "val_declaration", "var_declaration", "enum_case_definitions":
			continue
		default:
			e.walkNode(ch, c)
		}
	}
}

func (e *scalaExtractor) extractTypeAlias(node *gotreesitter.Node, c scalaContext) {
	name := e.nameOf(node)
	if name == "" {
		return
	}
	underlying := ""
	if tyNode := node.ChildByFieldName("type", e.lang); tyNode != nil {
		underlying = CollapseWhitespace(e.text(tyNode))
	}
	e.out.TypeAliases = append(e.out.TypeAliases, parser.ParsedTypeAlias{
		Name:           name,
		QName:          JoinQName(c.scope, name),
		UnderlyingType: underlying,
		IsAlias:        true,
		StartLine:      NodeStartLine(node),
		EndLine:        NodeEndLine(node),
		Exported:       e.isExported(node),
		TypeParams:     e.extractTypeParams(node),
		Docstring:      LeadingDocComment(node, e.src, e.lang),
	})
}

func (e *scalaExtractor) extractFunction(node *gotreesitter.Node, c scalaContext) {
	name := e.nameOf(node)
	if name == "" {
		return
	}

	isCtor := name == "this"
	isMethod := c.enclosingTy != ""
	qname := JoinQName(c.scope, name)

	var params []graph.Param
	var typeParams []string
	for _, pNode := range ChildrenByField(node, "parameters", e.lang) {
		switch pNode.Type(e.lang) {
		case "type_parameters":
			typeParams = append(typeParams, e.collectTypeParamNames(pNode)...)
		case "parameters":
			params = append(params, e.extractParams(pNode)...)
		}
	}
	if len(typeParams) == 0 {
		typeParams = e.extractTypeParams(node)
	}

	returnType := ""
	if rtNode := node.ChildByFieldName("return_type", e.lang); rtNode != nil {
		returnType = CollapseWhitespace(e.text(rtNode))
	}

	fn := parser.ParsedFunction{
		Name:          name,
		QName:         qname,
		Kind:          graph.KindFunction,
		ReceiverType:  c.enclosingTy,
		StartLine:     NodeStartLine(node),
		EndLine:       NodeEndLine(node),
		Params:        params,
		ReturnType:    returnType,
		Signature:     buildScalaSignature(name, typeParams, params, returnType),
		TypeParams:    typeParams,
		Exported:      e.isExported(node),
		IsMethod:      isMethod,
		IsConstructor: isCtor,
		Decorators:    e.extractAnnotations(node),
		Docstring:     LeadingDocComment(node, e.src, e.lang),
		Complexity:    1,
	}

	body := node.ChildByFieldName("body", e.lang)
	if body != nil {
		fn.Complexity = e.estimateComplexity(body)
	}

	e.out.Functions = append(e.out.Functions, fn)

	if body != nil {
		e.walkNode(body, scalaContext{
			scope:       qname,
			caller:      qname,
			enclosingTy: c.enclosingTy,
			inFunction:  true,
		})
	}
}

func (e *scalaExtractor) extractValOrVar(node *gotreesitter.Node, c scalaContext) {
	isConst := node.Type(e.lang) == "val_definition" || node.Type(e.lang) == "val_declaration"
	patNode := node.ChildByFieldName("pattern", e.lang)
	name := strings.TrimSpace(e.text(patNode))
	explicitType := ""
	if tyNode := node.ChildByFieldName("type", e.lang); tyNode != nil {
		explicitType = CollapseWhitespace(e.text(tyNode))
	}
	valNode := node.ChildByFieldName("value", e.lang)

	if c.inFunction {
		if isSimpleIdent(name) {
			lv := parser.ParsedLocalVar{
				ScopeQName:   c.caller,
				Name:         name,
				ExplicitType: explicitType,
				Line:         NodeStartLine(node),
			}
			e.populateLocalVarInit(&lv, valNode)
			e.out.LocalVars = append(e.out.LocalVars, lv)
		}
	} else if c.enclosingTy == "" && isSimpleIdent(name) {
		e.out.Variables = append(e.out.Variables, parser.ParsedVariable{
			Name:      name,
			QName:     JoinQName(c.scope, name),
			Type:      explicitType,
			StartLine: NodeStartLine(node),
			EndLine:   NodeEndLine(node),
			Exported:  e.isExported(node),
			IsConst:   isConst,
			Docstring: LeadingDocComment(node, e.src, e.lang),
		})
	}

	if valNode != nil {
		e.walkNode(valNode, c)
	}
}

func (e *scalaExtractor) populateLocalVarInit(lv *parser.ParsedLocalVar, valNode *gotreesitter.Node) {
	if valNode == nil {
		return
	}
	switch valNode.Type(e.lang) {
	case "instance_expression":
		_, typeName, _ := e.extractInstanceTarget(valNode)
		if typeName != "" {
			lv.InitCallee = typeName
			lv.IsConstructor = true
		}
	case "call_expression":
		fnNode := valNode.ChildByFieldName("function", e.lang)
		fnNode, _ = e.unwrapGenericFunction(fnNode)
		if fnNode == nil {
			return
		}
		switch fnNode.Type(e.lang) {
		case "identifier":
			callee := strings.TrimSpace(e.text(fnNode))
			lv.InitCallee = callee
			if startsUpper(callee) {
				lv.IsConstructor = true
			}
		case "field_expression":
			recv, field := e.splitFieldExpr(fnNode)
			lv.InitReceiver = recv
			lv.InitCallee = field
			if field == "apply" {
				lv.IsConstructor = true
			}
		}
	}
}

func (e *scalaExtractor) extractCall(node *gotreesitter.Node, c scalaContext) {
	fnNode := node.ChildByFieldName("function", e.lang)
	argsNode := node.ChildByFieldName("arguments", e.lang)
	argCount := e.countArguments(argsNode)

	targetNode, typeArgs := e.unwrapGenericFunction(fnNode)

	call := parser.ParsedCall{
		CallerQName:   c.caller,
		Line:          NodeStartLine(node),
		Col:           NodeStartCol(node),
		ArgumentCount: argCount,
	}
	if len(typeArgs) > 0 {
		call.HasTypeArgs = true
		call.TypeArgCount = uint8(min(len(typeArgs), 255))
		call.TypeArgNames = typeArgs
	}

	recorded := false
	if targetNode != nil {
		switch targetNode.Type(e.lang) {
		case "identifier":
			callee := strings.TrimSpace(e.text(targetNode))
			if callee != "" {
				call.CalleeName = callee
				if callee == "this" || callee == "super" {
					call.IsConstructor = true
				}
				recorded = true
			}
		case "field_expression":
			valNode := targetNode.ChildByFieldName("value", e.lang)
			fieldNode := targetNode.ChildByFieldName("field", e.lang)
			field := strings.TrimSpace(e.text(fieldNode))
			if field != "" {
				call.CalleeName = field
				call.IsMethodCall = true
				call.ReceiverName = e.receiverText(valNode)
				recorded = true
			}
			// Walk receiver sub-expression for chained calls (e.g., a().b()).
			if valNode != nil {
				e.walkNode(valNode, c)
			}
		default:
			// Dynamic/chained call target (e.g., curried f(x)(y) or closure call).
			e.walkNode(targetNode, c)
		}
	}

	if recorded {
		e.out.Calls = append(e.out.Calls, call)
	}

	if argsNode != nil {
		e.walkNode(argsNode, c)
	}
}

func (e *scalaExtractor) extractInstance(node *gotreesitter.Node, c scalaContext) {
	qualifier, typeName, typeArgs := e.extractInstanceTarget(node)
	argsNode := node.ChildByFieldName("arguments", e.lang)

	if typeName != "" {
		call := parser.ParsedCall{
			CallerQName:   c.caller,
			CalleeName:    typeName,
			Qualifier:     qualifier,
			Line:          NodeStartLine(node),
			Col:           NodeStartCol(node),
			ArgumentCount: e.countArguments(argsNode),
			IsConstructor: true,
		}
		if len(typeArgs) > 0 {
			call.HasTypeArgs = true
			call.TypeArgCount = uint8(min(len(typeArgs), 255))
			call.TypeArgNames = typeArgs
		}
		e.out.Calls = append(e.out.Calls, call)
	}

	// Walk constructor arguments and anonymous class template body if present.
	for i := 0; i < node.NamedChildCount(); i++ {
		ch := node.NamedChild(i)
		if ch == nil {
			continue
		}
		switch ch.Type(e.lang) {
		case "arguments", "template_body":
			e.walkNode(ch, c)
		}
	}
}

func (e *scalaExtractor) extractInfix(node *gotreesitter.Node, c scalaContext) {
	left := node.ChildByFieldName("left", e.lang)
	op := node.ChildByFieldName("operator", e.lang)
	right := node.ChildByFieldName("right", e.lang)

	if left != nil {
		e.walkNode(left, c)
	}

	// Only alphabetic identifier operators (e.g., "list map f") represent Scala
	// infix method calls; symbolic operator_identifiers (+, ==, &&) are skipped.
	if op != nil && op.Type(e.lang) == "identifier" {
		if opName := strings.TrimSpace(e.text(op)); opName != "" {
			argCount := uint16(1)
			if right != nil && right.Type(e.lang) == "tuple_expression" {
				argCount = uint16(right.NamedChildCount())
			}
			e.out.Calls = append(e.out.Calls, parser.ParsedCall{
				CallerQName:   c.caller,
				CalleeName:    opName,
				ReceiverName:  e.receiverText(left),
				Line:          NodeStartLine(op),
				Col:           NodeStartCol(op),
				ArgumentCount: argCount,
				IsMethodCall:  true,
			})
		}
	}

	if right != nil {
		e.walkNode(right, c)
	}
}

func (e *scalaExtractor) extractInstanceTarget(node *gotreesitter.Node) (qualifier, typeName string, typeArgs []string) {
	for i := 0; i < node.NamedChildCount(); i++ {
		ch := node.NamedChild(i)
		if ch == nil {
			continue
		}
		switch ch.Type(e.lang) {
		case "type_identifier":
			return "", strings.TrimSpace(e.text(ch)), nil
		case "stable_type_identifier":
			q, name := splitQualifiedType(cleanScalaDotted(e.text(ch)))
			return q, name, nil
		case "generic_type":
			tyNode := ch.ChildByFieldName("type", e.lang)
			argsNode := ch.ChildByFieldName("type_arguments", e.lang)
			q, name := splitQualifiedType(cleanScalaDotted(e.text(tyNode)))
			return q, name, e.collectTypeArgNames(argsNode)
		}
	}
	return "", "", nil
}

func (e *scalaExtractor) unwrapGenericFunction(fnNode *gotreesitter.Node) (*gotreesitter.Node, []string) {
	if fnNode == nil || fnNode.Type(e.lang) != "generic_function" {
		return fnNode, nil
	}
	inner := fnNode.ChildByFieldName("function", e.lang)
	typeArgsNode := fnNode.ChildByFieldName("type_arguments", e.lang)
	return inner, e.collectTypeArgNames(typeArgsNode)
}

func (e *scalaExtractor) collectTypeArgNames(node *gotreesitter.Node) []string {
	if node == nil {
		return nil
	}
	var out []string
	for i := 0; i < node.NamedChildCount(); i++ {
		ch := node.NamedChild(i)
		if ch == nil {
			continue
		}
		if txt := CollapseWhitespace(e.text(ch)); txt != "" {
			out = append(out, txt)
		}
	}
	return out
}

func (e *scalaExtractor) extractExtendsBases(node *gotreesitter.Node) []string {
	extClause := node.ChildByFieldName("extend", e.lang)
	if extClause == nil {
		return nil
	}
	var bases []string
	var collect func(n *gotreesitter.Node)
	collect = func(n *gotreesitter.Node) {
		if n == nil {
			return
		}
		switch n.Type(e.lang) {
		case "compound_type", "infix_type":
			for i := 0; i < n.NamedChildCount(); i++ {
				collect(n.NamedChild(i))
			}
			return
		}
		raw := CollapseWhitespace(e.text(n))
		for _, part := range strings.Split(raw, " with ") {
			base := normalizeScalaBaseType(part)
			if base != "" && base != "with" && base != "extends" && base != "derives" {
				bases = append(bases, base)
			}
		}
	}
	for _, tyNode := range ChildrenByField(extClause, "type", e.lang) {
		collect(tyNode)
	}
	return bases
}

func (e *scalaExtractor) extractTypeParams(node *gotreesitter.Node) []string {
	tpNode := node.ChildByFieldName("type_parameters", e.lang)
	if tpNode == nil {
		return nil
	}
	return e.collectTypeParamNames(tpNode)
}

func (e *scalaExtractor) collectTypeParamNames(tpNode *gotreesitter.Node) []string {
	var out []string
	for i := 0; i < tpNode.NamedChildCount(); i++ {
		ch := tpNode.NamedChild(i)
		if ch == nil {
			continue
		}
		if ch.Type(e.lang) == "identifier" {
			if name := strings.TrimSpace(e.text(ch)); name != "" {
				out = append(out, name)
			}
		} else if nameNode := ch.ChildByFieldName("name", e.lang); nameNode != nil {
			if name := strings.TrimSpace(e.text(nameNode)); name != "" {
				out = append(out, name)
			}
		}
	}
	return out
}

func (e *scalaExtractor) extractParams(paramsNode *gotreesitter.Node) []graph.Param {
	var out []graph.Param
	for i := 0; i < paramsNode.NamedChildCount(); i++ {
		p := paramsNode.NamedChild(i)
		if p == nil || p.Type(e.lang) != "parameter" {
			continue
		}
		name := e.nameOf(p)
		if name == "" {
			continue
		}
		ty := ""
		if tyNode := p.ChildByFieldName("type", e.lang); tyNode != nil {
			ty = CollapseWhitespace(e.text(tyNode))
		}
		out = append(out, graph.Param{
			Name:     name,
			Type:     ty,
			Optional: p.ChildByFieldName("default_value", e.lang) != nil,
			Variadic: strings.HasSuffix(ty, "*"),
		})
	}
	return out
}

func (e *scalaExtractor) extractClassParamFields(paramsNode *gotreesitter.Node, ownerQName string) []parser.ParsedField {
	var fields []parser.ParsedField
	for i := 0; i < paramsNode.NamedChildCount(); i++ {
		cp := paramsNode.NamedChild(i)
		if cp == nil || cp.Type(e.lang) != "class_parameter" {
			continue
		}
		name := e.nameOf(cp)
		if name == "" {
			continue
		}
		ty := ""
		if tyNode := cp.ChildByFieldName("type", e.lang); tyNode != nil {
			ty = CollapseWhitespace(e.text(tyNode))
		}
		fields = append(fields, parser.ParsedField{
			Name:      name,
			QName:     JoinQName(ownerQName, name),
			Type:      ty,
			StartLine: NodeStartLine(cp),
			EndLine:   NodeEndLine(cp),
			Exported:  e.isExported(cp),
		})
	}
	return fields
}

func (e *scalaExtractor) extractTemplateFields(body *gotreesitter.Node, ownerQName string, isStatic bool) []parser.ParsedField {
	var fields []parser.ParsedField
	for i := 0; i < body.NamedChildCount(); i++ {
		ch := body.NamedChild(i)
		if ch == nil {
			continue
		}
		switch ch.Type(e.lang) {
		case "val_definition", "var_definition", "val_declaration", "var_declaration":
			patNode := ch.ChildByFieldName("pattern", e.lang)
			name := strings.TrimSpace(e.text(patNode))
			if !isSimpleIdent(name) {
				continue
			}
			ty := ""
			if tyNode := ch.ChildByFieldName("type", e.lang); tyNode != nil {
				ty = CollapseWhitespace(e.text(tyNode))
			}
			fields = append(fields, parser.ParsedField{
				Name:       name,
				QName:      JoinQName(ownerQName, name),
				Type:       ty,
				StartLine:  NodeStartLine(ch),
				EndLine:    NodeEndLine(ch),
				Exported:   e.isExported(ch),
				IsStatic:   isStatic,
				Decorators: e.extractAnnotations(ch),
				Docstring:  LeadingDocComment(ch, e.src, e.lang),
			})
		}
	}
	return fields
}

func (e *scalaExtractor) extractAnnotations(node *gotreesitter.Node) []string {
	var out []string
	for i := 0; i < node.NamedChildCount(); i++ {
		ch := node.NamedChild(i)
		if ch == nil || ch.Type(e.lang) != "annotation" {
			continue
		}
		if nameNode := ch.ChildByFieldName("name", e.lang); nameNode != nil {
			if name := strings.TrimSpace(e.text(nameNode)); name != "" {
				out = append(out, name)
			}
		}
	}
	return out
}

func (e *scalaExtractor) isExported(node *gotreesitter.Node) bool {
	for i := 0; i < node.NamedChildCount(); i++ {
		ch := node.NamedChild(i)
		if ch == nil || ch.Type(e.lang) != "modifiers" {
			continue
		}
		for j := 0; j < ch.NamedChildCount(); j++ {
			m := ch.NamedChild(j)
			if m != nil && m.Type(e.lang) == "access_modifier" {
				txt := strings.TrimSpace(e.text(m))
				if strings.HasPrefix(txt, "private") || strings.HasPrefix(txt, "protected") {
					return false
				}
			}
		}
	}
	return true
}

func (e *scalaExtractor) hasModifier(node *gotreesitter.Node, word string) bool {
	for i := 0; i < node.NamedChildCount(); i++ {
		ch := node.NamedChild(i)
		if ch == nil || ch.Type(e.lang) != "modifiers" {
			continue
		}
		for _, tok := range strings.Fields(e.text(ch)) {
			if tok == word {
				return true
			}
		}
	}
	return false
}

func (e *scalaExtractor) hasKeyword(node *gotreesitter.Node, kw string) bool {
	for i := 0; i < node.ChildCount(); i++ {
		ch := node.Child(i)
		if ch != nil && !ch.IsNamed() && strings.TrimSpace(e.text(ch)) == kw {
			return true
		}
	}
	return false
}

func (e *scalaExtractor) countArguments(argsNode *gotreesitter.Node) uint16 {
	if argsNode == nil {
		return 0
	}
	return uint16(argsNode.NamedChildCount())
}

func (e *scalaExtractor) splitFieldExpr(node *gotreesitter.Node) (receiver, field string) {
	if node == nil {
		return "", ""
	}
	valNode := node.ChildByFieldName("value", e.lang)
	fieldNode := node.ChildByFieldName("field", e.lang)
	return e.receiverText(valNode), strings.TrimSpace(e.text(fieldNode))
}

func (e *scalaExtractor) receiverText(node *gotreesitter.Node) string {
	if node == nil {
		return ""
	}
	switch node.Type(e.lang) {
	case "identifier", "this", "super":
		return strings.TrimSpace(e.text(node))
	case "field_expression":
		left := e.receiverText(node.ChildByFieldName("value", e.lang))
		right := strings.TrimSpace(e.text(node.ChildByFieldName("field", e.lang)))
		if left != "" && right != "" {
			return left + "." + right
		}
		return right
	default:
		return ""
	}
}

func (e *scalaExtractor) estimateComplexity(node *gotreesitter.Node) uint16 {
	if node == nil {
		return 1
	}
	complexity := uint16(1)
	var walk func(n *gotreesitter.Node)
	walk = func(n *gotreesitter.Node) {
		if n == nil {
			return
		}
		switch n.Type(e.lang) {
		case "if_expression", "case_clause", "while_expression", "for_expression", "catch_clause":
			complexity++
		case "infix_expression":
			if op := n.ChildByFieldName("operator", e.lang); op != nil {
				txt := strings.TrimSpace(e.text(op))
				if txt == "&&" || txt == "||" {
					complexity++
				}
			}
		}
		for i := 0; i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}
	walk(node)
	return complexity
}

func (e *scalaExtractor) sortOutputs() {
	sort.SliceStable(e.out.Imports, func(i, j int) bool {
		if e.out.Imports[i].Line != e.out.Imports[j].Line {
			return e.out.Imports[i].Line < e.out.Imports[j].Line
		}
		if e.out.Imports[i].Path != e.out.Imports[j].Path {
			return e.out.Imports[i].Path < e.out.Imports[j].Path
		}
		return e.out.Imports[i].Alias < e.out.Imports[j].Alias
	})
	sort.SliceStable(e.out.Classes, func(i, j int) bool {
		if e.out.Classes[i].StartLine != e.out.Classes[j].StartLine {
			return e.out.Classes[i].StartLine < e.out.Classes[j].StartLine
		}
		return e.out.Classes[i].QName < e.out.Classes[j].QName
	})
	sort.SliceStable(e.out.Functions, func(i, j int) bool {
		if e.out.Functions[i].StartLine != e.out.Functions[j].StartLine {
			return e.out.Functions[i].StartLine < e.out.Functions[j].StartLine
		}
		return e.out.Functions[i].QName < e.out.Functions[j].QName
	})
	sort.SliceStable(e.out.Calls, func(i, j int) bool {
		if e.out.Calls[i].Line != e.out.Calls[j].Line {
			return e.out.Calls[i].Line < e.out.Calls[j].Line
		}
		if e.out.Calls[i].Col != e.out.Calls[j].Col {
			return e.out.Calls[i].Col < e.out.Calls[j].Col
		}
		return e.out.Calls[i].CalleeName < e.out.Calls[j].CalleeName
	})
	sort.SliceStable(e.out.Variables, func(i, j int) bool {
		if e.out.Variables[i].StartLine != e.out.Variables[j].StartLine {
			return e.out.Variables[i].StartLine < e.out.Variables[j].StartLine
		}
		return e.out.Variables[i].QName < e.out.Variables[j].QName
	})
	sort.SliceStable(e.out.TypeAliases, func(i, j int) bool {
		if e.out.TypeAliases[i].StartLine != e.out.TypeAliases[j].StartLine {
			return e.out.TypeAliases[i].StartLine < e.out.TypeAliases[j].StartLine
		}
		return e.out.TypeAliases[i].QName < e.out.TypeAliases[j].QName
	})
	sort.SliceStable(e.out.LocalVars, func(i, j int) bool {
		if e.out.LocalVars[i].Line != e.out.LocalVars[j].Line {
			return e.out.LocalVars[i].Line < e.out.LocalVars[j].Line
		}
		return e.out.LocalVars[i].Name < e.out.LocalVars[j].Name
	})
}

func (e *scalaExtractor) nameOf(node *gotreesitter.Node) string {
	if node == nil {
		return ""
	}
	return strings.TrimSpace(e.text(node.ChildByFieldName("name", e.lang)))
}

func (e *scalaExtractor) text(node *gotreesitter.Node) string {
	if node == nil {
		return ""
	}
	return node.Text(e.src)
}

func cleanScalaDotted(s string) string {
	parts := strings.Split(s, ".")
	clean := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			clean = append(clean, t)
		}
	}
	return strings.Join(clean, ".")
}

func normalizeScalaBaseType(raw string) string {
	s := CollapseWhitespace(raw)
	if idx := strings.IndexByte(s, '['); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	return cleanScalaDotted(s)
}

func splitQualifiedType(dotted string) (qualifier, name string) {
	if idx := strings.LastIndexByte(dotted, '.'); idx >= 0 {
		return dotted[:idx], dotted[idx+1:]
	}
	return "", dotted
}

func buildScalaSignature(name string, typeParams []string, params []graph.Param, returnType string) string {
	var sb strings.Builder
	sb.WriteString("def ")
	sb.WriteString(name)
	if len(typeParams) > 0 {
		sb.WriteByte('[')
		sb.WriteString(strings.Join(typeParams, ", "))
		sb.WriteByte(']')
	}
	sb.WriteByte('(')
	for i, p := range params {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(p.Name)
		if p.Type != "" {
			sb.WriteString(": ")
			sb.WriteString(p.Type)
		}
	}
	sb.WriteByte(')')
	if returnType != "" {
		sb.WriteString(": ")
		sb.WriteString(returnType)
	}
	return sb.String()
}

func isSimpleIdent(s string) bool {
	if s == "" || s == "_" {
		return false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '$' {
			return false
		}
	}
	return true
}

func startsUpper(s string) bool {
	for _, r := range s {
		return unicode.IsUpper(r)
	}
	return false
}
