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

func TestGoRootModuleReceiverResolution(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.test/module\n\ngo 1.22\n"), 0600); err != nil {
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
		{Path: "command.go", Source: []byte("package toolkit\ntype Command struct{}\nfunc (Command) Run() {}\n")},
		{Path: "command_test.go", Source: []byte("package toolkit_test\nfunc Helper() {}\n")},
		{Path: "other/command.go", Source: []byte("package toolkit\ntype Command struct{}\nfunc (Command) Run() {}\n")},
		{Path: "doc/doc.go", Source: []byte("package doc\nimport root \"example.test/module\"\nfunc Execute(c root.Command) { c.Run() }\n")},
		{Path: "doc/implicit.go", Source: []byte("package doc\nimport \"example.test/module\"\nfunc Implicit(c toolkit.Command) { c.Run() }\n")},
	})
	if err != nil || batch.HasErrors() {
		t.Fatalf("parse: %v, %v", err, batch.Errors)
	}
	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatal(err)
		}
	}
	rr := resolver.NewRegistry()
	rr.MustRegister(resolverlang.NewGoResolver())
	g.View(func(view *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: view, NameIndex: batch.NameIndex, RepoRoot: repo}
		rc.IndexFiles(batch.Files)
		for _, pf := range batch.Files {
			if pf.Path != "doc/doc.go" && pf.Path != "doc/implicit.go" {
				continue
			}
			fr, err := rr.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatal(err)
			}
			wantAlias := "root"
			if pf.Path == "doc/implicit.go" {
				wantAlias = "toolkit"
			}
			if len(fr.Imports) != 1 || fr.Imports[0].Alias != wantAlias || fr.Imports[0].TargetPackage != "toolkit" || fr.Imports[0].TargetFile != "command.go" || fr.Imports[0].IsExternal {
				t.Fatalf("incorrect root import: %+v", fr.Imports)
			}
			if len(fr.Resolved) != 1 || fr.Resolved[0].TargetQName != "toolkit::Command::Run" || len(fr.Unresolved) != 0 {
				t.Fatalf("incorrect root receiver: resolved=%+v unresolved=%+v", fr.Resolved, fr.Unresolved)
			}
		}
	})
}
