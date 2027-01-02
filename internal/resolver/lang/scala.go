package lang

import (
	"context"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	"github.com/roshankumar0036singh/gographctx/internal/resolver"
)

// ScalaResolver implements LanguageResolver, LinkResolver, and ReferenceResolver
// for Scala codebases, supporting:
//   - single, grouped, renamed, wildcard, and object-member imports
//   - companion object apply() desugaring and case class / constructor dispatch
//   - Scala trait linearization (extends ... with ...) with rightmost-mixin priority
//   - local val/var, parameter, field, companion apply(), and method return type inference
//   - INHERITS / IMPLEMENTS / DECORATED_BY semantic links and external stdlib classification
type ScalaResolver struct{}

// NewScalaResolver returns a Scala LanguageResolver.
func NewScalaResolver() *ScalaResolver {
	return &ScalaResolver{}
}

// Language returns the canonical language identifier.
func (r *ScalaResolver) Language() string {
	return "scala"
}

// ResolveImports resolves Scala explicit, grouped, aliased, wildcard, and
// companion/object member imports against indexed project symbols.
func (r *ScalaResolver) ResolveImports(ctx context.Context, file *parser.ParsedFile, rc *resolver.ResolutionContext) ([]resolver.ResolvedImport, error) {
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

	idx := getScalaIndex(rc)
	out := make([]resolver.ResolvedImport, 0, len(file.Imports))
	for _, imp := range file.Imports {
		ri := resolver.ResolvedImport{
			SourceFile:    file.Path,
			ImportPath:    imp.Path,
			Alias:         imp.Alias,
			ImportedNames: append([]string(nil), imp.Names...),
			Line:          imp.Line,
			IsWildcard:    imp.IsWildcard,
		}

		// 1. Direct package match: "import com.acme._" or "import com.acme.{User, Order}"
		if idx.hasPackage(imp.Path) {
			ri.TargetPackage = imp.Path
			if len(imp.Names) == 1 {
				if n, ok := idx.findTypeOrObjectInPkg(imp.Path, imp.Names[0]); ok {
					ri.TargetFile = n.File
				}
			}
			if ri.TargetFile == "" {
				if files := idx.packages[imp.Path]; len(files) > 0 {
					ri.TargetFile = files[0]
				}
			}
			ri.IsExternal = false
			out = append(out, ri)
			continue
		}

		// 2. Type or object match: "import com.acme.User", "import com.acme.User._",
		// "import com.acme.User.{apply, create}", or "import com.acme.{User => U}".
		if pkg, targetNode, ok := idx.resolveImportPathToType(imp.Path); ok {
			ri.TargetPackage = pkg
			ri.TargetFile = targetNode.File
			if ri.Alias == "" && !imp.IsWildcard && len(imp.Names) == 0 {
				ri.Alias = targetNode.Name
			}
			ri.IsExternal = false
			out = append(out, ri)
			continue
		}

		// 3. Direct member import: "import com.acme.User.create" or "import com.acme.utils.helper"
		if pkg, targetNode, ok := idx.resolveImportPathToMember(imp.Path); ok {
			ri.TargetPackage = pkg
			ri.TargetFile = targetNode.File
			if ri.Alias == "" && !imp.IsWildcard && len(imp.Names) == 0 {
				ri.Alias = targetNode.Name
			}
			ri.IsExternal = false
			out = append(out, ri)
			continue
		}

		ri.IsExternal = true
		out = append(out, ri)
	}

	return out, nil
}

// InferTypes builds scoped Scala variable, parameter, field, companion apply(),
// constructor, and method return type bindings.
func (r *ScalaResolver) InferTypes(ctx context.Context, file *parser.ParsedFile, rc *resolver.ResolutionContext) (map[string]resolver.TypeInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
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
	if err != nil {
		return nil, err
	}
	idx := getScalaIndex(rc)
	pkgScope := scalaPackageScope(file)
	bindings := buildScalaBindings(file, imports, idx)

	localTypes := make(map[string]parser.ParsedClass, len(file.Classes))
	for _, cls := range file.Classes {
		// Prefer class/trait/enum over companion object for type-position lookups.
		if existing, ok := localTypes[cls.Name]; !ok || (existing.Kind == graph.KindModule && cls.Kind != graph.KindModule) {
			localTypes[cls.Name] = cls
		}
	}

	resolveTypeExpr := func(typeExpr string) (graph.Node, string, bool) {
		base := cleanScalaTypeExpr(typeExpr)
		if base == "" {
			return graph.Node{}, "", false
		}
		return resolveScalaTypeNode(idx, bindings, pkgScope, base, localTypes)
	}

	// 1. Primary constructor params & template val/var fields on classes/traits/objects.
	for _, cls := range file.Classes {
		for _, f := range cls.Fields {
			if f.Type == "" {
				continue
			}
			if typeNode, targetPkg, ok := resolveTypeExpr(f.Type); ok {
				info := resolver.TypeInfo{
					Name:       typeNode.Name,
					QName:      typeNode.QName,
					Package:    targetPkg,
					Origin:     resolver.OriginField,
					Confidence: 0.96,
					Line:       f.StartLine,
				}
				tm.Set(cls.QName, f.Name, info)
				tm.Set(cls.QName, "this."+f.Name, info)
				tm.SetField(cls.Name, f.Name, info)
				tm.SetField(cls.QName, f.Name, info)
			}
		}
	}

	// 2. Method & function parameters.
	for _, fn := range file.Functions {
		for _, p := range fn.Params {
			if p.Name == "" || p.Type == "" {
				continue
			}
			if typeNode, targetPkg, ok := resolveTypeExpr(p.Type); ok {
				tm.Set(fn.QName, p.Name, resolver.TypeInfo{
					Name:       typeNode.Name,
					QName:      typeNode.QName,
					Package:    targetPkg,
					Origin:     resolver.OriginParameter,
					Confidence: 0.96,
					Line:       fn.StartLine,
				})
			}
		}
	}

	// 3. Top-level variables with explicit types.
	for _, v := range file.Variables {
		if v.Name == "" || v.Type == "" {
			continue
		}
		if typeNode, targetPkg, ok := resolveTypeExpr(v.Type); ok {
			tm.Set(pkgScope, v.Name, resolver.TypeInfo{
				Name:       typeNode.Name,
				QName:      typeNode.QName,
				Package:    targetPkg,
				Origin:     resolver.OriginAssignment,
				Confidence: 0.95,
				Line:       v.StartLine,
			})
		}
	}

	// Index same-line calls by (scope, line) so local val/var initializers that use
	// infix expressions (e.g., "val acc = repo fetch id") can still infer return types.
	type scopeLineKey struct {
		scope string
		line  uint32
	}
	callsByScopeLine := make(map[scopeLineKey][]parser.ParsedCall, len(file.Calls))
	for _, c := range file.Calls {
		k := scopeLineKey{scope: c.CallerQName, line: c.Line}
		callsByScopeLine[k] = append(callsByScopeLine[k], c)
	}

	// 4. Local val/var declarations (two passes so chained initializers propagate).
	for pass := 0; pass < 2; pass++ {
		for _, lv := range file.LocalVars {
			if lv.Name == "" {
				continue
			}
			initCallee := lv.InitCallee
			initReceiver := lv.InitReceiver
			initIsCtor := lv.IsConstructor
			if initCallee == "" && lv.ExplicitType == "" {
				if lineCalls := callsByScopeLine[scopeLineKey{scope: lv.ScopeQName, line: lv.Line}]; len(lineCalls) == 1 {
					initCallee = lineCalls[0].CalleeName
					initReceiver = lineCalls[0].ReceiverName
					initIsCtor = lineCalls[0].IsConstructor
				}
			}
			// Explicit type annotation wins.
			if lv.ExplicitType != "" {
				if typeNode, targetPkg, ok := resolveTypeExpr(lv.ExplicitType); ok {
					tm.Set(lv.ScopeQName, lv.Name, resolver.TypeInfo{
						Name:       typeNode.Name,
						QName:      typeNode.QName,
						Package:    targetPkg,
						Origin:     resolver.OriginAssignment,
						Confidence: 0.98,
						Line:       lv.Line,
					})
					continue
				}
			}

			// Constructor / companion apply(): "val u = new User(...)", "val u = User(...)", "val u = User.apply(...)"
			if initCallee != "" {
				if initReceiver == "" && initIsCtor {
					// Check companion apply() explicit return type first; fall back to the type itself.
					if typeNode, targetPkg, ok := resolveScalaTypeNode(idx, bindings, pkgScope, initCallee, localTypes); ok {
						if retNode, retPkg, okRet := inferScalaCompanionApplyReturn(idx, bindings, pkgScope, typeNode, localTypes); okRet {
							tm.Set(lv.ScopeQName, lv.Name, resolver.TypeInfo{
								Name:       retNode.Name,
								QName:      retNode.QName,
								Package:    retPkg,
								Origin:     resolver.OriginReturnType,
								Confidence: 0.94,
								Line:       lv.Line,
							})
							continue
						}
						tm.Set(lv.ScopeQName, lv.Name, resolver.TypeInfo{
							Name:       typeNode.Name,
							QName:      typeNode.QName,
							Package:    targetPkg,
							Origin:     resolver.OriginConstructor,
							Confidence: 0.95,
							Line:       lv.Line,
						})
						continue
					}
				}

				if initReceiver != "" && initCallee == "apply" {
					if typeNode, targetPkg, ok := resolveScalaTypeNode(idx, bindings, pkgScope, initReceiver, localTypes); ok {
						if retNode, retPkg, okRet := inferScalaCompanionApplyReturn(idx, bindings, pkgScope, typeNode, localTypes); okRet {
							tm.Set(lv.ScopeQName, lv.Name, resolver.TypeInfo{
								Name:       retNode.Name,
								QName:      retNode.QName,
								Package:    retPkg,
								Origin:     resolver.OriginReturnType,
								Confidence: 0.94,
								Line:       lv.Line,
							})
							continue
						}
						tm.Set(lv.ScopeQName, lv.Name, resolver.TypeInfo{
							Name:       typeNode.Name,
							QName:      typeNode.QName,
							Package:    targetPkg,
							Origin:     resolver.OriginConstructor,
							Confidence: 0.95,
							Line:       lv.Line,
						})
						continue
					}
				}

				// Method call initializer: "val x = svc.find(id)" or "val x = Factory.build()"
				if initReceiver != "" {
					var ownerQName string
					if objNode, _, ok := resolveScalaObjectNode(idx, bindings, pkgScope, initReceiver, localTypes); ok {
						ownerQName = objNode.QName
					} else if recvInfo, ok := tm.LookupReceiver(lv.ScopeQName, initReceiver); ok {
						ownerQName = recvInfo.QName
						if ownerQName == "" && recvInfo.Name != "" {
							if tn, _, okT := resolveScalaTypeNode(idx, bindings, pkgScope, recvInfo.Name, localTypes); okT {
								ownerQName = tn.QName
							}
						}
					} else if recvInfo, ok := lookupScalaFieldInEnclosing(tm, idx, file, lv.ScopeQName, initReceiver); ok {
						ownerQName = recvInfo.QName
					}
					if ownerQName != "" {
						if methodNode, ok := idx.findMethodLinearized(ownerQName, initCallee, -1, false); ok && methodNode.ReturnType != "" {
							retNode, retPkg, okRet := resolveTypeExpr(methodNode.ReturnType)
							if !okRet {
								// Return type annotation is written in the declaring method's package scope.
								methodPkg := idx.pkgByTypeQName[parentQName(methodNode.QName)]
								if methodPkg != "" {
									retNode, retPkg, okRet = resolveScalaTypeNode(idx, nil, methodPkg, methodNode.ReturnType, nil)
								}
							}
							if okRet {
								tm.Set(lv.ScopeQName, lv.Name, resolver.TypeInfo{
									Name:       retNode.Name,
									QName:      retNode.QName,
									Package:    retPkg,
									Origin:     resolver.OriginReturnType,
									Confidence: 0.90,
									Line:       lv.Line,
								})
								continue
							}
						}
					}
				} else {
					// Bare function call initializer: "val x = buildService()"
					if fnNode, ok := findScalaCallableInScope(idx, bindings, file, pkgScope, lv.ScopeQName, initCallee, -1); ok && fnNode.ReturnType != "" {
						retNode, retPkg, okRet := resolveTypeExpr(fnNode.ReturnType)
						if !okRet {
							fnPkg := scalaPackageFromQName(fnNode.QName)
							if fnPkg != "" {
								retNode, retPkg, okRet = resolveScalaTypeNode(idx, nil, fnPkg, fnNode.ReturnType, nil)
							}
						}
						if okRet {
							tm.Set(lv.ScopeQName, lv.Name, resolver.TypeInfo{
								Name:       retNode.Name,
								QName:      retNode.QName,
								Package:    retPkg,
								Origin:     resolver.OriginReturnType,
								Confidence: 0.88,
								Line:       lv.Line,
							})
							continue
						}
					}
				}
			}
		}
	}

	return tm.ToFlatMap(), nil
}

