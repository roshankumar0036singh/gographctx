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

func TestRustResolverCargoWorkspaceCrates(t *testing.T) {
	repoDir := t.TempDir()
	for path, body := range map[string]string{
		"Cargo.toml":                "[workspace]\nmembers = [\n  \"crates/*\", # libraries\n  \"app\",\n]\n",
		"crates/my-core/Cargo.toml": "[package]\nname = \"my-core\"\n",
		"app/Cargo.toml":            "[package]\nname = \"app\"\n",
	} {
		full := filepath.Join(repoDir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	reg := parser.NewRegistry()
	if _, err := parserlang.RegisterRust(reg, mgr); err != nil {
		t.Fatal(err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatal(err)
	}
	batch, err := coord.ParseFiles(context.Background(), []parser.FileInput{
		{Path: "crates/my-core/src/lib.rs", Source: []byte("pub mod client;\npub use crate::client::Client;\n")},
		{Path: "crates/my-core/src/client.rs", Source: []byte("pub struct Client;\nimpl Client {\n    pub fn new() -> Self { Client }\n    pub fn send(&self) {}\n}\n")},
		{Path: "app/src/main.rs", Source: []byte("use my_core::Client;\nuse other_core::Thing;\n\nfn main() {\n    let c = Client::new();\n    c.send();\n    Thing::new();\n}\n")},
	})
	if err != nil || len(batch.Errors) > 0 {
		t.Fatalf("ParseFiles failed: err=%v errs=%v", err, batch.Errors)
	}

	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatal(err)
		}
	}
	resReg := resolver.NewRegistry()
	resReg.MustRegister(resolverlang.NewRustResolver())

	targets := map[string]bool{}
	external := map[string]bool{}
	g.View(func(view *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: view, NameIndex: batch.NameIndex, RepoRoot: repoDir}
		rc.IndexFiles(batch.Files)
		for _, pf := range batch.Files {
			fr, err := resReg.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatal(err)
			}
			if pf.Path != "app/src/main.rs" {
				continue
			}
			for _, c := range fr.Resolved {
				targets[c.TargetQName] = true
			}
			imports, err := resolverlang.NewRustResolver().ResolveImports(context.Background(), pf, rc)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range imports {
				external[imp.ImportPath] = imp.IsExternal
			}
		}
	})

	if external["my_core"] || !external["other_core"] {
		t.Errorf("external flags: %v", external)
	}
	for _, want := range []string{"crates::my-core::src::client::Client::new", "crates::my-core::src::client::Client::send"} {
		if !targets[want] {
			t.Errorf("missing call target %s, got %v", want, targets)
		}
	}
	for got := range targets {
		if got == "other_core::Thing::new" {
			t.Errorf("unrelated crate resolved: %s", got)
		}
	}
}

func registerRustCorpus(reg *parser.Registry, mgr *treesitter.Manager) error {
	_, err := parserlang.RegisterRust(reg, mgr)
	return err
}

func TestRustResolverWorkspaceCrateEdges(t *testing.T) {
	files := map[string]string{
		"core/src/lib.rs":   "pub mod shape;\npub mod util;\npub use crate::shape::Square;\n",
		"core/src/shape.rs": "pub struct Square;\nimpl Square {\n    pub fn new() -> Self { Square }\n}\n",
		"core/src/util.rs":  "use crate::shape::Square;\n\npub fn measure(_s: &Square) {}\n\npub fn build() {\n    let s = crate::shape::Square::new();\n    measure(&s);\n}\n",
		"app/src/main.rs":   "use my_core::Square;\nuse my_core::util::measure;\n\nfn main() {\n    let s = Square::new();\n    measure(&s);\n    my_core::util::build();\n}\n",
	}
	repoDir := t.TempDir()
	for path, body := range map[string]string{
		"Cargo.toml":      "[workspace]\nmembers = [\"core\", \"app\"]\n",
		"core/Cargo.toml": "[package]\nname = \"my-core\"\n",
		"app/Cargo.toml":  "[package]\nname = \"app\"\n",
	} {
		full := filepath.Join(repoDir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	calls, _ := resolveCorpus(t, repoDir, resolverlang.NewRustResolver(), registerRustCorpus, files)
	wantEdges(t, calls,
		"core::src::util::build -> core::src::shape::Square::new",
		"core::src::util::build -> core::src::util::measure",
		"app::src::main::main -> core::src::shape::Square::new",
		"app::src::main::main -> core::src::util::measure",
		"app::src::main::main -> core::src::util::build",
	)
}
