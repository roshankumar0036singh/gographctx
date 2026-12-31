package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/storage"
)

func TestStatsAuditFromSnapshot(t *testing.T) {
	// Save the graph in a repository with no source files: stats must use the stored data.
	repo := t.TempDir()
	storeDir := filepath.Join(repo, ".ggctx")
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	g := graph.New()
	add := func(name string) graph.UID {
		t.Helper()
		uid, err := g.AddNode(graph.Node{Kind: graph.KindFunction, Name: name, QName: "fixture::" + name, File: "fixture.go", StartLine: 1, Language: "go"})
		if err != nil {
			t.Fatal(err)
		}
		return uid
	}
	caller, target := add("caller"), add("target")
	for _, edge := range []graph.Edge{
		{Source: caller, Target: target, Kind: graph.EdgeCalls, Tier: graph.TierLocal},
		{Source: target, Target: caller, Kind: graph.EdgeLikelyCalls, Tier: graph.TierTypeNarrowed},
	} {
		if err := g.AddEdge(edge); err != nil {
			t.Fatal(err)
		}
	}
	for i, site := range []graph.CallSite{
		{Status: graph.CallStatusUnresolved, Reason: "no match", CalleeExpr: "missing()"},
		{Status: graph.CallStatusUnresolved, Reason: "no match", CalleeExpr: "missing()"},
		{Status: graph.CallStatusAmbiguous, Reason: "ambiguous", CalleeExpr: "choose()", Candidates: []graph.UID{caller, target}},
		{Status: graph.CallStatusExternal, Reason: "external", CalleeExpr: "other()"},
	} {
		site.Caller, site.File, site.Line = caller, "fixture.go", uint32(2+i)
		site.LookupKey, site.Tier = "lookup", graph.TierUnresolved
		if err := g.AddCallSite(site); err != nil {
			t.Fatal(err)
		}
	}
	snapPath := filepath.Join(storeDir, storage.SnapshotFileName)
	if _, err := storage.WriteSnapshot(snapPath, g, storage.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	runStats := func(args ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		if code := run(context.Background(), append([]string{"stats", repo}, args...), nil, &out, &errOut); code != 0 {
			t.Fatalf("stats %v failed (%d): %s", args, code, errOut.String())
		}
		return out.String()
	}
	decode := func(raw string) map[string]json.RawMessage {
		t.Helper()
		var result map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &result); err != nil {
			t.Fatalf("decode stats JSON: %v\n%s", err, raw)
		}
		return result
	}
	plain := decode(runStats("--format", "json"))
	if _, ok := plain["audit"]; ok {
		t.Fatal("default JSON includes unsolicited audit")
	}
	if strings.Contains(runStats("--format", "text"), "Resolution audit") {
		t.Fatal("default text includes unsolicited audit")
	}
	payload := decode(runStats("--audit", "--format", "json"))
	if !bytes.Equal(plain["graph_stats"], payload["graph_stats"]) {
		t.Fatal("audit changed existing graph stats")
	}
	var audit graph.ResolutionAudit
	if err := json.Unmarshal(payload["audit"], &audit); err != nil {
		t.Fatalf("decode audit: %v", err)
	}
	want := graph.ResolutionAudit{
		CertainCallEdges: 1, LikelyCallEdges: 1,
		UnresolvedCallSites: 2, AmbiguousCallSites: 1, ExternalCallSites: 1,
		TopUnresolvedReasons:     []graph.AuditPattern{{Pattern: "no match", Count: 2}, {Pattern: "ambiguous", Count: 1}},
		TopUnresolvedExpressions: []graph.AuditPattern{{Pattern: "missing()", Count: 2}, {Pattern: "choose()", Count: 1}},
	}
	if !reflect.DeepEqual(audit, want) {
		t.Fatalf("audit = %+v, want %+v", audit, want)
	}
	text := runStats("--audit")
	for _, line := range []string{
		"Call edges: certain=1, likely=1", "Call sites: unresolved=2, ambiguous=1, external=1",
		"Top unresolved reasons:\n    2 \"no match\"\n    1 \"ambiguous\"",
		"Top unresolved expressions:\n    2 \"missing()\"\n    1 \"choose()\"",
	} {
		if !strings.Contains(text, line) {
			t.Errorf("audit text missing %q:\n%s", line, text)
		}
	}
	if strings.Contains(text, "other()") {
		t.Fatal("external expression appeared in unresolved rankings")
	}
	after, err := os.ReadFile(snapPath)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("stats changed the snapshot: %v", err)
	}
}

func TestStatsAuditEmptySnapshot(t *testing.T) {
	repo := t.TempDir()
	storeDir := filepath.Join(repo, ".ggctx")
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.WriteSnapshot(filepath.Join(storeDir, storage.SnapshotFileName), graph.New(), storage.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"stats", "--audit", repo, "--format", "json"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("stats failed (%d): %s", code, errOut.String())
	}
	var payload struct {
		Audit graph.ResolutionAudit `json:"audit"`
	}
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	want := graph.ResolutionAudit{TopUnresolvedReasons: []graph.AuditPattern{}, TopUnresolvedExpressions: []graph.AuditPattern{}}
	if !reflect.DeepEqual(payload.Audit, want) {
		t.Fatalf("empty audit = %+v, want %+v", payload.Audit, want)
	}
	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"stats", repo, "--audit"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("stats failed (%d): %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "Call edges: certain=0, likely=0") || !strings.Contains(out.String(), "Call sites: unresolved=0, ambiguous=0, external=0") || strings.Count(out.String(), "(none)") != 2 {
		t.Fatalf("unexpected empty audit text:\n%s", out.String())
	}
}
