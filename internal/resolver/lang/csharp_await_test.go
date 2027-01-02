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

// TestCSharpAwaitTaskUnwrap covers #144 Track A: awaiting Task<T>, ValueTask<T>
// and ConfigureAwait results yields T, while a non-awaited task keeps its own type.
func TestCSharpAwaitTaskUnwrap(t *testing.T) {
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
using System.Threading.Tasks;
namespace App {
  class User { public void Save() {} public Task<User> NextAsync() { return null; } }
  class Repo {
    public Task<User> GetUserAsync() { return null; }
    public ValueTask<User> GetVAsync() { return default; }
    public Task GetDoneAsync() { return null; }
    public async Task Run(Repo repo) {
      var u = await GetUserAsync();
      u.Save();
      var c = await GetUserAsync().ConfigureAwait(false);
      c.Save();
      User e = await GetUserAsync();
      e.Save();
      var n = GetUserAsync();
      n.Save();
      (await GetUserAsync()).Save();
      var w = await GetVAsync();
      w.Save();
      var d = await GetDoneAsync();
      (await GetUserAsync()).NextAsync();
      var q = await repo.GetUserAsync();
      q.Save();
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

	// Line numbers refer to src above (line 1 is empty).
	wantResolved := map[uint32]string{
		11: "App::User::Save",      // var u = await GetUserAsync()
		13: "App::User::Save",      // var c = await GetUserAsync().ConfigureAwait(false)
		15: "App::User::Save",      // explicitly typed User e
		18: "App::User::Save",      // (await GetUserAsync()).Save()
		20: "App::User::Save",      // var w = await GetVAsync() (ValueTask<User>)
		22: "App::User::NextAsync", // (await GetUserAsync()).NextAsync()
		24: "App::User::Save",      // var q = await repo.GetUserAsync()
	}
	wantNotUser := map[uint32]string{
		17: "n.Save", // var n = GetUserAsync() is a Task<User>, not a User
	}

	g.View(func(v *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: v, NameIndex: batch.NameIndex}
		rc.IndexFiles(batch.Files)
		for _, pf := range batch.Files {
			fr, err := rr.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatal(err)
			}
			for line, target := range wantResolved {
				ok := false
				for _, c := range fr.Resolved {
					if c.Line == line && c.TargetQName == target {
						ok = true
					}
				}
				if !ok {
					t.Errorf("line %d: want %s; resolved=%+v unresolved=%+v", line, target, fr.Resolved, fr.Unresolved)
				}
			}
			for line, expr := range wantNotUser {
				for _, c := range fr.Resolved {
					if c.Line == line && c.TargetQName == "App::User::Save" {
						t.Errorf("line %d (%s): non-awaited task must not resolve to User.Save: %+v", line, expr, c)
					}
				}
			}
			for _, lv := range pf.LocalVars {
				if lv.Name == "u" && lv.DestructuredProp != "await" {
					t.Errorf("awaited local u not marked: %+v", lv)
				}
				if lv.Name == "n" && lv.DestructuredProp == "await" {
					t.Errorf("non-awaited local n marked as awaited: %+v", lv)
				}
			}
		}
	})
}
