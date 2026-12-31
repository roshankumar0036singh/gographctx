package pipeline_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/config"
	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/pipeline"
)

func TestRubyEndToEndIndexRepository(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"app/base.rb": `class Base
  def format_name(name)
    name.strip
  end
end
`,
		"app/greeter.rb": `require_relative "base"

class Greeter < Base
  def greet(name)
    format_name(name)
  end
end
`,
		".bundle/config.rb":       "BUNDLE_PATH = 'vendor/bundle'\n",
		"vendor/bundle/gem.rb":    "module BundledGem; end\n",
	}
	for rel, src := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("MkdirAll(%q): %v", full, err)
		}
		if err := os.WriteFile(full, []byte(src), 0o600); err != nil {
			t.Fatalf("WriteFile(%q): %v", full, err)
		}
	}

	res, err := pipeline.IndexRepository(context.Background(), root, config.DefaultConfig(), pipeline.IndexOptions{Force: true})
	if err != nil {
		t.Fatalf("IndexRepository failed: %v", err)
	}
	if len(res.Errors) != 0 {
		t.Fatalf("unexpected parse/index errors: %v", res.Errors)
	}
	if res.Stats.IndexedFiles != 2 {
		t.Fatalf("IndexedFiles = %d, want 2 (discovered=%+v)", res.Stats.IndexedFiles, res.Discovery.Files)
	}
	if res.Discovery.Stats.CountByLang["ruby"] != 2 {
		t.Fatalf("CountByLang[ruby] = %d, want 2", res.Discovery.Stats.CountByLang["ruby"])
	}

	var hasGreeter, hasFormatName, hasCall bool
	res.Graph.View(func(v *graph.ReadView) {
		for _, n := range v.GetByKind(graph.KindClass) {
			if n.Name == "Greeter" && n.Language == "ruby" {
				hasGreeter = true
			}
		}
		var greetUID, formatUID graph.UID
		var hasGreet bool
		for _, n := range v.GetByKind(graph.KindFunction) {
			if n.Name == "greet" && n.Language == "ruby" {
				hasGreet = true
				greetUID = n.UID
			}
			if n.Name == "format_name" && n.Language == "ruby" {
				hasFormatName = true
				formatUID = n.UID
			}
		}
		if hasGreet && hasFormatName {
			hasCall = v.HasEdge(greetUID, formatUID, graph.EdgeCalls)
		}
	})
	if !hasGreeter {
		t.Fatal("expected Ruby class Greeter in graph")
	}
	if !hasFormatName {
		t.Fatal("expected Ruby method format_name in graph")
	}
	if !hasCall {
		t.Fatal("expected CALLS edge from Greeter#greet to Helper.format_name")
	}
}
