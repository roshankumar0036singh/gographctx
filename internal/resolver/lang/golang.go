package lang

import (
	"bufio"
	"cmp"
	"context"
	"go/ast"
	"go/build"
	"go/build/constraint"
	"go/format"
	goparser "go/parser"
	"go/scanner"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	"github.com/roshankumar0036singh/gographctx/internal/resolver"
)

// GoModInfo holds module identity and local replace directives parsed from go.mod.
type GoModInfo struct {
	ModulePath string
	GoVersion  string
	Replaces   map[string]string // module prefix -> relative local path
}

// ParseGoMod reads and parses go.mod inside repoRoot (returning zero GoModInfo
// if no go.mod exists).
func ParseGoMod(repoRoot string) (GoModInfo, error) {
	var info GoModInfo
	if strings.TrimSpace(repoRoot) == "" {
		return info, nil
	}
	modPath := filepath.Join(repoRoot, "go.mod")
	f, err := os.Open(modPath)
	if err != nil {
		if os.IsNotExist(err) {
			return info, nil
		}
		return info, err
	}
	defer f.Close()

	info.Replaces = make(map[string]string)
	inReplaceBlock := false

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(stripGoLineComment(sc.Text()))
		if line == "" {
			continue
		}
		if inReplaceBlock {
			if line == ")" {
				inReplaceBlock = false
				continue
			}
			parseGoModReplaceLine(line, repoRoot, info.Replaces)
			continue
		}
		switch {
		case strings.HasPrefix(line, "module "):
			info.ModulePath = strings.TrimSpace(strings.TrimPrefix(line, "module "))
		case strings.HasPrefix(line, "go "):
			info.GoVersion = strings.TrimSpace(strings.TrimPrefix(line, "go "))
		case line == "replace (" || strings.HasPrefix(line, "replace("):
			inReplaceBlock = true
		case strings.HasPrefix(line, "replace "):
			parseGoModReplaceLine(strings.TrimPrefix(line, "replace "), repoRoot, info.Replaces)
		}
	}
	return info, sc.Err()
}

func stripGoLineComment(s string) string {
	if idx := strings.Index(s, "//"); idx >= 0 {
		return s[:idx]
	}
	return s
}

func parseGoModReplaceLine(line, repoRoot string, out map[string]string) {
	parts := strings.SplitN(line, "=>", 2)
	if len(parts) != 2 {
		return
	}
	leftFields := strings.Fields(parts[0])
	rightFields := strings.Fields(parts[1])
	if len(leftFields) == 0 || len(rightFields) == 0 {
		return
	}
	oldMod := leftFields[0]
	rawTarget := rightFields[0]
	target := filepath.ToSlash(filepath.Clean(rawTarget))
	if strings.HasPrefix(rawTarget, "./") || strings.HasPrefix(rawTarget, "../") || strings.HasPrefix(target, ".") {
		out[oldMod] = strings.TrimPrefix(target, "./")
		return
	}
	if repoRoot != "" && !filepath.IsAbs(rawTarget) {
		if st, err := os.Stat(filepath.Join(repoRoot, filepath.FromSlash(target))); err == nil && st.IsDir() {
			out[oldMod] = strings.TrimPrefix(target, "./")
		}
	}
}

// InterfaceSatisfaction summarizes one struct's structural satisfaction of a Go interface.
type InterfaceSatisfaction struct {
	StructUID      graph.UID
	StructQName    string
	InterfaceUID   graph.UID
	InterfaceQName string
	MatchedMethods []string
}

type cachedGoMod struct {
	info      GoModInfo
	exists    bool
	modTime   time.Time
	size      int64
	checkedAt time.Time
}

// GoResolver implements LanguageResolver for Go packages using go.mod module
// resolution, receiver type inference, embedded struct lookup, and Tier 1-8 scoring.
type GoResolver struct {
	modMu    sync.RWMutex
	modCache map[string]cachedGoMod
}

// NewGoResolver returns a Go LanguageResolver.
func NewGoResolver() *GoResolver {
	return &GoResolver{
		modCache: make(map[string]cachedGoMod),
	}
}

func (r *GoResolver) parseGoModCached(repoRoot string) (GoModInfo, error) {
	if r == nil || strings.TrimSpace(repoRoot) == "" {
		return ParseGoMod(repoRoot)
	}
	cleanRoot := filepath.Clean(repoRoot)
	now := time.Now()
	r.modMu.RLock()
	cached, ok := r.modCache[cleanRoot]
	r.modMu.RUnlock()
	if ok && now.Sub(cached.checkedAt) < 500*time.Millisecond {
		return cached.info, nil
	}

	modFile := filepath.Join(cleanRoot, "go.mod")
	st, statErr := os.Stat(modFile)
	exists := statErr == nil
	var modTime time.Time
	var size int64
	if exists {
		modTime = st.ModTime()
		size = st.Size()
	} else if !os.IsNotExist(statErr) {
		return ParseGoMod(cleanRoot)
	}

	if ok && cached.exists == exists && (!exists || (cached.modTime.Equal(modTime) && cached.size == size)) {
		r.modMu.Lock()
		cached.checkedAt = now
		r.modCache[cleanRoot] = cached
		r.modMu.Unlock()
		return cached.info, nil
	}

	info, err := ParseGoMod(cleanRoot)
	if err != nil {
		return info, err
	}
	r.modMu.Lock()
	if r.modCache == nil {
		r.modCache = make(map[string]cachedGoMod)
	}
	r.modCache[cleanRoot] = cachedGoMod{
		info:      info,
		exists:    exists,
		modTime:   modTime,
		size:      size,
		checkedAt: now,
	}
	r.modMu.Unlock()
	return info, nil
}

// Language returns "go".
func (r *GoResolver) Language() string {
	return "go"
}

// ResolveImports resolves Go import statements against go.mod and indexed project files.
func (r *GoResolver) ResolveImports(ctx context.Context, file *parser.ParsedFile, rc *resolver.ResolutionContext) ([]resolver.ResolvedImport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if file == nil {
		return nil, nil
	}
	if rc == nil {
		rc = &resolver.ResolutionContext{}
	}

	modInfo, err := r.parseGoModCached(rc.RepoRoot)
	if err != nil {
		return nil, err
	}

	out := make([]resolver.ResolvedImport, 0, len(file.Imports))
	fileDir := path.Dir(strings.ReplaceAll(strings.TrimSpace(file.Path), "\\", "/"))

	for _, imp := range file.Imports {
		ri := resolver.ResolvedImport{
			SourceFile: file.Path,
			ImportPath: imp.Path,
			Alias:      imp.Alias,
			Line:       imp.Line,
			IsWildcard: imp.IsWildcard,
			IsRelative: imp.IsRelative,
		}
		if ri.Alias == "" {
			ri.Alias = path.Base(imp.Path)
		}

		// 1. Check local replace mappings, relative paths, and module-local prefix.
		var candidatePkg string
		switch {
		case imp.IsRelative:
			candidatePkg = path.Clean(path.Join(fileDir, imp.Path))
		case modInfo.ModulePath != "" && imp.Path == modInfo.ModulePath:
			candidatePkg = "."
		case modInfo.ModulePath != "" && strings.HasPrefix(imp.Path, modInfo.ModulePath+"/"):
			candidatePkg = strings.TrimPrefix(imp.Path, modInfo.ModulePath+"/")
		default:
			for repMod, localDir := range modInfo.Replaces {
				if imp.Path == repMod {
					candidatePkg = localDir
					break
				}
				if strings.HasPrefix(imp.Path, repMod+"/") {
					candidatePkg = path.Join(localDir, strings.TrimPrefix(imp.Path, repMod+"/"))
					break
				}
			}
		}

		if candidatePkg != "" {
			ri.TargetPackage = candidatePkg
			if rc.NameIndex != nil {
				if candidatePkg == "." {
					if pkg, file := goRootPackage(rc.NameIndex.ByPackage); pkg != "" {
						ri.TargetPackage = pkg
						ri.TargetFile = file
						// A Go import without an explicit alias binds the package
						// declaration name, not necessarily the module path basename.
						if imp.Alias == "" {
							ri.Alias = pkg
						}
					}
				} else if files := rc.NameIndex.FilesForPackage(candidatePkg); len(files) > 0 {
					ri.TargetFile = files[0]
				} else if files := rc.NameIndex.FilesForPackage(path.Base(candidatePkg)); len(files) > 0 {
					for _, f := range files {
						normF := strings.ReplaceAll(strings.TrimSpace(f), "\\", "/")
						if path.Dir(normF) == candidatePkg {
							ri.TargetFile = f
							break
						}
					}
					if ri.TargetFile == "" {
						ri.TargetPackage = path.Base(candidatePkg)
						ri.TargetFile = files[0]
					}
				}
			}
			ri.IsExternal = false
		} else if rc.NameIndex != nil && hasPackageDirInIndex(rc, imp.Path) {
			ri.TargetPackage = imp.Path
			if files := rc.NameIndex.FilesForPackage(imp.Path); len(files) > 0 {
				ri.TargetFile = files[0]
			}
			ri.IsExternal = false
		} else {
			ri.IsExternal = true
		}

		out = append(out, ri)
	}
	return out, nil
}

func hasPackageDirInIndex(rc *resolver.ResolutionContext, pkg string) bool {
	if rc == nil || rc.NameIndex == nil {
		return false
	}
	return len(rc.NameIndex.FilesForPackage(pkg)) > 0
}