// ResolveCalls resolves Scala call sites across companion apply() desugaring,
// constructors, trait-linearized method dispatch, infix calls, imports, and
// package-object functions.
func (r *ScalaResolver) ResolveCalls(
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

	idx := getScalaIndex(rc)
	pkgScope := scalaPackageScope(file)
	bindings := buildScalaBindings(file, imports, idx)

	localClassesByQName := make(map[string]parser.ParsedClass, len(file.Classes))
	localTypes := make(map[string]parser.ParsedClass, len(file.Classes))
	for _, cls := range file.Classes {
		localClassesByQName[cls.QName] = cls
		if existing, ok := localTypes[cls.Name]; !ok || (existing.Kind == graph.KindModule && cls.Kind != graph.KindModule) {
			localTypes[cls.Name] = cls
		}
	}

	resolved := make([]resolver.ResolvedCall, 0, len(file.Calls))
	unresolved := make([]resolver.UnresolvedCall, 0)

	for _, call := range file.Calls {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		res, unres, isResolved := r.resolveOneCall(file, rc, idx, bindings, pkgScope, localClassesByQName, localTypes, types, call)
		if isResolved {
			resolved = append(resolved, res)
		} else {
			unresolved = append(unresolved, unres)
		}
	}

	return resolved, unresolved, nil
}

