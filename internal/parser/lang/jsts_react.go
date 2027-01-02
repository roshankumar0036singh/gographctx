package lang

import (
	"slices"
	"strings"

	"github.com/odvcencio/gotreesitter"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
)

// reactCall reports whether node is a call to React's memo, forwardRef or lazy,
// imported by name or reached through `React.`, and returns its first argument.
func (e *jstsExtractor) reactCall(node *gotreesitter.Node) (helper string, arg *gotreesitter.Node) {
	node = e.unwrapTSExprNode(node)
	if node == nil || node.Type(e.lang) != "call_expression" {
		return "", nil
	}
	fn := node.ChildByFieldName("function", e.lang)
	args := node.ChildByFieldName("arguments", e.lang)
	if fn == nil || args == nil || args.NamedChildCount() == 0 {
		return "", nil
	}
	name := strings.TrimSpace(fn.Text(e.src))
	if rest, ok := strings.CutPrefix(name, "React."); ok {
		helper = rest
	} else {
		for _, imp := range e.out.Imports {
			if imp.Exported || (imp.Path != "react" && imp.Path != "preact/compat") {
				continue
			}
			if imp.Alias == name && len(imp.Names) == 1 {
				helper = imp.Names[0]
			} else if imp.Alias == "" && slices.Contains(imp.Names, name) {
				helper = name
			}
		}
	}
	if helper != "memo" && helper != "forwardRef" && helper != "lazy" {
		return "", nil
	}
	return helper, args.NamedChild(0)
}

// reactWrapped returns the component inside memo(...) and forwardRef(...),
// either an inline function or the name of one declared elsewhere.
func (e *jstsExtractor) reactWrapped(node *gotreesitter.Node) *gotreesitter.Node {
	var inner *gotreesitter.Node
	for {
		helper, arg := e.reactCall(node)
		if helper != "memo" && helper != "forwardRef" {
			break
		}
		node, inner = arg, arg
	}
	inner = e.unwrapTSExprNode(inner)
	if inner == nil {
		return nil
	}
	switch inner.Type(e.lang) {
	case "identifier", "arrow_function", "function_expression":
		return inner
	}
	return nil
}

// extractReactComponent handles `const name = memo(...)`, forwardRef and lazy.
// An inline component becomes a function called name, in which case defined is
// true. A named or lazily imported component makes name an alias of it.
func (e *jstsExtractor) extractReactComponent(val *gotreesitter.Node, name, scopeQName, callerQName string, exported bool, doc string, decs []string) (defined, aliased bool) {
	if inner := e.reactWrapped(val); inner != nil {
		if inner.Type(e.lang) != "identifier" {
			e.extractFunctionValue(inner, name, scopeQName, exported, doc, decs)
			e.collectReactWrapperArgs(val, JoinQName(scopeQName, name), callerQName)
			return true, false
		}
		target := strings.TrimSpace(inner.Text(e.src))
		if callerQName != e.moduleCaller || target == name {
			return false, false
		}
		for _, imp := range e.out.Imports {
			if imp.Exported {
				continue
			}
			orig := ""
			if imp.Alias == target && len(imp.Names) == 1 {
				orig = imp.Names[0]
			} else if imp.Alias == "" && slices.Contains(imp.Names, target) {
				orig = target
			}
			if orig != "" {
				imp.Names, imp.Alias, imp.Line = []string{orig}, name, NodeStartLine(val)
				e.out.Imports = append(e.out.Imports, imp)
				return false, true
			}
		}
		e.reactAliases[name] = target
		e.out.LocalVars = append(e.out.LocalVars, parser.ParsedLocalVar{
			ScopeQName: callerQName,
			Name:       name,
			InitAlias:  target,
			Line:       NodeStartLine(val),
		})
		return false, true
	}

	helper, loader := e.reactCall(val)
	if helper != "lazy" || callerQName != e.moduleCaller {
		return false, false
	}
	modPath, member := e.lazyImportTarget(loader)
	if modPath == "" {
		return false, false
	}
	e.out.Imports = append(e.out.Imports, parser.ParsedImport{
		Path:       modPath,
		Alias:      name,
		Names:      []string{member},
		Line:       NodeStartLine(val),
		IsRelative: isJSRelativePath(modPath),
	})
	return false, true
}