// InferTypes infers scoped Go variable, parameter, receiver, multi-return, and
// constructor types in file.
func (r *GoResolver) InferTypes(ctx context.Context, file *parser.ParsedFile, rc *resolver.ResolutionContext) (map[string]resolver.TypeInfo, error) {
	if file == nil {
		return map[string]resolver.TypeInfo{}, nil
	}
	if rc == nil {
		rc = &resolver.ResolutionContext{}
	}
	tm, err := resolver.InferTypes(ctx, file, rc)
	if err != nil {
		return nil, err
	}

	imports, err := r.ResolveImports(ctx, file, rc)
	if err == nil {
		impByAlias := indexGoImportsByAlias(imports)
		bindGoTypeParamConstraints(tm, file, impByAlias, file.Package)
		paramsByFn := make(map[string]map[string]bool, len(file.Functions))
		for _, fn := range file.Functions {
			pm := make(map[string]bool, len(fn.Params))
			for _, p := range fn.Params {
				pm[p.Name] = true
			}
			paramsByFn[fn.QName] = pm
		}
		updatedVars := make(map[string]bool)
		localClassByName := make(map[string]parser.ParsedClass, len(file.Classes))
		for _, cls := range file.Classes {
			localClassByName[cls.Name] = cls
		}
		fileScope := file.Package
		if len(file.Functions) > 0 {
			if p := PackageScopePrefix(file.Functions[0].QName); p != "" {
				fileScope = p
			}
		} else if len(file.Classes) > 0 {
			if p := PackageScopePrefix(file.Classes[0].QName); p != "" {
				fileScope = p
			}
		}
		for _, lv := range file.LocalVars {
			name := lv.LookupName()
			if lv.ExplicitType != "" {
				continue
			}
			// Unwrap range loops over dotted struct fields (e.g. `for _, cmd := range rootCmd.commands`).
			if lv.UnwrapElement && lv.InitAlias != "" && strings.Contains(lv.InitAlias, ".") {
				if info, ok := r.lookupGoReceiverTypeWithResolver(ctx, rc, lv.ScopeQName, lv.InitAlias, tm.ToFlatMap(), localClassByName, impByAlias, fileScope); ok {
					elem := info.ElementType
					if elem == "" {
						elem = resolver.ExtractContainerElementType(info.Name)
					}
					if elem != "" {
						base := resolver.StripTypeDecorations(elem)
						elemPkg := pkgOrDefault(info.Package, fileScope)
						qname := ""
						if elemPkg != "" && !strings.ContainsAny(base, ".:") {
							qname = elemPkg + "::" + base
						}
						tm.Set(lv.ScopeQName, name, resolver.TypeInfo{
							Name:        base,
							QName:       qname,
							ElementType: resolver.ExtractContainerElementType(elem),
							Package:     elemPkg,
							Origin:      resolver.OriginAssignment,
							Confidence:  0.88,
							Line:        lv.Line,
						})
						updatedVars[lv.ScopeQName+"::"+name] = true
						continue
					}
				}
			}
			if lv.InitReceiver == "" || lv.InitCallee == "" {
				continue
			}
			if paramsByFn[lv.ScopeQName][lv.InitReceiver] {
				continue
			}
			if shadow, shadowed := tm.Lookup(lv.ScopeQName, lv.InitReceiver); shadowed && !(name == lv.InitReceiver && shadow.Line == lv.Line) {
				continue
			}
			imp, ok := impByAlias[lv.InitReceiver]
			if !ok {
				// Method call on a typed receiver whose declared return type has an imported qualifier
				// (e.g., `inherited := child1.InheritedFlags()` where InheritedFlags returns `*flag.FlagSet`).
				if recvInfo, okRecv := r.lookupGoReceiverTypeWithResolver(ctx, rc, lv.ScopeQName, lv.InitReceiver, tm.ToFlatMap(), localClassByName, impByAlias, fileScope); okRecv {
					if retInfo, okRet := r.lookupGoChainedMethodReturn(ctx, rc, recvInfo, lv.InitCallee); okRet && (strings.HasPrefix(retInfo.Name, "external:") || retInfo.QName != "") {
						retInfo.Origin = resolver.OriginReturnType
						retInfo.Confidence = 0.90
						retInfo.Line = lv.Line
						tm.Set(lv.ScopeQName, name, retInfo)
						updatedVars[lv.ScopeQName+"::"+name] = true
					}
				}
				continue
			}
			if imp.IsExternal {
				if lv.ResultIndex == 0 {
					tm.Set(lv.ScopeQName, name, resolver.TypeInfo{
						Name:       "external:" + imp.ImportPath,
						Package:    imp.ImportPath,
						Origin:     resolver.OriginReturnType,
						Confidence: 0.90,
						Line:       lv.Line,
					})
					updatedVars[lv.ScopeQName+"::"+name] = true
				} else if lv.Name == "err" {
					tm.Set(lv.ScopeQName, name, resolver.TypeInfo{
						Name:       "external:builtin::error",
						Package:    "builtin",
						Origin:     resolver.OriginReturnType,
						Confidence: 0.90,
						Line:       lv.Line,
					})
					updatedVars[lv.ScopeQName+"::"+name] = true
				}
				continue
			}
			if imp.TargetPackage == "" {
				continue
			}
			if info, found := r.qualifiedGoFactoryType(ctx, rc, imp, lv); found {
				if prev, exists := tm.Lookup(lv.ScopeQName, name); !exists || prev.Line == lv.Line {
					tm.Set(lv.ScopeQName, name, info)
					updatedVars[lv.ScopeQName+"::"+name] = true
					continue
				}
			}
			if prev, already := tm.Lookup(lv.ScopeQName, name); already {
				if prev.Package == "" || prev.Package == file.Package || prev.Package == imp.Alias {
					prev.Package = imp.TargetPackage
					if prev.Name != "" && prev.QName == "" {
						prev.QName = imp.TargetPackage + "::" + resolver.StripTypeDecorations(prev.Name)
					}
					tm.Set(lv.ScopeQName, name, prev)
					updatedVars[lv.ScopeQName+"::"+name] = true
				}
				continue
			}
			if lv.ResultIndex == 0 && isGoNewConstructor(lv.InitCallee) {
				typeName := lv.InitCallee[3:]
				tm.Set(lv.ScopeQName, name, resolver.TypeInfo{
					Name:       typeName,
					Package:    imp.TargetPackage,
					QName:      imp.TargetPackage + "::" + typeName,
					Origin:     resolver.OriginConstructor,
					Confidence: 0.88,
					Line:       lv.Line,
				})
				updatedVars[lv.ScopeQName+"::"+name] = true
			}
		}
		// Propagate corrected factory/package types through dependent alias assignments (`b := a`).
		if len(updatedVars) > 0 {
			for pass := 0; pass < 3; pass++ {
				changed := false
				for _, lv := range file.LocalVars {
					if lv.ExplicitType != "" || lv.InitAlias == "" || lv.InitCallee != "" || lv.InitReceiver != "" || lv.UnwrapElement {
						continue
					}
					name := lv.LookupName()
					srcKey := lv.ScopeQName + "::" + lv.InitAlias
					if !updatedVars[srcKey] {
						continue
					}
					if srcInfo, ok := tm.Lookup(lv.ScopeQName, lv.InitAlias); ok {
						dstKey := lv.ScopeQName + "::" + name
						if prev, exists := tm.Lookup(lv.ScopeQName, name); !exists || prev.QName != srcInfo.QName || prev.Package != srcInfo.Package {
							srcInfo.Line = lv.Line
							tm.Set(lv.ScopeQName, name, srcInfo)
							updatedVars[dstKey] = true
							changed = true
						}
					}
				}
				if !changed {
					break
				}
			}
		}
	}

	return tm.ToFlatMap(), nil
}

// qualifiedGoFactoryType resolves a package function's named result using
// the function's own declaration context, not the caller's import aliases.
func (r *GoResolver) qualifiedGoFactoryType(ctx context.Context, rc *resolver.ResolutionContext, imp resolver.ResolvedImport, lv parser.ParsedLocalVar) (resolver.TypeInfo, bool) {
	if rc.View == nil || lv.UnwrapElement {
		return resolver.TypeInfo{}, false
	}
	fn, ok := resolveMethodOrFuncInPkg(rc, imp.TargetPackage, "", lv.InitCallee)
	if !ok || fn.Receiver != "" || !fn.Exported || fn.ReturnType == "" {
		return resolver.TypeInfo{}, false
	}
	raw := strings.TrimSpace(resolver.PickReturnElement(fn.ReturnType, lv.ResultIndex))
	raw = strings.TrimSpace(strings.TrimPrefix(raw, "*"))
	pkg, name := imp.TargetPackage, raw
	if alias, member, qualified := strings.Cut(raw, "."); qualified {
		if !token.IsIdentifier(alias) {
			return resolver.TypeInfo{}, false
		}
		decl := rc.LookupFile(fn.File)
		if decl == nil {
			return resolver.TypeInfo{}, false
		}
		imports, err := r.ResolveImports(ctx, decl, rc)
		if err != nil {
			return resolver.TypeInfo{}, false
		}
		target, found := indexGoImportsByAlias(imports)[alias]
		if !found || target.IsExternal || target.TargetPackage == "" {
			return resolver.TypeInfo{}, false
		}
		pkg, name = target.TargetPackage, member
	}
	if !token.IsIdentifier(name) {
		return resolver.TypeInfo{}, false
	}
	qname := pkg + "::" + name
	node, found := lookupGoClassNode(rc, qname)
	if !found || (node.Kind != graph.KindStruct && node.Kind != graph.KindInterface) {
		return resolver.TypeInfo{}, false
	}
	return resolver.TypeInfo{
		Name: name, Package: pkg, QName: qname, Origin: resolver.OriginReturnType,
		Confidence: 0.98, Line: lv.Line,
	}, true
}

