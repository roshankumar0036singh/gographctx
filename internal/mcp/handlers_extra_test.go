package mcp_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/mcp"
)

func TestNewMCPToolsDeadCodeDepsAndSymbolSource(t *testing.T) {
	repoDir := t.TempDir()
	srcPath := filepath.Join(repoDir, "pkg", "core.go")
	if err := os.MkdirAll(filepath.Dir(srcPath), 0o755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	fileContent := strings.Join([]string{
		"package pkg",
		"",
		"import \"fmt\"",
		"",
		"// Save persists an item.",
		"func Save(id string) {",
		"\tfmt.Println(id)",
		"}",
		"",
		"func deadHelper() {}",
		"",
	}, "\n")
	if err := os.WriteFile(srcPath, []byte(fileContent), 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	g := graph.New()
	fCore := graph.Node{Kind: graph.KindFile, Name: "core.go", File: "pkg/core.go", StartLine: 1}
	fCaller := graph.Node{Kind: graph.KindFile, Name: "caller.go", File: "pkg/caller.go", StartLine: 1}
	fnSave := graph.Node{Kind: graph.KindFunction, Name: "Save", QName: "pkg::Save", File: "pkg/core.go", StartLine: 6, EndLine: 8, Exported: true}
	fnDead := graph.Node{Kind: graph.KindFunction, Name: "deadHelper", QName: "pkg::deadHelper", File: "pkg/core.go", StartLine: 10, EndLine: 10}
	for _, n := range []graph.Node{fCore, fCaller, fnSave, fnDead} {
		if _, err := g.AddNode(n); err != nil {
			t.Fatalf("AddNode failed: %v", err)
		}
	}
	_ = g.AddEdge(graph.Edge{
		Source: graph.ComputeNodeUID(fCaller),
		Target: graph.ComputeNodeUID(fCore),
		Kind:   graph.EdgeImports,
		Tier:   graph.TierStructural,
		Label:  "pkg/core",
	})

	h := mcp.NewHandler(g, mcp.FormatterConfig{
		RepoRoot:       repoDir,
		RepoName:       "sample",
		FixedTimestamp: "2026-12-06T00:00:00Z",
	})

	callTool := func(name, rawArgs string) mcp.FormattedResponse {
		t.Helper()
		b, err := h.HandleCall(context.Background(), name, json.RawMessage(rawArgs))
		if err != nil {
			t.Fatalf("%s failed: %v", name, err)
		}
		var out mcp.FormattedResponse
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("Unmarshal(%s) failed: %v", name, err)
		}
		return out
	}

	// 1. find_dead_code
	dc := callTool("find_dead_code", `{}`)
	if dc.Returned != 1 || !strings.Contains(dc.Summary, "1") {
		t.Fatalf("find_dead_code unexpected: %+v", dc)
	}

	// 2. get_dependencies
	deps := callTool("get_dependencies", `{"target":"pkg/core.go","direction":"importers"}`)
	if deps.Returned != 1 {
		t.Fatalf("get_dependencies unexpected: %+v", deps)
	}

	// 3. get_symbol_source with context_lines=1
	srcResp := callTool("get_symbol_source", `{"symbol":"pkg::Save","context_lines":1}`)
	if srcResp.Returned != 5 { // lines 5..9 inclusive
		t.Fatalf("get_symbol_source expected 5 lines with context_lines=1, got %+v", srcResp)
	}
	dataMap, _ := srcResp.Data.(map[string]any)
	srcText, _ := dataMap["source"].(string)
	if !strings.Contains(srcText, "func Save(id string)") || !strings.Contains(srcText, "// Save persists an item.") {
		t.Fatalf("unexpected source slice: %q", srcText)
	}
}

func TestGetUnresolvedSitesFiltering(t *testing.T) {
	g := graph.New()
	caller := graph.Node{Kind: graph.KindFunction, Name: "Run", QName: "app::Run", File: "app/run.rb", StartLine: 1, EndLine: 9}
	target := graph.Node{Kind: graph.KindFunction, Name: "save", QName: "app::A::save", File: "app/a.rb", StartLine: 1}
	clean := graph.Node{Kind: graph.KindFunction, Name: "noop", QName: "app::noop", File: "app/clean.rb", StartLine: 1}
	for _, n := range []graph.Node{caller, target, clean} {
		if _, err := g.AddNode(n); err != nil {
			t.Fatalf("AddNode failed: %v", err)
		}
	}
	site := func(line uint32, callee string, status graph.CallStatus, reason string) graph.CallSite {
		return graph.CallSite{
			Caller: graph.ComputeNodeUID(caller), File: "app/run.rb", Line: line,
			CalleeExpr: callee, LookupKey: callee, Status: status, Tier: graph.TierUnresolved, Reason: reason,
		}
	}
	ambiguous := site(4, "x.save", graph.CallStatusAmbiguous, "multiple candidates")
	ambiguous.Candidates = []graph.UID{graph.ComputeNodeUID(target)}
	for _, s := range []graph.CallSite{
		site(2, "obj.send", graph.CallStatusUnresolved, "dynamic call"),
		site(3, "cb.send", graph.CallStatusUnresolved, "dynamic call"),
		ambiguous,
		site(5, "File.read", graph.CallStatusExternal, "stdlib call"),
	} {
		if err := g.AddCallSite(s); err != nil {
			t.Fatalf("AddCallSite failed: %v", err)
		}
	}
	h := mcp.NewHandler(g, mcp.FormatterConfig{RepoRoot: "/repo"})

	type data struct {
		Found   bool `json:"found"`
		Reasons []struct {
			Status, Reason string
			Count          int
		} `json:"reasons"`
		Sites []struct {
			Caller     string   `json:"caller"`
			Line       int      `json:"line"`
			Status     string   `json:"status"`
			Candidates []string `json:"candidates"`
		} `json:"sites"`
	}
	call := func(args string) (mcp.FormattedResponse, data) {
		t.Helper()
		b, err := h.HandleCall(context.Background(), "get_unresolved_sites", json.RawMessage(args))
		if err != nil {
			t.Fatalf("%s: %v", args, err)
		}
		var d data
		out := mcp.FormattedResponse{Data: &d}
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("%s: %v", args, err)
		}
		return out, d
	}

	for args, want := range map[string]string{
		`{}`:                          "2 3 4",
		`{"status":"unresolved"}`:     "2 3",
		`{"status":"ambiguous"}`:      "4",
		`{"status":"external"}`:       "5",
		`{"status":"all"}`:            "2 3 4 5",
		`{"file":"/repo/app/run.rb"}`: "2 3 4",
		`{"file":"app/clean.rb"}`:     "",
	} {
		_, d := call(args)
		var lines []string
		for _, s := range d.Sites {
			lines = append(lines, strconv.Itoa(s.Line))
		}
		if got := strings.Join(lines, " "); !d.Found || got != want {
			t.Errorf("%s: found=%v lines=%q, want %q", args, d.Found, got, want)
		}
	}

	resp, d := call(`{"limit":1}`)
	if resp.Total != 3 || resp.Returned != 1 || !resp.Truncated {
		t.Errorf("limit: total=%d returned=%d truncated=%v", resp.Total, resp.Returned, resp.Truncated)
	}
	if len(d.Reasons) != 2 || d.Reasons[0].Reason != "dynamic call" || d.Reasons[0].Count != 2 {
		t.Errorf("reason groups must cover all matches, not just returned sites: %+v", d.Reasons)
	}

	_, d = call(`{"status":"ambiguous"}`)
	if len(d.Sites) != 1 || d.Sites[0].Caller != "app::Run" || strings.Join(d.Sites[0].Candidates, ",") != "app::A::save" {
		t.Errorf("ambiguous site: %+v", d.Sites)
	}

	if _, d = call(`{"file":"app/missing.rb"}`); d.Found {
		t.Errorf("missing file reported as found")
	}
	if _, err := h.HandleCall(context.Background(), "get_unresolved_sites", json.RawMessage(`{"status":"dynamic"}`)); err == nil {
		t.Errorf("invalid status accepted")
	}
}
