package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDefaultConfigAndLoadWithoutRCFile(t *testing.T) {
	dir := t.TempDir()
	cfg, err := Load(dir)
	if err != nil {
		t.Fatalf("Load without .ggctxrc failed: %v", err)
	}

	wantWorkers := runtime.NumCPU()
	if wantWorkers < 1 {
		wantWorkers = 1
	}
	if cfg.Workers != wantWorkers {
		t.Fatalf("Workers = %d, want %d", cfg.Workers, wantWorkers)
	}
	if cfg.TokenBudget != DefaultTokenBudget {
		t.Fatalf("TokenBudget = %d, want %d", cfg.TokenBudget, DefaultTokenBudget)
	}
	if cfg.DebounceDuration() != 100*time.Millisecond {
		t.Fatalf("DebounceDuration() = %v, want 100ms", cfg.DebounceDuration())
	}
	if !cfg.CompressSnapshots || cfg.SyncWrites || !cfg.UseGitignore || cfg.FollowSymlinks {
		t.Fatalf("unexpected boolean defaults: %+v", cfg)
	}
	if cfg.DataDir != ".ggctx" || cfg.IgnoreFile != ".ggctxignore" {
		t.Fatalf("unexpected path defaults: %+v", cfg)
	}
	if !slices.Equal(cfg.Languages, DefaultLanguages) {
		t.Fatalf("Languages = %v, want %v", cfg.Languages, DefaultLanguages)
	}
	if !slices.Contains(cfg.Languages, "ruby") {
		t.Fatalf("default Languages = %v, want ruby enabled", cfg.Languages)
	}
}