// ResolveCalls resolves Go function calls, selector/package calls, method calls,
// embedded struct methods, and same-package calls into ResolvedCall / UnresolvedCall.
func (r *GoResolver) ResolveCalls(
	ctx context.Context,
	file *parser.ParsedFile,
	rc *resolver.ResolutionContext,
	imports []resolver.ResolvedImport,
	types map[string]resolver.TypeInfo,
) ([]resolver.ResolvedCall, []resolver.UnresolvedCall, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if file == nil {
		return nil, nil, nil
	}
	if rc == nil {
		rc = &resolver.ResolutionContext{}
	}

	impByAlias := indexGoImportsByAlias(imports)
	var dotImports []resolver.ResolvedImport
	for _, imp := range imports {
		if imp.IsWildcard && !imp.IsExternal && imp.TargetPackage != "" {
			dotImports = append(dotImports, imp)
		}
	}

	fileScope := file.Package
	if len(file.Functions) > 0 {
		if p := PackageScopePrefix(file.Functions[0].QName); p != "" {
			fileScope = p
		}
	} else if len(file.Classes) > 0 {
		if p := PackageScopePrefix(file.Classes[0].QName); p != "" {
			fileScope = p
		}
	}

	fnByQName := make(map[string]parser.ParsedFunction, len(file.Functions))
	for _, fn := range file.Functions {
		fnByQName[fn.QName] = fn
	}
	localClassByName := make(map[string]parser.ParsedClass, len(file.Classes))
	for _, cls := range file.Classes {
		localClassByName[cls.Name] = cls
	}

	var resolved []resolver.ResolvedCall
	var unresolved []resolver.UnresolvedCall

	for _, call := range file.Calls {
		callerUID := ResolveCallerUIDForFile(rc, file, call.CallerQName, call.Line)

		// Tier 1 / Tier 2 / Tier 3 / Tier 4 / Tier 6 cascade.
		if res, unres, handled := r.resolveOneCall(ctx, file, rc, callerUID, call, fileScope, fnByQName, localClassByName, impByAlias, dotImports, types); handled {
			if res != nil {
				resolved = append(resolved, *res)
				if extra := resolveGoInterfaceImplementerCalls(rc, *res, call); len(extra) > 0 {
					resolved = append(resolved, extra...)
				}
			}
			if unres != nil {
				unresolved = append(unresolved, *unres)
			}
		}
	}

	return resolved, unresolved, nil
}

func (r *GoResolver) resolveOneCall(
	ctx context.Context,
	file *parser.ParsedFile,
	rc *resolver.ResolutionContext,
	callerUID graph.UID,
	call parser.ParsedCall,
	fileScope string,
	fnByQName map[string]parser.ParsedFunction,
	localClassByName map[string]parser.ParsedClass,
	impByAlias map[string]resolver.ResolvedImport,
	dotImports []resolver.ResolvedImport,
	types map[string]resolver.TypeInfo,
) (*resolver.ResolvedCall, *resolver.UnresolvedCall, bool) {
	callerFn, inFunc := fnByQName[call.CallerQName]

	// 1. Direct / non-method function call: foo(...)
	if !call.IsMethodCall || call.ReceiverName == "" {
		// Tier 2: same-file function definition
		if targetNode, ok := FindSameFileFuncUID(rc, file, call.CallerQName, call.CalleeName, ""); ok {
			return &resolver.ResolvedCall{
				CallerUID:   callerUID,
				CallerQName: call.CallerQName,
				TargetUID:   targetNode.UID,
				TargetQName: targetNode.QName,
				Tier:        resolver.TierLocal,
				EdgeKind:    graph.EdgeCalls,
				Line:        call.Line,
				Column:      uint16(call.Col),
				Method:      "local definition: " + call.CalleeName,
				LookupKey:   resolver.BuildLookupKey("", fileScope, call.CalleeName),
			}, nil, true
		}

		// Local function value binding (`fn := helper; fn()`).
		if targetNode, ok := ResolveCallableAlias(rc, call.CallerQName, call.CalleeName, types); ok {
			return &resolver.ResolvedCall{
				CallerUID:   callerUID,
				CallerQName: call.CallerQName,
				TargetUID:   targetNode.UID,
				TargetQName: targetNode.QName,
				Tier:        resolver.TierLocal,
				EdgeKind:    graph.EdgeCalls,
				Line:        call.Line,
				Column:      uint16(call.Col),
				Method:      "local callable alias: " + targetNode.QName,
				LookupKey:   resolver.BuildLookupKey("", fileScope, call.CalleeName),
			}, nil, true
		}

		// Tier 6: same-package function across sibling files
		if fileScope != "" && rc.View != nil {
			qname := fileScope + "::" + call.CalleeName
			if targetNode, ok, cands := FilterUniqueFunctionMatches(filterGoBuildTagNodes(rc, rc.View.GetByQName(qname)), true, nil); ok {
				return &resolver.ResolvedCall{
					CallerUID:   callerUID,
					CallerQName: call.CallerQName,
					TargetUID:   targetNode.UID,
					TargetQName: targetNode.QName,
					Tier:        resolver.TierSamePackage,
					EdgeKind:    graph.EdgeCalls,
					Line:        call.Line,
					Column:      uint16(call.Col),
					Method:      "same package: " + qname,
					LookupKey:   resolver.BuildLookupKey("", fileScope, call.CalleeName),
				}, nil, true
			} else if len(cands) > 1 {
				return nil, &resolver.UnresolvedCall{
					CallerUID:   callerUID,
					CallerQName: call.CallerQName,
					File:        file.Path,
					Line:        call.Line,
					Column:      uint16(call.Col),
					CalleeExpr:  call.CalleeName,
					LookupKey:   resolver.BuildLookupKey("", fileScope, call.CalleeName),
					Candidates:  cands,
					Status:      graph.CallStatusAmbiguous,
					Tier:        resolver.TierTypeNarrowed,
					Reason:      "multiple same-package matches",
				}, true
			}
		}

		// Dot-imported package calls
		for _, dotImp := range dotImports {
			if target, ok := resolveMethodOrFuncInPkg(rc, dotImp.TargetPackage, "", call.CalleeName); ok {
				return &resolver.ResolvedCall{
					CallerUID:   callerUID,
					CallerQName: call.CallerQName,
					TargetUID:   target.UID,
					TargetQName: target.QName,
					Tier:        resolver.TierQualifiedImport,
					EdgeKind:    graph.EdgeCalls,
					Line:        call.Line,
					Column:      uint16(call.Col),
					Method:      "dot import: " + target.QName,
					LookupKey:   resolver.BuildLookupKey("", dotImp.TargetPackage, call.CalleeName),
				}, nil, true
			}
		}

		if isGoPredeclaredBuiltin(call.CalleeName) || (call.IsDynamic && call.CalleeName == "<anonymous>") {
			reason := "Go predeclared builtin: " + call.CalleeName
			if call.IsDynamic && call.CalleeName == "<anonymous>" {
				reason = "anonymous Go closure invocation"
			}
			return nil, &resolver.UnresolvedCall{
				CallerUID:   callerUID,
				CallerQName: call.CallerQName,
				File:        file.Path,
				Line:        call.Line,
				Column:      uint16(call.Col),
				CalleeExpr:  call.CalleeName,
				LookupKey:   resolver.BuildLookupKey("", "builtin", call.CalleeName),
				Status:      graph.CallStatusExternal,
				Tier:        resolver.TierUnresolved,
				Reason:      reason,
			}, true
		}

		// Unresolved function call
		return nil, &resolver.UnresolvedCall{
			CallerUID:   callerUID,
			CallerQName: call.CallerQName,
			File:        file.Path,
			Line:        call.Line,
			Column:      uint16(call.Col),
			CalleeExpr:  call.CalleeName,
			LookupKey:   resolver.BuildLookupKey("", fileScope, call.CalleeName),
			Status:      graph.CallStatusUnresolved,
			Tier:        resolver.TierUnresolved,
			Reason:      "no matching local or package function",
		}, true
	}

	// 2. Method or package-qualified call: expr.Method(...)
	// Tier 1: Call on enclosing method's own receiver (s.validateCommand() or s.EmbeddedMethod())
	if inFunc && call.ReceiverBinding == "" && callerFn.ReceiverType != "" && isCallerReceiverExpr(call.ReceiverName, callerFn, types) {
		if target, viaEmbed, ok, ambiguous := r.resolveGoReceiverMethodStatus(ctx, rc, file, fileScope, fileScope, callerFn.ReceiverType, call.CalleeName, localClassByName, impByAlias); ambiguous {
			return nil, &resolver.UnresolvedCall{
				CallerUID:   callerUID,
				CallerQName: call.CallerQName,
				File:        file.Path,
				Line:        call.Line,
				Column:      uint16(call.Col),
				CalleeExpr:  call.ReceiverName + "." + call.CalleeName,
				LookupKey:   resolver.BuildLookupKey(callerFn.ReceiverType, fileScope, call.CalleeName),
				Status:      graph.CallStatusAmbiguous,
				Tier:        resolver.TierUnresolved,
				Reason:      "ambiguous promoted method on self receiver " + callerFn.ReceiverType,
			}, true
		} else if ok {
			methodDesc := "self receiver: " + callerFn.ReceiverType + "." + call.CalleeName
			if viaEmbed != "" {
				methodDesc = "self receiver via embedded " + viaEmbed + ": " + call.CalleeName
			}
			return &resolver.ResolvedCall{
				CallerUID:   callerUID,
				CallerQName: call.CallerQName,
				TargetUID:   target.UID,
				TargetQName: target.QName,
				Tier:        resolver.TierSelf,
				EdgeKind:    graph.EdgeCalls,
				Line:        call.Line,
				Column:      uint16(call.Col),
				Method:      methodDesc,
				LookupKey:   resolver.BuildLookupKey(callerFn.ReceiverType, fileScope, call.CalleeName),
			}, nil, true
		}
	}

	// Tier 3: Qualified import package call (e.g. store.NewClient(), fmt.Println())
	// Respect lexical shadowing: if Call.ReceiverName resolves as a local variable/param/field,
	// route through Tier 4 receiver inference rather than treating it as an imported package.
	if imp, ok := impByAlias[call.ReceiverName]; ok && call.ReceiverBinding == "" {
		if _, shadowed := r.lookupGoReceiverTypeWithResolver(ctx, rc, call.CallerQName, call.ReceiverName, types, localClassByName, nil, fileScope); !shadowed {
			if imp.IsExternal {
				return nil, &resolver.UnresolvedCall{
					CallerUID:   callerUID,
					CallerQName: call.CallerQName,
					File:        file.Path,
					Line:        call.Line,
					Column:      uint16(call.Col),
					CalleeExpr:  call.ReceiverName + "." + call.CalleeName,
					LookupKey:   resolver.BuildLookupKey("", imp.ImportPath, call.CalleeName),
					Status:      graph.CallStatusExternal,
					Tier:        resolver.TierUnresolved,
					Reason:      "external Go package import: " + imp.ImportPath,
				}, true
			}
			if target, ok := resolveMethodOrFuncInPkg(rc, imp.TargetPackage, "", call.CalleeName); ok {
				return &resolver.ResolvedCall{
					CallerUID:   callerUID,
					CallerQName: call.CallerQName,
					TargetUID:   target.UID,
					TargetQName: target.QName,
					Tier:        resolver.TierQualifiedImport,
					EdgeKind:    graph.EdgeCalls,
					Line:        call.Line,
					Column:      uint16(call.Col),
					Method:      "qualified import: " + target.QName,
					LookupKey:   resolver.BuildLookupKey("", imp.TargetPackage, call.CalleeName),
				}, nil, true
			}
		}
	}

	// Tier 4: Receiver type inferred (client.Save(), s.repo.Save(), ord.Clone())
	receiver := call.ReceiverName
	if call.ReceiverBinding != "" {
		receiver = call.ReceiverBinding
	}
	recvType, ok := r.lookupGoReceiverTypeWithResolver(ctx, rc, call.CallerQName, receiver, types, localClassByName, impByAlias, fileScope)
	if ok && call.ReceiverElement {
		element := recvType.ElementType
		recvType = resolver.TypeInfo{
			Name:        resolver.StripTypeDecorations(element),
			Package:     recvType.Package,
			ElementType: resolver.ExtractContainerElementType(element),
		}
		ok = recvType.Name != ""
	}
	if ok && recvType.ElementType == "" {
		if strings.HasPrefix(recvType.Name, "external:") {
			return nil, &resolver.UnresolvedCall{
				CallerUID:   callerUID,
				CallerQName: call.CallerQName,
				File:        file.Path,
				Line:        call.Line,
				Column:      uint16(call.Col),
				CalleeExpr:  call.ReceiverName + "." + call.CalleeName,
				LookupKey:   resolver.BuildLookupKey(recvType.Name, recvType.Package, call.CalleeName),
				Status:      graph.CallStatusExternal,
				Tier:        resolver.TierUnresolved,
				Reason:      "method on external package type " + strings.TrimPrefix(recvType.Name, "external:"),
			}, true
		}
		targetPkg, targetType := splitGoTypePackage(recvType, fileScope, file.Package, impByAlias)
		if (targetPkg != "" && isExternalGoPkg(targetPkg, impByAlias)) || (targetType == "error" && targetPkg == fileScope && !hasGoTypeInPkg(rc, fileScope, "error")) {
			reason := "method on external package type " + targetType
			if targetType == "error" {
				reason = "Go builtin error interface method"
			}
			return nil, &resolver.UnresolvedCall{
				CallerUID:   callerUID,
				CallerQName: call.CallerQName,
				File:        file.Path,
				Line:        call.Line,
				Column:      uint16(call.Col),
				CalleeExpr:  call.ReceiverName + "." + call.CalleeName,
				LookupKey:   resolver.BuildLookupKey(targetType, targetPkg, call.CalleeName),
				Status:      graph.CallStatusExternal,
				Tier:        resolver.TierUnresolved,
				Reason:      reason,
			}, true
		}
		if target, viaEmbed, found, ambiguous := r.resolveGoReceiverMethodStatus(ctx, rc, file, fileScope, targetPkg, targetType, call.CalleeName, localClassByName, impByAlias); ambiguous {
			return nil, &resolver.UnresolvedCall{
				CallerUID:   callerUID,
				CallerQName: call.CallerQName,
				File:        file.Path,
				Line:        call.Line,
				Column:      uint16(call.Col),
				CalleeExpr:  call.ReceiverName + "." + call.CalleeName,
				LookupKey:   resolver.BuildLookupKey(targetType, targetPkg, call.CalleeName),
				Status:      graph.CallStatusAmbiguous,
				Tier:        resolver.TierUnresolved,
				Reason:      "ambiguous promoted method on receiver type " + targetType,
			}, true
		} else if found {
			desc := "receiver type inferred: " + targetType + "." + call.CalleeName
			if viaEmbed != "" {
				desc = "receiver type via embedded " + viaEmbed + ": " + call.CalleeName
			}
			return &resolver.ResolvedCall{
				CallerUID:   callerUID,
				CallerQName: call.CallerQName,
				TargetUID:   target.UID,
				TargetQName: target.QName,
				Tier:        resolver.TierReceiverType,
				EdgeKind:    graph.EdgeCalls,
				Line:        call.Line,
				Column:      uint16(call.Col),
				Method:      desc,
				LookupKey:   resolver.BuildLookupKey(targetType, targetPkg, call.CalleeName),
			}, nil, true
		}
		if implTarget, okImpl := resolveGoUniqueImplementerMethod(rc, targetPkg, targetType, call.CalleeName); okImpl {
			return &resolver.ResolvedCall{
				CallerUID:   callerUID,
				CallerQName: call.CallerQName,
				TargetUID:   implTarget.UID,
				TargetQName: implTarget.QName,
				Tier:        resolver.TierTypeNarrowed,
				EdgeKind:    graph.EdgeLikelyCalls,
				Line:        call.Line,
				Column:      uint16(call.Col),
				Method:      "unique EdgeImplements implementer for " + targetType + "." + call.CalleeName,
				LookupKey:   resolver.BuildLookupKey(targetType, targetPkg, call.CalleeName),
			}, nil, true
		}
		// Fallback search across indexed graph methods matching Receiver == targetType & visibility + arity.
		if rc.View != nil {
			if target, unique, cands := FilterUniqueFunctionMatches(rc.View.GetByName(call.CalleeName), false, func(n graph.Node) bool {
				if resolver.StripTypeDecorations(n.Receiver) != targetType {
					return false
				}
				nPkg := PackageScopePrefix(n.QName)
				if targetPkg != "" && nPkg != targetPkg {
					return false
				}
				if !n.Exported && nPkg != fileScope && nPkg != "" {
					return false
				}
				return IsArityCompatible(n, call.ArgumentCount, false)
			}); unique {
				return &resolver.ResolvedCall{
					CallerUID:   callerUID,
					CallerQName: call.CallerQName,
					TargetUID:   target.UID,
					TargetQName: target.QName,
					Tier:        resolver.TierReceiverType,
					EdgeKind:    graph.EdgeCalls,
					Line:        call.Line,
					Column:      uint16(call.Col),
					Method:      "receiver type inferred: " + targetType + "." + call.CalleeName,
					LookupKey:   resolver.BuildLookupKey(targetType, targetPkg, call.CalleeName),
				}, nil, true
			} else if len(cands) > 1 {
				return nil, &resolver.UnresolvedCall{
					CallerUID:   callerUID,
					CallerQName: call.CallerQName,
					File:        file.Path,
					Line:        call.Line,
					Column:      uint16(call.Col),
					CalleeExpr:  call.ReceiverName + "." + call.CalleeName,
					LookupKey:   resolver.BuildLookupKey(targetType, targetPkg, call.CalleeName),
					Candidates:  cands,
					Status:      graph.CallStatusAmbiguous,
					Tier:        resolver.TierTypeNarrowed,
					Reason:      "multiple candidate methods on receiver type " + targetType,
				}, true
			}
		}
	}

	return nil, &resolver.UnresolvedCall{
		CallerUID:   callerUID,
		CallerQName: call.CallerQName,
		File:        file.Path,
		Line:        call.Line,
		Column:      uint16(call.Col),
		CalleeExpr:  call.ReceiverName + "." + call.CalleeName,
		LookupKey:   resolver.BuildLookupKey(call.ReceiverName, fileScope, call.CalleeName),
		Status:      graph.CallStatusUnresolved,
		Tier:        resolver.TierUnresolved,
		Reason:      "unresolved Go selector call",
	}, true
}

