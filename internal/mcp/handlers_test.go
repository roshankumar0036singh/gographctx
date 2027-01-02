package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/mcp"
)

func buildMockHandlerGraph(t *testing.T) *graph.Graph {
	t.Helper()
	g := graph.New()

	fileCore := graph.Node{Kind: graph.KindFile, Name: "pkg/core.go", QName: "pkg/core.go", File: "pkg/core.go", Language: "go"}
	fileSvc := graph.Node{Kind: graph.KindFile, Name: "pkg/service.go", QName: "pkg/service.go", File: "pkg/service.go", Language: "go"}
	fileAPI := graph.Node{Kind: graph.KindFile, Name: "api/handler.py", QName: "api/handler.py", File: "api/handler.py", Language: "python"}
	modCore := graph.Node{Kind: graph.KindModule, Name: "pkg", QName: "mod:pkg/core.go", File: "pkg/core.go", Language: "go"}

	clsSvc := graph.Node{Kind: graph.KindStruct, Name: "OrderService", QName: "pkg::OrderService", File: "pkg/service.go", StartLine: 5, EndLine: 25, Language: "go", Exported: true}
	fnSave := graph.Node{Kind: graph.KindFunction, Name: "Save", QName: "pkg::Save", File: "pkg/core.go", StartLine: 10, EndLine: 20, Language: "go", Exported: true, Complexity: 4}
	fnProcess := graph.Node{Kind: graph.KindFunction, Name: "Process", QName: "pkg::OrderService::Process", File: "pkg/service.go", StartLine: 12, EndLine: 22, Language: "go", Receiver: "OrderService", Exported: true, Complexity: 8}
	fnRoute := graph.Node{Kind: graph.KindFunction, Name: "handle_order", QName: "api.handler::handle_order", File: "api/handler.py", StartLine: 4, EndLine: 14, Language: "python", Exported: true, Complexity: 12}
	fnPriv := graph.Node{Kind: graph.KindFunction, Name: "helper", QName: "pkg::helper", File: "pkg/core.go", StartLine: 25, EndLine: 30, Language: "go", Exported: false, Complexity: 2}

	for _, n := range []graph.Node{fileCore, fileSvc, fileAPI, modCore, clsSvc, fnSave, fnProcess, fnRoute, fnPriv} {
		if _, err := g.AddNode(n); err != nil {
			t.Fatalf("AddNode(%s) failed: %v", n.QName, err)
		}
	}

	uSave := graph.ComputeNodeUID(fnSave)
	uProc := graph.ComputeNodeUID(fnProcess)
	uRoute := graph.ComputeNodeUID(fnRoute)
	uSvcFile := graph.ComputeNodeUID(fileSvc)
	uCoreFile := graph.ComputeNodeUID(fileCore)

	edges := []graph.Edge{
		{Source: uSvcFile, Target: uCoreFile, Kind: graph.EdgeImports, Tier: graph.TierQualifiedImport, Label: "demo/pkg/core"},
		{Source: uProc, Target: uSave, Kind: graph.EdgeCalls, Tier: graph.TierQualifiedImport, Sites: []graph.CallSiteRef{{Line: 16, Column: 8, Tier: graph.TierQualifiedImport}}},
		{Source: uRoute, Target: uProc, Kind: graph.EdgeLikelyCalls, Tier: graph.TierTypeNarrowed, Sites: []graph.CallSiteRef{{Line: 9, Column: 12, Tier: graph.TierTypeNarrowed}}},
	}
	for _, e := range edges {
		if err := g.AddEdge(e); err != nil {
			t.Fatalf("AddEdge(%v) failed: %v", e, err)
		}
	}
	return g
}