// collectReactWrapperArgs keeps what the wrappers themselves mention: type
// arguments of forwardRef and the comparison function of memo.
func (e *jstsExtractor) collectReactWrapperArgs(node *gotreesitter.Node, qname, callerQName string) {
	for {
		node = e.unwrapTSExprNode(node)
		helper, arg := e.reactCall(node)
		if helper == "" {
			return
		}
		e.collectJSTSTypeRefs(node.ChildByFieldName("type_arguments", e.lang), qname)
		args := node.ChildByFieldName("arguments", e.lang)
		for i := 1; i < args.NamedChildCount(); i++ {
			e.collectCalls(args.NamedChild(i), callerQName)
		}
		node = arg
	}
}

// lazyImportTarget reads the loader of lazy(): `() => import("./page")`, with an
// optional `.then(m => ({ default: m.Named }))` that picks a named export.
func (e *jstsExtractor) lazyImportTarget(loader *gotreesitter.Node) (modPath, member string) {
	if loader == nil || loader.Type(e.lang) != "arrow_function" {
		return "", ""
	}
	call := e.unwrapTSExprNode(loader.ChildByFieldName("body", e.lang))
	member = "default"
	if call == nil || call.Type(e.lang) != "call_expression" {
		return "", ""
	}
	if fn := call.ChildByFieldName("function", e.lang); fn != nil && fn.Type(e.lang) == "member_expression" {
		prop := fn.ChildByFieldName("property", e.lang)
		args := call.ChildByFieldName("arguments", e.lang)
		if prop == nil || prop.Text(e.src) != "then" || args == nil || args.NamedChildCount() != 1 {
			return "", ""
		}
		if member = e.thenDefaultMember(args.NamedChild(0)); member == "" {
			return "", ""
		}
		call = fn.ChildByFieldName("object", e.lang)
	}
	if call == nil || call.Type(e.lang) != "call_expression" {
		return "", ""
	}
	fn := call.ChildByFieldName("function", e.lang)
	args := call.ChildByFieldName("arguments", e.lang)
	if fn == nil || fn.Type(e.lang) != "import" || args == nil || args.NamedChildCount() == 0 {
		return "", ""
	}
	if first := args.NamedChild(0); first.Type(e.lang) == "string" {
		return unquoteJSString(first.Text(e.src)), member
	}
	return "", ""
}

// thenDefaultMember returns Named for `m => ({ default: m.Named })`.
func (e *jstsExtractor) thenDefaultMember(cb *gotreesitter.Node) string {
	if cb == nil || cb.Type(e.lang) != "arrow_function" {
		return ""
	}
	obj := e.unwrapTSExprNode(cb.ChildByFieldName("body", e.lang))
	if obj == nil || obj.Type(e.lang) != "object" {
		return ""
	}
	for i := 0; i < obj.NamedChildCount(); i++ {
		pair := obj.NamedChild(i)
		if pair.Type(e.lang) != "pair" {
			continue
		}
		key := pair.ChildByFieldName("key", e.lang)
		val := pair.ChildByFieldName("value", e.lang)
		if key != nil && val != nil && key.Text(e.src) == "default" && val.Type(e.lang) == "member_expression" {
			if prop := val.ChildByFieldName("property", e.lang); prop != nil {
				return prop.Text(e.src)
			}
		}
	}
	return ""
}

// recordObjectAlias notes that objName.prop names an existing function or
// component, as in `{ Item: Row }` or `{ save }`.
func (e *jstsExtractor) recordObjectAlias(callerQName, objName, prop string, val *gotreesitter.Node) {
	e.out.LocalVars = append(e.out.LocalVars, parser.ParsedLocalVar{
		ScopeQName: callerQName,
		Name:       objName + "." + prop,
		InitAlias:  strings.TrimSpace(val.Text(e.src)),
		Line:       NodeStartLine(val),
	})
}
