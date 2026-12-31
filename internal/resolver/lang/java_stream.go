package lang

import (
	"slices"
	"strings"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	"github.com/roshankumar0036singh/gographctx/internal/resolver"
)

var javaElementContainers = []string{"List", "Set", "Collection", "Iterable", "Queue", "Deque", "Stream", "ArrayList", "LinkedList", "HashSet", "LinkedHashSet", "TreeSet", "ArrayDeque"}

// javaDeclaredType returns the written type of name as seen from a method: a
// local or parameter first, then a field of the enclosing class.
func javaDeclaredType(file *parser.ParsedFile, scopeQName string, cls parser.ParsedClass, name string) string {
	field, onlyField := strings.CutPrefix(name, "this.")
	if !onlyField {
		for _, lv := range file.LocalVars {
			if lv.ScopeQName == scopeQName && lv.Name == name {
				return lv.ExplicitType
			}
		}
		for _, fn := range file.Functions {
			if fn.QName != scopeQName {
				continue
			}
			for _, p := range fn.Params {
				if p.Name == name {
					return p.Type
				}
			}
		}
	}
	for _, f := range cls.Fields {
		if f.Name == field {
			return f.Type
		}
	}
	return ""
}

// resolveJavaStreamCall resolves a method called on a lambda parameter by
// following the element type from the source collection through each map().
func resolveJavaStreamCall(
	file *parser.ParsedFile,
	rc *resolver.ResolutionContext,
	call parser.ParsedCall,
	chain, pkgScope string,
	bindings *javaBindings,
	enclosing parser.ParsedClass,
	localClassByName map[string]parser.ParsedClass,
) (target graph.Node, targetPkg string, ok bool) {
	parts := strings.Split(chain, "|")
	raw := javaDeclaredType(file, call.CallerQName, enclosing, parts[0])
	container, _, generic := strings.Cut(raw, "<")
	if !generic || !slices.Contains(javaElementContainers, strings.TrimPrefix(container, "java.util.")) {
		return target, "", false
	}
	elem := resolver.StripTypeDecorations(resolver.ExtractContainerElementType(raw))
	cls, pkg, found := resolveJavaClassNode(rc, bindings, pkgScope, elem, localClassByName)

	for _, step := range parts[1:] {
		if !found {
			return target, "", false
		}
		if created, isNew := strings.CutPrefix(step, "="); isNew {
			cls, pkg, found = resolveJavaClassNode(rc, bindings, pkgScope, created, localClassByName)
			continue
		}
		if owner, method, isRef := strings.Cut(step, "."); isRef {
			if owner != cls.Name {
				return target, "", false // e.g. a static helper, whose argument we do not follow
			}
			step = method
		}
		meths := filterJavaOverloads(findJavaMethodsInHierarchy(rc, pkg, graphNodeToParsedClass(cls), step, bindings, localClassByName), 0)
		if len(meths) != 1 {
			return target, "", false
		}
		cls, pkg, found = resolveJavaClassNode(rc, bindings, pkg, pickJavaFactoryReturnType(meths), localClassByName)
	}
	if !found {
		return target, "", false
	}
	cands := filterJavaOverloads(findJavaMethodsInHierarchy(rc, pkg, graphNodeToParsedClass(cls), call.CalleeName, bindings, localClassByName), call.ArgumentCount)
	if len(cands) != 1 {
		return target, "", false
	}
	return cands[0], pkg, true
}