func TestAllSevenMCPToolHandlers(t *testing.T) {
	g := buildMockHandlerGraph(t)
	h := mcp.NewHandler(g, mcp.FormatterConfig{
		RepoRoot:       "C:/repo/demo",
		RepoName:       "demo",
		FixedTimestamp: "2026-11-28T00:00:00Z",
	})
	ctx := context.Background()

	execTool := func(name, argsJSON string) mcp.FormattedResponse {
		t.Helper()
		raw, err := h.HandleCall(ctx, name, json.RawMessage(argsJSON))
		if err != nil {
			t.Fatalf("HandleCall(%q, %s) failed: %v", name, argsJSON, err)
		}
		var env mcp.FormattedResponse
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatalf("unmarshal %s output: %v\n%s", name, err, raw)
		}
		return env
	}

	// 1. find_symbol
	rFind := execTool("find_symbol", `{"name":"Save","kind":"Function","language":"go"}`)
	if rFind.Returned != 1 || rFind.Total != 1 {
		t.Fatalf("find_symbol unexpected counts: %+v", rFind)
	}

	// 2. get_callers
	rCallers := execTool("get_callers", `{"symbol":"pkg::Save"}`)
	if rCallers.Returned != 1 || rCallers.ConfidenceSummary.Certain != 1 {
		t.Fatalf("get_callers unexpected: %+v", rCallers)
	}
	// Exclude Tier 7 LIKELY_CALLS on pkg::OrderService::Process
	rCallersStrict := execTool("get_callers", `{"symbol":"pkg::OrderService::Process","include_likely":false}`)
	if rCallersStrict.Returned != 0 {
		t.Fatalf("expected 0 callers when include_likely=false, got %+v", rCallersStrict)
	}

	// 3. get_callees
	rCallees := execTool("get_callees", `{"symbol":"Process","file":"pkg/service.go"}`)
	if rCallees.Returned != 1 || !strings.Contains(rCallees.Summary, "callees of pkg::OrderService::Process") {
		t.Fatalf("get_callees unexpected: %+v", rCallees)
	}

	// 4. get_impact (transitive: Process (depth 1, certain) + handle_order (depth 2, likely))
	rImpact := execTool("get_impact", `{"symbol":"pkg::Save","max_depth":3}`)
	if rImpact.Returned != 2 || rImpact.ConfidenceSummary.Certain != 1 || rImpact.ConfidenceSummary.Likely != 1 {
		t.Fatalf("get_impact unexpected: %+v", rImpact)
	}

	// 5. file_outline (with include_private=false filtering out helper)
	rOutline := execTool("file_outline", `{"file":"pkg/core.go","include_private":false}`)
	if rOutline.Returned != 1 {
		t.Fatalf("file_outline(include_private=false) expected 1 symbol (Save), got %+v", rOutline)
	}

	// 6. search_code (complexity + language filters)
	rSearch := execTool("search_code", `{"min_complexity":10,"languages":["python"]}`)
	if rSearch.Returned != 1 || rSearch.Total != 1 {
		t.Fatalf("search_code unexpected: %+v", rSearch)
	}

	// 7. repo_overview
	rOver := execTool("repo_overview", `{"include_top_complex":true,"limit":5}`)
	dataBytes, _ := json.Marshal(rOver.Data)
	if !strings.Contains(string(dataBytes), `"complexity_distribution"`) || !strings.Contains(string(dataBytes), `"nodes_by_language"`) {
		t.Fatalf("repo_overview missing expected stats: %s", dataBytes)
	}

	// Unknown tool error & invalid arg validation
	if _, err := h.HandleCall(ctx, "does_not_exist", nil); !errors.Is(err, mcp.ErrUnknownTool) {
		t.Fatalf("expected ErrUnknownTool, got %v", err)
	}
	if _, err := h.HandleCall(ctx, "get_callers", json.RawMessage(`{"symbol":""}`)); !errors.Is(err, mcp.ErrInvalidArgs) {
		t.Fatalf("expected ErrInvalidArgs for empty symbol, got %v", err)
	}
}

