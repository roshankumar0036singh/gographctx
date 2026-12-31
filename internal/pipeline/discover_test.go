package pipeline_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/config"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	parserlang "github.com/roshankumar0036singh/gographctx/internal/parser/lang"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
	"github.com/roshankumar0036singh/gographctx/internal/pipeline"
)

func TestDiscoverFilesMixedLanguagesIgnoresAndDeterminism(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		".ggctxignore":               "*.gen.go\nignored_dir/\n!sub/keep.py\n",
		".gitignore":                 "*.tmp.js\n",
		"README.md":                  "# docs\n",
		"cmd/app/main.go":            "package main\nfunc main() {}\n",
		"internal/types.gen.go":      "package internal\n",
		"ignored_dir/skip.py":        "x = 1\n",
		"pkg/service.py":             "def run(): pass\n",
		"sub/.ggctxignore":           "secret.ts\n",
		"sub/keep.py":                "x = 2\n",
		"sub/secret.ts":              "export const k = 1;\n",
		"web/app.tsx":                "export function App() { return null; }\n",
		"web/temp.tmp.js":            "var a = 1;\n",
		"node_modules/dep/index.js":  "module.exports = {};\n",
		"crates/core/src/lib.rs":     "pub fn ping() {}\n",
		"jvm/src/com/acme/Main.java": "package com.acme; class Main {}\n",
		"app/Program.cs":             "class Program {}",
		"app/obj/Debug/Generated.cs": "class Generated {}",
		"app/bin/Temp.CS":            "class Temp {}",
		"app/bin/tool.py":            "print(1)",
		"scripts/run.sh":             "echo hi\n",
	}
	for rel, body := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("MkdirAll(%q) failed: %v", full, err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatalf("WriteFile(%q) failed: %v", full, err)
		}
	}

	cfg := config.DefaultConfig()
	res, err := pipeline.DiscoverFiles(context.Background(), root, cfg, nil)
	if err != nil {
		t.Fatalf("DiscoverFiles failed: %v", err)
	}

	var rels []string
	for _, f := range res.Files {
		rels = append(rels, f.RelPath)
	}

	wantRels := []string{
		"app/Program.cs", "app/bin/tool.py",
		"cmd/app/main.go",
		"crates/core/src/lib.rs",
		"jvm/src/com/acme/Main.java",
		"pkg/service.py",
		"sub/keep.py",
		"web/app.tsx",
	}
	if !slices.Equal(rels, wantRels) {
		t.Fatalf("discovered files = %v, want %v (stats=%+v)", rels, wantRels, res.Stats)
	}
	if res.Stats.MatchedFiles != len(wantRels) {
		t.Fatalf("MatchedFiles = %d, want %d", res.Stats.MatchedFiles, len(wantRels))
	}
	if res.Stats.IgnoredFiles < 3 || res.Stats.IgnoredDirs < 2 {
		t.Fatalf("expected ignored counts recorded, got %+v", res.Stats)
	}
	if res.Stats.UnsupportedFiles < 2 { // README.md, scripts/run.sh
		t.Fatalf("expected unsupported counts >= 2, got %+v", res.Stats)
	}
	if res.Stats.CountByLang["csharp"] != 1 || res.Stats.CountByLang["python"] != 3 || res.Stats.CountByLang["tsx"] != 1 {
		t.Fatalf("unexpected CountByLang: %+v", res.Stats.CountByLang)
	}

	// Verify language filtering respects cfg.Languages allow-list.
	goOnly := config.DefaultConfig()
	goOnly.Languages = []string{"go"}
	goRes, err := pipeline.DiscoverFiles(context.Background(), root, goOnly, nil)
	if err != nil {
		t.Fatalf("DiscoverFiles(goOnly) failed: %v", err)
	}
	if len(goRes.Files) != 1 || goRes.Files[0].RelPath != "cmd/app/main.go" {
		t.Fatalf("expected only cmd/app/main.go for goOnly, got %+v", goRes.Files)
	}
}

func TestDiscoverFilesSymlinkHandling(t *testing.T) {
	root := t.TempDir()
	realDir := filepath.Join(root, "real")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(realDir, "mod.go"), []byte("package real\n"), 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	linkFile := filepath.Join(root, "alias.go")
	if err := os.Symlink(filepath.Join(realDir, "mod.go"), linkFile); err != nil {
		t.Skipf("symlinks not permitted in test environment: %v", err)
	}
	// Add a circular symlink directory to ensure cycle protection holds.
	loopDir := filepath.Join(realDir, "loop")
	if err := os.Symlink(realDir, loopDir); err != nil {
		t.Skipf("directory symlinks not permitted in test environment: %v", err)
	}

	cfg := config.DefaultConfig()
	cfg.FollowSymlinks = false
	skipRes, err := pipeline.DiscoverFiles(context.Background(), root, cfg, nil)
	if err != nil {
		t.Fatalf("DiscoverFiles(FollowSymlinks=false) failed: %v", err)
	}
	if skipRes.Stats.SymlinksSkipped != 2 {
		t.Fatalf("expected 2 symlinks skipped, got %+v", skipRes.Stats)
	}

	cfg.FollowSymlinks = true
	followRes, err := pipeline.DiscoverFiles(context.Background(), root, cfg, nil)
	if err != nil {
		t.Fatalf("DiscoverFiles(FollowSymlinks=true) failed: %v", err)
	}
	if followRes.Stats.MatchedFiles != 2 || followRes.Stats.SymlinksSkipped != 1 {
		t.Fatalf("expected 2 matched files and 1 circular loop skipped, got files=%+v stats=%+v", followRes.Files, followRes.Stats)
	}
}