func TestLoadJSONAndKeyValueRCWithEnvPrecedence(t *testing.T) {
	// 1. JSON .ggctxrc
	jsonDir := t.TempDir()
	jsonRC := `{
		"workers": 6,
		"token_budget": 8000,
		"debounce_ms": 250,
		"compress_snapshots": false,
		"sync_writes": true,
		"wal_compact_threshold_bytes": 1048576,
		"data_dir": ".custom_ggctx",
		"ignore_file": ".customignore",
		"use_gitignore": false,
		"follow_symlinks": true,
		"max_call_chain_depth": 5,
		"max_search_results": 50,
		"languages": ["Go", "Python"]
	}`
	if err := os.WriteFile(filepath.Join(jsonDir, DefaultRCFileName), []byte(jsonRC), 0o644); err != nil {
		t.Fatal(err)
	}

	// Env overrides specific fields on top of .ggctxrc
	t.Setenv("GGCTX_WORKERS", "12")
	t.Setenv("GGCTX_COMPRESS_SNAPSHOTS", "true")
	t.Setenv("GGCTX_LANGUAGES", "rust, java")

	cfg, err := Load(jsonDir)
	if err != nil {
		t.Fatalf("Load JSON .ggctxrc failed: %v", err)
	}
	if cfg.Workers != 12 {
		t.Fatalf("env GGCTX_WORKERS did not override JSON rc: got %d", cfg.Workers)
	}
	if cfg.TokenBudget != 8000 || cfg.DebounceMs != 250 || !cfg.SyncWrites || cfg.UseGitignore || !cfg.FollowSymlinks {
		t.Fatalf("JSON rc values not applied: %+v", cfg)
	}
	if !cfg.CompressSnapshots {
		t.Fatal("env GGCTX_COMPRESS_SNAPSHOTS did not override JSON rc")
	}
	if cfg.DataDir != ".custom_ggctx" || cfg.IgnoreFile != ".customignore" || cfg.WALCompactThresholdBytes != 1048576 {
		t.Fatalf("JSON path/threshold mismatch: %+v", cfg)
	}
	if !slices.Equal(cfg.Languages, []string{"rust", "java"}) {
		t.Fatalf("env GGCTX_LANGUAGES mismatch: %v", cfg.Languages)
	}

	// 2. Key = value .ggctxrc with inline comments and quotes
	kvDir := t.TempDir()
	kvRC := `
# GoGraphCtx settings
workers = 4 # worker threads
token_budget = 6000 // MCP token limit
debounce_ms = 0
data_dir = ".kv#data" # keeps '#' inside quotes
languages = "go, typescript"
`
	kvPath := filepath.Join(kvDir, DefaultRCFileName)
	if err := os.WriteFile(kvPath, []byte(kvRC), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("GGCTX_WORKERS", "9")
	cfgKV, err := LoadFromFile(kvPath)
	if err != nil {
		t.Fatalf("LoadFromFile key=value failed: %v", err)
	}
	if cfgKV.Workers != 9 || cfgKV.TokenBudget != 6000 || cfgKV.DebounceDuration() != 0 || cfgKV.DataDir != ".kv#data" {
		t.Fatalf("key=value rc mismatch: %+v", cfgKV)
	}
}

func TestConfigValidationAndMalformedErrors(t *testing.T) {
	dir := t.TempDir()

	// Empty .ggctxrc file succeeds with defaults
	emptyRC := filepath.Join(dir, DefaultRCFileName)
	if err := os.WriteFile(emptyRC, []byte("   \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFromFile(emptyRC); err != nil {
		t.Fatalf("empty .ggctxrc should succeed: %v", err)
	}

	// Unknown JSON field & trailing JSON content rejected cleanly
	badJSON := filepath.Join(dir, "bad.json.rc")
	if err := os.WriteFile(badJSON, []byte(`{"unknown_field": 1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFromFile(badJSON); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for unknown JSON field, got %v", err)
	}
	trailingJSON := filepath.Join(dir, "trailing.json.rc")
	if err := os.WriteFile(trailingJSON, []byte(`{"workers": 2}{"workers": 4}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFromFile(trailingJSON); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for trailing JSON object, got %v", err)
	}
	garbageJSON := filepath.Join(dir, "garbage.json.rc")
	if err := os.WriteFile(garbageJSON, []byte(`{"workers": 2} trailing`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFromFile(garbageJSON); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for trailing JSON garbage, got %v", err)
	}

	// Unknown key=value key or syntax error rejected
	badKV := filepath.Join(dir, "bad.kv.rc")
	if err := os.WriteFile(badKV, []byte("not_a_pair\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFromFile(badKV); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for malformed kv line, got %v", err)
	}

	// Missing path for LoadFromFile
	if _, err := LoadFromFile(""); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for empty path, got %v", err)
	}
	if _, err := LoadFromFile(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("expected error for missing file in LoadFromFile")
	}

	// Invalid env var value
	t.Run("bad env", func(t *testing.T) {
		t.Setenv("GGCTX_WORKERS", "abc")
		if _, err := Load(""); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("expected ErrInvalidConfig for non-int GGCTX_WORKERS, got %v", err)
		}
	})

	// Validation edge bounds
	invalidConfigs := []struct {
		name string
		mod  func(*Config)
	}{
		{"workers zero", func(c *Config) { c.Workers = 0 }},
		{"token budget too small", func(c *Config) { c.TokenBudget = 50 }},
		{"negative debounce", func(c *Config) { c.DebounceMs = -1 }},
		{"negative wal threshold", func(c *Config) { c.WALCompactThresholdBytes = -1 }},
		{"empty data dir", func(c *Config) { c.DataDir = "  " }},
		{"empty ignore file", func(c *Config) { c.IgnoreFile = "" }},
		{"depth zero", func(c *Config) { c.MaxCallChainDepth = 0 }},
		{"search limit zero", func(c *Config) { c.MaxSearchResults = 0 }},
		{"empty languages", func(c *Config) { c.Languages = nil }},
		{"blank language entry", func(c *Config) { c.Languages = []string{"go", "  "} }},
	}
	for _, tc := range invalidConfigs {
		c := DefaultConfig()
		tc.mod(&c)
		if err := c.Validate(); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("%s: Validate() = %v, want ErrInvalidConfig", tc.name, err)
		}
	}
}

func TestInvalidConfigValuesReportKeyAndLine(t *testing.T) {
	for _, key := range []string{
		"workers", "token_budget", "debounce_ms", "wal_compact_bytes",
		"max_call_chain_depth", "max_search_results", "compress_snapshots",
		"sync_writes", "use_gitignore", "follow_symlinks",
	} {
		t.Run(key, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), DefaultRCFileName)
			if err := os.WriteFile(path, []byte("# settings\n"+key+" = invalid"), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := LoadFromFile(path)
			if !errors.Is(err, ErrInvalidConfig) || !strings.Contains(err.Error(), path+":2") || !strings.Contains(err.Error(), key) {
				t.Fatalf("got %v, want ErrInvalidConfig identifying %s on line 2 of %s", err, key, path)
			}
		})
	}
}