func TestGetCallersAndImpactSurfaceUnresolvedHints(t *testing.T) {
	g := buildMockHandlerGraph(t)
	var privUID, routeUID graph.UID
	g.View(func(v *graph.ReadView) {
		privUID = v.GetByQName("pkg::helper")[0].UID
		routeUID = v.GetByQName("api.handler::handle_order")[0].UID
	})
	if err := g.AddCallSite(graph.CallSite{
		Caller:     routeUID,
		File:       "api/handler.py",
		Line:       11,
		Column:     8,
		CalleeExpr: "dyn.helper",
		LookupKey:  "api.handler::helper",
		Status:     graph.CallStatusUnresolved,
		Tier:       graph.TierUnresolved,
		Reason:     "dynamic receiver type unknown",
	}); err != nil {
		t.Fatalf("AddCallSite(unresolved) failed: %v", err)
	}
	if err := g.AddCallSite(graph.CallSite{
		Caller:     routeUID,
		File:       "api/handler.py",
		Line:       12,
		Column:     4,
		CalleeExpr: "print",
		LookupKey:  "builtins::print",
		Status:     graph.CallStatusExternal,
		Tier:       graph.TierUnresolved,
		Reason:     "external builtin",
	}); err != nil {
		t.Fatalf("AddCallSite(external) failed: %v", err)
	}

	h := mcp.NewHandler(g, mcp.FormatterConfig{
		RepoRoot:       "C:/repo/demo",
		RepoName:       "demo",
		FixedTimestamp: "2026-11-28T00:00:00Z",
	})
	_ = privUID

	rawCallers, err := h.HandleCall(context.Background(), "get_callers", json.RawMessage(`{"symbol":"pkg::helper"}`))
	if err != nil {
		t.Fatalf("get_callers failed: %v", err)
	}
	if !strings.Contains(string(rawCallers), `"unresolved_hints"`) || !strings.Contains(string(rawCallers), "1 unresolved call site(s) might match") {
		t.Fatalf("expected unresolved_hints in get_callers output, got: %s", rawCallers)
	}

	rawImpact, err := h.HandleCall(context.Background(), "get_impact", json.RawMessage(`{"symbol":"pkg::helper"}`))
	if err != nil {
		t.Fatalf("get_impact failed: %v", err)
	}
	if !strings.Contains(string(rawImpact), `"unresolved_hints"`) || !strings.Contains(string(rawImpact), `"dyn.helper"`) {
		t.Fatalf("expected unresolved_hints in get_impact output, got: %s", rawImpact)
	}
}