func isCallerReceiverExpr(expr string, callerFn parser.ParsedFunction, types map[string]resolver.TypeInfo) bool {
	if resolver.IsSelfOrSuperReceiver(expr) {
		return true
	}
	if strings.Contains(expr, ".") {
		return false
	}
	if info, ok := resolver.LookupFlat(types, callerFn.QName, expr); ok {
		return (info.Origin == resolver.OriginParameter && info.Confidence == 1.00) ||
			(info.Line == callerFn.StartLine && info.Name == callerFn.ReceiverType)
	}
	return false
}

func isGoPredeclaredBuiltin(name string) bool {
	switch name {
	case "append", "cap", "clear", "close", "complex", "copy", "delete", "imag",
		"len", "make", "max", "min", "new", "panic", "print", "println", "real", "recover":
		return true
	}
	return false
}

func hasGoTypeInPkg(rc *resolver.ResolutionContext, pkgScope, typeName string) bool {
	if rc == nil || rc.View == nil || pkgScope == "" || typeName == "" {
		return false
	}
	for _, n := range rc.View.GetByQName(pkgScope + "::" + typeName) {
		if n.Kind == graph.KindStruct || n.Kind == graph.KindInterface || n.Kind == graph.KindTypeAlias {
			return true
		}
	}
	return false
}

