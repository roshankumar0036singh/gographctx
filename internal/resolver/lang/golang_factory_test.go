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

func TestGoQualifiedFactoryReturnTypes(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.test/shop\n\ngo 1.22\n"), 0600); err != nil {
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
		{Path: "inner/item.go", Source: []byte("package inner\ntype Item struct{}\nfunc (Item) Work() {}\n")},
		{Path: "wrong/item.go", Source: []byte("package wrong\ntype Item struct{}\nfunc (Item) Work() {}\n")},
		{Path: "factory/factory.go", Source: []byte(`package factory
 import actual "example.test/shop/inner"
 type Product struct{}
 func (Product) Work() {}
 func Open() *Product { return &Product{} }
 func Make() *actual.Item { return &actual.Item{} }
 func Pair() (error, *actual.Item) { return nil, &actual.Item{} }
 `)},
		{Path: "cmd/app/main.go", Source: []byte(`package main
 import (
   "example.test/shop/factory"
   actual "example.test/shop/wrong"
 )
 type Local struct{}
 func (Local) Work() {}
 func Open() *Local { return &Local{} }
 func Run() {
   a := factory.Open()
   a.Work()
   b := factory.Make()
   b.Work()
   _, c := factory.Pair()
   c.Work()
   d := actual.Item{}
   d.Work()
   e := Open()
   e.Work()
 }
 type LocalFactory struct{}
 func (LocalFactory) Open() *Local { return &Local{} }
 func Shadow(factory LocalFactory) {
   x := factory.Open()
   x.Work()
 }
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
	rr := resolver.NewRegistry()
	rr.MustRegister(resolverlang.NewGoResolver())
	g.View(func(v *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: v, NameIndex: batch.NameIndex, RepoRoot: repo}
		rc.IndexFiles(batch.Files)
		for _, pf := range batch.Files {
			if pf.Path != "cmd/app/main.go" {
				continue
			}
			fr, err := rr.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatal(err)
			}
			want := map[uint32]string{11: "factory::Product::Work", 13: "inner::Item::Work", 15: "inner::Item::Work", 17: "wrong::Item::Work", 19: "cmd/app::Local::Work", 25: "cmd/app::Local::Work"}
			for _, call := range fr.Resolved {
				if target, ok := want[call.Line]; ok {
					if call.TargetQName != target || call.EdgeKind != graph.EdgeCalls {
						t.Errorf("line %d want %s, got %+v", call.Line, target, call)
					}
					delete(want, call.Line)
				}
			}
			if len(want) > 0 {
				t.Errorf("missing %+v; resolved=%+v unresolved=%+v", want, fr.Resolved, fr.Unresolved)
			}
		}
	})
}