func TestHandlerGetHierarchyAndTracePath(t *testing.T) {
	g := graph.New()
	addN := func(n graph.Node) graph.UID {
		t.Helper()
		n.UID = graph.ComputeNodeUID(n)
		if _, err := g.AddNode(n); err != nil {
			t.Fatalf("AddNode(%q): %v", n.QName, err)
		}
		return n.UID
	}
	addE := func(e graph.Edge) {
		t.Helper()
		if err := g.AddEdge(e); err != nil {
			t.Fatalf("AddEdge: %v", err)
		}
	}

	iface := addN(graph.Node{Kind: graph.KindInterface, Name: "Saver", QName: "pkg::Saver", File: "pkg/store.go", StartLine: 5, Language: "go"})
	ifaceSave := addN(graph.Node{Kind: graph.KindFunction, Name: "Save", QName: "pkg::Saver::Save", Receiver: "Saver", File: "pkg/store.go", StartLine: 6, Language: "go"})
	impl := addN(graph.Node{Kind: graph.KindStruct, Name: "PGStore", QName: "pkg::PGStore", File: "pkg/pg.go", StartLine: 10, Language: "go"})
	implSave := addN(graph.Node{Kind: graph.KindFunction, Name: "Save", QName: "pkg::PGStore::Save", Receiver: "PGStore", File: "pkg/pg.go", StartLine: 15, Language: "go"})
	entry := addN(graph.Node{Kind: graph.KindFunction, Name: "Handle", QName: "api::Handle", File: "api/handler.go", StartLine: 10, Language: "go"})
	execSQL := addN(graph.Node{Kind: graph.KindFunction, Name: "ExecSQL", QName: "pkg::ExecSQL", File: "pkg/pg.go", StartLine: 30, Language: "go"})

	addE(graph.Edge{Source: iface, Target: ifaceSave, Kind: graph.EdgeContains, Tier: graph.TierStructural})
	addE(graph.Edge{Source: impl, Target: implSave, Kind: graph.EdgeContains, Tier: graph.TierStructural})
	addE(graph.Edge{Source: impl, Target: iface, Kind: graph.EdgeImplements, Tier: graph.TierStructural})
	addE(graph.Edge{Source: entry, Target: implSave, Kind: graph.EdgeCalls, Tier: graph.TierReceiverType, Sites: []graph.CallSiteRef{{Line: 14}}})
	addE(graph.Edge{Source: implSave, Target: execSQL, Kind: graph.EdgeCalls, Tier: graph.TierLocal, Sites: []graph.CallSiteRef{{Line: 20}}})

	h := mcp.NewHandler(g, mcp.FormatterConfig{
		RepoName:       "demo",
		FixedTimestamp: "2026-11-28T00:00:00Z",
	})

	// 1. get_hierarchy on interface
	hTypeRaw, err := h.HandleCall(context.Background(), "get_hierarchy", json.RawMessage(`{"symbol":"Saver"}`))
	if err != nil {
		t.Fatalf("get_hierarchy(Saver) failed: %v", err)
	}
	if !strings.Contains(string(hTypeRaw), `"pkg::PGStore"`) || !strings.Contains(string(hTypeRaw), `"IMPLEMENTS"`) {
		t.Fatalf("expected PGStore IMPLEMENTS in get_hierarchy output: %s", hTypeRaw)
	}

	// 2. get_hierarchy on method -> shows implementation Save on PGStore
	hMethRaw, err := h.HandleCall(context.Background(), "get_hierarchy", json.RawMessage(`{"symbol":"pkg::Saver::Save"}`))
	if err != nil {
		t.Fatalf("get_hierarchy(Saver::Save) failed: %v", err)
	}
	if !strings.Contains(string(hMethRaw), `"is_method":true`) || !strings.Contains(string(hMethRaw), `"pkg::PGStore::Save"`) {
		t.Fatalf("expected method implementation PGStore::Save in output: %s", hMethRaw)
	}

	// 3. trace_path Handle -> ExecSQL
	pathRaw, err := h.HandleCall(context.Background(), "trace_path", json.RawMessage(`{"from_symbol":"api::Handle","to_symbol":"pkg::ExecSQL"}`))
	if err != nil {
		t.Fatalf("trace_path failed: %v", err)
	}
	if !strings.Contains(string(pathRaw), `"reachable":true`) || !strings.Contains(string(pathRaw), `"length":2`) || !strings.Contains(string(pathRaw), `"pkg::PGStore::Save"`) {
		t.Fatalf("unexpected trace_path output: %s", pathRaw)
	}

	// 4. find_references across calls, hierarchy, types, and fields
	orderStruct := addN(graph.Node{Kind: graph.KindStruct, Name: "Order", QName: "pkg::Order", File: "pkg/order.go", StartLine: 1, Language: "go"})
	orderID := addN(graph.Node{Kind: graph.KindProperty, Name: "ID", QName: "pkg::Order::ID", Receiver: "Order", File: "pkg/order.go", StartLine: 2, Language: "go"})
	addE(graph.Edge{Source: orderStruct, Target: orderID, Kind: graph.EdgeContains, Tier: graph.TierStructural})
	addE(graph.Edge{
		Source: entry,
		Target: orderStruct,
		Kind:   graph.EdgeReferences,
		Tier:   graph.TierQualifiedImport,
		Label:  "type_use",
		Sites:  []graph.CallSiteRef{{Line: 10, Column: 15, Tier: graph.TierQualifiedImport, Label: "type_use"}},
	})
	addE(graph.Edge{
		Source: entry,
		Target: orderID,
		Kind:   graph.EdgeReferences,
		Tier:   graph.TierReceiverType,
		Label:  "field_read",
		Sites:  []graph.CallSiteRef{{Line: 12, Column: 10, Tier: graph.TierReceiverType, Label: "field_read"}},
	})

	refTypeRaw, err := h.HandleCall(context.Background(), "find_references", json.RawMessage(`{"symbol":"pkg::Order","kind_filter":"types"}`))
	if err != nil {
		t.Fatalf("find_references(Order, types) failed: %v", err)
	}
	if !strings.Contains(string(refTypeRaw), `"api::Handle"`) || !strings.Contains(string(refTypeRaw), `"type_use"`) {
		t.Fatalf("unexpected find_references(Order, types) output: %s", refTypeRaw)
	}

	refFieldRaw, err := h.HandleCall(context.Background(), "find_references", json.RawMessage(`{"symbol":"pkg::Order::ID","kind_filter":"fields"}`))
	if err != nil {
		t.Fatalf("find_references(Order::ID, fields) failed: %v", err)
	}
	if !strings.Contains(string(refFieldRaw), `"api::Handle"`) || !strings.Contains(string(refFieldRaw), `"field_read"`) {
		t.Fatalf("unexpected find_references(Order::ID, fields) output: %s", refFieldRaw)
	}

	refIfaceRaw, err := h.HandleCall(context.Background(), "find_references", json.RawMessage(`{"symbol":"pkg::Saver","kind_filter":"hierarchy"}`))
	if err != nil {
		t.Fatalf("find_references(Saver, hierarchy) failed: %v", err)
	}
	if !strings.Contains(string(refIfaceRaw), `"pkg::PGStore"`) || !strings.Contains(string(refIfaceRaw), `"IMPLEMENTS"`) {
		t.Fatalf("unexpected find_references(Saver, hierarchy) output: %s", refIfaceRaw)
	}
}