func (r *GoResolver) lookupGoReceiverTypeWithResolver(
	ctx context.Context,
	rc *resolver.ResolutionContext,
	callerQName, expr string,
	types map[string]resolver.TypeInfo,
	localClassByName map[string]parser.ParsedClass,
	impByAlias map[string]resolver.ResolvedImport,
	fileScope string,
) (resolver.TypeInfo, bool) {
	if !strings.Contains(expr, "(") {
		if info, ok := LookupScopedReceiverType(rc, callerQName, "", expr, types, nil); ok {
			return info, true
		}
	}
	parts := splitReceiverChain(expr)
	if len(parts) == 0 {
		return resolver.TypeInfo{}, false
	}

	lookupSamePkgVar := func(pkgScope, varName string) (resolver.TypeInfo, bool) {
		if rc == nil || rc.View == nil || pkgScope == "" || varName == "" {
			return resolver.TypeInfo{}, false
		}
		for _, n := range rc.View.GetByQName(pkgScope + "::" + varName) {
			if n.Kind == graph.KindVariable && n.Type != "" {
				return r.resolveGoDeclType(ctx, rc, n.File, pkgScope, n.Type), true
			}
		}
		return resolver.TypeInfo{}, false
	}

	startIdx := 1
	var cur resolver.TypeInfo
	var ok bool
	first := strings.TrimSpace(parts[0])
	if rawCall, isCall := stripCallSuffix(first); isCall {
		cur, ok = resolveInitialCallSegmentType(rc, callerQName, rawCall, types, nil)
	} else {
		cur, ok = resolver.LookupFlat(types, callerQName, first)
		if !ok {
			cur, ok = lookupSamePkgVar(fileScope, first)
		}
		if !ok && len(parts) >= 2 && impByAlias != nil && rc != nil && rc.View != nil {
			if imp, isImp := impByAlias[first]; isImp && !imp.IsExternal && imp.TargetPackage != "" {
				if info, hit := lookupSamePkgVar(imp.TargetPackage, strings.TrimSpace(parts[1])); hit {
					cur = info
					ok = true
					startIdx = 2
				}
			}
		}
	}
	if !ok {
		return resolver.TypeInfo{}, false
	}
	for _, seg := range parts[startIdx:] {
		fieldName := strings.TrimSpace(seg)
		if fieldName == "" {
			return resolver.TypeInfo{}, false
		}
		if strings.HasPrefix(cur.Name, "external:") {
			return cur, true
		}
		if cur.QName == "" && strings.Contains(cur.Name, ".") && impByAlias != nil {
			pkg, tName := splitGoTypePackage(cur, cur.Package, fileScope, impByAlias)
			if pkg != "" && isExternalGoPkg(pkg, impByAlias) {
				return resolver.TypeInfo{Name: "external:" + pkg + "::" + tName, Package: pkg}, true
			}
			if pkg != "" && tName != "" {
				cur.Package = pkg
				cur.Name = tName
				cur.QName = pkg + "::" + tName
			}
		}
		if methodName, isCall := stripCallSuffix(fieldName); isCall {
			if r != nil {
				if next, matched := r.lookupGoChainedMethodReturn(ctx, rc, cur, methodName); matched {
					cur = next
					continue
				}
			}
			if next, matched := lookupChainedMethodReturnType(rc, cur, methodName); matched {
				cur = next
				continue
			}
			return resolver.TypeInfo{}, false
		}
		if cls, found := localClassByName[resolver.StripTypeDecorations(cur.Name)]; found {
			if next, matched := lookupFieldOnParsedClass(cls, fieldName, pkgOrDefault(cur.Package, fileScope)); matched {
				cur = next
				continue
			}
		}
		if next, matched := lookupCrossFileFieldType(rc, cur, fieldName); matched {
			cur = next
			continue
		}
		return resolver.TypeInfo{}, false
	}
	return cur, true
}

func (r *GoResolver) resolveGoDeclType(ctx context.Context, rc *resolver.ResolutionContext, declFile, fallbackPkg, rawType string) resolver.TypeInfo {
	stripped := resolver.StripTypeDecorations(rawType)
	elem := resolver.ExtractContainerElementType(rawType)
	if alias, member, okCut := strings.Cut(stripped, "."); okCut && token.IsIdentifier(alias) {
		if r != nil && rc != nil && declFile != "" {
			if decl := rc.LookupFile(declFile); decl != nil {
				if imports, err := r.ResolveImports(ctx, decl, rc); err == nil {
					if imp, found := indexGoImportsByAlias(imports)[alias]; found {
						if imp.IsExternal {
							return resolver.TypeInfo{
								Name:        "external:" + imp.ImportPath + "::" + member,
								Package:     imp.ImportPath,
								ElementType: elem,
							}
						}
						if imp.TargetPackage != "" {
							return resolver.TypeInfo{
								Name:        member,
								Package:     imp.TargetPackage,
								QName:       imp.TargetPackage + "::" + member,
								ElementType: elem,
							}
						}
					}
				}
			}
		}
	}
	qname := ""
	if fallbackPkg != "" && !strings.ContainsAny(stripped, ".:") {
		qname = fallbackPkg + "::" + stripped
	}
	return resolver.TypeInfo{
		Name:        stripped,
		ElementType: elem,
		Package:     fallbackPkg,
		QName:       qname,
	}
}

func (r *GoResolver) lookupGoChainedMethodReturn(ctx context.Context, rc *resolver.ResolutionContext, cur resolver.TypeInfo, methodName string) (resolver.TypeInfo, bool) {
	if rc == nil || rc.View == nil || methodName == "" {
		return resolver.TypeInfo{}, false
	}
	recvBase := resolver.StripTypeDecorations(cur.Name)
	var candNode graph.Node
	if cur.QName != "" {
		for _, n := range rc.View.GetByQName(cur.QName + "::" + methodName) {
			if n.Kind == graph.KindFunction && n.ReturnType != "" {
				candNode = n
				break
			}
		}
	}
	if candNode.UID.IsZero() && recvBase != "" {
		pkg := pkgOrDefault(cur.Package, PackageScopePrefix(cur.QName))
		if pkg != "" {
			for _, n := range rc.View.GetByQName(pkg + "::" + recvBase + "::" + methodName) {
				if n.Kind == graph.KindFunction && n.ReturnType != "" {
					candNode = n
					break
				}
			}
		}
	}
	if candNode.UID.IsZero() && recvBase != "" {
		for _, n := range rc.LookupByName(methodName) {
			if n.Kind == graph.KindFunction && resolver.StripTypeDecorations(n.Receiver) == recvBase && n.ReturnType != "" {
				candNode = n
				break
			}
		}
	}
	if candNode.UID.IsZero() || candNode.ReturnType == "" {
		return resolver.TypeInfo{}, false
	}
	firstRet := strings.TrimSpace(resolver.PickReturnElement(candNode.ReturnType, 0))
	if firstRet == "" {
		return resolver.TypeInfo{}, false
	}
	declPkg := pkgOrDefault(PackageScopePrefix(candNode.QName), cur.Package)
	return r.resolveGoDeclType(ctx, rc, candNode.File, declPkg, firstRet), true
}

func splitGoTypePackage(info resolver.TypeInfo, defaultScope, currentFilePkg string, impByAlias map[string]resolver.ResolvedImport) (pkg, typeName string) {
	raw := resolver.StripTypeDecorations(info.Name)
	if idx := strings.LastIndexByte(raw, '.'); idx >= 0 {
		alias := raw[:idx]
		typeName = raw[idx+1:]
		if imp, ok := impByAlias[alias]; ok {
			if imp.IsExternal {
				return imp.ImportPath, typeName
			}
			return imp.TargetPackage, typeName
		}
		return alias, typeName
	}
	if pkgPrefix := PackageScopePrefix(info.QName); pkgPrefix != "" && pkgPrefix != currentFilePkg && info.QName == pkgPrefix+"::"+raw {
		return pkgPrefix, raw
	}
	if info.Package != "" && info.Package != currentFilePkg {
		return info.Package, raw
	}
	return defaultScope, raw
}

func isExternalGoPkg(pkg string, impByAlias map[string]resolver.ResolvedImport) bool {
	for _, imp := range impByAlias {
		if imp.IsExternal && (imp.ImportPath == pkg || imp.Alias == pkg) {
			return true
		}
	}
	return false
}

func (r *GoResolver) resolveGoReceiverMethod(
	ctx context.Context,
	rc *resolver.ResolutionContext,
	file *parser.ParsedFile,
	fileScope string,
	pkgScope string,
	typeName string,
	methodName string,
	localClassByName map[string]parser.ParsedClass,
	impByAlias map[string]resolver.ResolvedImport,
) (node graph.Node, viaEmbed string, ok bool) {
	node, viaEmbed, ok, _ = r.resolveGoReceiverMethodStatus(ctx, rc, file, fileScope, pkgScope, typeName, methodName, localClassByName, impByAlias)
	return node, viaEmbed, ok
}

// resolveGoReceiverMethodStatus looks up methodName on typeName and on the
// members it promotes through embedded structs, level by level.
//
// Go promotion rules applied here:
//   - a method declared on the receiver type itself wins over any promoted one;
//   - a promoted method at a shallower embedding depth wins over a deeper one;
//   - two or more distinct methods promoted at the same shallowest depth are
//     ambiguous, so no target is returned and ambiguous is true.
//
// The same method reached through several embedding paths (a diamond) counts
// once. Cycles in the embedding graph are guarded by the visited set.
func (r *GoResolver) resolveGoReceiverMethodStatus(
	ctx context.Context,
	rc *resolver.ResolutionContext,
	file *parser.ParsedFile,
	fileScope string,
	pkgScope string,
	typeName string,
	methodName string,
	localClassByName map[string]parser.ParsedClass,
	impByAlias map[string]resolver.ResolvedImport,
) (node graph.Node, viaEmbed string, ok bool, ambiguous bool) {
	type queueItem struct {
		pkg   string
		typ   string
		via   string
		depth int
	}
	visited := make(map[string]struct{})
	level := []queueItem{{pkg: pkgScope, typ: typeName}}

	for len(level) > 0 {
		var next []queueItem
		type hit struct {
			node graph.Node
			via  string
		}
		var hits []hit
		seenHit := make(map[graph.UID]struct{})
		for _, cur := range level {
			visitKey := cur.pkg + "::" + cur.typ
			if _, seen := visited[visitKey]; seen {
				continue
			}
			visited[visitKey] = struct{}{}

			var foundNode graph.Node
			found := false
			// 1. Check same-file methods first when same package.
			if file != nil && (cur.pkg == "" || cur.pkg == fileScope) {
				if n, ok := FindSameFileFuncUID(rc, file, "", methodName, cur.typ); ok {
					foundNode, found = n, true
				}
			}
			// 2. Check graph View for <pkg>::<typ>::<methodName>.
			if !found && rc != nil && rc.View != nil && cur.typ != "" && cur.pkg != "" {
				qname := cur.pkg + "::" + cur.typ + "::" + methodName
				if n, ok, _ := FilterUniqueFunctionMatches(rc.View.GetByQName(qname), false, nil); ok {
					foundNode, found = n, true
				}
			}
			if found {
				if _, dup := seenHit[foundNode.UID]; !dup {
					seenHit[foundNode.UID] = struct{}{}
					hits = append(hits, hit{node: foundNode, via: cur.via})
				}
				// A type that declares the method does not promote it from
				// its own embedded fields, so do not descend past it.
				continue
			}

			// 3. Embedded type qualifiers are scoped to the declaring file, not the
			// caller. Resolve them only when that file's imports are available.
			bases, declarationFile := lookupStructBases(rc, file, cur.pkg, cur.typ, localClassByName)
			if len(bases) == 0 {
				continue
			}
			baseImports := impByAlias
			declarationKnown := file != nil && declarationFile == file.Path
			if !declarationKnown {
				baseImports = nil
				if decl := rc.LookupFile(declarationFile); decl != nil {
					declarationKnown = true
					if imports, err := r.ResolveImports(ctx, decl, rc); err == nil {
						baseImports = indexGoImportsByAlias(imports)
					}
				}
			}
			for _, rawBase := range bases {
				base := resolver.StripTypeDecorations(rawBase)
				basePkg, baseType := cur.pkg, base
				if idx := strings.LastIndexByte(base, '.'); idx >= 0 {
					alias := base[:idx]
					baseType = base[idx+1:]
					if imp, ok := baseImports[alias]; ok && !imp.IsExternal && imp.TargetPackage != "" {
						basePkg = imp.TargetPackage
					} else if !declarationKnown {
						// A cold incremental graph may already have a qualified
						// INHERITS link even when the declaring file is not cached.
						var found bool
						basePkg, found = indexedGoBasePackage(rc, cur.pkg, cur.typ, rawBase, baseType)
						if !found {
							continue
						}
					} else {
						continue
					}
				}
				via := baseType
				if cur.via != "" {
					via = cur.via + "." + baseType
				}
				next = append(next, queueItem{pkg: basePkg, typ: baseType, via: via, depth: cur.depth + 1})
			}
		}
		if len(hits) == 1 {
			return hits[0].node, hits[0].via, true, false
		}
		if len(hits) > 1 {
			return graph.Node{}, "", false, true
		}
		level = next
	}

	return graph.Node{}, "", false, false
}

