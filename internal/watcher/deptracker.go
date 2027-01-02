package watcher

import (
	"cmp"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
)

// DepTracker maintains a thread-safe reverse file dependency index derived from
// graph edges (IMPORTS, CALLS, LIKELY_CALLS, INHERITS, IMPLEMENTS, DECORATED_BY, REFERENCES).
type DepTracker struct {
	mu           sync.RWMutex
	depsByTarget map[string]map[string]struct{} // targetFile -> set(dependentFile)
	targetsByDep map[string]map[string]struct{} // dependentFile -> set(targetFile)
}

// NewDepTracker constructs an empty DepTracker.
func NewDepTracker() *DepTracker {
	return &DepTracker{
		depsByTarget: make(map[string]map[string]struct{}),
		targetsByDep: make(map[string]map[string]struct{}),
	}
}

// RefreshFromView rebuilds the entire reverse dependency index from view.
func (dt *DepTracker) RefreshFromView(view *graph.ReadView) {
	dt.mu.Lock()
	defer dt.mu.Unlock()

	dt.depsByTarget = make(map[string]map[string]struct{})
	dt.targetsByDep = make(map[string]map[string]struct{})
	if view == nil {
		return
	}

	for _, e := range view.AllEdges() {
		if !e.Kind.IsDependency() {
			continue
		}
		srcNode, okSrc := view.GetNode(e.Source)
		tgtNode, okTgt := view.GetNode(e.Target)
		if !okSrc || !okTgt {
			continue
		}
		srcFile := normalizeDepFile(srcNode.File)
		tgtFile := normalizeDepFile(tgtNode.File)
		if srcFile == "" || tgtFile == "" || srcFile == tgtFile {
			continue
		}
		dt.addPairLocked(tgtFile, srcFile)
	}
}

// UpdateFileOutgoing replaces all tracked outgoing dependencies originating from
// depFile using current edges in view.
func (dt *DepTracker) UpdateFileOutgoing(depFile string, view *graph.ReadView) {
	depFile = normalizeDepFile(depFile)
	if depFile == "" {
		return
	}

	dt.mu.Lock()
	defer dt.mu.Unlock()

	dt.clearDepOutgoingLocked(depFile)
	if view == nil {
		return
	}

	for _, srcNode := range view.GetByFile(depFile) {
		for _, e := range view.GetOutgoingEdges(srcNode.UID) {
			if !e.Kind.IsDependency() {
				continue
			}
			tgtNode, ok := view.GetNode(e.Target)
			if !ok {
				continue
			}
			tgtFile := normalizeDepFile(tgtNode.File)
			if tgtFile == "" || tgtFile == depFile {
				continue
			}
			dt.addPairLocked(tgtFile, depFile)
		}
	}
}

// RemoveFile removes all dependency entries associated with file (both as source and target).
func (dt *DepTracker) RemoveFile(file string) {
	file = normalizeDepFile(file)
	if file == "" {
		return
	}

	dt.mu.Lock()
	defer dt.mu.Unlock()

	dt.clearDepOutgoingLocked(file)
	if deps, ok := dt.depsByTarget[file]; ok {
		for dep := range deps {
			if tgts, okT := dt.targetsByDep[dep]; okT {
				delete(tgts, file)
				if len(tgts) == 0 {
					delete(dt.targetsByDep, dep)
				}
			}
		}
		delete(dt.depsByTarget, file)
	}
}

// Dependents returns a deterministically sorted slice of repository-relative file
// paths that directly depend on symbols or imports in targetFile (1 hop).
func (dt *DepTracker) Dependents(targetFile string) []string {
	return dt.DependentsWithinHops(targetFile, 1)
}

