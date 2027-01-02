package lang

import (
	"slices"
	"strings"

	"github.com/odvcencio/gotreesitter"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
)

// importedAs reports whether expr refers to module.symbol through the file's
// imports, so a user-defined look-alike with the same name is not matched.
func (e *pythonExtractor) importedAs(expr, module, symbol string) bool {
	for _, imp := range e.out.Imports {
		if imp.Path == module && slices.Contains(imp.Names, symbol) {
			local := symbol
			if imp.Alias != "" {
				local = imp.Alias
			}
			if expr == local {
				return true
			}
			continue
		}
		// `import module` / `import module as alias`.
		if imp.Path == module && len(imp.Names) == 0 {
			local := module
			if imp.Alias != "" {
				local = imp.Alias
			}
			if expr == local+"."+symbol {
				return true
			}
		}
	}
	return false
}

// partialTarget unwraps `functools.partial(fn, ...)`, returning the wrapped
// callable and the number of arguments bound by the partial.
func (e *pythonExtractor) partialTarget(call *gotreesitter.Node) (*gotreesitter.Node, uint16, bool) {
	if call == nil || call.Type(e.lang) != "call" {
		return nil, 0, false
	}
	fn := call.ChildByFieldName("function", e.lang)
	args := call.ChildByFieldName("arguments", e.lang)
	if fn == nil || args == nil || !e.importedAs(CollapseWhitespace(fn.Text(e.src)), "functools", "partial") {
		return nil, 0, false
	}
	target := args.NamedChild(0)
	if target == nil || (target.Type(e.lang) != "identifier" && target.Type(e.lang) != "attribute") {
		return nil, 0, false
	}
	return target, countPythonArguments(args, e.lang) - 1, true
}

func (e *pythonExtractor) isDataclassDecorator(decorator string) bool {
	name, args, _ := strings.Cut(decorator, "(")
	if strings.Contains(strings.ReplaceAll(args, " ", ""), "init=False") {
		return false
	}
	name = strings.TrimSpace(name)
	return e.importedAs(name, "dataclasses", "dataclass") ||
		e.importedAs(name, "pydantic.dataclasses", "dataclass")
}

// synthesizeDataclassInit adds the __init__ that @dataclass generates, unless
// the class declares its own. Fields of dataclass bases are merged only when
// the base is declared earlier in the same file.
func (e *pythonExtractor) synthesizeDataclassInit(cls parser.ParsedClass, body *gotreesitter.Node) {
	if body == nil || !slices.ContainsFunc(cls.Decorators, e.isDataclassDecorator) {
		return
	}
	initQName := JoinQName(cls.QName, "__init__")
	for _, fn := range e.out.Functions {
		if fn.QName == initQName {
			return
		}
	}

	params := []graph.Param{{Name: "self"}}
	add := func(p graph.Param) {
		for i := range params {
			if params[i].Name == p.Name {
				params[i] = p
				return
			}
		}
		params = append(params, p)
	}
	for i := len(cls.Bases) - 1; i >= 0; i-- {
		for _, base := range e.out.Classes {
			if base.Name != cls.Bases[i] || !slices.ContainsFunc(base.Decorators, e.isDataclassDecorator) {
				continue
			}
			for _, fn := range e.out.Functions {
				if fn.QName == JoinQName(base.QName, "__init__") && len(fn.Params) > 0 {
					for _, p := range fn.Params[1:] {
						add(p)
					}
				}
			}
		}
	}

	for i := 0; i < body.NamedChildCount(); i++ {
		stmt := unwrapPythonStatement(body.NamedChild(i), e.lang)
		if stmt == nil || stmt.Type(e.lang) != "assignment" {
			continue
		}
		left := stmt.ChildByFieldName("left", e.lang)
		typeNode := stmt.ChildByFieldName("type", e.lang)
		if left == nil || typeNode == nil || left.Type(e.lang) != "identifier" {
			continue
		}
		typ := CollapseWhitespace(typeNode.Text(e.src))
		base, _, _ := strings.Cut(typ, "[")
		if strings.HasSuffix(base, "ClassVar") || strings.HasSuffix(base, "KW_ONLY") {
			continue
		}
		p := graph.Param{Name: strings.TrimSpace(left.Text(e.src)), Type: typ}
		if right := stmt.ChildByFieldName("right", e.lang); right != nil {
			p.Optional = true
			value := strings.ReplaceAll(right.Text(e.src), " ", "")
			if callee, _, isCall := strings.Cut(value, "("); isCall && e.importedAs(callee, "dataclasses", "field") {
				if strings.Contains(value, "init=False") {
					continue
				}
				p.Optional = strings.Contains(value, "default=") || strings.Contains(value, "default_factory=")
			}
		}
		add(p)
	}

	e.out.Functions = append(e.out.Functions, parser.ParsedFunction{
		Name:          "__init__",
		QName:         initQName,
		Kind:          graph.KindFunction,
		Receiver:      "self",
		ReceiverType:  cls.Name,
		StartLine:     cls.StartLine,
		EndLine:       cls.StartLine,
		Params:        params,
		Signature:     formatPythonSignature(false, "__init__", params, ""),
		Exported:      isPythonExported("__init__"),
		IsMethod:      true,
		IsConstructor: true,
	})
}
