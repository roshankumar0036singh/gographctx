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

func TestFilterCallSites(t *testing.T) {
	var empty Graph
	if got := empty.FilterCallSites(CallSiteQuery{}); len(got) != 0 {
		t.Fatalf("empty graph returned %v", got)
	}

	g := New()
	callerA, callerB := UID{1}, UID{2}
	candidate := UID{3}
	// Deliberately insert out of source order, with another caller in the
	// same file and all three valid statuses. Dynamic sites retain the
	// unresolved status and their original reason.
	sites := []CallSite{
		{Caller: callerB, File: "b.go", Line: 1, Status: CallStatusUnresolved},
		{Caller: callerA, File: "a.go", Line: 30, Status: CallStatusExternal},
		{Caller: callerB, File: "a.go", Line: 20, Status: CallStatusAmbiguous, Candidates: []UID{candidate}},
		{Caller: callerA, File: "a.go", Line: 10, Status: CallStatusUnresolved, Reason: "dynamic dispatch"},
		{Caller: callerA, File: "a.go.bak", Line: 1, Status: CallStatusUnresolved},
	}
	for i := range sites {
		sites[i].LookupKey = "call"
		sites[i].Tier = TierUnresolved
		if err := g.AddCallSite(sites[i]); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		name  string
		query CallSiteQuery
		want  []CallSite
	}{
		{"all", CallSiteQuery{}, []CallSite{sites[3], sites[2], sites[1], sites[4], sites[0]}},
		{"file", CallSiteQuery{File: "a.go"}, []CallSite{sites[3], sites[2], sites[1]}},
		{"caller", CallSiteQuery{Caller: callerB}, []CallSite{sites[2], sites[0]}},
		{"unresolved", CallSiteQuery{Statuses: []CallStatus{CallStatusUnresolved}}, []CallSite{sites[3], sites[4], sites[0]}},
		{"external", CallSiteQuery{Statuses: []CallStatus{CallStatusExternal}}, []CallSite{sites[1]}},
		{"file and statuses", CallSiteQuery{File: "a.go", Statuses: []CallStatus{CallStatusUnresolved, CallStatusAmbiguous}}, []CallSite{sites[3], sites[2]}},
		{"all filters", CallSiteQuery{File: "a.go", Caller: callerB, Statuses: []CallStatus{CallStatusAmbiguous}}, []CallSite{sites[2]}},
		{"mismatched filters", CallSiteQuery{File: "a.go", Caller: callerA, Statuses: []CallStatus{CallStatusAmbiguous}}, nil},
		{"missing file", CallSiteQuery{File: "missing.go"}, nil},
		{"missing caller", CallSiteQuery{Caller: UID{9}}, nil},
		{"unknown status", CallSiteQuery{Statuses: []CallStatus{CallStatusUnknown}}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			check := func(got []CallSite) {
				t.Helper()
				if !slices.EqualFunc(got, tc.want, func(a, b CallSite) bool { return reflect.DeepEqual(a, b) }) {
					t.Fatalf("filtered sites = %+v, want %+v", got, tc.want)
				}
			}
			check(g.FilterCallSites(tc.query))
			g.View(func(v *ReadView) {
				check(v.FilterCallSites(tc.query))
			})
		})
	}

	matches := g.FilterCallSites(CallSiteQuery{Statuses: []CallStatus{CallStatusAmbiguous}})
	matches[0].Candidates[0] = UID{9}
	matches[0].Reason = "modified"
	if got := g.FilterCallSites(CallSiteQuery{Statuses: []CallStatus{CallStatusAmbiguous}}); !reflect.DeepEqual(got, []CallSite{sites[2]}) {
		t.Fatalf("mutating results changed stored site: %+v", got)
	}

	g.RemoveFile("a.go")
	if got := g.FilterCallSites(CallSiteQuery{File: "a.go"}); len(got) != 0 {
		t.Fatalf("removed file still has sites: %+v", got)
	}
	if got := g.FilterCallSites(CallSiteQuery{Caller: callerB}); !reflect.DeepEqual(got, []CallSite{sites[0]}) {
		t.Fatalf("removing file affected another file: %+v", got)
	}
}