type outlineData struct {
	Symbols   []mcp.SymbolSummary `json:"symbols"`
	Hierarchy []*mcp.OutlineNode  `json:"hierarchy"`
}

func callFileOutline(t *testing.T, budget int, argsJSON string) (mcp.FormattedResponse, outlineData, string) {
	t.Helper()
	g := graph.New()
	const file = "pkg/store.go"
	for _, n := range []graph.Node{
		{Kind: graph.KindFile, Name: file, QName: file},
		{Kind: graph.KindFunction, Name: "Open", QName: "pkg::Store::Open", Receiver: "Store", StartLine: 3, EndLine: 4, Exported: true},
		{Kind: graph.KindStruct, Name: "Store", QName: "pkg::Store", StartLine: 6, EndLine: 9, Exported: true},
		{Kind: graph.KindProperty, Name: "ID", QName: "pkg::Store::ID", Receiver: "Store", StartLine: 7, EndLine: 7, Exported: true},
		{Kind: graph.KindProperty, Name: "mu", QName: "pkg::Store::mu", Receiver: "Store", StartLine: 8, EndLine: 8},
		{Kind: graph.KindStruct, Name: "cache", QName: "pkg::cache", StartLine: 11, EndLine: 12},
		{Kind: graph.KindFunction, Name: "Get", QName: "pkg::cache::Get", Receiver: "cache", StartLine: 14, EndLine: 15, Exported: true},
		{Kind: graph.KindFunction, Name: "Close", QName: "pkg::Pool::Close", Receiver: "Pool", StartLine: 17, EndLine: 18, Exported: true},
		{Kind: graph.KindFunction, Name: "New", QName: "pkg::New", StartLine: 20, EndLine: 21, Exported: true},
	} {
		n.File, n.Language = file, "go"
		if _, err := g.AddNode(n); err != nil {
			t.Fatalf("AddNode(%s): %v", n.QName, err)
		}
	}
	h := mcp.NewHandler(g, mcp.FormatterConfig{DefaultTokenBudget: budget, FixedTimestamp: "2026-11-28T00:00:00Z"})
	raw, err := h.HandleCall(context.Background(), "file_outline", json.RawMessage(argsJSON))
	if err != nil {
		t.Fatalf("file_outline(%s): %v", argsJSON, err)
	}
	var data outlineData
	env := mcp.FormattedResponse{Data: &data}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, raw)
	}
	return env, data, string(raw)
}