// DependentsWithinHops returns a deterministically sorted slice of
// repository-relative file paths that depend on targetFile within maxHops
// reverse-dependency edges (1 = direct dependents only, 2 = up to 2 hops).
// Cycles are handled safely and targetFile itself is never included.
func (dt *DepTracker) DependentsWithinHops(targetFile string, maxHops int) []string {
	targetFile = normalizeDepFile(targetFile)
	if targetFile == "" || maxHops <= 0 {
		return nil
	}

	dt.mu.RLock()
	defer dt.mu.RUnlock()

	if len(dt.depsByTarget[targetFile]) == 0 {
		return nil
	}

	type queueItem struct {
		file  string
		depth int
	}
	visited := map[string]struct{}{
		targetFile: {},
	}
	queue := []queueItem{{file: targetFile, depth: 0}}
	var out []string

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur.depth >= maxHops {
			continue
		}
		for dep := range dt.depsByTarget[cur.file] {
			if dep == "" {
				continue
			}
			if _, seen := visited[dep]; seen {
				continue
			}
			visited[dep] = struct{}{}
			out = append(out, dep)
			if cur.depth+1 < maxHops {
				queue = append(queue, queueItem{file: dep, depth: cur.depth + 1})
			}
		}
	}

	if len(out) == 0 {
		return nil
	}
	slices.SortFunc(out, cmp.Compare[string])
	return out
}

// CallSiteDependents returns files containing unresolved or ambiguous CallSites
// whose lookup key or callee expression matches any symbol in symbolNames.
func (dt *DepTracker) CallSiteDependents(view *graph.ReadView, excludeFile string, symbolNames []string) []string {
	if view == nil || len(symbolNames) == 0 {
		return nil
	}
	excludeFile = normalizeDepFile(excludeFile)
	wanted := make(map[string]struct{}, len(symbolNames))
	for _, s := range symbolNames {
		if s != "" {
			wanted[s] = struct{}{}
		}
	}
	if len(wanted) == 0 {
		return nil
	}

	seenFiles := make(map[string]struct{})
	for _, cs := range view.GetCallSites() {
		csFile := normalizeDepFile(cs.File)
		if csFile == "" || csFile == excludeFile {
			continue
		}
		if callSiteMatchesAnySymbol(cs, wanted) {
			seenFiles[csFile] = struct{}{}
		}
	}

	if len(seenFiles) == 0 {
		return nil
	}
	out := make([]string, 0, len(seenFiles))
	for f := range seenFiles {
		out = append(out, f)
	}
	slices.SortFunc(out, cmp.Compare[string])
	return out
}

func callSiteMatchesAnySymbol(cs graph.CallSite, wanted map[string]struct{}) bool {
	return exprMatchesAnySymbol(cs.CalleeExpr, wanted) ||
		exprMatchesAnySymbol(cs.LookupKey, wanted)
}

func exprMatchesAnySymbol(expr string, wanted map[string]struct{}) bool {
	if expr == "" {
		return false
	}
	if _, ok := wanted[expr]; ok {
		return true
	}
	if idx := strings.LastIndexByte(expr, '.'); idx >= 0 {
		if _, ok := wanted[expr[idx+1:]]; ok {
			return true
		}
	}
	if idx := strings.LastIndex(expr, "::"); idx >= 0 {
		if _, ok := wanted[expr[idx+2:]]; ok {
			return true
		}
	}
	return false
}

func normalizeDepFile(file string) string {
	trimmed := strings.TrimSpace(file)
	if trimmed == "" {
		return ""
	}
	cleaned := path.Clean(strings.ReplaceAll(trimmed, "\\", "/"))
	cleaned = strings.TrimPrefix(cleaned, "./")
	if cleaned == "." || cleaned == "" {
		return ""
	}
	return cleaned
}

func (dt *DepTracker) addPairLocked(targetFile, depFile string) {
	deps, ok := dt.depsByTarget[targetFile]
	if !ok {
		deps = make(map[string]struct{})
		dt.depsByTarget[targetFile] = deps
	}
	deps[depFile] = struct{}{}

	tgts, ok := dt.targetsByDep[depFile]
	if !ok {
		tgts = make(map[string]struct{})
		dt.targetsByDep[depFile] = tgts
	}
	tgts[targetFile] = struct{}{}
}

func (dt *DepTracker) clearDepOutgoingLocked(depFile string) {
	tgts, ok := dt.targetsByDep[depFile]
	if !ok {
		return
	}
	for tgt := range tgts {
		if deps, okD := dt.depsByTarget[tgt]; okD {
			delete(deps, depFile)
			if len(deps) == 0 {
				delete(dt.depsByTarget, tgt)
			}
		}
	}
	delete(dt.targetsByDep, depFile)
}
