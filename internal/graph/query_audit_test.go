package graph

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
)

func TestResolutionAudit(t *testing.T) {
	var empty Graph
	wantEmpty := ResolutionAudit{TopUnresolvedReasons: []AuditPattern{}, TopUnresolvedExpressions: []AuditPattern{}}
	if got := empty.ResolutionAudit(); !reflect.DeepEqual(got, wantEmpty) {
		t.Fatalf("empty audit = %+v, want %+v", got, wantEmpty)
	}

	g, uids := buildQueryTestGraph(t)
	// An additional occurrence on an existing call edge must not increase the edge count.
	if err := g.UpsertEdge(Edge{Source: uids["main"], Target: uids["handleReq"], Kind: EdgeCalls, Tier: TierQualifiedImport, Sites: []CallSiteRef{{Line: 99}}}); err != nil {
		t.Fatal(err)
	}
	// Deleted edges must not be counted.
	if err := g.AddEdge(Edge{Source: uids["main"], Target: uids["execSQL"], Kind: EdgeCalls, Tier: TierLocal}); err != nil {
		t.Fatal(err)
	}
	if err := g.RemoveEdge(uids["main"], uids["execSQL"], EdgeCalls); err != nil {
		t.Fatal(err)
	}
	for i, site := range []CallSite{
		{Status: CallStatusUnresolved, Reason: "missing target", CalleeExpr: "foo()"},
		{Status: CallStatusUnresolved, Reason: "missing target", CalleeExpr: "foo()"},
		{Status: CallStatusAmbiguous, Reason: "multiple targets", CalleeExpr: "bar()", Candidates: []UID{uids["handleReq"], uids["handleAdm"]}},
		{Status: CallStatusExternal, Reason: "missing target", CalleeExpr: "foo()"},
	} {
		site.Caller, site.File, site.Line = uids["main"], "cmd/main.go", uint32(100+i)
		site.LookupKey, site.Tier = "lookup", TierUnresolved
		if err := g.AddCallSite(site); err != nil {
			t.Fatal(err)
		}
	}
	want := ResolutionAudit{
		CertainCallEdges: 9, LikelyCallEdges: 1,
		UnresolvedCallSites: 3, AmbiguousCallSites: 1, ExternalCallSites: 2,
		TopUnresolvedReasons:     []AuditPattern{{"missing target", 2}, {"(no recorded reason)", 1}, {"multiple targets", 1}},
		TopUnresolvedExpressions: []AuditPattern{{"foo()", 2}, {"bar()", 1}, {"unknownFn", 1}},
	}
	for i := 0; i < 5; i++ {
		if got := g.ResolutionAudit(); !reflect.DeepEqual(got, want) {
			t.Fatalf("audit = %+v, want %+v", got, want)
		}
	}
	g.View(func(v *ReadView) {
		if got := v.ResolutionAudit(); !reflect.DeepEqual(got, want) {
			t.Fatalf("ReadView audit = %+v, want %+v", got, want)
		}
	})
}

func TestTopAuditPatternsLimitAndOrder(t *testing.T) {
	counts := map[string]int{"popular": 2}
	for i := 11; i >= 0; i-- {
		counts[fmt.Sprintf("pattern-%02d", i)] = 1
	}
	want := []AuditPattern{{"popular", 2}}
	for i := 0; i < 9; i++ {
		want = append(want, AuditPattern{fmt.Sprintf("pattern-%02d", i), 1})
	}
	for i := 0; i < 5; i++ {
		if got := topAuditPatterns(counts); !slices.Equal(got, want) {
			t.Fatalf("top patterns = %+v, want %+v", got, want)
		}
	}
}