// outlineString writes a tree as "Store(ID mu) Close<Pool>".
func outlineString(nodes []*mcp.OutlineNode) string {
	parts := make([]string, 0, len(nodes))
	for _, n := range nodes {
		s := n.Name
		if n.Receiver != "" {
			s += "<" + n.Receiver + ">"
		}
		if len(n.Children) > 0 {
			s += "(" + outlineString(n.Children) + ")"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, " ")
}

func TestFileOutlineHierarchy(t *testing.T) {
	const big = 100000
	tests := []struct{ name, args, want string }{
		{"nests members in line order", `{"file":"pkg/store.go"}`, "Store(Open ID mu) cache(Get) Close<Pool> New"},
		{"private parent is hidden", `{"file":"pkg/store.go","include_private":false}`, "Store(Open ID) Get<cache> Close<Pool> New"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, data, raw := callFileOutline(t, big, tt.args)
			if got := outlineString(data.Hierarchy); got != tt.want {
				t.Fatalf("got  %s\nwant %s\n%s", got, tt.want, raw)
			}
		})
	}

	t.Run("flat symbols do not change", func(t *testing.T) {
		with, withData, _ := callFileOutline(t, big, `{"file":"pkg/store.go"}`)
		without, withoutData, raw := callFileOutline(t, big, `{"file":"pkg/store.go","include_hierarchy":false}`)
		if strings.Contains(raw, `"hierarchy"`) {
			t.Fatalf("include_hierarchy=false still returned a hierarchy: %s", raw)
		}
		if with.Returned != 8 || with.Total != 8 || without.Returned != 8 || without.Total != 8 {
			t.Fatalf("counts changed: with %d/%d, without %d/%d", with.Returned, with.Total, without.Returned, without.Total)
		}
		if !reflect.DeepEqual(withData.Symbols, withoutData.Symbols) {
			t.Fatalf("symbols differ:\n%+v\n%+v", withData.Symbols, withoutData.Symbols)
		}
	})
}

func TestFileOutlineHierarchyTokenBudget(t *testing.T) {
	full, _, _ := callFileOutline(t, 100000, `{"file":"pkg/store.go"}`)
	var count func([]*mcp.OutlineNode) int
	count = func(nodes []*mcp.OutlineNode) int {
		total := len(nodes)
		for _, n := range nodes {
			total += count(n.Children)
		}
		return total
	}
	cutParent := false
	for budget := 150; budget <= full.Metadata.EstimatedTokens; budget++ {
		env, data, raw := callFileOutline(t, budget, `{"file":"pkg/store.go"}`)
		if env.Returned > 0 && env.Metadata.EstimatedTokens > budget {
			t.Fatalf("budget %d exceeded: %s", budget, raw)
		}
		if n := count(data.Hierarchy); n != env.Returned || len(data.Symbols) != env.Returned {
			t.Fatalf("budget %d: %d in hierarchy, %d symbols, returned %d", budget, n, len(data.Symbols), env.Returned)
		}
		if env.Returned == 1 {
			cutParent = true
			if got := outlineString(data.Hierarchy); got != "Open<Store>" {
				t.Fatalf("method whose type was cut: got %s", got)
			}
		}
	}
	if !cutParent {
		t.Fatal("no budget cut the list after the first symbol")
	}
}