func TestLoadFromFileRejectsInvalidOverride(t *testing.T) {
	path := filepath.Join(t.TempDir(), DefaultRCFileName)
	if err := os.WriteFile(path, []byte("workers = 2"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"many", "0"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("GGCTX_WORKERS", value)
			_, err := LoadFromFile(path)
			if !errors.Is(err, ErrInvalidConfig) || !strings.Contains(err.Error(), "workers") {
				t.Fatalf("GGCTX_WORKERS=%q: got %v, want invalid workers error", value, err)
			}
		})
	}
}

func TestMalformedConfigErrorsNameFieldAndLine(t *testing.T) {
	tests := []struct {
		name string
		rc   string
		line int // 0 when the error is not tied to a line
		want []string
	}{
		{"unknown key", "{\n  \"token_budegt\": 5000\n}", 2,
			[]string{`unknown config key "token_budegt"`, `did you mean "token_budget"?`}},
		{"unknown key after blank lines", "\n\n{\n  \"workers\": 2,\n  \"worker\": 2\n}", 5,
			[]string{`unknown config key "worker"`, `did you mean "workers"?`}},
		{"unrelated key", "{\"colour\": 1}", 1,
			[]string{`unknown config key "colour"`, "valid keys: workers, token_budget,", "languages"}},
		{"wrong type", "{\n  \"workers\": 2,\n  \"token_budget\": \"big\"\n}", 3,
			[]string{`field "token_budget"`}},
		{"wrong element type", "{\n  \"languages\": [\"go\", 1]\n}", 2,
			[]string{`field "languages"`}},
		{"wrong type, other case", "{\n  \"Sync_Writes\": 1\n}", 2,
			[]string{`field "sync_writes"`}},
		{"syntax", "{\n  \"workers\": 2,\n  \"token_budget\" 5000\n}", 3, nil},
		{"truncated", "{\n  \"workers\": 2,\n", 2, nil},
		{"trailing value", "{\"workers\": 2}\n{}", 2, []string{"trailing JSON value"}},
		{"trailing garbage", "{\"workers\": 2}\n\noops", 3, []string{"trailing content"}},
		{"key=value unknown key", "\n\nmax_search_result = 5", 3,
			[]string{`unknown config key "max_search_result"`, `did you mean "max_search_results"?`}},
		{"negative workers", "{\"workers\": -1}", 0, []string{"workers must be >= 1, got -1"}},
		{"NUL in data_dir", "{\"data_dir\": \"a\\u0000b\"}", 0, []string{"data_dir"}},
		{"NUL in ignore_file", "{\"ignore_file\": \"a\\u0000b\"}", 0, []string{"ignore_file"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), DefaultRCFileName)
			if err := os.WriteFile(path, []byte(tc.rc), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := LoadFromFile(path)
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("got %v, want ErrInvalidConfig", err)
			}
			want := tc.want
			if tc.line > 0 {
				want = append(want, fmt.Sprintf("%s:%d", path, tc.line))
			}
			for _, w := range want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not contain %q", err, w)
				}
			}
		})
	}
}

func TestLoadJSONKeysIgnoreCase(t *testing.T) {
	path := filepath.Join(t.TempDir(), DefaultRCFileName)
	rc := `{"Workers": 3, "TOKEN_BUDGET": 500, "Languages": ["Go"], "debounce_ms": null}`
	if err := os.WriteFile(path, []byte(rc), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFromFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Workers != 3 || cfg.TokenBudget != 500 || !slices.Equal(cfg.Languages, []string{"go"}) || cfg.DebounceMs != DefaultDebounceMs {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}
