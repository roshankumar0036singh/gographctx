package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strconv"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
)

func summary(file string, line uint32, uid string) SymbolSummary {
	return SymbolSummary{File: file, StartLine: line, UID: uid}
}

// assertShuffleStable checks that sortFn restores want from any input order.
func assertShuffleStable[T any](t *testing.T, want []T, sortFn func([]T)) {
	t.Helper()
	rng := rand.New(rand.NewPCG(1, 2))
	wantJSON, _ := json.Marshal(want)
	for range 100 {
		got := slices.Clone(want)
		rng.Shuffle(len(got), func(i, j int) { got[i], got[j] = got[j], got[i] })
		sortFn(got)
		if gotJSON, _ := json.Marshal(got); string(gotJSON) != string(wantJSON) {
			t.Fatalf("order mismatch:\n got %s\nwant %s", gotJSON, wantJSON)
		}
	}
}

func TestSortCallEdgesTieBreaks(t *testing.T) {
	// Each comment names the key that puts that entry ahead of the next.
	assertShuffleStable(t, []CallEdgeSummary{
		{Symbol: summary("z.go", 9, "9"), Confidence: 0.95, EdgeKind: "CALLS"}, // confidence beats file
		{Symbol: summary("a.go", 5, "5"), Confidence: 0.60, EdgeKind: "CALLS"}, // file
		{Symbol: summary("b.go", 1, "4"), Confidence: 0.60, EdgeKind: "CALLS"}, // start line
		{Symbol: summary("b.go", 2, "1"), Confidence: 0.60, EdgeKind: "CALLS"}, // UID
		{Symbol: summary("b.go", 2, "2"), Confidence: 0.60, EdgeKind: "CALLS"}, // edge kind
		{Symbol: summary("b.go", 2, "2"), Confidence: 0.60, EdgeKind: "LIKELY_CALLS"},
	}, sortCallEdges)
}

func TestSortImpactEntriesKeepsDepthFirst(t *testing.T) {
	assertShuffleStable(t, []ImpactEntry{
		{Depth: 1, Confidence: 0.60, Symbol: summary("z.go", 9, "9")}, // depth beats confidence
		{Depth: 2, Confidence: 0.95, Symbol: summary("y.go", 7, "7")}, // confidence beats file
		{Depth: 2, Confidence: 0.60, Symbol: summary("a.go", 5, "5")}, // file
		{Depth: 2, Confidence: 0.60, Symbol: summary("b.go", 1, "4")}, // start line
		{Depth: 2, Confidence: 0.60, Symbol: summary("b.go", 2, "1")}, // UID
		{Depth: 2, Confidence: 0.60, Symbol: summary("b.go", 2, "2")},
	}, sortImpactEntries)
}