func (r *ScalaResolver) resolveOneCall(
	file *parser.ParsedFile,
	rc *resolver.ResolutionContext,
	idx *scalaIndex,
	bindings *scalaBindings,
	pkgScope string,
	localClassesByQName map[string]parser.ParsedClass,
	localTypes map[string]parser.ParsedClass,
	types map[string]resolver.TypeInfo,
	call parser.ParsedCall,
) (resolver.ResolvedCall, resolver.UnresolvedCall, bool) {
	callerUID := ResolveCallerUIDForFile(rc, file, call.CallerQName, call.Line)
	enclosing := FindEnclosingClass(call.CallerQName, localClassesByQName, rc)
	argCount := int(call.ArgumentCount)

	emitResolved := func(target graph.Node, tier graph.ResolutionTier, method, lookupKey string) (resolver.ResolvedCall, resolver.UnresolvedCall, bool) {
		return resolver.ResolvedCall{
			CallerUID:   callerUID,
			CallerQName: call.CallerQName,
			TargetUID:   target.UID,
			TargetQName: target.QName,
			Tier:        tier,
			EdgeKind:    resolver.EdgeKindForTier(tier),
			Line:        call.Line,
			Column:      uint16(call.Col),
			Method:      method,
			LookupKey:   lookupKey,
		}, resolver.UnresolvedCall{}, true
	}

	emitUnresolved := func(status graph.CallStatus, reason, lookupKey string, candidates []graph.UID) (resolver.ResolvedCall, resolver.UnresolvedCall, bool) {
		calleeExpr := call.CalleeName
		if call.ReceiverName != "" {
			calleeExpr = call.ReceiverName + "." + call.CalleeName
		} else if call.Qualifier != "" {
			calleeExpr = call.Qualifier + "." + call.CalleeName
		}
		return resolver.ResolvedCall{}, resolver.UnresolvedCall{
			CallerUID:   callerUID,
			CallerQName: call.CallerQName,
			File:        file.Path,
			Line:        call.Line,
			Column:      uint16(call.Col),
			CalleeExpr:  calleeExpr,
			LookupKey:   lookupKey,
			Candidates:  candidates,
			Status:      status,
			Tier:        resolver.TierUnresolved,
			Reason:      reason,
		}, false
	}

	// 1. Explicit constructor calls: "new Foo(...)", "this(...)", "super(...)"
	if call.IsConstructor {
		if call.CalleeName == "this" && enclosing.QName != "" {
			if target, ok := idx.findConstructorTarget(enclosing.QName, argCount); ok {
				return emitResolved(target, resolver.TierSelf, "scala_self_constructor", resolver.BuildLookupKey(enclosing.QName, "", "this"))
			}
		}
		if call.CalleeName == "super" && enclosing.QName != "" {
			lin := idx.linearizeType(enclosing.QName)
			for _, supQName := range lin[1:] {
				if target, ok := idx.findConstructorTarget(supQName, argCount); ok {
					return emitResolved(target, resolver.TierSelf, "scala_super_constructor", resolver.BuildLookupKey(supQName, "", "this"))
				}
			}
		}

		typeName := call.CalleeName
		if call.Qualifier != "" {
			typeName = call.Qualifier + "." + call.CalleeName
		}
		if typeNode, targetPkg, ok := resolveScalaTypeNode(idx, bindings, pkgScope, typeName, localTypes); ok {
			tier := scalaTierForNode(file, pkgScope, targetPkg, typeNode, bindings, typeName)
			if ctorNode, okCtor := idx.findConstructorTarget(typeNode.QName, argCount); okCtor {
				return emitResolved(ctorNode, tier, "scala_constructor", resolver.BuildLookupKey(typeNode.QName, "", "this"))
			}
			return emitResolved(typeNode, tier, "scala_constructor", resolver.BuildLookupKey("", targetPkg, typeNode.Name))
		}
		if isScalaExternalType(typeName, bindings) {
			return emitUnresolved(graph.CallStatusExternal, "external Scala/JVM constructor", resolver.BuildLookupKey("", call.Qualifier, call.CalleeName), nil)
		}
		return emitUnresolved(graph.CallStatusUnresolved, "constructor target not found", resolver.BuildLookupKey("", call.Qualifier, call.CalleeName), nil)
	}

	// 2. Receiver / method calls: "recv.method(...)" or infix "recv method arg"
	if call.IsMethodCall && call.ReceiverName != "" {
		recv := strings.TrimSpace(call.ReceiverName)
		callee := call.CalleeName

		// 2a. Explicit this / super dispatch via trait linearization.
		if recv == "this" && enclosing.QName != "" {
			if target, ok := idx.findMethodLinearized(enclosing.QName, callee, argCount, false); ok {
				return emitResolved(target, resolver.TierSelf, "scala_this_linearized_dispatch", resolver.BuildLookupKey(enclosing.QName, "", callee))
			}
		}
		if (recv == "super" || strings.HasPrefix(recv, "super[")) && enclosing.QName != "" {
			if strings.HasPrefix(recv, "super[") && strings.HasSuffix(recv, "]") {
				qualTrait := strings.TrimSpace(recv[len("super[") : len(recv)-1])
				if qualNode, _, ok := resolveScalaTypeNode(idx, bindings, pkgScope, qualTrait, localTypes); ok {
					if target, okM := idx.findMethodLinearized(qualNode.QName, callee, argCount, false); okM {
						return emitResolved(target, resolver.TierSelf, "scala_qualified_super_dispatch", resolver.BuildLookupKey(qualNode.QName, "", callee))
					}
				}
			} else {
				if target, ok := idx.findMethodLinearized(enclosing.QName, callee, argCount, true); ok {
					return emitResolved(target, resolver.TierSelf, "scala_super_linearized_dispatch", resolver.BuildLookupKey(enclosing.QName, "", callee))
				}
			}
		}

		// 2b. Receiver is a known Scala singleton object, companion object, or package object.
		if objNode, objPkg, okObj := resolveScalaObjectNode(idx, bindings, pkgScope, recv, localTypes); okObj {
			tier := scalaTierForNode(file, pkgScope, objPkg, objNode, bindings, recv)
			if callee == "apply" {
				if target, method, okApply := idx.resolveCompanionApply(objNode.QName, argCount); okApply {
					return emitResolved(target, tier, method, resolver.BuildLookupKey(objNode.QName, "", "apply"))
				}
			}
			if target, okM := idx.findMethodLinearized(objNode.QName, callee, argCount, false); okM {
				return emitResolved(target, tier, "scala_object_method", resolver.BuildLookupKey(objNode.QName, "", callee))
			}
		}

		// 2c. Explicit Foo.apply(...) where Foo is a case class without an explicit companion object.
		if callee == "apply" {
			if typeNode, targetPkg, okT := resolveScalaTypeNode(idx, bindings, pkgScope, recv, localTypes); okT {
				tier := scalaTierForNode(file, pkgScope, targetPkg, typeNode, bindings, recv)
				if target, method, okApply := idx.resolveCompanionApply(typeNode.QName, argCount); okApply {
					return emitResolved(target, tier, method, resolver.BuildLookupKey(typeNode.QName, "", "apply"))
				}
			}
		}

		// 2d. Qualified companion call: "pkg.User(...)" parsed as ReceiverName="pkg", CalleeName="User".
		if qualType, targetPkg, okQ := resolveScalaTypeNode(idx, bindings, pkgScope, recv+"."+callee, localTypes); okQ {
			tier := scalaTierForNode(file, pkgScope, targetPkg, qualType, bindings, recv+"."+callee)
			if target, method, okApply := idx.resolveCompanionApply(qualType.QName, argCount); okApply {
				return emitResolved(target, tier, method, resolver.BuildLookupKey(qualType.QName, "", "apply"))
			}
		}
		if idx.hasPackage(recv) {
			if fn, okFn := idx.findPackageFunc(recv, callee, argCount); okFn {
				return emitResolved(fn, resolver.TierQualifiedImport, "scala_qualified_package_call", resolver.BuildLookupKey("", recv, callee))
			}
		}

		// 2e. Receiver is a typed local variable, parameter, field, or chained expression.
		if recvTypeQName, okRecv := resolveScalaReceiverTypeQName(idx, bindings, file, pkgScope, call.CallerQName, enclosing, recv, localTypes, types); okRecv {
			if target, okM := idx.findMethodLinearized(recvTypeQName, callee, argCount, false); okM {
				return emitResolved(target, resolver.TierReceiverType, "scala_receiver_linearized_dispatch", resolver.BuildLookupKey(recvTypeQName, "", callee))
			}
			// If receiver is a companion/object type and callee is apply.
			if callee == "apply" {
				if target, method, okApply := idx.resolveCompanionApply(recvTypeQName, argCount); okApply {
					return emitResolved(target, resolver.TierReceiverType, method, resolver.BuildLookupKey(recvTypeQName, "", "apply"))
				}
			}
		}

		// 2f. External receiver (stdlib, Spark, Akka/Pekko, ZIO, Cats, Java, or external import).
		if isScalaExternalReceiver(recv, bindings) {
			return emitUnresolved(graph.CallStatusExternal, "external Scala/JVM receiver", resolver.BuildLookupKey(recv, "", callee), nil)
		}

		return emitUnresolved(graph.CallStatusUnresolved, "receiver method not resolved", resolver.BuildLookupKey(recv, "", callee), nil)
	}

	// 3. Unqualified calls: "foo(...)" or companion apply desugaring "Foo(...)"
	callee := call.CalleeName

	// 3a. Local variable / parameter / field of a type with an apply() method (e.g., val h = new Handler(); h(req)).
	if recvTypeQName, okRecv := resolveScalaReceiverTypeQName(idx, bindings, file, pkgScope, call.CallerQName, enclosing, callee, localTypes, types); okRecv {
		if target, okM := idx.findMethodLinearized(recvTypeQName, "apply", argCount, false); okM {
			return emitResolved(target, resolver.TierReceiverType, "scala_instance_apply_desugar", resolver.BuildLookupKey(recvTypeQName, "", "apply"))
		}
	}

	// 3b. Implicit-this method on enclosing class / trait / object (via trait linearization).
	if enclosing.QName != "" {
		if target, okM := idx.findMethodLinearized(enclosing.QName, callee, argCount, false); okM {
			tier := resolver.TierSelf
			method := "scala_implicit_this_dispatch"
			if target.QName == enclosing.QName+"::"+callee {
				method = "scala_enclosing_method"
			} else {
				method = "scala_inherited_linearized_dispatch"
			}
			return emitResolved(target, tier, method, resolver.BuildLookupKey(enclosing.QName, "", callee))
		}
	}

	// 3c. Same-file nested or top-level function.
	if localFn, ok := FindSameFileFuncUID(rc, file, call.CallerQName, callee, ""); ok {
		return emitResolved(localFn, resolver.TierLocal, "scala_same_file_func", resolver.BuildLookupKey("", pkgScope, callee))
	}

	// 3d. Companion object apply() desugaring: "User(name)" -> User$::apply (or case class User).
	if typeNode, targetPkg, okT := resolveScalaTypeNode(idx, bindings, pkgScope, callee, localTypes); okT {
		tier := scalaTierForNode(file, pkgScope, targetPkg, typeNode, bindings, callee)
		if target, method, okApply := idx.resolveCompanionApply(typeNode.QName, argCount); okApply {
			return emitResolved(target, tier, method, resolver.BuildLookupKey(typeNode.QName, "", "apply"))
		}
	}
	// Also check standalone singleton object with apply(): "Registry(key)" -> Registry::apply.
	if objNode, objPkg, okObj := resolveScalaObjectNode(idx, bindings, pkgScope, callee, localTypes); okObj {
		tier := scalaTierForNode(file, pkgScope, objPkg, objNode, bindings, callee)
		if target, method, okApply := idx.resolveCompanionApply(objNode.QName, argCount); okApply {
			return emitResolved(target, tier, method, resolver.BuildLookupKey(objNode.QName, "", "apply"))
		}
	}

	// 3e. Explicitly imported function/method ("import pkg.Obj.helper" or renamed).
	if target, ok := bindings.resolveImportedMember(idx, callee, argCount); ok {
		return emitResolved(target, resolver.TierQualifiedImport, "scala_explicit_import_member", resolver.BuildLookupKey("", "", callee))
	}

	// 3f. Same-package top-level function or package object method.
	if pkgScope != "" {
		if fn, ok := idx.findPackageFunc(pkgScope, callee, argCount); ok {
			return emitResolved(fn, resolver.TierSamePackage, "scala_same_package_func", resolver.BuildLookupKey("", pkgScope, callee))
		}
	}

	// 3g. Wildcard-imported object or package member ("import pkg.Obj._", "import pkg._").
	if target, candidates, status := bindings.resolveWildcardMember(idx, callee, argCount); status == graph.CallStatusUnknown && !target.UID.IsZero() {
		return emitResolved(target, resolver.TierModuleUnique, "scala_wildcard_import_member", resolver.BuildLookupKey("", "", callee))
	} else if status == graph.CallStatusAmbiguous {
		return emitUnresolved(graph.CallStatusAmbiguous, "ambiguous wildcard import target", resolver.BuildLookupKey("", "", callee), candidates)
	}

	// 3h. Built-in / Predef / stdlib / external import.
	if isScalaBuiltinOrExternal(callee, bindings) {
		return emitUnresolved(graph.CallStatusExternal, "external Scala/Predef symbol", resolver.BuildLookupKey("", pkgScope, callee), nil)
	}

	return emitUnresolved(graph.CallStatusUnresolved, "callee not found in Scala scope", resolver.BuildLookupKey("", pkgScope, callee), nil)
}