// resolveGoUniqueImplementerMethod resolves an interface call to a unique concrete
// struct linked via EdgeImplements when the interface method node itself is absent.
func resolveGoInterfaceImplementerCalls(rc *resolver.ResolutionContext, ifaceCall resolver.ResolvedCall, call parser.ParsedCall) []resolver.ResolvedCall {
	if rc == nil || rc.View == nil || ifaceCall.TargetUID.IsZero() {
		return nil
	}
	targetNode, ok := rc.View.GetNode(ifaceCall.TargetUID)
	if !ok {
		return nil
	}
	isIfaceMethod := false
	for _, d := range targetNode.Decorators {
		if d == "go:interface_method" {
			isIfaceMethod = true
			break
		}
	}
	if !isIfaceMethod {
		return nil
	}
	lastSep := strings.LastIndex(targetNode.QName, "::")
	if lastSep <= 0 {
		return nil
	}
	ifaceQName := targetNode.QName[:lastSep]
	var ifaceNode graph.Node
	for _, n := range rc.View.GetByQName(ifaceQName) {
		if n.Kind == graph.KindInterface {
			ifaceNode = n
			break
		}
	}
	if ifaceNode.UID.IsZero() {
		return nil
	}
	pkgScope := PackageScopePrefix(ifaceQName)
	const maxImplementerEdges = 25
	var out []resolver.ResolvedCall
	seen := make(map[graph.UID]struct{})
	for _, implCls := range goInterfaceImplementers(rc, ifaceNode) {
		if m, found, _ := FilterUniqueFunctionMatches(rc.View.GetByQName(implCls.QName+"::"+call.CalleeName), false, nil); found {
			implPkg := PackageScopePrefix(m.QName)
			if !m.Exported && implPkg != "" && implPkg != pkgScope {
				continue
			}
			if _, dup := seen[m.UID]; dup {
				continue
			}
			seen[m.UID] = struct{}{}
			out = append(out, resolver.ResolvedCall{
				CallerUID:   ifaceCall.CallerUID,
				CallerQName: ifaceCall.CallerQName,
				TargetUID:   m.UID,
				TargetQName: m.QName,
				Tier:        resolver.TierTypeNarrowed,
				EdgeKind:    graph.EdgeLikelyCalls,
				Line:        call.Line,
				Column:      uint16(call.Col),
				Method:      "interface implementer dispatch: " + implCls.Name + "." + call.CalleeName,
				LookupKey:   ifaceCall.LookupKey,
			})
			if len(out) >= maxImplementerEdges {
				break
			}
		}
	}
	return out
}

func resolveGoUniqueImplementerMethod(rc *resolver.ResolutionContext, pkgScope, ifaceName, methodName string) (graph.Node, bool) {
	if rc == nil || rc.View == nil || ifaceName == "" || methodName == "" {
		return graph.Node{}, false
	}
	var ifaceNodes []graph.Node
	if pkgScope != "" {
		ifaceNodes = rc.View.GetByQName(pkgScope + "::" + ifaceName)
	}
	if len(ifaceNodes) == 0 {
		for _, n := range rc.View.GetByName(ifaceName) {
			if n.Kind == graph.KindInterface {
				ifaceNodes = append(ifaceNodes, n)
			}
		}
	}
	if len(ifaceNodes) != 1 || ifaceNodes[0].Kind != graph.KindInterface {
		return graph.Node{}, false
	}
	var implMethods []graph.Node
	seenUID := make(map[graph.UID]struct{})
	for _, implCls := range goInterfaceImplementers(rc, ifaceNodes[0]) {
		if m, found, _ := FilterUniqueFunctionMatches(rc.View.GetByQName(implCls.QName+"::"+methodName), false, nil); found {
			implPkg := PackageScopePrefix(m.QName)
			if !m.Exported && implPkg != "" && implPkg != pkgScope {
				continue
			}
			if _, dup := seenUID[m.UID]; !dup {
				seenUID[m.UID] = struct{}{}
				implMethods = append(implMethods, m)
			}
		}
	}
	if len(implMethods) == 1 {
		return implMethods[0], true
	}
	return graph.Node{}, false
}

// indexedGoBasePackage recovers a proven imported embedded type from a
// finalized graph. Never interpret a missing declaration's alias as a package.
func indexedGoBasePackage(rc *resolver.ResolutionContext, pkg, typ, rawBase, baseType string) (string, bool) {
	if rc == nil || rc.View == nil || pkg == "" {
		return "", false
	}
	var targetPkg string
	for _, n := range rc.View.GetByQName(pkg + "::" + typ) {
		if n.Kind != graph.KindStruct && n.Kind != graph.KindInterface {
			continue
		}
		for _, edge := range rc.View.GetOutgoingEdges(n.UID, graph.EdgeInherits) {
			if edge.Tier != resolver.TierQualifiedImport || edge.Label != "embedded: "+rawBase {
				continue
			}
			target, ok := rc.View.GetNode(edge.Target)
			if !ok || target.Name != baseType || (target.Kind != graph.KindStruct && target.Kind != graph.KindInterface) {
				continue
			}
			scope := PackageScopePrefix(target.QName)
			if scope == "" {
				continue
			}
			if targetPkg != "" && targetPkg != scope {
				return "", false
			}
			targetPkg = scope
		}
	}
	return targetPkg, targetPkg != ""
}

func lookupStructBases(rc *resolver.ResolutionContext, file *parser.ParsedFile, pkgScope, typeName string, localClassByName map[string]parser.ParsedClass) ([]string, string) {
	if cls, ok := localClassByName[typeName]; ok && file != nil && PackageScopePrefix(cls.QName) == pkgScope {
		return cls.Bases, file.Path
	}
	if rc != nil && rc.View != nil && pkgScope != "" {
		nodes := rc.View.GetByQName(pkgScope + "::" + typeName)
		for _, n := range nodes {
			if n.Kind == graph.KindStruct || n.Kind == graph.KindInterface {
				return n.Bases, n.File
			}
		}
	}
	return nil, ""
}

func resolveMethodOrFuncInPkg(rc *resolver.ResolutionContext, pkgScope, typeName, fnName string) (graph.Node, bool) {
	if rc == nil || rc.View == nil || pkgScope == "" {
		return graph.Node{}, false
	}
	qname := pkgScope + "::" + fnName
	if typeName != "" {
		qname = pkgScope + "::" + typeName + "::" + fnName
	}
	n, ok, _ := FilterUniqueFunctionMatches(filterGoBuildTagNodes(rc, rc.View.GetByQName(qname)), false, nil)
	return n, ok
}

func matchesGoDefaultBuildTags(pf *parser.ParsedFile) bool {
	if pf == nil || strings.TrimSpace(pf.BuildTags) == "" {
		return true
	}
	ctx := build.Default
	for _, raw := range strings.Split(pf.BuildTags, ";") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		expr, err := constraint.Parse(line)
		if err != nil {
			continue
		}
		ok := expr.Eval(func(tag string) bool {
			if tag == ctx.GOOS || tag == ctx.GOARCH || tag == ctx.Compiler {
				return true
			}
			for _, bt := range ctx.BuildTags {
				if bt == tag {
					return true
				}
			}
			for _, rt := range ctx.ReleaseTags {
				if rt == tag {
					return true
				}
			}
			return false
		})
		if !ok {
			return false
		}
	}
	return true
}

func filterGoBuildTagNodes(rc *resolver.ResolutionContext, nodes []graph.Node) []graph.Node {
	if rc == nil || len(nodes) <= 1 {
		return nodes
	}
	filtered := make([]graph.Node, 0, len(nodes))
	for _, n := range nodes {
		if matchesGoDefaultBuildTags(rc.LookupFile(n.File)) {
			filtered = append(filtered, n)
		}
	}
	if len(filtered) > 0 {
		return filtered
	}
	return nodes
}

func indexGoImportsByAlias(imports []resolver.ResolvedImport) map[string]resolver.ResolvedImport {
	out := make(map[string]resolver.ResolvedImport, len(imports))
	for _, imp := range imports {
		if imp.Alias != "" && imp.Alias != "." && imp.Alias != "_" {
			out[imp.Alias] = imp
		}
	}
	return out
}

