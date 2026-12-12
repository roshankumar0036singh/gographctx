package lang_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	parserlang "github.com/roshankumar0036singh/gographctx/internal/parser/lang"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
	"github.com/roshankumar0036singh/gographctx/internal/resolver"
	resolverlang "github.com/roshankumar0036singh/gographctx/internal/resolver/lang"
)

func TestGoPromotedMethodDeclarationImports(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.test/shop\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	reg := parser.NewRegistry()
	if _, err := parserlang.RegisterGo(reg, mgr); err != nil {
		t.Fatal(err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatal(err)
	}
	batch, err := coord.ParseFiles(context.Background(), []parser.FileInput{
		{Path: "inner/base.go", Source: []byte("package inner\ntype Base struct{}\nfunc (Base) Work() {}\n")},
		{Path: "wrong/base.go", Source: []byte("package wrong\ntype Base struct{}\nfunc (Base) Work() {}\n")},
		{Path: "outer/mid.go", Source: []byte(`package outer
import actual "example.test/shop/inner"
type Mid struct { actual.Base }
`)},
		{Path: "outer/wrapper.go", Source: []byte("package outer\ntype Wrapper struct { Mid }\n")},
		{Path: "cmd/app/alias.go", Source: []byte(`package main
import (
    "example.test/shop/outer"
    actual "example.test/shop/wrong"
)
func AliasCollision(w outer.Wrapper, other actual.Base) {
    w.Work()
    other.Work()
}
`)},
		{Path: "cmd/app/local.go", Source: []byte(`package main
import "example.test/shop/outer"
type Wrapper struct{}
func (Wrapper) Work() {}
func LocalCollision(w outer.Wrapper) { w.Work() }
`)},
		{Path: "cmd/app/without.go", Source: []byte(`package main
import "example.test/shop/outer"
func WithoutBaseImport(w outer.Wrapper) { w.Work() }
`)},
	})
	if err != nil || batch.HasErrors() {
		t.Fatalf("parse: %v %v", err, batch.Errors)
	}
	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatal(err)
		}
	}
	resReg := resolver.NewRegistry()
	resReg.MustRegister(resolverlang.NewGoResolver())
	want := map[string][]string{
		"cmd/app/alias.go":   {"inner::Base::Work", "wrong::Base::Work"},
		"cmd/app/local.go":   {"inner::Base::Work"},
		"cmd/app/without.go": {"inner::Base::Work"},
	}
	check := func(t *testing.T, indexed bool) {
		g.View(func(view *graph.ReadView) {
			rc := &resolver.ResolutionContext{View: view, NameIndex: batch.NameIndex, RepoRoot: repo}
			if indexed {
				rc.IndexFiles(batch.Files)
			}
			for _, pf := range batch.Files {
				targets, ok := want[pf.Path]
				if !ok {
					continue
				}
				t.Run(pf.Path, func(t *testing.T) {
					fr, err := resReg.ResolveFile(context.Background(), pf, rc)
					if err != nil {
						t.Fatal(err)
					}
					if len(fr.Resolved) != len(targets) || len(fr.Unresolved) != 0 {
						t.Fatalf("resolved=%+v unresolved=%+v", fr.Resolved, fr.Unresolved)
					}
					for i, target := range targets {
						call := fr.Resolved[i]
						if call.TargetQName != target || call.Tier != resolver.TierReceiverType || call.EdgeKind != graph.EdgeCalls {
							t.Errorf("call %d: want %s receiver tier, got %+v", i, target, call)
						}
					}
				})
			}
		})
	}
	t.Run("warm", func(t *testing.T) { check(t, true) })

	// Without the declaration cache or a proven INHERITS edge, the caller's
	// conflicting alias must not produce a confident call.
	g.View(func(view *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: view, NameIndex: batch.NameIndex, RepoRoot: repo}
		for _, pf := range batch.Files {
			if pf.Path != "cmd/app/alias.go" {
				continue
			}
			fr, err := resReg.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatal(err)
			}
			if len(fr.Resolved) != 1 || fr.Resolved[0].TargetQName != "wrong::Base::Work" || len(fr.Unresolved) != 1 || fr.Unresolved[0].CalleeExpr != "w.Work" {
				t.Fatalf("expected only other.Work resolved, got %+v / %+v", fr.Resolved, fr.Unresolved)
			}
		}
	})

	// Materialize the existing link resolver's qualified INHERITS edge,
	// as in a finalized graph loaded by the incremental watcher.
	var edges []graph.Edge
	g.View(func(view *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: view, NameIndex: batch.NameIndex, RepoRoot: repo}
		rc.IndexFiles(batch.Files)
		for _, pf := range batch.Files {
			if pf.Path != "outer/mid.go" {
				continue
			}
			fr, err := resReg.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatal(err)
			}
			for _, link := range fr.Links {
				if link.Kind == graph.EdgeInherits {
					edges = append(edges, graph.Edge{Source: link.SourceUID, Target: link.TargetUID, Kind: link.Kind, Tier: link.Tier, Label: link.Method})
				}
			}
		}
	})
	if len(edges) != 1 {
		t.Fatalf("expected one qualified inheritance link, got %+v", edges)
	}
	for _, edge := range edges {
		if err := g.AddEdge(edge); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("cold_with_inherits", func(t *testing.T) { check(t, false) })
}