// ResolveLinks resolves Scala INHERITS (class extends class, trait extends trait),
// IMPLEMENTS (class/object/enum extends/with trait), and DECORATED_BY annotation links.
func (r *ScalaResolver) ResolveLinks(
	ctx context.Context,
	file *parser.ParsedFile,
	rc *resolver.ResolutionContext,
	imports []resolver.ResolvedImport,
) ([]resolver.ResolvedLink, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if file == nil || rc == nil || rc.View == nil {
		return nil, nil
	}

	idx := getScalaIndex(rc)
	pkgScope := scalaPackageScope(file)
	bindings := buildScalaBindings(file, imports, idx)

	localTypes := make(map[string]parser.ParsedClass, len(file.Classes))
	for _, cls := range file.Classes {
		if existing, ok := localTypes[cls.Name]; !ok || (existing.Kind == graph.KindModule && cls.Kind != graph.KindModule) {
			localTypes[cls.Name] = cls
		}
	}

	var links []resolver.ResolvedLink
	seen := make(map[string]struct{})
	addLink := func(src graph.Node, dst graph.Node, kind graph.EdgeKind, line uint32, method string) {
		if src.UID.IsZero() || dst.UID.IsZero() || src.UID == dst.UID {
			return
		}
		key := src.UID.String() + "|" + dst.UID.String() + "|" + kind.String()
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		links = append(links, resolver.ResolvedLink{
			SourceUID:   src.UID,
			SourceQName: src.QName,
			TargetUID:   dst.UID,
			TargetQName: dst.QName,
			Kind:        kind,
			Tier:        resolver.TierStructural,
			Line:        line,
			Method:      method,
		})
	}

	for _, cls := range file.Classes {
		srcNode, ok := idx.typeByQName[cls.QName]
		if !ok {
			if nodes := rc.LookupByQName(cls.QName); len(nodes) > 0 {
				srcNode = nodes[0]
			} else {
				continue
			}
		}

		for _, base := range cls.Bases {
			baseName := cleanScalaTypeExpr(base)
			if baseName == "" {
				continue
			}
			dstNode, _, okDst := resolveScalaTypeNode(idx, bindings, pkgScope, baseName, localTypes)
			if !okDst {
				continue
			}
			edgeKind := graph.EdgeInherits
			method := "scala_extends"
			if dstNode.Kind == graph.KindInterface && cls.Kind != graph.KindInterface {
				edgeKind = graph.EdgeImplements
				method = "scala_implements_trait"
			}
			addLink(srcNode, dstNode, edgeKind, cls.StartLine, method)
		}

		for _, dec := range cls.Decorators {
			if isScalaInternalDecorator(dec) {
				continue
			}
			decName := cleanScalaTypeExpr(strings.TrimPrefix(dec, "@"))
			if dstNode, _, okDst := resolveScalaTypeNode(idx, bindings, pkgScope, decName, localTypes); okDst {
				addLink(srcNode, dstNode, graph.EdgeDecoratedBy, cls.StartLine, "scala_annotation")
			}
		}
	}

	for _, fn := range file.Functions {
		if len(fn.Decorators) == 0 {
			continue
		}
		srcNodes := rc.LookupByQName(fn.QName)
		if len(srcNodes) == 0 {
			continue
		}
		srcNode := srcNodes[0]
		for _, dec := range fn.Decorators {
			if isScalaInternalDecorator(dec) {
				continue
			}
			decName := cleanScalaTypeExpr(strings.TrimPrefix(dec, "@"))
			if dstNode, _, okDst := resolveScalaTypeNode(idx, bindings, pkgScope, decName, localTypes); okDst {
				addLink(srcNode, dstNode, graph.EdgeDecoratedBy, fn.StartLine, "scala_annotation")
			}
		}
	}

	return links, nil
}

