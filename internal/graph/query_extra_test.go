package graph

import "testing"

func TestFindDeadCodeAndGetDependencies(t *testing.T) {
	g := New()

	fA := Node{Kind: KindFile, Name: "a.go", File: "pkg/a.go", StartLine: 1}
	fB := Node{Kind: KindFile, Name: "b.go", File: "pkg/b.go", StartLine: 1}
	fMain := Node{Kind: KindFile, Name: "main.go", File: "cmd/main.go", StartLine: 1}
	extFmt := Node{Kind: KindExternal, Name: "fmt", QName: "ext::fmt"}

	fnMain := Node{Kind: KindFunction, Name: "main", QName: "cmd::main", File: "cmd/main.go", StartLine: 5, EndLine: 10}
	fnLive := Node{Kind: KindFunction, Name: "liveHelper", QName: "pkg::liveHelper", File: "pkg/a.go", StartLine: 5, EndLine: 12}
	fnDead := Node{Kind: KindFunction, Name: "unusedHelper", QName: "pkg::unusedHelper", File: "pkg/a.go", StartLine: 15, EndLine: 20}
	fnDeadExp := Node{Kind: KindFunction, Name: "UnusedPublic", QName: "pkg::UnusedPublic", File: "pkg/a.go", StartLine: 22, EndLine: 26, Exported: true}
	fnTest := Node{Kind: KindFunction, Name: "TestSomething", QName: "pkg::TestSomething", File: "pkg/a.go", StartLine: 30, EndLine: 35}

	ifaceNode := Node{Kind: KindInterface, Name: "Runner", QName: "pkg::Runner", File: "pkg/b.go", StartLine: 3, EndLine: 6, Exported: true}
	ifaceMethod := Node{Kind: KindFunction, Name: "Run", QName: "pkg::Runner::Run", Receiver: "Runner", File: "pkg/b.go", StartLine: 4, EndLine: 5, Exported: true}
	implStruct := Node{Kind: KindStruct, Name: "jobImpl", QName: "pkg::jobImpl", File: "pkg/b.go", StartLine: 8, EndLine: 12}
	implMethod := Node{Kind: KindFunction, Name: "Run", QName: "pkg::jobImpl::Run", Receiver: "jobImpl", File: "pkg/b.go", StartLine: 10, EndLine: 12}

	for _, n := range []Node{fA, fB, fMain, extFmt, fnMain, fnLive, fnDead, fnDeadExp, fnTest, ifaceNode, ifaceMethod, implStruct, implMethod} {
		if _, err := g.AddNode(n); err != nil {
			t.Fatalf("AddNode(%s) failed: %v", n.Name, err)
		}
	}

	uFA := ComputeNodeUID(fA)
	uFB := ComputeNodeUID(fB)
	uFMain := ComputeNodeUID(fMain)
	uExt := ComputeNodeUID(extFmt)
	uMain := ComputeNodeUID(fnMain)
	uLive := ComputeNodeUID(fnLive)
	uIface := ComputeNodeUID(ifaceNode)
	uIfaceMeth := ComputeNodeUID(ifaceMethod)
	uImpl := ComputeNodeUID(implStruct)
	uImplMeth := ComputeNodeUID(implMethod)

	for _, e := range []Edge{
		{Source: uFMain, Target: uFA, Kind: EdgeImports, Tier: TierStructural, Label: "pkg"},
		{Source: uFA, Target: uFB, Kind: EdgeImports, Tier: TierStructural, Label: "pkg/b"},
		{Source: uFB, Target: uFA, Kind: EdgeImports, Tier: TierStructural, Label: "pkg/a"},
		{Source: uFA, Target: uExt, Kind: EdgeImports, Tier: TierStructural, Label: "fmt"},
		{Source: uMain, Target: uLive, Kind: EdgeCalls, Tier: TierQualifiedImport, Sites: []CallSiteRef{{Line: 7}}},
		{Source: uIface, Target: uIfaceMeth, Kind: EdgeContains, Tier: TierStructural},
		{Source: uImpl, Target: uImplMeth, Kind: EdgeContains, Tier: TierStructural},
		{Source: uImpl, Target: uIface, Kind: EdgeImplements, Tier: TierStructural},
	} {
		if err := g.AddEdge(e); err != nil {
			t.Fatalf("AddEdge failed: %v", err)
		}
	}

	// FindDeadCode (exclude exported + entrypoints) should report only unusedHelper.
	dc := g.FindDeadCode(DeadCodeQuery{})
	if dc.Total != 1 || len(dc.Nodes) != 1 || dc.Nodes[0].Name != "unusedHelper" {
		t.Fatalf("expected only unusedHelper, got %+v", dc)
	}

	// IncludeExported should also catch UnusedPublic (and jobImpl only if unused; jobImpl::Run implements Runner::Run).
	dcExp := g.FindDeadCode(DeadCodeQuery{IncludeExported: true})
	foundExp := false
	for _, n := range dcExp.Nodes {
		if n.Name == "UnusedPublic" {
			foundExp = true
		}
		if n.Name == "Run" && n.Receiver == "jobImpl" {
			t.Fatalf("interface implementation method jobImpl::Run should not be flagged dead")
		}
	}
	if !foundExp {
		t.Fatalf("expected UnusedPublic when IncludeExported=true, got %+v", dcExp.Nodes)
	}

	// GetDependencies for pkg/a.go with cycle detection + external filtering
	deps := g.GetDependencies(DependenciesQuery{
		Target:          "pkg/a.go",
		Direction:       "both",
		IncludeExternal: false,
		DetectCycles:    true,
	})
	if len(deps.Imports) != 1 || deps.Imports[0].TargetFile != "pkg/b.go" {
		t.Fatalf("unexpected internal imports for pkg/a.go: %+v", deps.Imports)
	}
	if len(deps.Importers) != 2 {
		t.Fatalf("expected 2 importers for pkg/a.go (cmd/main.go, pkg/b.go), got %+v", deps.Importers)
	}
	if len(deps.Cycles) != 1 || len(deps.Cycles[0].Files) != 3 {
		t.Fatalf("expected 1 cycle [pkg/a.go pkg/b.go pkg/a.go], got %+v", deps.Cycles)
	}
}