func TestCSharpDiscoveryRequiresExtractorForIndexing(t *testing.T) {
	if _, ok := pipeline.DetectLanguage("Program.cs", &parser.Registry{}); ok {
		t.Fatal("discovery returned C# to an indexer without a C# extractor")
	}
}

func TestDiscoverFilesRubyAndCustomRegistry(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"main.go":              "package main\nfunc main() {}\n",
		"app.rb":               "class App; end\n",
		"Program.cs":           "class Program {}\n",
		"script.py":            "def run(): pass\n",
		".bundle/config.rb":    "BUNDLE = 1\n",
		"vendor/bundle/gem.rb": "module Gem; end\n",
	}
	for rel, body := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("MkdirAll(%q): %v", full, err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatalf("WriteFile(%q): %v", full, err)
		}
	}

	// Default discovery (nil registry) detects all four languages and ignores .bundle/ and vendor/.
	cfg := config.DefaultConfig()
	allRes, err := pipeline.DiscoverFiles(context.Background(), root, cfg, nil)
	if err != nil {
		t.Fatalf("DiscoverFiles(nil) failed: %v", err)
	}
	if allRes.Stats.CountByLang["ruby"] != 1 {
		t.Fatalf("CountByLang[ruby] = %d, want 1", allRes.Stats.CountByLang["ruby"])
	}
	if allRes.Stats.MatchedFiles != 4 {
		t.Fatalf("MatchedFiles = %d, want 4 (files=%+v)", allRes.Stats.MatchedFiles, allRes.Files)
	}

	// Partial custom registry with only Go must cleanly skip .rb, .cs, and .py.
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	goOnlyReg := parser.NewRegistry()
	if _, err := parserlang.RegisterGo(goOnlyReg, mgr); err != nil {
		t.Fatalf("RegisterGo: %v", err)
	}
	partialRes, err := pipeline.DiscoverFiles(context.Background(), root, cfg, goOnlyReg)
	if err != nil {
		t.Fatalf("DiscoverFiles(partial) failed: %v", err)
	}
	if partialRes.Stats.MatchedFiles != 1 || partialRes.Files[0].RelPath != "main.go" {
		t.Fatalf("expected only main.go for Go-only registry, got %+v", partialRes.Files)
	}
}

func TestDiscoverFilesMutualSymlinkCyclesAndBrokenLinks(t *testing.T) {
	root := t.TempDir()
	dirA := filepath.Join(root, "a")
	dirB := filepath.Join(root, "b")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatalf("MkdirAll(a) failed: %v", err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatalf("MkdirAll(b) failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dirA, "a.go"), []byte("package a\n"), 0o600); err != nil {
		t.Fatalf("WriteFile(a.go) failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "b.go"), []byte("package b\n"), 0o600); err != nil {
		t.Fatalf("WriteFile(b.go) failed: %v", err)
	}

	if err := os.Symlink(dirB, filepath.Join(dirA, "to_b")); err != nil {
		t.Skipf("directory symlinks not permitted in test environment: %v", err)
	}
	if err := os.Symlink(dirA, filepath.Join(dirB, "to_a")); err != nil {
		t.Skipf("directory symlinks not permitted in test environment: %v", err)
	}
	if err := os.Symlink(filepath.Join(root, "does_not_exist.go"), filepath.Join(root, "broken.go")); err != nil {
		t.Skipf("file symlinks not permitted in test environment: %v", err)
	}

	cfg := config.DefaultConfig()
	cfg.FollowSymlinks = false
	skipRes, err := pipeline.DiscoverFiles(context.Background(), root, cfg, nil)
	if err != nil {
		t.Fatalf("DiscoverFiles(FollowSymlinks=false) failed: %v", err)
	}
	if skipRes.Stats.MatchedFiles != 2 || skipRes.Stats.SymlinksSkipped != 3 {
		t.Fatalf("expected 2 matched and 3 skipped when FollowSymlinks=false, got files=%+v stats=%+v", skipRes.Files, skipRes.Stats)
	}

	cfg.FollowSymlinks = true
	followRes, err := pipeline.DiscoverFiles(context.Background(), root, cfg, nil)
	if err != nil {
		t.Fatalf("DiscoverFiles(FollowSymlinks=true) failed: %v", err)
	}
	if followRes.Stats.MatchedFiles < 2 || followRes.Stats.SymlinksSkipped != 3 {
		t.Fatalf("expected >=2 matched and 3 skipped (2 cycles + 1 broken) when FollowSymlinks=true, got files=%+v stats=%+v", followRes.Files, followRes.Stats)
	}
}

func TestDiscoverFilesPermissionErrors(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("chmod 0000 does not restrict owner reads on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root bypasses filesystem permission checks")
	}

	root := t.TempDir()
	unreadableFile := filepath.Join(root, "secret.go")
	if err := os.WriteFile(unreadableFile, []byte("package secret\n"), 0o000); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadableFile, 0o600) })

	cfg := config.DefaultConfig()
	res, err := pipeline.DiscoverFiles(context.Background(), root, cfg, nil)
	if err != nil {
		t.Fatalf("DiscoverFiles with unreadable file failed: %v", err)
	}
	if res.Stats.MatchedFiles != 1 || res.Files[0].RelPath != "secret.go" {
		t.Fatalf("expected secret.go to be discovered via stat, got %+v", res.Files)
	}

	lockedDir := filepath.Join(root, "locked")
	if err := os.MkdirAll(lockedDir, 0o755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	if err := os.Chmod(lockedDir, 0o000); err != nil {
		t.Fatalf("Chmod failed: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(lockedDir, 0o755) })

	if _, err := pipeline.DiscoverFiles(context.Background(), root, cfg, nil); err == nil {
		t.Fatalf("expected permission error when reading chmod 0000 directory")
	}
}