// ResolveReferences resolves non-call Scala symbol references.
func (r *ScalaResolver) ResolveReferences(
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

// ---------------------------------------------------------------------------
// Scala workspace index (cached per ResolutionContext)
// ---------------------------------------------------------------------------

type scalaFieldInfo struct {
	Name string
	Type string
	Line uint32
}

type scalaIndex struct {
	packages       map[string][]string
	typeByQName    map[string]graph.Node
	typesByPkg     map[string]map[string][]graph.Node
	companions     map[string]graph.Node // class/trait/enum QName -> companion object node (Foo$)
	packageObjects map[string]graph.Node // package path -> package object node
	methodsByOwner map[string]map[string][]graph.Node
	fieldsByOwner  map[string]map[string]scalaFieldInfo
	basesByType    map[string][]string
	typeAliases    map[string]string
	pkgByTypeQName map[string]string
	funcsByPkg     map[string]map[string][]graph.Node

	linMu    sync.Mutex
	linCache map[string][]string
}

func getScalaIndex(rc *resolver.ResolutionContext) *scalaIndex {
	if rc == nil {
		return buildScalaIndex(nil)
	}
	cached := rc.GetOrComputeCache("scala:index", func() any {
		return buildScalaIndex(rc)
	})
	if idx, ok := cached.(*scalaIndex); ok && idx != nil {
		return idx
	}
	return buildScalaIndex(rc)
}

func buildScalaIndex(rc *resolver.ResolutionContext) *scalaIndex {
	idx := &scalaIndex{
		packages:       make(map[string][]string),
		typeByQName:    make(map[string]graph.Node),
		typesByPkg:     make(map[string]map[string][]graph.Node),
		companions:     make(map[string]graph.Node),
		packageObjects: make(map[string]graph.Node),
		methodsByOwner: make(map[string]map[string][]graph.Node),
		fieldsByOwner:  make(map[string]map[string]scalaFieldInfo),
		basesByType:    make(map[string][]string),
		typeAliases:    make(map[string]string),
		pkgByTypeQName: make(map[string]string),
		funcsByPkg:     make(map[string]map[string][]graph.Node),
		linCache:       make(map[string][]string),
	}
	if rc == nil {
		return idx
	}

	pkgFilesSeen := make(map[string]map[string]struct{})
	addPkgFile := func(pkg, filePath string) {
		if pkg == "" || filePath == "" {
			return
		}
		if pkgFilesSeen[pkg] == nil {
			pkgFilesSeen[pkg] = make(map[string]struct{})
		}
		if _, exists := pkgFilesSeen[pkg][filePath]; !exists {
			pkgFilesSeen[pkg][filePath] = struct{}{}
			idx.packages[pkg] = append(idx.packages[pkg], filePath)
		}
	}

	// Collect bases, fields, packages, and type aliases from rc.Files when available.
	for _, f := range rc.Files {
		if f == nil || parser.NormalizeLanguage(f.Language) != "scala" {
			continue
		}
		pkg := scalaPackageScope(f)
		if pkg != "" {
			addPkgFile(pkg, f.Path)
		}
		for _, cls := range f.Classes {
			if len(cls.Bases) > 0 {
				idx.basesByType[cls.QName] = append([]string(nil), cls.Bases...)
			}
			if len(cls.Fields) > 0 {
				if idx.fieldsByOwner[cls.QName] == nil {
					idx.fieldsByOwner[cls.QName] = make(map[string]scalaFieldInfo, len(cls.Fields))
				}
				for _, fld := range cls.Fields {
					idx.fieldsByOwner[cls.QName][fld.Name] = scalaFieldInfo{
						Name: fld.Name,
						Type: fld.Type,
						Line: fld.StartLine,
					}
				}
			}
		}
		for _, ta := range f.TypeAliases {
			idx.typeAliases[ta.QName] = ta.UnderlyingType
		}
	}

	if rc.View == nil {
		return idx
	}

	allNodes := rc.View.AllNodes()
	for _, n := range allNodes {
		if n.Language != "" && parser.NormalizeLanguage(n.Language) != "scala" {
			continue
		}
		switch n.Kind {
		case graph.KindClass, graph.KindInterface, graph.KindEnum, graph.KindModule, graph.KindStruct:
			idx.typeByQName[n.QName] = n
			if len(n.Bases) > 0 && len(idx.basesByType[n.QName]) == 0 {
				idx.basesByType[n.QName] = append([]string(nil), n.Bases...)
			}
			pkg := scalaPackageFromQName(n.QName)
			if slices.Contains(n.Decorators, "package_object") {
				idx.packageObjects[n.QName] = n
				addPkgFile(n.QName, n.File)
				pkg = n.QName
			} else if pkg != "" {
				addPkgFile(pkg, n.File)
			}
			idx.pkgByTypeQName[n.QName] = pkg
			if idx.typesByPkg[pkg] == nil {
				idx.typesByPkg[pkg] = make(map[string][]graph.Node)
			}
			idx.typesByPkg[pkg][n.Name] = append(idx.typesByPkg[pkg][n.Name], n)

		case graph.KindTypeAlias:
			idx.typeByQName[n.QName] = n
			if n.Type != "" && idx.typeAliases[n.QName] == "" {
				idx.typeAliases[n.QName] = n.Type
			}
			pkg := scalaPackageFromQName(n.QName)
			if pkg != "" {
				addPkgFile(pkg, n.File)
			}
			idx.pkgByTypeQName[n.QName] = pkg
			if idx.typesByPkg[pkg] == nil {
				idx.typesByPkg[pkg] = make(map[string][]graph.Node)
			}
			idx.typesByPkg[pkg][n.Name] = append(idx.typesByPkg[pkg][n.Name], n)

		case graph.KindFunction:
			owner := parentQName(n.QName)
			if owner != "" {
				if idx.methodsByOwner[owner] == nil {
					idx.methodsByOwner[owner] = make(map[string][]graph.Node)
				}
				idx.methodsByOwner[owner][n.Name] = append(idx.methodsByOwner[owner][n.Name], n)
			}
			// Package-level or package-object functions.
			if owner != "" {
				if _, isType := idx.typeByQName[owner]; !isType || slices.Contains(idx.typeByQName[owner].Decorators, "package_object") {
					if idx.funcsByPkg[owner] == nil {
						idx.funcsByPkg[owner] = make(map[string][]graph.Node)
					}
					idx.funcsByPkg[owner][n.Name] = append(idx.funcsByPkg[owner][n.Name], n)
				}
			}
		}
	}

	// Second pass: wire package-object methods into funcsByPkg and link companions (Foo <-> Foo$).
	for pkgPath, pkgObj := range idx.packageObjects {
		for fnName, fns := range idx.methodsByOwner[pkgObj.QName] {
			if idx.funcsByPkg[pkgPath] == nil {
				idx.funcsByPkg[pkgPath] = make(map[string][]graph.Node)
			}
			idx.funcsByPkg[pkgPath][fnName] = append(idx.funcsByPkg[pkgPath][fnName], fns...)
		}
	}
	for qname, n := range idx.typeByQName {
		if n.Kind == graph.KindModule && strings.HasSuffix(qname, "$") {
			classQName := strings.TrimSuffix(qname, "$")
			idx.companions[classQName] = n
		}
	}

	// Sort package file lists for deterministic output.
	for pkg := range idx.packages {
		sort.Strings(idx.packages[pkg])
	}

	return idx
}

func (idx *scalaIndex) hasPackage(pkg string) bool {
	if pkg == "" {
		return false
	}
	if _, ok := idx.packages[pkg]; ok {
		return true
	}
	if _, ok := idx.packageObjects[pkg]; ok {
		return true
	}
	if _, ok := idx.typesByPkg[pkg]; ok {
		return true
	}
	return false
}

func (idx *scalaIndex) findTypeOrObjectInPkg(pkg, name string) (graph.Node, bool) {
	nodes := idx.typesByPkg[pkg][name]
	if len(nodes) == 0 {
		return graph.Node{}, false
	}
	// Prefer non-module (class/trait/enum) if both class and companion exist.
	for _, n := range nodes {
		if n.Kind != graph.KindModule {
			return n, true
		}
	}
	return nodes[0], true
}

func (idx *scalaIndex) findObjectInPkg(pkg, name string) (graph.Node, bool) {
	nodes := idx.typesByPkg[pkg][name]
	for _, n := range nodes {
		if n.Kind == graph.KindModule {
			return n, true
		}
	}
	// Also check package object by full path.
	full := name
	if pkg != "" {
		full = pkg + "." + name
	}
	if po, ok := idx.packageObjects[full]; ok {
		return po, true
	}
	return graph.Node{}, false
}

// resolveImportPathToType maps a dotted Scala import path like "com.acme.User"
// or "com.acme.Outer.Inner" to its indexed type/object node.
func (idx *scalaIndex) resolveImportPathToType(importPath string) (string, graph.Node, bool) {
	if importPath == "" {
		return "", graph.Node{}, false
	}
	// Try splitting at the last dot first: pkg = "com.acme", name = "User".
	if dot := strings.LastIndexByte(importPath, '.'); dot > 0 {
		pkg := importPath[:dot]
		name := importPath[dot+1:]
		if n, ok := idx.findTypeOrObjectInPkg(pkg, name); ok {
			return pkg, n, true
		}
		// Nested type: "com.acme.Outer.Inner" -> "com.acme::Outer::Inner"
		if qn, ok := idx.lookupNestedTypeByDottedPath(importPath); ok {
			return idx.pkgByTypeQName[qn.QName], qn, true
		}
	} else {
		if n, ok := idx.findTypeOrObjectInPkg("", importPath); ok {
			return "", n, true
		}
	}
	return "", graph.Node{}, false
}

func (idx *scalaIndex) lookupNestedTypeByDottedPath(dotted string) (graph.Node, bool) {
	parts := strings.Split(dotted, ".")
	for split := len(parts) - 1; split >= 1; split-- {
		pkg := strings.Join(parts[:split], ".")
		rest := strings.Join(parts[split:], "::")
		cand := pkg + "::" + rest
		if n, ok := idx.typeByQName[cand]; ok {
			return n, true
		}
		if n, ok := idx.typeByQName[cand+"$"]; ok {
			return n, true
		}
	}
	return graph.Node{}, false
}

// resolveImportPathToMember maps "com.acme.User.create" or "com.acme.helper"
// to an indexed method or package function.
func (idx *scalaIndex) resolveImportPathToMember(importPath string) (string, graph.Node, bool) {
	dot := strings.LastIndexByte(importPath, '.')
	if dot <= 0 {
		return "", graph.Node{}, false
	}
	ownerPath := importPath[:dot]
	memberName := importPath[dot+1:]

	// Owner is a package (or package object).
	if fn, ok := idx.findPackageFunc(ownerPath, memberName, -1); ok {
		return ownerPath, fn, true
	}

	// Owner is a companion/singleton object.
	if pkg, typeNode, ok := idx.resolveImportPathToType(ownerPath); ok {
		ownerQName := typeNode.QName
		if comp, hasComp := idx.companions[typeNode.QName]; hasComp {
			ownerQName = comp.QName
		}
		if fn, okM := idx.findMethodLinearized(ownerQName, memberName, -1, false); okM {
			return pkg, fn, true
		}
	}

	return "", graph.Node{}, false
}

func (idx *scalaIndex) findPackageFunc(pkg, fnName string, argCount int) (graph.Node, bool) {
	fns := idx.funcsByPkg[pkg][fnName]
	if len(fns) == 0 {
		return graph.Node{}, false
	}
	return pickBestScalaOverload(fns, argCount), true
}

// linearizeType computes Scala's trait linearization (SLS §5.1.2) for typeQName:
//
//	L(C extends B with T1 with T2) = C + (L(T2) + (L(T1) + L(B)))
//
// where right-associative concatenation keeps duplicates at their rightmost
// occurrence so rightmost mixins take precedence over earlier mixins and base classes.
func (idx *scalaIndex) linearizeType(typeQName string) []string {
	if typeQName == "" {
		return nil
	}
	idx.linMu.Lock()
	if cached, ok := idx.linCache[typeQName]; ok {
		idx.linMu.Unlock()
		return cached
	}
	idx.linMu.Unlock()

	visiting := make(map[string]bool)
	lin := idx.computeLinearization(typeQName, visiting)

	idx.linMu.Lock()
	idx.linCache[typeQName] = lin
	idx.linMu.Unlock()
	return lin
}

func (idx *scalaIndex) computeLinearization(typeQName string, visiting map[string]bool) []string {
	if visiting[typeQName] {
		return nil
	}
	visiting[typeQName] = true
	defer delete(visiting, typeQName)

	bases := idx.basesByType[typeQName]
	if len(bases) == 0 {
		return []string{typeQName}
	}

	pkg := idx.pkgByTypeQName[typeQName]
	// Merge base linearizations left-to-right into a right-to-left precedence chain:
	// For "extends B with T1 with T2", we want T2 before T1 before B, with duplicates
	// kept at their rightmost (earliest-defined base) position.
	var acc []string
	for _, rawBase := range bases {
		baseQName := idx.resolveBaseQName(pkg, rawBase)
		if baseQName == "" || baseQName == typeQName {
			continue
		}
		baseLin := idx.computeLinearization(baseQName, visiting)
		acc = scalaLinearizationPrepend(baseLin, acc)
	}

	return scalaLinearizationPrepend([]string{typeQName}, acc)
}

// scalaLinearizationPrepend prepends prefix before tail while removing from prefix
// any element already present in tail (Scala's right-biased deduplication).
func scalaLinearizationPrepend(prefix, tail []string) []string {
	if len(prefix) == 0 {
		return tail
	}
	if len(tail) == 0 {
		return append([]string(nil), prefix...)
	}
	inTail := make(map[string]struct{}, len(tail))
	for _, s := range tail {
		inTail[s] = struct{}{}
	}
	out := make([]string, 0, len(prefix)+len(tail))
	for _, s := range prefix {
		if _, dup := inTail[s]; !dup {
			out = append(out, s)
		}
	}
	out = append(out, tail...)
	return out
}

func (idx *scalaIndex) resolveBaseQName(pkg, rawBase string) string {
	base := cleanScalaTypeExpr(rawBase)
	if base == "" {
		return ""
	}
	// Exact QName match.
	if _, ok := idx.typeByQName[base]; ok {
		return base
	}
	// Qualified dotted name (e.g. "com.acme.BaseTrait").
	if strings.Contains(base, ".") {
		if _, n, ok := idx.resolveImportPathToType(base); ok {
			return n.QName
		}
	}
	// Same-package lookup.
	if n, ok := idx.findTypeOrObjectInPkg(pkg, base); ok {
		return n.QName
	}
	// Unique workspace-wide match by short name.
	var matches []graph.Node
	for _, byName := range idx.typesByPkg {
		for _, n := range byName[base] {
			if n.Kind != graph.KindModule {
				matches = append(matches, n)
			}
		}
	}
	if len(matches) == 1 {
		return matches[0].QName
	}
	return ""
}

// findMethodLinearized walks the Scala linearization of ownerQName and returns
// the first matching method (disambiguating overloads by argCount when >= 0).
// If skipSelf is true (for super.m()), index 0 (ownerQName itself) is skipped.
func (idx *scalaIndex) findMethodLinearized(ownerQName, methodName string, argCount int, skipSelf bool) (graph.Node, bool) {
	if ownerQName == "" || methodName == "" {
		return graph.Node{}, false
	}
	lin := idx.linearizeType(ownerQName)
	start := 0
	if skipSelf {
		start = 1
	}
	for i := start; i < len(lin); i++ {
		if methods := idx.methodsByOwner[lin[i]][methodName]; len(methods) > 0 {
			return pickBestScalaOverload(methods, argCount), true
		}
	}
	return graph.Node{}, false
}

// resolveCompanionApply implements Scala companion apply() desugaring for typeOrObjQName:
//  1. Explicit apply() on the companion object Foo$ (or linearized traits of Foo$)
//  2. Explicit apply() on a standalone singleton object Foo (or linearized traits of Foo)
//  3. Case class synthetic apply() -> class node Foo
//  4. Auxiliary constructor "this" matching arity, else primary class node Foo
func (idx *scalaIndex) resolveCompanionApply(typeOrObjQName string, argCount int) (graph.Node, string, bool) {
	if typeOrObjQName == "" {
		return graph.Node{}, "", false
	}
	node, exists := idx.typeByQName[typeOrObjQName]
	if !exists {
		return graph.Node{}, "", false
	}

	// If called with companion/singleton object directly.
	if node.Kind == graph.KindModule {
		if fn, ok := idx.findMethodLinearized(node.QName, "apply", argCount, false); ok {
			return fn, "scala_companion_apply_desugar", true
		}
		// Companion object without explicit apply: fall back to companion class if case class.
		if strings.HasSuffix(node.QName, "$") {
			classQName := strings.TrimSuffix(node.QName, "$")
			if clsNode, okCls := idx.typeByQName[classQName]; okCls && slices.Contains(clsNode.Decorators, "case") {
				return clsNode, "scala_case_class_apply", true
			}
		}
		return graph.Node{}, "", false
	}

	// Class / trait / enum: check companion object Foo$ first!
	if comp, hasComp := idx.companions[node.QName]; hasComp {
		if fn, ok := idx.findMethodLinearized(comp.QName, "apply", argCount, false); ok {
			return fn, "scala_companion_apply_desugar", true
		}
	}

	// No explicit companion apply(): case class synthesizes apply() constructing the class.
	if slices.Contains(node.Decorators, "case") {
		return node, "scala_case_class_apply", true
	}

	// Scala 3 universal apply / constructor fallback for classes.
	if node.Kind == graph.KindClass {
		if ctor, ok := idx.findConstructorTarget(node.QName, argCount); ok {
			return ctor, "scala_constructor", true
		}
	}

	return graph.Node{}, "", false
}

func (idx *scalaIndex) findConstructorTarget(classQName string, argCount int) (graph.Node, bool) {
	if ctors := idx.methodsByOwner[classQName]["this"]; len(ctors) > 0 && argCount >= 0 {
		for _, c := range ctors {
			if len(c.Params) == argCount {
				return c, true
			}
		}
	}
	if clsNode, ok := idx.typeByQName[classQName]; ok {
		return clsNode, true
	}
	return graph.Node{}, false
}

func pickBestScalaOverload(candidates []graph.Node, argCount int) graph.Node {
	if len(candidates) == 1 || argCount < 0 {
		return candidates[0]
	}
	for _, c := range candidates {
		if len(c.Params) == argCount {
			return c
		}
	}
	return candidates[0]
}

// ---------------------------------------------------------------------------
// Per-file Scala import bindings
// ---------------------------------------------------------------------------

type scalaBindings struct {
	explicitTypes   map[string]graph.Node // local name -> class/trait/enum/object node
	explicitObjects map[string]graph.Node // local name -> object/companion node
	explicitMembers map[string]graph.Node // local name -> imported method/func node
	wildcardPkgs    []string              // packages imported with _ / *
	wildcardOwners  []string              // object/companion QNames imported with _ / *
	externalNames   map[string]bool       // imported names that resolved as external
	externalPkgs    []string              // external wildcard package prefixes
}

func buildScalaBindings(file *parser.ParsedFile, imports []resolver.ResolvedImport, idx *scalaIndex) *scalaBindings {
	b := &scalaBindings{
		explicitTypes:   make(map[string]graph.Node),
		explicitObjects: make(map[string]graph.Node),
		explicitMembers: make(map[string]graph.Node),
		externalNames:   make(map[string]bool),
	}
	if file == nil {
		return b
	}

	for _, imp := range imports {
		if imp.IsExternal {
			if imp.IsWildcard {
				b.externalPkgs = append(b.externalPkgs, imp.ImportPath)
			}
			for _, name := range imp.ImportedNames {
				b.externalNames[name] = true
			}
			if imp.Alias != "" {
				b.externalNames[imp.Alias] = true
			} else if !imp.IsWildcard && len(imp.ImportedNames) == 0 {
				if dot := strings.LastIndexByte(imp.ImportPath, '.'); dot >= 0 {
					b.externalNames[imp.ImportPath[dot+1:]] = true
				} else if imp.ImportPath != "" {
					b.externalNames[imp.ImportPath] = true
				}
			}
			continue
		}

		// Grouped imports: "import com.acme.{User, Order}" or "import com.acme.Obj.{foo, bar}"
		if len(imp.ImportedNames) > 0 {
			if idx.hasPackage(imp.ImportPath) {
				for _, name := range imp.ImportedNames {
					if n, ok := idx.findTypeOrObjectInPkg(imp.ImportPath, name); ok {
						b.explicitTypes[name] = n
					}
					if obj, ok := idx.findObjectInPkg(imp.ImportPath, name); ok {
						b.explicitObjects[name] = obj
					}
					if fn, ok := idx.findPackageFunc(imp.ImportPath, name, -1); ok {
						b.explicitMembers[name] = fn
					}
				}
			} else if _, typeNode, ok := idx.resolveImportPathToType(imp.ImportPath); ok {
				ownerQName := typeNode.QName
				if comp, hasComp := idx.companions[typeNode.QName]; hasComp {
					ownerQName = comp.QName
				}
				for _, name := range imp.ImportedNames {
					if fn, okM := idx.findMethodLinearized(ownerQName, name, -1, false); okM {
						b.explicitMembers[name] = fn
					}
				}
			}
		}

		// Wildcard imports: "import com.acme._" or "import com.acme.Obj._"
		if imp.IsWildcard {
			if idx.hasPackage(imp.ImportPath) {
				b.wildcardPkgs = append(b.wildcardPkgs, imp.ImportPath)
			}
			if _, typeNode, ok := idx.resolveImportPathToType(imp.ImportPath); ok {
				ownerQName := typeNode.QName
				if comp, hasComp := idx.companions[typeNode.QName]; hasComp {
					ownerQName = comp.QName
				}
				b.wildcardOwners = append(b.wildcardOwners, ownerQName)
			}
			continue
		}

		// Single or renamed import: "import com.acme.User" or "import com.acme.{User => U}"
		if len(imp.ImportedNames) == 0 {
			localName := imp.Alias
			if localName == "" {
				if dot := strings.LastIndexByte(imp.ImportPath, '.'); dot >= 0 {
					localName = imp.ImportPath[dot+1:]
				} else {
					localName = imp.ImportPath
				}
			}
			if pkg, typeNode, ok := idx.resolveImportPathToType(imp.ImportPath); ok {
				b.explicitTypes[localName] = typeNode
				if obj, okObj := idx.findObjectInPkg(pkg, typeNode.Name); okObj {
					b.explicitObjects[localName] = obj
				}
				continue
			}
			if _, memberNode, ok := idx.resolveImportPathToMember(imp.ImportPath); ok {
				b.explicitMembers[localName] = memberNode
			}
		}
	}

	return b
}

func (b *scalaBindings) resolveImportedMember(idx *scalaIndex, name string, argCount int) (graph.Node, bool) {
	if b == nil {
		return graph.Node{}, false
	}
	if n, ok := b.explicitMembers[name]; ok {
		owner := parentQName(n.QName)
		if methods := idx.methodsByOwner[owner][n.Name]; len(methods) > 1 && argCount >= 0 {
			return pickBestScalaOverload(methods, argCount), true
		}
		return n, true
	}
	return graph.Node{}, false
}

func (b *scalaBindings) resolveWildcardMember(idx *scalaIndex, name string, argCount int) (graph.Node, []graph.UID, graph.CallStatus) {
	if b == nil {
		return graph.Node{}, nil, graph.CallStatusUnresolved
	}
	var matches []graph.Node
	seen := make(map[graph.UID]struct{})
	addMatch := func(n graph.Node) {
		if n.UID.IsZero() {
			return
		}
		if _, dup := seen[n.UID]; !dup {
			seen[n.UID] = struct{}{}
			matches = append(matches, n)
		}
	}

	for _, ownerQName := range b.wildcardOwners {
		if fn, ok := idx.findMethodLinearized(ownerQName, name, argCount, false); ok {
			addMatch(fn)
		}
	}
	for _, pkg := range b.wildcardPkgs {
		if fn, ok := idx.findPackageFunc(pkg, name, argCount); ok {
			addMatch(fn)
		}
	}

	if len(matches) == 1 {
		return matches[0], nil, graph.CallStatusUnknown
	}
	if len(matches) > 1 {
		uids := make([]graph.UID, 0, len(matches))
		for _, m := range matches {
			uids = append(uids, m.UID)
		}
		slices.SortFunc(uids, func(a, b graph.UID) int { return a.Compare(b) })
		return graph.Node{}, uids, graph.CallStatusAmbiguous
	}
	return graph.Node{}, nil, graph.CallStatusUnresolved
}

// ---------------------------------------------------------------------------
// Type, object, and receiver resolution helpers
// ---------------------------------------------------------------------------

func resolveScalaTypeNode(
	idx *scalaIndex,
	bindings *scalaBindings,
	pkgScope string,
	name string,
	localTypes map[string]parser.ParsedClass,
) (graph.Node, string, bool) {
	clean := cleanScalaTypeExpr(name)
	if clean == "" {
		return graph.Node{}, "", false
	}

	// Dotted qualified type: "com.acme.User" or "Outer.Inner"
	if strings.Contains(clean, ".") {
		if pkg, n, ok := idx.resolveImportPathToType(clean); ok {
			return unwrapScalaTypeAlias(idx, bindings, pkg, n, localTypes)
		}
		// Check if prefix is an imported alias (e.g., "import com.acme.{Models => M}; M.User").
		if dot := strings.IndexByte(clean, '.'); dot > 0 && bindings != nil {
			head := clean[:dot]
			tail := clean[dot+1:]
			if baseNode, ok := bindings.explicitTypes[head]; ok {
				cand := baseNode.QName + "::" + strings.ReplaceAll(tail, ".", "::")
				if n, okN := idx.typeByQName[cand]; okN {
					return unwrapScalaTypeAlias(idx, bindings, idx.pkgByTypeQName[n.QName], n, localTypes)
				}
			}
		}
		return graph.Node{}, "", false
	}

	// 1. Same-file type declaration.
	if localCls, ok := localTypes[clean]; ok {
		if n, okN := idx.typeByQName[localCls.QName]; okN {
			return unwrapScalaTypeAlias(idx, bindings, pkgScope, n, localTypes)
		}
	}

	// 2. Explicit or aliased import.
	if bindings != nil {
		if n, ok := bindings.explicitTypes[clean]; ok {
			return unwrapScalaTypeAlias(idx, bindings, idx.pkgByTypeQName[n.QName], n, localTypes)
		}
	}

	// 3. Same-package type.
	if pkgScope != "" {
		if n, ok := idx.findTypeOrObjectInPkg(pkgScope, clean); ok {
			return unwrapScalaTypeAlias(idx, bindings, pkgScope, n, localTypes)
		}
	}

	// 4. Wildcard-imported packages.
	if bindings != nil {
		for _, wpkg := range bindings.wildcardPkgs {
			if n, ok := idx.findTypeOrObjectInPkg(wpkg, clean); ok {
				return unwrapScalaTypeAlias(idx, bindings, wpkg, n, localTypes)
			}
		}
	}

	return graph.Node{}, "", false
}

func unwrapScalaTypeAlias(
	idx *scalaIndex,
	bindings *scalaBindings,
	pkg string,
	n graph.Node,
	localTypes map[string]parser.ParsedClass,
) (graph.Node, string, bool) {
	if n.Kind != graph.KindTypeAlias {
		return n, pkg, true
	}
	if underlying, ok := idx.typeAliases[n.QName]; ok && underlying != "" {
		if target, targetPkg, okT := resolveScalaTypeNode(idx, bindings, pkg, underlying, localTypes); okT {
			return target, targetPkg, true
		}
	}
	return n, pkg, true
}

func resolveScalaObjectNode(
	idx *scalaIndex,
	bindings *scalaBindings,
	pkgScope string,
	name string,
	localTypes map[string]parser.ParsedClass,
) (graph.Node, string, bool) {
	clean := strings.TrimSpace(name)
	if clean == "" {
		return graph.Node{}, "", false
	}

	// Qualified object: "com.acme.User" or "com.acme.utils"
	if strings.Contains(clean, ".") {
		if po, ok := idx.packageObjects[clean]; ok {
			return po, clean, true
		}
		if pkg, n, ok := idx.resolveImportPathToType(clean); ok {
			if comp, hasComp := idx.companions[n.QName]; hasComp {
				return comp, pkg, true
			}
			if n.Kind == graph.KindModule {
				return n, pkg, true
			}
		}
		return graph.Node{}, "", false
	}

	// 1. Same-file companion or standalone object.
	if localCls, ok := localTypes[clean]; ok {
		if comp, hasComp := idx.companions[localCls.QName]; hasComp {
			return comp, pkgScope, true
		}
		if n, okN := idx.typeByQName[localCls.QName]; okN && n.Kind == graph.KindModule {
			return n, pkgScope, true
		}
	}
	// Check if there is a same-package companion/object matching clean.
	if obj, ok := idx.findObjectInPkg(pkgScope, clean); ok {
		return obj, pkgScope, true
	}

	// 2. Explicit/aliased import.
	if bindings != nil {
		if obj, ok := bindings.explicitObjects[clean]; ok {
			return obj, idx.pkgByTypeQName[obj.QName], true
		}
		if n, ok := bindings.explicitTypes[clean]; ok {
			if comp, hasComp := idx.companions[n.QName]; hasComp {
				return comp, idx.pkgByTypeQName[comp.QName], true
			}
			if n.Kind == graph.KindModule {
				return n, idx.pkgByTypeQName[n.QName], true
			}
		}
	}

	// 3. Wildcard-imported packages.
	if bindings != nil {
		for _, wpkg := range bindings.wildcardPkgs {
			if obj, ok := idx.findObjectInPkg(wpkg, clean); ok {
				return obj, wpkg, true
			}
		}
	}

	return graph.Node{}, "", false
}

func resolveScalaReceiverTypeQName(
	idx *scalaIndex,
	bindings *scalaBindings,
	file *parser.ParsedFile,
	pkgScope string,
	callerQName string,
	enclosing parser.ParsedClass,
	recv string,
	localTypes map[string]parser.ParsedClass,
	types map[string]resolver.TypeInfo,
) (string, bool) {
	// Direct scoped lookup on inferred types map.
	lookupFlat := func(name string) (resolver.TypeInfo, bool) {
		for _, sc := range []string{callerQName, enclosing.QName, pkgScope, ""} {
			if info, ok := resolver.LookupFlat(types, sc, name); ok {
				return info, true
			}
		}
		return resolver.TypeInfo{}, false
	}
	if info, ok := lookupFlat(recv); ok {
		if info.QName != "" {
			if _, exists := idx.typeByQName[info.QName]; exists {
				return info.QName, true
			}
		}
		if info.Name != "" {
			if tn, _, okT := resolveScalaTypeNode(idx, bindings, pkgScope, info.Name, localTypes); okT {
				return tn.QName, true
			}
		}
	}

	// Handle "this.field" or implicit field on enclosing class / linearized supertypes.
	fieldName := strings.TrimPrefix(recv, "this.")
	if enclosing.QName != "" && !strings.Contains(fieldName, ".") {
		for _, ownerQName := range idx.linearizeType(enclosing.QName) {
			if fld, ok := idx.fieldsByOwner[ownerQName][fieldName]; ok && fld.Type != "" {
				if tn, _, okT := resolveScalaTypeNode(idx, bindings, pkgScope, fld.Type, localTypes); okT {
					return tn.QName, true
				}
			}
		}
	}

	// Handle dotted field/method chains like "a.b" where "a" has an inferred type.
	if dot := strings.IndexByte(recv, '.'); dot > 0 {
		head := recv[:dot]
		rest := recv[dot+1:]
		headQName, okHead := resolveScalaReceiverTypeQName(idx, bindings, file, pkgScope, callerQName, enclosing, head, localTypes, types)
		if !okHead {
			if objNode, _, okObj := resolveScalaObjectNode(idx, bindings, pkgScope, head, localTypes); okObj {
				headQName = objNode.QName
				okHead = true
			}
		}
		if okHead {
			curQName := headQName
			for _, seg := range strings.Split(rest, ".") {
				nextQName := ""
				// Check field on linearized chain.
				for _, owner := range idx.linearizeType(curQName) {
					if fld, okF := idx.fieldsByOwner[owner][seg]; okF && fld.Type != "" {
						if tn, _, okT := resolveScalaTypeNode(idx, bindings, pkgScope, fld.Type, localTypes); okT {
							nextQName = tn.QName
							break
						}
					}
				}
				// Check zero-arg method return type on linearized chain.
				if nextQName == "" {
					if fn, okM := idx.findMethodLinearized(curQName, seg, 0, false); okM && fn.ReturnType != "" {
						if tn, _, okT := resolveScalaTypeNode(idx, bindings, pkgScope, fn.ReturnType, localTypes); okT {
							nextQName = tn.QName
						}
					}
				}
				if nextQName == "" {
					return "", false
				}
				curQName = nextQName
			}
			return curQName, true
		}
	}

	return "", false
}

func inferScalaCompanionApplyReturn(
	idx *scalaIndex,
	bindings *scalaBindings,
	pkgScope string,
	typeNode graph.Node,
	localTypes map[string]parser.ParsedClass,
) (graph.Node, string, bool) {
	ownerQName := typeNode.QName
	if comp, hasComp := idx.companions[typeNode.QName]; hasComp {
		ownerQName = comp.QName
	} else if typeNode.Kind != graph.KindModule {
		return graph.Node{}, "", false
	}
	fn, ok := idx.findMethodLinearized(ownerQName, "apply", -1, false)
	if !ok || fn.ReturnType == "" {
		return graph.Node{}, "", false
	}
	return resolveScalaTypeNode(idx, bindings, pkgScope, fn.ReturnType, localTypes)
}

func lookupScalaFieldInEnclosing(
	tm *resolver.TypeMap,
	idx *scalaIndex,
	file *parser.ParsedFile,
	scopeQName string,
	fieldName string,
) (resolver.TypeInfo, bool) {
	for _, cls := range file.Classes {
		if scopeQName == cls.QName || strings.HasPrefix(scopeQName, cls.QName+"::") {
			if info, ok := tm.Lookup(cls.QName, fieldName); ok {
				return info, true
			}
			if info, ok := tm.LookupField(cls.QName, fieldName); ok {
				return info, true
			}
		}
	}
	return resolver.TypeInfo{}, false
}

func findScalaCallableInScope(
	idx *scalaIndex,
	bindings *scalaBindings,
	file *parser.ParsedFile,
	pkgScope string,
	scopeQName string,
	callee string,
	argCount int,
) (graph.Node, bool) {
	// Check enclosing class/object methods via linearization.
	for _, cls := range file.Classes {
		if scopeQName == cls.QName || strings.HasPrefix(scopeQName, cls.QName+"::") {
			if fn, ok := idx.findMethodLinearized(cls.QName, callee, argCount, false); ok {
				return fn, true
			}
		}
	}
	if fn, ok := bindings.resolveImportedMember(idx, callee, argCount); ok {
		return fn, true
	}
	if pkgScope != "" {
		if fn, ok := idx.findPackageFunc(pkgScope, callee, argCount); ok {
			return fn, true
		}
	}
	if fn, _, status := bindings.resolveWildcardMember(idx, callee, argCount); status == graph.CallStatusUnknown && !fn.UID.IsZero() {
		return fn, true
	}
	return graph.Node{}, false
}

// ---------------------------------------------------------------------------
// Tier & external classification helpers
// ---------------------------------------------------------------------------

func scalaTierForNode(
	file *parser.ParsedFile,
	pkgScope string,
	targetPkg string,
	target graph.Node,
	bindings *scalaBindings,
	usedName string,
) graph.ResolutionTier {
	if file != nil && target.File == file.Path {
		return resolver.TierLocal
	}
	if bindings != nil {
		if _, ok := bindings.explicitTypes[usedName]; ok {
			return resolver.TierQualifiedImport
		}
		if _, ok := bindings.explicitObjects[usedName]; ok {
			return resolver.TierQualifiedImport
		}
	}
	if strings.Contains(usedName, ".") {
		return resolver.TierQualifiedImport
	}
	if pkgScope != "" && targetPkg == pkgScope {
		return resolver.TierSamePackage
	}
	return resolver.TierModuleUnique
}

func scalaPackageScope(file *parser.ParsedFile) string {
	if file == nil {
		return ""
	}
	return strings.TrimSpace(file.Package)
}

func scalaPackageFromQName(qname string) string {
	if idx := strings.Index(qname, "::"); idx > 0 {
		return qname[:idx]
	}
	return ""
}

func parentQName(qname string) string {
	if idx := strings.LastIndex(qname, "::"); idx > 0 {
		return qname[:idx]
	}
	return ""
}

// cleanScalaTypeExpr strips generic parameters, by-name ("=> T"), varargs ("T*"),
// and whitespace from a Scala type expression.
func cleanScalaTypeExpr(expr string) string {
	s := strings.TrimSpace(expr)
	s = strings.TrimPrefix(s, "=>")
	s = strings.TrimSpace(s)
	s = strings.TrimSuffix(s, "*")
	s = strings.TrimSpace(s)
	return resolver.StripTypeDecorations(s)
}

func isScalaInternalDecorator(dec string) bool {
	switch dec {
	case "case", "sealed", "abstract", "object", "companion", "package_object":
		return true
	default:
		return false
	}
}

var scalaExternalPrefixes = []string{
	"scala.",
	"java.",
	"javax.",
	"org.apache.spark.",
	"akka.",
	"org.apache.pekko.",
	"zio.",
	"cats.",
	"play.",
	"fs2.",
	"org.http4s.",
	"slick.",
	"io.circe.",
	"scalaz.",
}

var scalaBuiltins = map[string]bool{
	"println": true, "print": true, "printf": true, "require": true, "assert": true,
	"assume": true, "implicitly": true, "summon": true, "locally": true, "identity": true,
	"Option": true, "Some": true, "None": true, "Either": true, "Left": true, "Right": true,
	"Try": true, "Success": true, "Failure": true, "Future": true, "Promise": true,
	"List": true, "Seq": true, "IndexedSeq": true, "Vector": true, "Set": true, "Map": true,
	"Array": true, "ArrayBuffer": true, "ListBuffer": true, "Range": true, "LazyList": true,
	"Stream": true, "Iterator": true, "Iterable": true, "StringBuilder": true,
	"String": true, "Int": true, "Long": true, "Double": true, "Float": true, "Boolean": true,
	"Byte": true, "Short": true, "Char": true, "Unit": true, "Any": true, "AnyRef": true,
	"AnyVal": true, "Nothing": true, "BigInt": true, "BigDecimal": true,
	"Predef": true, "Console": true, "System": true, "Math": true, "Runtime": true,
	"Thread": true, "ExecutionContext": true, "SparkSession": true, "SparkConf": true,
	"ZIO": true, "ZLayer": true, "ActorSystem": true, "Behaviors": true, "IO": true,
}

func isScalaExternalType(name string, bindings *scalaBindings) bool {
	if scalaBuiltins[name] {
		return true
	}
	for _, p := range scalaExternalPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	if bindings != nil && bindings.externalNames[name] {
		return true
	}
	return false
}

func isScalaExternalReceiver(recv string, bindings *scalaBindings) bool {
	head := recv
	if dot := strings.IndexByte(recv, '.'); dot > 0 {
		head = recv[:dot]
	}
	if scalaBuiltins[head] {
		return true
	}
	for _, p := range scalaExternalPrefixes {
		if strings.HasPrefix(recv+".", p) || strings.HasPrefix(recv, p) {
			return true
		}
	}
	if bindings != nil && bindings.externalNames[head] {
		return true
	}
	return false
}

func isScalaBuiltinOrExternal(callee string, bindings *scalaBindings) bool {
	if scalaBuiltins[callee] {
		return true
	}
	if bindings != nil && (bindings.externalNames[callee] || len(bindings.externalPkgs) > 0) {
		return true
	}
	return false
}

var (
	_ resolver.LanguageResolver  = (*ScalaResolver)(nil)
	_ resolver.LinkResolver      = (*ScalaResolver)(nil)
	_ resolver.ReferenceResolver = (*ScalaResolver)(nil)
)