// TestHandlerResultOrderIgnoresInsertionOrder inserts the same graph in shuffled
// orders. Call-site lines run opposite to file order, so the tie-break decides.
func TestHandlerResultOrderIgnoresInsertionOrder(t *testing.T) {
	fn := func(name, file string, line uint32) graph.Node {
		return graph.Node{Kind: graph.KindFunction, Name: name, QName: "p::" + name, File: file, StartLine: line, EndLine: line + 1, Language: "go"}
	}
	hub := fn("Hub", "hub.go", 1)
	peers := []graph.Node{
		fn("Peer1", "a.go", 10),
		fn("Peer2", "b.go", 10),
		fn("Peer3", "c.go", 10),
		fn("Peer4", "c.go", 10), // same file and line, ordered by UID
	}
	first, second := "p::Peer3", "p::Peer4"
	if graph.ComputeNodeUID(peers[3]).Compare(graph.ComputeNodeUID(peers[2])) < 0 {
		first, second = second, first
	}
	want := []string{"p::Peer1", "p::Peer2", first, second}

	rng := rand.New(rand.NewPCG(3, 4))
	baseline := map[string]string{}
	for range 20 {
		g := graph.New()
		nodes := append([]graph.Node{hub}, peers...)
		rng.Shuffle(len(nodes), func(i, j int) { nodes[i], nodes[j] = nodes[j], nodes[i] })
		for _, n := range nodes {
			if _, err := g.AddNode(n); err != nil {
				t.Fatal(err)
			}
		}
		var edges []graph.Edge
		for i, p := range peers {
			site := []graph.CallSiteRef{{Line: uint32(100 - i), Tier: graph.TierLocal}}
			hubID, peerID := graph.ComputeNodeUID(hub), graph.ComputeNodeUID(p)
			edges = append(edges,
				graph.Edge{Source: peerID, Target: hubID, Kind: graph.EdgeCalls, Tier: graph.TierLocal, Sites: site},
				graph.Edge{Source: hubID, Target: peerID, Kind: graph.EdgeCalls, Tier: graph.TierLocal, Sites: site})
		}
		rng.Shuffle(len(edges), func(i, j int) { edges[i], edges[j] = edges[j], edges[i] })
		for _, e := range edges {
			if err := g.AddEdge(e); err != nil {
				t.Fatal(err)
			}
		}
		h := NewHandler(g, FormatterConfig{FixedTimestamp: "2026-11-28T00:00:00Z"})

		for _, tc := range []struct {
			tool, args, list string
			want             []string
		}{
			{"find_symbol", `{"name":"Peer"}`, "symbols", want},
			{"get_callers", `{"symbol":"p::Hub"}`, "callers", want},
			{"get_callers", `{"symbol":"p::Hub","limit":2}`, "callers", want[:2]},
			{"get_callees", `{"symbol":"p::Hub"}`, "callees", want},
			{"get_impact", `{"symbol":"p::Hub"}`, "impacted", want},
		} {
			raw, err := h.HandleCall(context.Background(), tc.tool, json.RawMessage(tc.args))
			if err != nil {
				t.Fatal(err)
			}
			var env struct {
				Data map[string]json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal(raw, &env); err != nil {
				t.Fatal(err)
			}
			var items []struct {
				QName  string `json:"qualified_name"`
				Symbol struct {
					QName string `json:"qualified_name"`
				} `json:"symbol"`
			}
			if err := json.Unmarshal(env.Data[tc.list], &items); err != nil {
				t.Fatal(err)
			}
			got := make([]string, len(items))
			for i, it := range items {
				got[i] = it.QName + it.Symbol.QName
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("%s %s: order = %v, want %v", tc.tool, tc.args, got, tc.want)
			}
			key := tc.tool + tc.args
			if prev, ok := baseline[key]; ok && prev != string(raw) {
				t.Fatalf("%s %s: output changed with insertion order", tc.tool, tc.args)
			}
			baseline[key] = string(raw)
		}
	}
}

func TestCursorRoundTripAndRejection(t *testing.T) {
	const query = "find_symbol|name=Load"
	for _, offset := range []int{0, 1, 50, math.MaxInt} {
		c, err := EncodeCursor(query, offset)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range c {
			if r == '+' || r == '/' || r == '=' {
				t.Fatalf("cursor %q is not URL-safe", c)
			}
		}
		got, err := DecodeCursor(query, c)
		if err != nil || got != offset {
			t.Fatalf("DecodeCursor(%q) = %d, %v, want %d", c, got, err, offset)
		}
	}
	if got, err := DecodeCursor(query, ""); err != nil || got != 0 {
		t.Fatalf("empty cursor = %d, %v, want 0", got, err)
	}
	if _, err := EncodeCursor(query, -1); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("negative offset: got %v", err)
	}

	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	digest := queryDigest(query)
	other, _ := EncodeCursor("find_symbol|name=Save", 1)
	tooBig := strconv.FormatUint(uint64(math.MaxInt)+1, 10)
	for name, cursor := range map[string]string{
		"not base64":      "!!!",
		"padded":          enc("v1:1:"+digest) + "=",
		"no separator":    enc("garbage"),
		"missing digest":  enc("v1:1"),
		"extra field":     enc("v1:1:" + digest + ":x"),
		"empty offset":    enc("v1::" + digest),
		"negative":        enc("v1:-1:" + digest),
		"signed":          enc("v1:+1:" + digest),
		"not a number":    enc("v1:ten:" + digest),
		"overflow":        enc(fmt.Sprintf("v1:%s:%s", tooBig, digest)),
		"unknown version": enc("v2:1:" + digest),
		"other query":     other,
	} {
		got, err := DecodeCursor(query, cursor)
		if !errors.Is(err, ErrInvalidArgs) || got != 0 {
			t.Errorf("%s: DecodeCursor(%q) = %d, %v, want ErrInvalidArgs", name, cursor, got, err)
		}
	}
}