func TestFindImplementationsDirectTransitiveCertaintyAndMethods(t *testing.T) {
	var empty Graph
	if res := empty.FindImplementations(ZeroUID, ImplementationOptions{}); res.Found {
		t.Fatal("empty graph FindImplementations should report Found=false")
	}

	g := New()
	addN := func(n Node) UID {
		t.Helper()
		n.UID = ComputeNodeUID(n)
		if _, err := g.AddNode(n); err != nil {
			t.Fatalf("AddNode(%q) failed: %v", n.QName, err)
		}
		return n.UID
	}
	addE := func(e Edge) {
		t.Helper()
		if err := g.AddEdge(e); err != nil {
			t.Fatalf("AddEdge(%s->%s) failed: %v", e.Source, e.Target, err)
		}
	}

	uStore := addN(Node{Kind: KindInterface, Name: "Store", QName: "pkg::Store", File: "pkg/store.go", StartLine: 3, Language: "go"})
	uStoreSave := addN(Node{Kind: KindFunction, Name: "Save", QName: "pkg::Store::Save", Receiver: "Store", File: "pkg/store.go", StartLine: 4, Language: "go"})
	uBase := addN(Node{Kind: KindStruct, Name: "BaseStore", QName: "pkg::BaseStore", File: "pkg/base.go", StartLine: 5, Language: "go"})
	uBaseSave := addN(Node{Kind: KindFunction, Name: "Save", QName: "pkg::BaseStore::Save", Receiver: "BaseStore", File: "pkg/base.go", StartLine: 8, Language: "go"})
	uFile := addN(Node{Kind: KindStruct, Name: "FileStore", QName: "pkg::FileStore", File: "pkg/file.go", StartLine: 5, Language: "go"})
	uFileSave := addN(Node{Kind: KindFunction, Name: "Save", QName: "pkg::FileStore::Save", Receiver: "FileStore", File: "pkg/file.go", StartLine: 9, Language: "go"})
	uCached := addN(Node{Kind: KindStruct, Name: "CachedStore", QName: "pkg::CachedStore", File: "pkg/cached.go", StartLine: 5, Language: "go"})
	uLikely := addN(Node{Kind: KindStruct, Name: "LikelyStore", QName: "pkg::LikelyStore", File: "pkg/likely.go", StartLine: 5, Language: "go"})
	uLikelyChild := addN(Node{Kind: KindStruct, Name: "LikelyChild", QName: "pkg::LikelyChild", File: "pkg/likely.go", StartLine: 15, Language: "go"})
	uUnrelated := addN(Node{Kind: KindStruct, Name: "Unrelated", QName: "pkg::Unrelated", File: "pkg/other.go", StartLine: 5, Language: "go"})
	_ = uUnrelated

	addE(Edge{Source: uStore, Target: uStoreSave, Kind: EdgeContains, Tier: TierStructural})
	addE(Edge{Source: uBase, Target: uBaseSave, Kind: EdgeContains, Tier: TierStructural})
	addE(Edge{Source: uFile, Target: uFileSave, Kind: EdgeContains, Tier: TierStructural})

	addE(Edge{Source: uBase, Target: uStore, Kind: EdgeImplements, Tier: TierStructural, Label: "structural interface satisfaction"})
	addE(Edge{Source: uFile, Target: uBase, Kind: EdgeInherits, Tier: TierQualifiedImport, Label: "embedded: BaseStore"})
	addE(Edge{Source: uCached, Target: uFile, Kind: EdgeInherits, Tier: TierSamePackage, Label: "embedded: FileStore"})
	addE(Edge{Source: uLikely, Target: uStore, Kind: EdgeImplements, Tier: TierSamePackage, Label: "same package"})
	addE(Edge{Source: uLikelyChild, Target: uLikely, Kind: EdgeInherits, Tier: TierStructural, Label: "extends"})
	// Diamond: CachedStore also has a direct depth-1 edge, while FileStore->BaseStore is depth 2.
	// Here the direct shortcut is weakest (TierSamePackage), whereas Local Mid -> Structural Base -> Store is stronger (TierLocal).
	uStrongMid := addN(Node{Kind: KindStruct, Name: "StrongMid", QName: "pkg::StrongMid", File: "pkg/mid.go", StartLine: 5, Language: "go"})
	addE(Edge{Source: uStrongMid, Target: uBase, Kind: EdgeInherits, Tier: TierLocal, Label: "local embed"})
	addE(Edge{Source: uCached, Target: uStrongMid, Kind: EdgeInherits, Tier: TierStructural, Label: "direct child"})

	// 1. Direct-only (default options)
	direct := g.FindImplementations(uStore, ImplementationOptions{})
	if !direct.Found || direct.Transitive || direct.MaxDepth != 1 || len(direct.Implementations) != 2 {
		t.Fatalf("unexpected direct FindImplementations: %+v", direct)
	}
	if direct.CertainCount != 2 || direct.LikelyCount != 0 {
		t.Fatalf("expected direct 2 certain / 0 likely, got certain=%d likely=%d", direct.CertainCount, direct.LikelyCount)
	}

	// 2. Transitive max_depth=3: BaseStore (depth 1, TierStructural 1.00), LikelyStore (depth 1, TierSamePackage 0.85),
	//    StrongMid (depth 2, TierLocal 0.98), FileStore (depth 2, TierQualifiedImport 0.95),
	//    LikelyChild (depth 2, inherits weakest hop TierSamePackage 0.85 from LikelyStore),
	//    CachedStore (depth 3 via StrongMid, effective tier TierLocal 0.98 instead of FileStore's TierSamePackage).
	trans := g.FindImplementations(uStore, ImplementationOptions{Transitive: true, MaxDepth: 3})
	if !trans.Transitive || len(trans.Implementations) != 6 {
		t.Fatalf("expected 6 transitive implementers, got %d: %+v", len(trans.Implementations), trans.Implementations)
	}
	byUID := make(map[UID]ImplementationEntry, len(trans.Implementations))
	for _, e := range trans.Implementations {
		byUID[e.Node.UID] = e
	}
	if !byUID[uBase].Direct || byUID[uBase].Relation != EdgeImplements || byUID[uBase].Confidence != TierStructural.Confidence() {
		t.Fatalf("BaseStore entry unexpected: %+v", byUID[uBase])
	}
	if byUID[uFile].Direct || byUID[uFile].Depth != 2 || byUID[uFile].EffectiveTier != TierQualifiedImport || byUID[uFile].Confidence != TierQualifiedImport.Confidence() {
		t.Fatalf("FileStore entry unexpected: %+v", byUID[uFile])
	}
	if byUID[uLikelyChild].Depth != 2 || byUID[uLikelyChild].EffectiveTier != TierSamePackage || byUID[uLikelyChild].Confidence != TierSamePackage.Confidence() {
		t.Fatalf("LikelyChild must propagate weakest TierSamePackage link: %+v", byUID[uLikelyChild])
	}
	if byUID[uCached].Depth != 3 || byUID[uCached].EffectiveTier != TierLocal || !byUID[uCached].Certain {
		t.Fatalf("CachedStore should take stronger depth-3 TierLocal path via StrongMid: %+v", byUID[uCached])
	}

	// 3. CertainOnly retains all valid certain implementers cleanly
	certain := g.FindImplementations(uStore, ImplementationOptions{Transitive: true, CertainOnly: true})
	if certain.LikelyCount != 0 || certain.CertainCount != 6 || len(certain.Implementations) != 6 {
		t.Fatalf("CertainOnly unexpected: %+v", certain)
	}

	// 4. Cycle safety (does not infinite-loop on mutual inheritance cycle)
	uCycA := addN(Node{Kind: KindClass, Name: "CycleA", QName: "pkg::CycleA", File: "pkg/cyc.go", StartLine: 1, Language: "go"})
	uCycB := addN(Node{Kind: KindClass, Name: "CycleB", QName: "pkg::CycleB", File: "pkg/cyc.go", StartLine: 5, Language: "go"})
	addE(Edge{Source: uCycB, Target: uCycA, Kind: EdgeInherits, Tier: TierLocal})
	addE(Edge{Source: uCycA, Target: uCycB, Kind: EdgeInherits, Tier: TierLocal})
	cycRes := g.FindImplementations(uCycA, ImplementationOptions{Transitive: true})
	if !cycRes.Found || len(cycRes.Implementations) != 1 || cycRes.Implementations[0].Node.UID != uCycB {
		t.Fatalf("cycle traversal unexpected: %+v", cycRes)
	}

	// 5. Method-level FindImplementations + ReadView parity
	methImpls := g.FindImplementations(uStoreSave, ImplementationOptions{Transitive: true, MaxDepth: 2})
	if !methImpls.Found || !methImpls.IsMethod || methImpls.OwnerType == nil || methImpls.OwnerType.UID != uStore {
		t.Fatalf("expected method owner Store: %+v", methImpls)
	}
	if len(methImpls.Implementations) != 2 || methImpls.Implementations[0].Node.UID != uBaseSave || methImpls.Implementations[1].Node.UID != uFileSave {
		t.Fatalf("unexpected method implementations: %+v", methImpls.Implementations)
	}
	g.View(func(v *ReadView) {
		vRes := v.FindImplementations(uStore, ImplementationOptions{Transitive: true, MaxDepth: 3})
		if len(vRes.Implementations) != len(trans.Implementations) {
			t.Fatalf("ReadView FindImplementations mismatch: %d vs %d", len(vRes.Implementations), len(trans.Implementations))
		}
	})
}