func isGoNewConstructor(name string) bool {
	if !strings.HasPrefix(name, "New") || len(name) <= 3 {
		return false
	}
	r, _ := utf8.DecodeRuneInString(name[3:])
	return unicode.IsUpper(r)
}

// DetectInterfaceSatisfaction inspects all structs and interfaces in view and
// reports structural interface satisfaction pairs where a struct provides all
// required methods (directly or via embedded structs).
func DetectInterfaceSatisfaction(view *graph.ReadView) []InterfaceSatisfaction {
	if view == nil {
		return nil
	}
	return detectInterfaceSatisfactionForStructs(view, nil)
}

type goInterfaceSatCache struct {
	byIfaceUID    map[graph.UID][]graph.Node
	byStructQName map[string][]InterfaceSatisfaction
}

func getGoInterfaceSatCache(rc *resolver.ResolutionContext) *goInterfaceSatCache {
	if rc == nil || rc.View == nil {
		return nil
	}
	val := rc.GetOrComputeCache("go:iface_sat", func() any {
		sats := DetectInterfaceSatisfaction(rc.View)
		cache := &goInterfaceSatCache{
			byIfaceUID:    make(map[graph.UID][]graph.Node),
			byStructQName: make(map[string][]InterfaceSatisfaction),
		}
		for _, sat := range sats {
			cache.byStructQName[sat.StructQName] = append(cache.byStructQName[sat.StructQName], sat)
			if implCls, ok := rc.View.GetNode(sat.StructUID); ok {
				cache.byIfaceUID[sat.InterfaceUID] = append(cache.byIfaceUID[sat.InterfaceUID], implCls)
			}
		}
		return cache
	})
	c, _ := val.(*goInterfaceSatCache)
	return c
}

func goInterfaceImplementers(rc *resolver.ResolutionContext, ifaceNode graph.Node) []graph.Node {
	if rc == nil || rc.View == nil || ifaceNode.UID.IsZero() {
		return nil
	}
	edges := rc.View.GetIncomingEdges(ifaceNode.UID, graph.EdgeImplements)
	if len(edges) > 0 {
		out := make([]graph.Node, 0, len(edges))
		for _, edge := range edges {
			if implCls, ok := rc.View.GetNode(edge.Source); ok {
				out = append(out, implCls)
			}
		}
		slices.SortFunc(out, func(a, b graph.Node) int {
			return cmp.Compare(a.QName, b.QName)
		})
		return out
	}
	if cache := getGoInterfaceSatCache(rc); cache != nil {
		return cache.byIfaceUID[ifaceNode.UID]
	}
	return nil
}

func detectInterfaceSatisfactionForStructs(view *graph.ReadView, targetStructs []graph.Node) []InterfaceSatisfaction {
	return detectInterfaceSatisfactionFiltered(view, targetStructs, nil)
}

func detectInterfaceSatisfactionFiltered(view *graph.ReadView, targetStructs, targetInterfaces []graph.Node) []InterfaceSatisfaction {
	if view == nil {
		return nil
	}
	interfaces := targetInterfaces
	if interfaces == nil {
		interfaces = view.GetByKind(graph.KindInterface)
	}
	if len(interfaces) == 0 {
		return nil
	}

	// Collect required methods for each interface, including methods from embedded interfaces.
	ifaceMethodsByQName := make(map[string]map[string]graph.Node, len(interfaces))
	allIfaces := interfaces
	if targetInterfaces != nil {
		allIfaces = view.GetByKind(graph.KindInterface)
	}
	ifaceByQName := make(map[string]graph.Node, len(allIfaces))
	for _, iface := range allIfaces {
		ifaceByQName[iface.QName] = iface
	}
	directMethodsByQName := make(map[string]map[string]graph.Node, len(allIfaces))
	fileNodesCache := make(map[string][]graph.Node)
	collectDirect := func(iface graph.Node) map[string]graph.Node {
		if m, ok := directMethodsByQName[iface.QName]; ok {
			return m
		}
		var nodes []graph.Node
		if iface.File != "" {
			var cached bool
			nodes, cached = fileNodesCache[iface.File]
			if !cached {
				nodes = view.GetByFile(iface.File)
				fileNodesCache[iface.File] = nodes
			}
		} else {
			nodes = view.GetContains(iface.UID)
		}
		mset := make(map[string]graph.Node)
		for _, n := range nodes {
			if n.Kind == graph.KindFunction && n.Receiver != "" {
				key := PackageScopePrefix(n.QName) + "::" + resolver.StripTypeDecorations(n.Receiver)
				if key == iface.QName {
					mset[n.Name] = n
				}
			}
		}
		directMethodsByQName[iface.QName] = mset
		return mset
	}
	for _, iface := range interfaces {
		merged := make(map[string]graph.Node)
		visitedIfaces := make(map[string]struct{})
		queue := []graph.Node{iface}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			if _, seen := visitedIfaces[cur.QName]; seen {
				continue
			}
			visitedIfaces[cur.QName] = struct{}{}
			for mName, mNode := range collectDirect(cur) {
				if _, exists := merged[mName]; !exists {
					merged[mName] = mNode
				}
			}
			pkg := PackageScopePrefix(cur.QName)
			for _, base := range cur.Bases {
				baseKey := pkg + "::" + resolver.StripTypeDecorations(base)
				if idx := strings.LastIndexByte(base, '.'); idx >= 0 {
					baseKey = base[:idx] + "::" + resolver.StripTypeDecorations(base[idx+1:])
				}
				if bIface, ok := ifaceByQName[baseKey]; ok {
					queue = append(queue, bIface)
				}
			}
		}
		if len(merged) > 0 {
			ifaceMethodsByQName[iface.QName] = merged
		}
	}
	if len(ifaceMethodsByQName) == 0 {
		return nil
	}
	structs := targetStructs
	if structs == nil {
		structs = view.GetByKind(graph.KindStruct)
	}
	if len(structs) == 0 {
		return nil
	}

	lookupStructMethod := func(st graph.Node, methodName string) (graph.Node, bool) {
		visited := make(map[string]struct{}, 4)
		queue := []graph.Node{st}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			if _, seen := visited[cur.QName]; seen {
				continue
			}
			visited[cur.QName] = struct{}{}
			for _, cand := range view.GetByQName(cur.QName + "::" + methodName) {
				if cand.Kind == graph.KindFunction && cand.Receiver != "" {
					return cand, true
				}
			}
			pkg := PackageScopePrefix(cur.QName)
			for _, base := range cur.Bases {
				baseKey := pkg + "::" + resolver.StripTypeDecorations(base)
				if idx := strings.LastIndexByte(base, '.'); idx >= 0 {
					baseKey = base[:idx] + "::" + resolver.StripTypeDecorations(base[idx+1:])
				}
				for _, bNode := range view.GetByQName(baseKey) {
					if bNode.Kind == graph.KindStruct {
						queue = append(queue, bNode)
						break
					}
				}
			}
		}
		return graph.Node{}, false
	}

	var results []InterfaceSatisfaction
	for _, iface := range interfaces {
		reqMethods := ifaceMethodsByQName[iface.QName]
		if len(reqMethods) == 0 {
			continue
		}
		reqNames := make([]string, 0, len(reqMethods))
		for mName := range reqMethods {
			reqNames = append(reqNames, mName)
		}
		slices.Sort(reqNames)

		for _, st := range structs {
			var matched []string
			satisfied := true
			for _, mName := range reqNames {
				reqFn := reqMethods[mName]
				implFn, ok := lookupStructMethod(st, mName)
				if !ok || !goInterfaceMethodMatch(view, implFn, reqFn) {
					satisfied = false
					break
				}
				matched = append(matched, mName)
			}
			if satisfied && len(matched) > 0 {
				results = append(results, InterfaceSatisfaction{
					StructUID:      st.UID,
					StructQName:    st.QName,
					InterfaceUID:   iface.UID,
					InterfaceQName: iface.QName,
					MatchedMethods: matched,
				})
			}
		}
	}
	slices.SortFunc(results, func(a, b InterfaceSatisfaction) int {
		if c := cmp.Compare(a.StructQName, b.StructQName); c != 0 {
			return c
		}
		return cmp.Compare(a.InterfaceQName, b.InterfaceQName)
	})
	return results
}

func goInterfaceMethodMatch(view *graph.ReadView, implFn, reqFn graph.Node) bool {
	if len(implFn.Params) != len(reqFn.Params) {
		return false
	}

	implPkg := PackageScopePrefix(implFn.QName)
	reqPkg := PackageScopePrefix(reqFn.QName)

	for i := range implFn.Params {
		implType := canonicalGoMethodType(view, implPkg, implFn.Params[i].Type)
		reqType := canonicalGoMethodType(view, reqPkg, reqFn.Params[i].Type)

		if implType != reqType {
			return false
		}
	}

	return canonicalGoMethodType(view, implPkg, implFn.ReturnType) ==
		canonicalGoMethodType(view, reqPkg, reqFn.ReturnType)
}

