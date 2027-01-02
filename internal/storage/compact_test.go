package storage

import (
	"bytes"
	"errors"
	"os"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
)

// A stopped compaction leaves the new snapshot beside the old WAL. The history
// below calls a symbol that a later frame removes, so replaying it a second time
// onto that snapshot fails on the missing edge endpoint.
func TestInterruptedCompactionLosesNothing(t *testing.T) {
	node := func(file, name string) graph.Node {
		n := graph.Node{Kind: graph.KindFunction, Name: name, QName: name, File: file, Language: "go"}
		n.UID = graph.ComputeNodeUID(n)
		return n
	}
	caller, target := node("b.go", "Caller"), node("a.go", "Target")
	call := graph.Edge{Source: caller.UID, Target: target.UID, Kind: graph.EdgeCalls, Tier: graph.TierSamePackage}

	for _, compress := range []bool{false, true} {
		dir := t.TempDir()
		opts := WriteOptions{Compress: compress}
		store, err := OpenStore(dir, opts, WALOptions{})
		if err != nil {
			t.Fatal(err)
		}
		g := graph.New()
		replace := func(file string, nodes []graph.Node, edges []graph.Edge) {
			t.Helper()
			if _, err := g.ReplaceFile(file, nodes, edges, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := store.AppendReplaceFile(file, nodes, edges, nil); err != nil {
				t.Fatal(err)
			}
		}
		replace("a.go", []graph.Node{target}, nil)
		if _, err := store.Compact(g); err != nil {
			t.Fatal(err)
		}
		replace("b.go", []graph.Node{caller}, []graph.Edge{call})
		replace("b.go", []graph.Node{caller}, nil)
		replace("a.go", []graph.Node{node("a.go", "Renamed")}, nil)

		stop := errors.New("process stopped")
		store.compactHook = func() error { return stop }
		if _, err := store.Compact(g); !errors.Is(err, stop) {
			t.Fatalf("Compact error = %v, want %v", err, stop)
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}

		reopened, got, stats, err := LoadStore(dir, opts, WALOptions{}, LoadOptions{})
		if err != nil {
			t.Fatalf("compress=%v: load after interrupted compaction: %v", compress, err)
		}
		if stats.WALFramesApplied != 0 {
			t.Fatalf("applied %d frames already held by the snapshot", stats.WALFramesApplied)
		}
		assertSameSnapshot(t, got, g)

		// Writes made after the recovery must still replay.
		later := []graph.Node{node("c.go", "Later")}
		if _, err := got.ReplaceFile("c.go", later, nil, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := reopened.AppendReplaceFile("c.go", later, nil, nil); err != nil {
			t.Fatal(err)
		}
		if err := reopened.Close(); err != nil {
			t.Fatal(err)
		}
		again, got2, stats, err := LoadStore(dir, opts, WALOptions{}, LoadOptions{})
		if err != nil {
			t.Fatal(err)
		}
		_ = again.Close()
		if stats.WALFramesApplied != 1 {
			t.Fatalf("applied %d frames, want the 1 written after the checkpoint", stats.WALFramesApplied)
		}
		assertSameSnapshot(t, got2, got)
	}
}

// If the process stops after the checkpoint frame but before the snapshot rename,
// the old snapshot does not match it and the whole WAL must replay.
func TestCheckpointWithoutSnapshotReplaysEverything(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(dir, WriteOptions{}, WALOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveSnapshot(graph.New()); err != nil {
		t.Fatal(err)
	}
	n := graph.Node{Kind: graph.KindFunction, Name: "F", QName: "F", File: "f.go", Language: "go"}
	n.UID = graph.ComputeNodeUID(n)
	if _, err := store.AppendReplaceFile("f.go", []graph.Node{n}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.wal.appendRawFrame(checkpointBody([32]byte{1})); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, got, stats, err := LoadStore(dir, WriteOptions{}, WALOptions{}, LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_ = reopened.Close()
	if stats.WALFramesApplied != 1 || got.NodeCount() != 1 {
		t.Fatalf("applied %d frames, %d nodes; want 1 and 1", stats.WALFramesApplied, got.NodeCount())
	}
}

func assertSameSnapshot(t *testing.T, got, want *graph.Graph) {
	t.Helper()
	encode := func(g *graph.Graph) []byte {
		path := t.TempDir() + "/s.ggctx"
		if _, err := WriteSnapshot(path, g, WriteOptions{}); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	if !bytes.Equal(encode(got), encode(want)) {
		t.Fatalf("graphs differ: %d/%d nodes, %d/%d edges", got.NodeCount(), want.NodeCount(), got.EdgeCount(), want.EdgeCount())
	}
}
