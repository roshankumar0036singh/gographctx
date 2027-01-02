package lang_test

import (
	"context"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	parserlang "github.com/roshankumar0036singh/gographctx/internal/parser/lang"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
	"github.com/roshankumar0036singh/gographctx/internal/resolver"
	resolverlang "github.com/roshankumar0036singh/gographctx/internal/resolver/lang"
)

// TestCSharpAwaitUserTaskLookAlike checks that a repository's own generic type
// named Task<T> is not unwrapped like System.Threading.Tasks.Task<T>.
func TestCSharpAwaitUserTaskLookAlike(t *testing.T) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	reg := parser.NewRegistry()
	if _, err := parserlang.RegisterCSharp(reg, mgr); err != nil {
		t.Fatal(err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatal(err)
	}
	src := `
namespace App {
  class Task<T> { public void Save() {} }
  class User { public void Save() {} }
  class Repo {
    public Task<User> GetUserAsync() { return null; }
    public async System.Threading.Tasks.Task Run() {
      var u = await GetUserAsync();
      u.Save();
    }
  }
}
`
	batch, err := coord.ParseFiles(context.Background(), []parser.FileInput{{Path: "A.cs", Source: []byte(src)}})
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
	rr.MustRegister(resolverlang.NewCSharpResolver())
	g.View(func(v *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: v, NameIndex: batch.NameIndex}
		rc.IndexFiles(batch.Files)
		for _, pf := range batch.Files {
			fr, err := rr.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range fr.Resolved {
				if c.TargetQName == "App::User::Save" {
					t.Errorf("user-declared Task<User> was unwrapped to User: %+v", c)
				}
			}
			tm, _ := resolverlang.NewCSharpResolver().InferTypes(context.Background(), pf, rc)
			for k, val := range tm {
				if k == "App::Repo::Run::u" {
					t.Logf("u typed as %s", val.Name)
					if val.Name == "User" {
						t.Errorf("u should keep the user-declared Task type, got %s", val.Name)
					}
				}
			}
		}
	})
}