func canonicalGoMethodType(view *graph.ReadView, pkgScope, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}

	raw = expandGoMethodAliases(view, pkgScope, raw, make(map[string]bool))

	expr, err := goparser.ParseExpr(raw)
	if err != nil {
		return stripGoPkgQualifiers(raw)
	}

	// Preserve selector names such as pkg.byte and pkg.rune.
	selectorNames := make(map[*ast.Ident]bool)
	ast.Inspect(expr, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			selectorNames[sel.Sel] = true
		}
		return true
	})

	ast.Inspect(expr, func(n ast.Node) bool {
		fn, ok := n.(*ast.FuncType)
		if ok && fn.Params != nil {
			for _, field := range fn.Params.List {
				field.Names = nil
			}
		}

		id, ok := n.(*ast.Ident)
		if !ok || selectorNames[id] {
			return true
		}

		switch id.Name {
		case "byte":
			id.Name = "uint8"
		case "rune":
			id.Name = "int32"
		case "any":
			id.Name = "interface{}"
		}

		return true
	})

	var out strings.Builder
	if err := format.Node(&out, token.NewFileSet(), expr); err != nil {
		return stripGoPkgQualifiers(raw)
	}

	return stripGoPkgQualifiers(out.String())
}
func expandGoMethodAliases(
	view *graph.ReadView,
	pkgScope string,
	raw string,
	seen map[string]bool,
) string {
	if view == nil || pkgScope == "" || raw == "" {
		return raw
	}

	fset := token.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(raw))

	var scannerState scanner.Scanner
	scannerState.Init(file, []byte(raw), nil, scanner.ScanComments)

	type replacement struct {
		start int
		end   int
		value string
	}

	var replacements []replacement
	var previous token.Token

	for {
		pos, tok, lit := scannerState.Scan()
		if tok == token.EOF {
			break
		}

		if tok == token.IDENT && previous != token.PERIOD {
			qname := pkgScope + "::" + lit

			if !seen[qname] {
				for _, node := range view.GetByQName(qname) {
					if node.Kind != graph.KindTypeAlias ||
						!node.IsAlias || node.Type == "" {
						continue
					}

					nextSeen := make(map[string]bool, len(seen)+1)
					for key, value := range seen {
						nextSeen[key] = value
					}
					nextSeen[qname] = true

					expanded := expandGoMethodAliases(
						view, pkgScope, node.Type, nextSeen,
					)

					if expanded != lit {
						replacements = append(replacements, replacement{
							start: fset.Position(pos).Offset,
							end:   fset.Position(pos).Offset + len(lit),
							value: expanded,
						})
					}
					break
				}
			}
		}

		previous = tok
	}

	if len(replacements) == 0 {
		return raw
	}

	var out strings.Builder
	last := 0

	for _, r := range replacements {
		if r.start < last || r.end > len(raw) {
			continue
		}
		out.WriteString(raw[last:r.start])
		out.WriteString(r.value)
		last = r.end
	}

	out.WriteString(raw[last:])
	return out.String()
}
func stripGoPkgQualifiers(sig string) string {
	sig = strings.TrimSpace(sig)
	if sig == "" {
		return ""
	}
	var out strings.Builder
	out.Grow(len(sig))
	i := 0
	for i < len(sig) {
		if isGoIdentStart(sig[i]) {
			start := i
			i++
			for i < len(sig) && isGoIdentChar(sig[i]) {
				i++
			}
			// Drop "<pkg>." when followed immediately by an identifier.
			if i < len(sig) && sig[i] == '.' && i+1 < len(sig) && isGoIdentStart(sig[i+1]) {
				i++
				continue
			}
			out.WriteString(sig[start:i])
			continue
		}
		if sig[i] != ' ' && sig[i] != '\t' {
			out.WriteByte(sig[i])
		}
		i++
	}
	return out.String()
}

func isGoIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isGoIdentChar(b byte) bool {
	return isGoIdentStart(b) || (b >= '0' && b <= '9')
}

// ResolveLinks resolves Go embedded struct/interface INHERITS edges and
// structural interface satisfaction IMPLEMENTS edges.
func (r *GoResolver) ResolveLinks(ctx context.Context, file *parser.ParsedFile, rc *resolver.ResolutionContext, imports []resolver.ResolvedImport) ([]resolver.ResolvedLink, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if file == nil {
		return nil, nil
	}
	if rc == nil {
		rc = &resolver.ResolutionContext{}
	}

	impByAlias := indexGoImportsByAlias(imports)
	fileScope := file.Package
	if len(file.Classes) > 0 {
		if p := PackageScopePrefix(file.Classes[0].QName); p != "" {
			fileScope = p
		}
	} else if len(file.Functions) > 0 {
		if p := PackageScopePrefix(file.Functions[0].QName); p != "" {
			fileScope = p
		}
	}

	localClassByQName := make(map[string]parser.ParsedClass, len(file.Classes))
	for _, cls := range file.Classes {
		localClassByQName[cls.QName] = cls
	}

	var links []resolver.ResolvedLink
	for _, cls := range file.Classes {
		srcUID := ResolveClassOrSymbolUID(rc, cls.EffectiveKind(), cls.QName)
		for _, base := range cls.Bases {
			targetPkg := fileScope
			baseType := resolver.StripTypeDecorations(base)
			tier := resolver.TierSamePackage
			if idx := strings.LastIndexByte(baseType, '.'); idx >= 0 {
				alias := baseType[:idx]
				baseType = baseType[idx+1:]
				if imp, ok := impByAlias[alias]; ok && !imp.IsExternal && imp.TargetPackage != "" {
					targetPkg = imp.TargetPackage
					tier = resolver.TierQualifiedImport
				}
			}
			targetQName := targetPkg + "::" + baseType
			if _, isLocal := localClassByQName[targetQName]; isLocal {
				tier = resolver.TierLocal
			}
			if targetNode, ok := lookupGoClassNode(rc, targetQName); ok {
				links = append(links, MakeResolvedLink(srcUID, cls.QName, targetNode, graph.EdgeInherits, tier, cls.StartLine, "embedded: "+base))
			}
		}
	}

	if rc.View != nil && len(localClassByQName) > 0 {
		if cache := getGoInterfaceSatCache(rc); cache != nil && len(cache.byStructQName) > 0 {
			for _, cls := range file.Classes {
				if cls.EffectiveKind() != graph.KindStruct {
					continue
				}
				for _, sat := range cache.byStructQName[cls.QName] {
					if ifaceNode, okIface := lookupGoClassNode(rc, sat.InterfaceQName); okIface {
						links = append(links, MakeResolvedLink(sat.StructUID, sat.StructQName, ifaceNode, graph.EdgeImplements, resolver.TierStructural, cls.StartLine, "structural interface satisfaction"))
					}
				}
			}
		}
	}

	return DedupeResolvedLinks(links), nil
}

func lookupGoClassNode(rc *resolver.ResolutionContext, qname string) (graph.Node, bool) {
	if rc == nil || rc.View == nil || qname == "" {
		return graph.Node{}, false
	}
	for _, n := range rc.View.GetByQName(qname) {
		if n.Kind == graph.KindStruct || n.Kind == graph.KindInterface || n.Kind == graph.KindClass {
			return n, true
		}
	}
	return graph.Node{}, false
}

// ResolveReferences resolves non-call Go symbol references (type uses, struct field
// reads/writes, composite literal fields, and package var/const/func value uses).
func (r *GoResolver) ResolveReferences(
	ctx context.Context,
	file *parser.ParsedFile,
	rc *resolver.ResolutionContext,
	imports []resolver.ResolvedImport,
	types map[string]resolver.TypeInfo,
) ([]resolver.ResolvedReference, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	return ResolveFileReferences(file, rc, imports, types), nil
}

func parseGoTypeParamEntry(raw string) (string, string, bool) {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) < 2 {
		return "", "", false
	}
	name := fields[0]
	constraint := strings.Join(fields[1:], " ")
	return name, constraint, true
}

func bindGoTypeParamConstraints(tm *resolver.TypeMap, file *parser.ParsedFile, impByAlias map[string]resolver.ResolvedImport, fileScope string) {
	if tm == nil || file == nil {
		return
	}
	classTP := make(map[string]map[string]string)
	for _, cls := range file.Classes {
		if len(cls.TypeParams) == 0 {
			continue
		}
		m := make(map[string]string, len(cls.TypeParams))
		for _, tp := range cls.TypeParams {
			if name, constraint, ok := parseGoTypeParamEntry(tp); ok {
				m[name] = constraint
			}
		}
		if len(m) > 0 {
			classTP[cls.Name] = m
		}
	}

	for _, fn := range file.Functions {
		tpMap := make(map[string]string)
		if fn.ReceiverType != "" {
			baseRecv := strings.TrimPrefix(strings.TrimSpace(fn.ReceiverType), "*")
			if idx := strings.IndexByte(baseRecv, '['); idx > 0 {
				baseRecv = baseRecv[:idx]
			}
			for k, v := range classTP[baseRecv] {
				tpMap[k] = v
			}
		}
		for _, tp := range fn.TypeParams {
			if name, constraint, ok := parseGoTypeParamEntry(tp); ok {
				tpMap[name] = constraint
			}
		}
		if len(tpMap) == 0 {
			continue
		}

		resolveConstraint := func(rawType string) (resolver.TypeInfo, bool) {
			base := resolver.StripTypeDecorations(rawType)
			constraint, ok := tpMap[base]
			if !ok {
				return resolver.TypeInfo{}, false
			}
			if constraint == "" || constraint == "any" || constraint == "comparable" || constraint == "interface{}" || strings.ContainsAny(constraint, "|~{") {
				return resolver.TypeInfo{}, false
			}
			cBase := resolver.StripTypeDecorations(constraint)
			if cBase == "" {
				return resolver.TypeInfo{}, false
			}
			pkg := fileScope
			qname := ""
			if dot := strings.LastIndexByte(cBase, '.'); dot > 0 {
				alias := cBase[:dot]
				sym := cBase[dot+1:]
				if imp, okImp := impByAlias[alias]; okImp && imp.ImportPath != "" {
					pkg = imp.ImportPath
					if imp.TargetFile != "" {
						qname = imp.ImportPath + "::" + sym
					}
				}
			} else if pkg != "" {
				qname = pkg + "::" + cBase
			}
			return resolver.TypeInfo{
				Name:       cBase,
				QName:      qname,
				Package:    pkg,
				Origin:     resolver.OriginParameter,
				Confidence: 0.97,
			}, true
		}

		for _, p := range fn.Params {
			if info, ok := resolveConstraint(p.Type); ok {
				info.Line = fn.StartLine
				tm.Set(fn.QName, p.Name, info)
			} else if elem := resolver.ExtractContainerElementType(p.Type); elem != "" {
				if elemInfo, okElem := resolveConstraint(elem); okElem {
					if existing, found := tm.Lookup(fn.QName, p.Name); found {
						existing.ElementType = elemInfo.Name
						tm.Set(fn.QName, p.Name, existing)
					}
				}
			}
		}
		for _, lv := range file.LocalVars {
			if lv.ScopeQName != fn.QName || lv.ExplicitType == "" {
				continue
			}
			if info, ok := resolveConstraint(lv.ExplicitType); ok {
				info.Line = lv.Line
				tm.Set(fn.QName, lv.Name, info)
			}
		}
	}
}
