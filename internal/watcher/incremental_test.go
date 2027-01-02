package watcher_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/config"
	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/pipeline"
	"github.com/roshankumar0036singh/gographctx/internal/storage"
	"github.com/roshankumar0036singh/gographctx/internal/watcher"
)

func createIncrementalRepoFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"pkg/helpers.py": `def clean(raw: str) -> str:
    return raw.strip()
`,
		"pkg/app.py": `from .helpers import *

def process(text: str) -> str:
    val = clean(text)
    return emit_metric(val)
`,
		"pkg/standalone.py": `def independent() -> int:
    return 42
`,
	}
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("MkdirAll failed: %v", err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("WriteFile failed: %v", err)
		}
	}
	return root
}

// compareWithForcedIndex uses a separate store so the oracle cannot read the
// incremental engine's snapshot or WAL. Compare graph content, not just counts.
func compareWithForcedIndex(t *testing.T, root string, cfg config.Config, incremental *graph.Graph) {
	t.Helper()
	full, err := pipeline.IndexRepository(context.Background(), root, cfg, pipeline.IndexOptions{
		Force: true, StoreDir: filepath.Join(t.TempDir(), "full-index"),
	})
	if err != nil {
		t.Fatalf("forced full index failed: %v", err)
	}
	if len(full.Errors) != 0 {
		t.Fatalf("forced full index errors: %v", full.Errors)
	}
	if got, want := incremental.AllNodes(), full.Graph.AllNodes(); !reflect.DeepEqual(got, want) {
		t.Errorf("nodes differ from forced full index\nincremental: %+v\nfull: %+v", got, want)
	}
	if got, want := incremental.AllEdges(), full.Graph.AllEdges(); !reflect.DeepEqual(got, want) {
		t.Errorf("edges differ from forced full index\nincremental: %+v\nfull: %+v", got, want)
	}
	if got, want := incremental.GetCallSites(), full.Graph.GetCallSites(); !reflect.DeepEqual(got, want) {
		t.Errorf("call sites differ from forced full index\nincremental: %+v\nfull: %+v", got, want)
	}
}

