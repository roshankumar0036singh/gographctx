package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunStatsByTierAndByLanguage(t *testing.T) {
	repo := createCLIFixtureRepo(t)
	ctx := context.Background()

	var idxOut, idxErr strings.Builder
	if code := run(ctx, []string{"index", repo, "--format", "json"}, nil, &idxOut, &idxErr); code != 0 {
		t.Fatalf("index failed (%d): %s", code, idxErr.String())
	}

	// Default JSON stats should not include opt-in breakdown keys.
	var defOut, defErr strings.Builder
	if code := run(ctx, []string{"stats", repo, "--format", "json"}, nil, &defOut, &defErr); code != 0 {
		t.Fatalf("default stats failed (%d): %s", code, defErr.String())
	}
	var defMap map[string]any
	if err := json.Unmarshal([]byte(defOut.String()), &defMap); err != nil {
		t.Fatalf("unmarshal default stats: %v", err)
	}
	if _, ok := defMap["by_tier"]; ok {
		t.Fatalf("unexpected by_tier in default stats JSON")
	}
	if _, ok := defMap["by_language"]; ok {
		t.Fatalf("unexpected by_language in default stats JSON")
	}

	// Opt-in JSON breakdown.
	var jsonOut, jsonErr strings.Builder
	if code := run(ctx, []string{"stats", repo, "--by-tier", "--by-language", "--format", "json"}, nil, &jsonOut, &jsonErr); code != 0 {
		t.Fatalf("stats --by-tier --by-language json failed (%d): %s", code, jsonErr.String())
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(jsonOut.String()), &got); err != nil {
		t.Fatalf("unmarshal breakdown stats: %v", err)
	}
	if _, ok := got["by_tier"].(map[string]any); !ok {
		t.Fatalf("expected by_tier map in JSON, got %T", got["by_tier"])
	}
	if _, ok := got["by_language"].(map[string]any); !ok {
		t.Fatalf("expected by_language map in JSON, got %T", got["by_language"])
	}

	// Opt-in text breakdown.
	var txtOut, txtErr strings.Builder
	if code := run(ctx, []string{"stats", repo, "--by-tier", "--by-language"}, nil, &txtOut, &txtErr); code != 0 {
		t.Fatalf("stats --by-tier --by-language text failed (%d): %s", code, txtErr.String())
	}
	txt := txtOut.String()
	if !strings.Contains(txt, "By Tier:") || !strings.Contains(txt, "By Language:") {
		t.Fatalf("expected By Tier and By Language sections in text output:\n%s", txt)
	}
}

func TestRunStatsMixedGoRubyCSharp(t *testing.T) {
	repo := t.TempDir()
	files := map[string]string{
		"main.go":    "package main\nfunc main() { helper() }\nfunc helper() {}\n",
		"app.rb":     "class App\n  def run\n    work\n  end\n  def work\n  end\nend\n",
		"Program.cs": "namespace App;\npublic class Program { public static void Main() {} }\n",
	}
	for rel, body := range files {
		if err := os.WriteFile(filepath.Join(repo, rel), []byte(body), 0o600); err != nil {
			t.Fatalf("WriteFile(%q): %v", rel, err)
		}
	}

	ctx := context.Background()
	var idxOut, idxErr strings.Builder
	if code := run(ctx, []string{"index", repo, "--format", "json"}, nil, &idxOut, &idxErr); code != 0 {
		t.Fatalf("index failed (%d): %s", code, idxErr.String())
	}

	var jsonOut, jsonErr strings.Builder
	if code := run(ctx, []string{"stats", repo, "--by-language", "--format", "json"}, nil, &jsonOut, &jsonErr); code != 0 {
		t.Fatalf("stats json failed (%d): %s", code, jsonErr.String())
	}
	var got struct {
		ByLanguage map[string]any `json:"by_language"`
	}
	if err := json.Unmarshal([]byte(jsonOut.String()), &got); err != nil {
		t.Fatalf("unmarshal stats json: %v\nraw: %s", err, jsonOut.String())
	}
	for _, lang := range []string{"go", "ruby", "csharp"} {
		if _, ok := got.ByLanguage[lang]; !ok {
			t.Fatalf("expected %q in by_language, got %+v", lang, got.ByLanguage)
		}
	}

	var txtOut, txtErr strings.Builder
	if code := run(ctx, []string{"stats", repo}, nil, &txtOut, &txtErr); code != 0 {
		t.Fatalf("stats text failed (%d): %s", code, txtErr.String())
	}
	if !strings.Contains(txtOut.String(), "ruby=") {
		t.Fatalf("expected ruby= in stats text output, got:\n%s", txtOut.String())
	}
}
