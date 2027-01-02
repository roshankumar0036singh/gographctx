package lang

import (
	"path"
	"slices"
	"strings"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	"github.com/roshankumar0036singh/gographctx/internal/resolver"
)

// resolveTSAliasImport follows a variable that is also an import binding of its
// own file. The parser records these for `lazy(() => import(...))` and for
// `memo(Imported)`, so the variable stands for the imported symbol.
func resolveTSAliasImport(rc *resolver.ResolutionContext, targetPkg, targetFile, sym string, visited map[string]struct{}, depth int) (graph.Node, string, bool) {
	pf := lookupTSFileByPathOrPkg(rc, targetPkg, targetFile)
	if pf == nil {
		return graph.Node{}, "", false
	}
	for _, imp := range pf.Imports {
		if imp.Exported || imp.Alias != sym || len(imp.Names) != 1 {
			continue
		}
		meta := getTSRepoMeta(rc.RepoRoot)
		dir := path.Dir(normalizeTSPath(pf.Path))
		if dir == "." {
			dir = ""
		}
		file, pkg, isExt, found := resolveTSImportTargetWithMeta(rc, meta, meta.cfg, dir, imp.Path)
		if found && !isExt {
			return resolveTSSymbolOrReexport(rc, pkg, file, imp.Names[0], visited, depth+1)
		}
	}
	return graph.Node{}, "", false
}

// resolveTSMemberAlias resolves recv.member when a file assigns it an existing
// symbol (`Menu.Item = Item`, `const List = { Item: Row }`). recv is a symbol of
// this file or an imported one. Several different assignments give no result.
func resolveTSMemberAlias(
	rc *resolver.ResolutionContext,
	file *parser.ParsedFile,
	callerQName string,
	bindings *tsBindings,
	recv, member string,
	cache map[string]*tsBindings,
) (graph.Node, string, bool) {
	if rc == nil || rc.View == nil || recv == "" || strings.ContainsAny(recv, ".( ") || isShadowedByTSParam(file, callerQName, recv) {
		return graph.Node{}, "", false
	}
	owner, ownerName := file, recv
	if targets, _, hitPkg := resolveTSSymbolCallTargets(rc, bindings, recv); len(targets) == 1 {
		if owner = lookupTSFileByPathOrPkg(rc, hitPkg, targets[0].File); owner == nil {
			return graph.Node{}, "", false
		}
		ownerName = targets[0].Name
		if targets[0].Receiver != "" {
			ownerName = targets[0].Receiver
		}
	}

	ownerPkg := tsModuleScope(owner)
	alias := ""
	for _, lv := range owner.LocalVars {
		if lv.ScopeQName != ownerPkg+"::<module>" || lv.Name != ownerName+"."+member || lv.InitAlias == "" || lv.InitCallee != "" {
			continue
		}
		if alias != "" && alias != lv.InitAlias {
			return graph.Node{}, "", false
		}
		alias = lv.InitAlias
	}
	if alias == "" {
		return graph.Node{}, "", false
	}

	if targets, _, hitPkg := resolveTSSymbolCallTargets(rc, resolveTSBindingsForFile(rc, owner, cache), alias); len(targets) == 1 {
		return targets[0], hitPkg, true
	}
	n, hitPkg, ok := resolveTSSymbolOrReexport(rc, ownerPkg, owner.Path, alias, make(map[string]struct{}), 0)
	if !ok || (n.Kind != graph.KindFunction && n.Kind != graph.KindClass) {
		return graph.Node{}, "", false
	}
	return n, hitPkg, true
}

// resolveTSMemberReferences links reads such as `onClick={handlers.save}` to the
// function that the object holds. Field references that already resolved are
// left alone.
func resolveTSMemberReferences(
	rc *resolver.ResolutionContext,
	file *parser.ParsedFile,
	imports []resolver.ResolvedImport,
	resolved []resolver.ResolvedReference,
) []resolver.ResolvedReference {
	if rc == nil || rc.View == nil || file == nil {
		return nil
	}
	bindings := buildTSBindings(file, imports, rc)
	cache := map[string]*tsBindings{file.Path: bindings}
	var out []resolver.ResolvedReference
	for _, ref := range file.References {
		if ref.RefKind != "field_read" || ref.Line == 0 || ref.Name == "" {
			continue
		}
		recv := ref.ReceiverName
		if recv == "" || strings.ContainsAny(recv, ".( ") || isShadowedByTSParam(file, ref.EnclosingQName, recv) {
			continue
		}
		if slices.ContainsFunc(resolved, func(r resolver.ResolvedReference) bool {
			return r.RefKind == ref.RefKind && r.Line == ref.Line && r.Column == uint16(ref.Col)
		}) {
			continue
		}

		var target graph.Node
		ownerQName := tsModuleScope(file) + "::" + recv
		if targets, _, _ := resolveTSSymbolCallTargets(rc, bindings, recv); len(targets) == 1 {
			ownerQName = targets[0].QName
		}
		for _, n := range rc.View.GetByQName(ownerQName + "::" + ref.Name) {
			if n.Kind == graph.KindFunction && slices.Contains(n.Decorators, "js:obj-method") {
				target = n
			}
		}
		if target.UID.IsZero() {
			target, _, _ = resolveTSMemberAlias(rc, file, ref.EnclosingQName, bindings, recv, ref.Name, cache)
		}

		source := ResolveEnclosingSymbolUID(rc, file, ref.EnclosingQName, ref.Line)
		if target.UID.IsZero() || source.IsZero() || source == target.UID {
			continue
		}
		out = append(out, resolver.ResolvedReference{
			SourceUID:   source,
			SourceQName: ref.EnclosingQName,
			TargetUID:   target.UID,
			TargetQName: target.QName,
			RefKind:     ref.RefKind,
			Tier:        resolver.TierQualifiedImport,
			Line:        ref.Line,
			Column:      uint16(ref.Col),
			Method:      "object member: " + target.QName,
		})
	}
	return out
}