func TestIncrementalMatchesForcedIndexAfterEditsRenamesAndDeletes(t *testing.T) {
	root := createIncrementalRepoFixture(t)
	cfg := config.DefaultConfig()
	cfg.Workers = 2
	eng, err := watcher.NewIncrementalEngine(context.Background(), root, cfg, pipeline.IndexOptions{})
	if err != nil {
		t.Fatalf("NewIncrementalEngine failed: %v", err)
	}
	defer func() { _ = eng.Close() }()

	compareWithForcedIndex(t, root, cfg, eng.Graph())

	// Editing an export changes resolution in its importing file.
	if err := os.WriteFile(filepath.Join(root, "pkg", "helpers.py"), []byte(`def clean(raw: str) -> str:
    return raw.strip()

def emit_metric(val: str) -> str:
    return val
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.UpdateFile(context.Background(), "pkg/helpers.py"); err != nil {
		t.Fatal(err)
	}
	t.Run("edit", func(t *testing.T) { compareWithForcedIndex(t, root, cfg, eng.Graph()) })

	// A rename is represented by removing the old path and adding the new path.
	if err := os.Rename(filepath.Join(root, "pkg", "standalone.py"), filepath.Join(root, "pkg", "renamed.py")); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.RemoveFile(context.Background(), "pkg/standalone.py"); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.UpdateFile(context.Background(), "pkg/renamed.py"); err != nil {
		t.Fatal(err)
	}
	t.Run("rename", func(t *testing.T) { compareWithForcedIndex(t, root, cfg, eng.Graph()) })

	if err := os.Remove(filepath.Join(root, "pkg", "helpers.py")); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.RemoveFile(context.Background(), "pkg/helpers.py"); err != nil {
		t.Fatal(err)
	}
	t.Run("delete", func(t *testing.T) { compareWithForcedIndex(t, root, cfg, eng.Graph()) })
}

func TestIncrementalEngineBodyExportAndDeleteUpdates(t *testing.T) {
	root := createIncrementalRepoFixture(t)
	cfg := config.DefaultConfig()
	cfg.Workers = 2

	eng, err := watcher.NewIncrementalEngine(context.Background(), root, cfg, pipeline.IndexOptions{})
	if err != nil {
		t.Fatalf("NewIncrementalEngine failed: %v", err)
	}
	defer func() { _ = eng.Close() }()

	if deps := eng.Dependents("pkg/helpers.py"); !slices.Equal(deps, []string{"pkg/app.py"}) {
		t.Fatalf("initial Dependents(pkg/helpers.py) = %v, want [pkg/app.py]", deps)
	}

	// Verify emit_metric in pkg/app.py starts as unresolved CallSite.
	eng.Graph().View(func(v *graph.ReadView) {
		var sawUnresolved bool
		for _, cs := range v.GetCallSitesByFile("pkg/app.py") {
			if cs.CalleeExpr == "emit_metric" && cs.Status == graph.CallStatusUnresolved {
				sawUnresolved = true
			}
		}
		if !sawUnresolved {
			t.Fatalf("expected initial unresolved CallSite emit_metric in pkg/app.py")
		}
	})

	// 1. Body-only edit in pkg/helpers.py -> no dependents re-resolved.
	helpersAbs := filepath.Join(root, "pkg", "helpers.py")
	if err := os.WriteFile(helpersAbs, []byte("def clean(raw: str) -> str:\n    return raw.strip().lower()\n"), 0o600); err != nil {
		t.Fatalf("WriteFile body edit failed: %v", err)
	}
	csBody, err := eng.UpdateFile(context.Background(), "pkg/helpers.py")
	if err != nil {
		t.Fatalf("UpdateFile(body edit) failed: %v", err)
	}
	if !csBody.BodyOnly || csBody.DependentsUpdated != 0 || !slices.Equal(csBody.ReResolvedFiles, []string{"pkg/helpers.py"}) {
		t.Fatalf("expected BodyOnly=true with 0 dependents updated, got %+v", csBody)
	}

	// 2. Add new export `emit_metric` to pkg/helpers.py -> pkg/app.py re-resolved via deps + CallSite lookup!
	if err := os.WriteFile(helpersAbs, []byte(`def clean(raw: str) -> str:
    return raw.strip().lower()

def emit_metric(val: str) -> str:
    return "metric:" + val
`), 0o600); err != nil {
		t.Fatalf("WriteFile add export failed: %v", err)
	}
	csAdd, err := eng.UpdateFile(context.Background(), "pkg/helpers.py")
	if err != nil {
		t.Fatalf("UpdateFile(add export) failed: %v", err)
	}
	if csAdd.BodyOnly || csAdd.DependentsUpdated != 1 || !slices.Contains(csAdd.AddedSymbols, "pkg.helpers::emit_metric") {
		t.Fatalf("expected new export emit_metric with 1 dependent updated, got %+v", csAdd)
	}
	eng.Graph().View(func(v *graph.ReadView) {
		var sawEdge bool
		for _, e := range v.AllEdges() {
			if e.Kind == graph.EdgeCalls {
				if tgt, ok := v.GetNode(e.Target); ok && tgt.QName == "pkg.helpers::emit_metric" {
					sawEdge = true
				}
			}
		}
		if !sawEdge {
			t.Fatalf("expected CALLS edge from pkg/app.py to newly added pkg.helpers::emit_metric")
		}
		for _, cs := range v.GetCallSitesByFile("pkg/app.py") {
			if cs.CalleeExpr == "emit_metric" {
				t.Fatalf("expected unresolved emit_metric CallSite cleared after resolution, got %+v", cs)
			}
		}
	})

	// 3. Delete `emit_metric` function from pkg/helpers.py -> pkg/app.py re-resolved back to unresolved CallSite.
	if err := os.WriteFile(helpersAbs, []byte(`def clean(raw: str) -> str:
    return raw.strip()
`), 0o600); err != nil {
		t.Fatalf("WriteFile delete func failed: %v", err)
	}
	csDelFn, err := eng.UpdateFile(context.Background(), "pkg/helpers.py")
	if err != nil {
		t.Fatalf("UpdateFile(delete func) failed: %v", err)
	}
	if !slices.Contains(csDelFn.RemovedSymbols, "pkg.helpers::emit_metric") || csDelFn.DependentsUpdated != 1 {
		t.Fatalf("expected RemovedSymbols=[pkg.helpers::emit_metric] and 1 dependent, got %+v", csDelFn)
	}
	eng.Graph().View(func(v *graph.ReadView) {
		if nodes := v.GetByQName("pkg.helpers::emit_metric"); len(nodes) != 0 {
			t.Fatalf("expected emit_metric node removed, got %+v", nodes)
		}
		var sawUnresolvedBack bool
		for _, cs := range v.GetCallSitesByFile("pkg/app.py") {
			if cs.CalleeExpr == "emit_metric" && cs.Status == graph.CallStatusUnresolved {
				sawUnresolvedBack = true
			}
		}
		if !sawUnresolvedBack {
			t.Fatalf("expected emit_metric back in unresolved CallSites after function deletion")
		}
	})

	// 4. Delete pkg/standalone.py on disk and invoke RemoveFile -> verify WAL replay persistence.
	if err := os.Remove(filepath.Join(root, "pkg", "standalone.py")); err != nil {
		t.Fatalf("Remove standalone.py failed: %v", err)
	}
	csDelFile, err := eng.RemoveFile(context.Background(), "pkg/standalone.py")
	if err != nil {
		t.Fatalf("RemoveFile failed: %v", err)
	}
	if csDelFile.Action != watcher.ChangeDeleted {
		t.Fatalf("expected ChangeDeleted, got %+v", csDelFile)
	}

	wantNodes := eng.Graph().NodeCount()
	wantEdges := eng.Graph().EdgeCount()
	if err := eng.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	// Verify WAL replay produces identical Graph state.
	storeDir := filepath.Join(root, cfg.DataDir)
	reStore, reG, lstats, err := storage.LoadStore(storeDir, storage.WriteOptions{Compress: cfg.CompressSnapshots}, storage.WALOptions{}, storage.LoadOptions{})
	if err != nil {
		t.Fatalf("LoadStore after incremental WAL appends failed: %v", err)
	}
	_ = reStore.Close()
	if lstats.WALFramesApplied == 0 || reG.NodeCount() != wantNodes || reG.EdgeCount() != wantEdges {
		t.Fatalf("WAL replay mismatch: stats=%+v reG(%d,%d) != live(%d,%d)",
			lstats, reG.NodeCount(), reG.EdgeCount(), wantNodes, wantEdges)
	}
}

func TestIncrementalPythonAll(t *testing.T) {
	for _, mode := range []string{"warm", "cold"} {
		t.Run(mode, func(t *testing.T) {
			root := createIncrementalRepoFixture(t)
			cfg := config.DefaultConfig()
			ctx := context.Background()
			write := func(names string) {
				t.Helper()
				src := "__all__ = [" + names + "]\ndef clean(raw): return raw.strip()\ndef emit_metric(val): return val\n"
				if err := os.WriteFile(filepath.Join(root, "pkg", "helpers.py"), []byte(src), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			open := func() *watcher.IncrementalEngine {
				t.Helper()
				eng, err := watcher.NewIncrementalEngine(ctx, root, cfg, pipeline.IndexOptions{})
				if err != nil {
					t.Fatal(err)
				}
				return eng
			}
			write("'clean'")
			eng := open()
			if mode == "cold" {
				if err := eng.Close(); err != nil {
					t.Fatal(err)
				}
				eng = open()
			} else if _, err := eng.UpdateFile(ctx, "pkg/helpers.py"); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = eng.Close() }()
			for _, names := range []string{"'clean', 'emit_metric'", "'clean'"} {
				write(names)
				if _, err := eng.UpdateFile(ctx, "pkg/helpers.py"); err != nil {
					t.Fatal(err)
				}
				compareWithForcedIndex(t, root, cfg, eng.Graph())
			}
		})
	}
}

func TestIncrementalPythonAllTransitions(t *testing.T) {
	const clean = "['clean']"
	const dynamic = "list(('clean', 'emit_metric'))"
	for _, tc := range []struct {
		name, before, after string
	}{
		{"static to dynamic", clean, dynamic},
		{"dynamic to static", dynamic, clean},
		{"dynamic to empty", dynamic, "[]"},
		{"empty to dynamic", "[]", dynamic},
	} {
		for _, mode := range []string{"warm", "cold"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				root := createIncrementalRepoFixture(t)
				ctx := context.Background()
				cfg := config.DefaultConfig()
				const path = "pkg/helpers.py"
				const functions = "def clean(raw): return raw.strip()\ndef emit_metric(val): return val\n"
				write := func(exports string) {
					t.Helper()
					src := "__all__ = " + exports + "\n" + functions
					if err := os.WriteFile(filepath.Join(root, path), []byte(src), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				write(tc.before)
				open := func() *watcher.IncrementalEngine {
					t.Helper()
					eng, err := watcher.NewIncrementalEngine(ctx, root, cfg, pipeline.IndexOptions{})
					if err != nil {
						t.Fatal(err)
					}
					return eng
				}
				eng := open()
				if mode == "cold" {
					if err := eng.Close(); err != nil {
						t.Fatal(err)
					}
					eng = open()
				} else if _, err := eng.UpdateFile(ctx, path); err != nil {
					t.Fatal(err)
				}
				defer func() { _ = eng.Close() }()
				t.Run("before", func(t *testing.T) { compareWithForcedIndex(t, root, cfg, eng.Graph()) })
				write(tc.after)
				if _, err := eng.UpdateFile(ctx, path); err != nil {
					t.Fatal(err)
				}
				t.Run("after", func(t *testing.T) { compareWithForcedIndex(t, root, cfg, eng.Graph()) })
			})
		}
	}
}

func TestIncrementalPythonAllReexports(t *testing.T) {
	const shown = "['shown']"
	const both = "['shown', 'hidden']"
	for _, chain := range []string{"package", "cycle"} {
		for _, mode := range []string{"warm", "cold"} {
			t.Run(chain+"/"+mode, func(t *testing.T) {
				root := t.TempDir()
				ctx := context.Background()
				cfg := config.DefaultConfig()
				write := func(path, src string) {
					t.Helper()
					full := filepath.Join(root, path)
					if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(full, []byte(src), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				pkg, importer, prefix := "app", "app", ""
				steps := []string{both, shown}
				if chain == "cycle" {
					pkg, importer, prefix = "a", "b", "from u import *\n"
					write("b.py", "from a import *\n")
					steps = append(steps, "list(('shown', 'hidden'))")
				}
				path := pkg + "/m.py"
				writeModule := func(exports string) {
					t.Helper()
					write(path, prefix+"__all__ = "+exports+"\ndef shown(): pass\ndef hidden(): pass\n")
				}
				writeModule(shown)
				write(pkg+"/__init__.py", "from .m import *\n")
				write("u.py", "from "+importer+" import *\ndef run():\n    hidden()\n")
				open := func() *watcher.IncrementalEngine {
					t.Helper()
					eng, err := watcher.NewIncrementalEngine(ctx, root, cfg, pipeline.IndexOptions{})
					if err != nil {
						t.Fatal(err)
					}
					return eng
				}
				eng := open()
				if mode == "cold" {
					if err := eng.Close(); err != nil {
						t.Fatal(err)
					}
					eng = open()
				}
				defer func() { _ = eng.Close() }()
				if mode == "warm" {
					if _, err := eng.UpdateFile(ctx, path); err != nil {
						t.Fatal(err)
					}
				}
				for _, exports := range steps {
					t.Run(exports, func(t *testing.T) {
						writeModule(exports)
						if _, err := eng.UpdateFile(ctx, path); err != nil {
							t.Fatal(err)
						}
						compareWithForcedIndex(t, root, cfg, eng.Graph())
					})
				}
			})
		}
	}
}

func TestIncrementalPythonAllRemoval(t *testing.T) {
	for _, mode := range []string{"warm", "cold"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			ctx := context.Background()
			cfg := config.DefaultConfig()
			if err := os.Mkdir(filepath.Join(root, "app"), 0o755); err != nil {
				t.Fatal(err)
			}
			write := func(path, src string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(root, path), []byte(src), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			const path = "app/m.py"
			const exports = "__all__ = ['shown']\n"
			const functions = "def shown(): pass\ndef hidden(): pass\n"
			write(path, exports+functions)
			write("app/__init__.py", "from .m import *\n")
			write("u.py", "from app import *\ndef run():\n    hidden()\n")
			open := func() *watcher.IncrementalEngine {
				t.Helper()
				eng, err := watcher.NewIncrementalEngine(ctx, root, cfg, pipeline.IndexOptions{})
				if err != nil {
					t.Fatal(err)
				}
				return eng
			}
			eng := open()
			defer func() { _ = eng.Close() }()
			if mode == "warm" {
				if _, err := eng.UpdateFile(ctx, path); err != nil {
					t.Fatal(err)
				}
			}
			for _, step := range []struct{ name, src string }{
				{"remove", functions},
				{"add", exports + functions},
			} {
				t.Run(step.name, func(t *testing.T) {
					if mode == "cold" {
						if err := eng.Close(); err != nil {
							t.Fatal(err)
						}
						eng = open()
					}
					write(path, step.src)
					if _, err := eng.UpdateFile(ctx, path); err != nil {
						t.Fatal(err)
					}
					compareWithForcedIndex(t, root, cfg, eng.Graph())
				})
			}
		})
	}
}

func TestIncrementalPythonAllBodyOnly(t *testing.T) {
	root := createIncrementalRepoFixture(t)
	ctx := context.Background()
	const path = "pkg/helpers.py"
	write := func(body string) {
		t.Helper()
		src := "__all__ = ['clean']\ndef clean(raw):\n    return " + body + "\n"
		if err := os.WriteFile(filepath.Join(root, path), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("raw.strip()")
	eng, err := watcher.NewIncrementalEngine(ctx, root, config.DefaultConfig(), pipeline.IndexOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = eng.Close() }()
	if _, err := eng.UpdateFile(ctx, path); err != nil {
		t.Fatal(err)
	}
	write("raw.lower()")
	cs, err := eng.UpdateFile(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if !cs.BodyOnly || cs.DependentsUpdated != 0 {
		t.Fatalf("expected a body-only edit with no dependent updates, got %+v", cs)
	}
}

func TestDepTrackerReverseClosureAndEdgeCases(t *testing.T) {
	mustAddFile := func(g *graph.Graph, file string) graph.UID {
		t.Helper()
		uid, err := g.AddNode(graph.Node{Kind: graph.KindFile, Name: file, QName: file, File: file})
		if err != nil {
			t.Fatalf("AddNode(%q) failed: %v", file, err)
		}
		return uid
	}
	mustAddEdge := func(g *graph.Graph, src, tgt graph.UID, kind graph.EdgeKind) {
		t.Helper()
		tier := graph.TierQualifiedImport
		if kind == graph.EdgeContains {
			tier = graph.TierStructural
		}
		if err := g.AddEdge(graph.Edge{Source: src, Target: tgt, Kind: kind, Tier: tier}); err != nil {
			t.Fatalf("AddEdge(%s) failed: %v", kind, err)
		}
	}

	g := graph.New()
	uA := mustAddFile(g, "pkg/a.py")
	uB := mustAddFile(g, "pkg/b.py")
	uC := mustAddFile(g, "pkg/c.py")
	uD := mustAddFile(g, "pkg/d.py")
	uE := mustAddFile(g, "pkg/e.py")

	// Chain: e -> d -> c -> b -> a, plus diamond c -> e (via b and c) & type reference.
	mustAddEdge(g, uB, uA, graph.EdgeImports)
	mustAddEdge(g, uC, uB, graph.EdgeReferences)
	mustAddEdge(g, uD, uC, graph.EdgeCalls)
	mustAddEdge(g, uE, uD, graph.EdgeInherits)

	// Non-dependency CONTAINS edge must NOT be tracked as reverse dependency.
	uASym, err := g.AddNode(graph.Node{Kind: graph.KindFunction, Name: "fn", QName: "pkg.a::fn", File: "pkg/a.py", StartLine: 1})
	if err != nil {
		t.Fatalf("AddNode(fn) failed: %v", err)
	}
	mustAddEdge(g, uA, uASym, graph.EdgeContains)

	dt := watcher.NewDepTracker()
	g.View(func(v *graph.ReadView) {
		dt.RefreshFromView(v)
	})

	// 1-hop vs 2-hop vs 3-hop bound checks (plus path normalization).
	if got := dt.Dependents("pkg/a.py"); !slices.Equal(got, []string{"pkg/b.py"}) {
		t.Fatalf("Dependents(pkg/a.py) = %v, want [pkg/b.py]", got)
	}
	if got := dt.DependentsWithinHops("./pkg\\a.py", 1); !slices.Equal(got, []string{"pkg/b.py"}) {
		t.Fatalf("DependentsWithinHops(a, 1) = %v, want [pkg/b.py]", got)
	}
	if got := dt.DependentsWithinHops("pkg/a.py", 2); !slices.Equal(got, []string{"pkg/b.py", "pkg/c.py"}) {
		t.Fatalf("DependentsWithinHops(a, 2) = %v, want [pkg/b.py pkg/c.py]", got)
	}
	if got := dt.DependentsWithinHops("pkg/a.py", 0); got != nil {
		t.Fatalf("DependentsWithinHops(a, 0) = %v, want nil", got)
	}
	if got := dt.DependentsWithinHops("pkg/a.py", -1); got != nil {
		t.Fatalf("DependentsWithinHops(a, -1) = %v, want nil", got)
	}
	if got := dt.DependentsWithinHops("", 2); got != nil {
		t.Fatalf("DependentsWithinHops('', 2) = %v, want nil", got)
	}

	// Cycle safety + diamond deduplication: add a -> c and f -> b -> a, f -> c -> a.
	uF := mustAddFile(g, "pkg/f.py")
	mustAddEdge(g, uA, uC, graph.EdgeImports)
	mustAddEdge(g, uF, uB, graph.EdgeImports)
	mustAddEdge(g, uF, uC, graph.EdgeImports)
	g.View(func(v *graph.ReadView) {
		dt.UpdateFileOutgoing("pkg/a.py", v)
		dt.UpdateFileOutgoing("pkg/f.py", v)
	})
	if got := dt.DependentsWithinHops("pkg/a.py", 2); !slices.Equal(got, []string{"pkg/b.py", "pkg/c.py", "pkg/f.py"}) {
		t.Fatalf("cycle DependentsWithinHops(a, 2) = %v, want [pkg/b.py pkg/c.py pkg/f.py]", got)
	}
	if got := dt.DependentsWithinHops("pkg/b.py", 2); !slices.Equal(got, []string{"pkg/a.py", "pkg/c.py", "pkg/d.py", "pkg/f.py"}) {
		t.Fatalf("diamond+cycle DependentsWithinHops(b, 2) = %v, want [pkg/a.py pkg/c.py pkg/d.py pkg/f.py]", got)
	}

	// RemoveFile clears both incoming and outgoing entries cleanly.
	dt.RemoveFile("./pkg\\b.py")
	if got := dt.DependentsWithinHops("pkg/a.py", 2); got != nil {
		t.Fatalf("after RemoveFile(b), DependentsWithinHops(a, 2) = %v, want nil", got)
	}
	if got := dt.Dependents("pkg/c.py"); !slices.Equal(got, []string{"pkg/a.py", "pkg/d.py", "pkg/f.py"}) {
		t.Fatalf("after RemoveFile(b), Dependents(c) = %v, want [pkg/a.py pkg/d.py pkg/f.py]", got)
	}

	// UpdateFileOutgoing removes stale edges when a file drops its imports.
	g.RemoveFile("pkg/f.py")
	g.View(func(v *graph.ReadView) {
		dt.UpdateFileOutgoing("pkg/f.py", v)
	})
	if got := dt.Dependents("pkg/c.py"); !slices.Equal(got, []string{"pkg/a.py", "pkg/d.py"}) {
		t.Fatalf("after clearing f outgoing, Dependents(c) = %v, want [pkg/a.py pkg/d.py]", got)
	}

	// CallSiteDependents matches bare, dot-qualified, and :: lookup keys as well as CalleeExpr.
	if err := g.AddCallSite(graph.CallSite{
		Caller: uC, File: "pkg/c.py", Line: 10, CalleeExpr: "wrapper", LookupKey: "emit_metric",
		Status: graph.CallStatusUnresolved, Tier: graph.TierUnresolved,
	}); err != nil {
		t.Fatalf("AddCallSite(bare) failed: %v", err)
	}
	if err := g.AddCallSite(graph.CallSite{
		Caller: uD, File: "pkg/d.py", Line: 12, CalleeExpr: "<unknown>", LookupKey: "pkg.a.build_ctx",
		Status: graph.CallStatusUnresolved, Tier: graph.TierUnresolved,
	}); err != nil {
		t.Fatalf("AddCallSite(dot) failed: %v", err)
	}
	if err := g.AddCallSite(graph.CallSite{
		Caller: uE, File: "pkg/e.py", Line: 14, CalleeExpr: "other", LookupKey: "pkg.a::load_cfg",
		Status: graph.CallStatusUnresolved, Tier: graph.TierUnresolved,
	}); err != nil {
		t.Fatalf("AddCallSite(double-colon) failed: %v", err)
	}
	g.View(func(v *graph.ReadView) {
		got := dt.CallSiteDependents(v, "./pkg\\c.py", []string{"emit_metric", "build_ctx", "load_cfg"})
		want := []string{"pkg/d.py", "pkg/e.py"}
		if !slices.Equal(got, want) {
			t.Fatalf("CallSiteDependents = %v, want %v", got, want)
		}
	})
}

func TestIncrementalEngineTwoHopImportTypeAndDeleteClosure(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"pkg/leaf.py": `class Value:
    pass

def compute(x: Value) -> Value:
    return x
`,
		"pkg/alt.py": `def alt_compute(x: str) -> str:
    return x
`,
		"pkg/mid.py": `from .leaf import Value, compute

def wrap(x: Value) -> Value:
    return compute(x)
`,
		"pkg/top.py": `from .mid import wrap

def run(x):
    return wrap(x)
`,
		"pkg/far.py": `from .top import run

def entry(x):
    return run(x)
`,
	}
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("MkdirAll failed: %v", err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("WriteFile failed: %v", err)
		}
	}

	cfg := config.DefaultConfig()
	cfg.Workers = 2
	eng, err := watcher.NewIncrementalEngine(context.Background(), root, cfg, pipeline.IndexOptions{})
	if err != nil {
		t.Fatalf("NewIncrementalEngine failed: %v", err)
	}
	defer func() { _ = eng.Close() }()

	// 1. Cold-start import-only edit in mid.py (oldPF == nil) -> propagates to top.py (1-hop) and far.py (2-hop).
	midAbs := filepath.Join(root, "pkg", "mid.py")
	if err := os.WriteFile(midAbs, []byte(`from .alt import alt_compute

def wrap(x: Value) -> Value:
    return alt_compute(x)
`), 0o600); err != nil {
		t.Fatal(err)
	}
	csImportCold, err := eng.UpdateFile(context.Background(), "pkg/mid.py")
	if err != nil {
		t.Fatalf("UpdateFile(import edit cold) failed: %v", err)
	}
	if csImportCold.BodyOnly {
		t.Fatalf("expected BodyOnly=false for cold import-only edit, got %+v", csImportCold)
	}
	wantMid := []string{"pkg/mid.py", "pkg/far.py", "pkg/top.py"}
	if !slices.Equal(csImportCold.ReResolvedFiles, wantMid) {
		t.Fatalf("cold import edit ReResolvedFiles = %v, want %v", csImportCold.ReResolvedFiles, wantMid)
	}

	// 2. Cached import-only edit in mid.py switching back to .leaf -> still propagates 1-to-2 hops.
	if err := os.WriteFile(midAbs, []byte(`from .leaf import Value, compute

def wrap(x: Value) -> Value:
    return compute(x)
`), 0o600); err != nil {
		t.Fatal(err)
	}
	csImportCached, err := eng.UpdateFile(context.Background(), "pkg/mid.py")
	if err != nil {
		t.Fatalf("UpdateFile(import edit cached) failed: %v", err)
	}
	if csImportCached.BodyOnly {
		t.Fatalf("expected BodyOnly=false for cached import-only edit, got %+v", csImportCached)
	}
	if !slices.Equal(csImportCached.ReResolvedFiles, wantMid) {
		t.Fatalf("cached import edit ReResolvedFiles = %v, want %v", csImportCached.ReResolvedFiles, wantMid)
	}

	// 3. Type/signature edit in leaf.py -> 1-hop mid.py and 2-hop top.py re-resolved; 3-hop far.py excluded.
	leafAbs := filepath.Join(root, "pkg", "leaf.py")
	if err := os.WriteFile(leafAbs, []byte(`class Value:
    pass

def compute(x: Value, scale: int = 1) -> Value:
    return x
`), 0o600); err != nil {
		t.Fatal(err)
	}
	csType, err := eng.UpdateFile(context.Background(), "pkg/leaf.py")
	if err != nil {
		t.Fatalf("UpdateFile(type edit) failed: %v", err)
	}
	if csType.BodyOnly {
		t.Fatalf("expected BodyOnly=false for signature edit, got %+v", csType)
	}
	wantType := []string{"pkg/leaf.py", "pkg/mid.py", "pkg/top.py"}
	if !slices.Equal(csType.ReResolvedFiles, wantType) {
		t.Fatalf("type edit ReResolvedFiles = %v, want %v", csType.ReResolvedFiles, wantType)
	}

	// 4. Delete leaf.py -> 1-hop mid.py and 2-hop top.py re-resolved; 3-hop far.py excluded.
	if err := os.Remove(leafAbs); err != nil {
		t.Fatal(err)
	}
	csDel, err := eng.RemoveFile(context.Background(), "pkg/leaf.py")
	if err != nil {
		t.Fatalf("RemoveFile(leaf.py) failed: %v", err)
	}
	wantDel := []string{"pkg/mid.py", "pkg/top.py"}
	if !slices.Equal(csDel.ReResolvedFiles, wantDel) {
		t.Fatalf("delete ReResolvedFiles = %v, want %v", csDel.ReResolvedFiles, wantDel)
	}
}
