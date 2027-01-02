package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/bench"
)

func TestCompareBaselineAndMarkdownReport(t *testing.T) {
	prev := FullBenchReport{
		Performance: bench.PerfSuiteResult{
			Flask:             bench.RepoIndexMetric{DurationMs: 400, PeakRSSMB: 40},
			Go1k:              bench.RepoIndexMetric{DurationMs: 1200, PeakRSSMB: 90},
			IncrementalBody:   bench.LatencySummary{P50Ms: 10},
			IncrementalExport: bench.LatencySummary{P50Ms: 20},
			MCPQueries:        bench.LatencySummary{P95Ms: 2.0},
			CLIStartupMs:      15,
			BinarySizeMB:      18,
		},
	}
	cur := prev
	cur.GeneratedAt = "2026-11-28T00:00:00Z"
	cur.GoVersion = "go1.25"
	cur.OSArch = "linux/amd64"
	cur.NumCPU = 8
	cur.Corpus = "flask-synth"
	cur.Targets = bench.DefaultSLATargets()
	cur.Performance.Flask.DurationMs = 500 // +25% regression!
	cur.Comparators = []ToolBenchmarkResult{
		{Tool: "gographctx", Category: "code-graph-mcp", Status: "ok", IndexDurationMs: 500, HasCallGraph: true, HasImpactAnalysis: true, HasConfidenceTiers: true},
		{Tool: "ctags", Category: "tag-indexer", Status: "skipped", Reason: "not installed"},
	}

	deltas, breaches := CompareBaseline(cur, prev, 0.20)
	if len(deltas) == 0 || len(breaches) != 1 || !strings.Contains(breaches[0], "flask_index_ms") {
		t.Fatalf("expected 1 regression breach for flask_index_ms, got deltas=%+v breaches=%v", deltas, breaches)
	}
	cur.BaselineDeltas = deltas
	cur.RegressionBreaches = breaches

	md := RenderMarkdownReport(cur)
	for _, want := range []string{"GoGraphCtx Comprehensive Benchmark Report", "Multi-Tool Comparison", "gographctx", "ctags", "REGRESSED"} {
		if !strings.Contains(md, want) {
			t.Fatalf("expected %q in rendered markdown report:\n%s", want, md)
		}
	}
}

func TestResolveCLIBinaryPath(t *testing.T) {
	tmpDir := t.TempDir()
	binDir := filepath.Join(tmpDir, "artifacts")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir artifacts: %v", err)
	}
	binFile := filepath.Join(binDir, "gographctx")
	if err := os.WriteFile(binFile, []byte("stub"), 0o755); err != nil {
		t.Fatalf("write stub binary: %v", err)
	}

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origWD)
	})

	resolved, err := resolveCLIBinaryPath("." + string(filepath.Separator) + filepath.Join("artifacts", "gographctx"))
	if err != nil {
		t.Fatalf("resolveCLIBinaryPath returned error: %v", err)
	}
	if !filepath.IsAbs(resolved) {
		t.Fatalf("expected absolute path, got %q", resolved)
	}
	gotInfo, err := os.Stat(resolved)
	if err != nil {
		t.Fatalf("stat resolved %q: %v", resolved, err)
	}
	wantInfo, err := os.Stat(binFile)
	if err != nil {
		t.Fatalf("stat target %q: %v", binFile, err)
	}
	if !os.SameFile(gotInfo, wantInfo) {
		t.Fatalf("resolved %q does not point to %q", resolved, binFile)
	}
}

func TestSerenaIndexComplete(t *testing.T) {
	for out, want := range map[string]bool{
		"Indexing...\nIndexed files per language: python=83\r\n":         true,
		"Indexed files per language: python=0":                           false,
		"Indexed files per language: python=82\nFailed to index 1 files": false,
		"Indexing...": false,
	} {
		if serenaIndexComplete(out) != want {
			t.Errorf("unexpected index status for %q", out)
		}
	}
}

func TestLoadBaselineReport(t *testing.T) {
	tmpDir := t.TempDir()
	validPath := filepath.Join(tmpDir, "baseline.json")
	validJSON := `{"corpus":"flask-synth","performance":{"flask":{"duration_ms":420,"peak_rss_mb":45}}}`
	if err := os.WriteFile(validPath, []byte(validJSON), 0o600); err != nil {
		t.Fatalf("write valid baseline: %v", err)
	}
	badPath := filepath.Join(tmpDir, "malformed.json")
	if err := os.WriteFile(badPath, []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("write malformed baseline: %v", err)
	}
	emptyFilePath := filepath.Join(tmpDir, "empty.json")
	if err := os.WriteFile(emptyFilePath, []byte("   \n"), 0o600); err != nil {
		t.Fatalf("write empty baseline: %v", err)
	}
	missingPath := filepath.Join(tmpDir, "missing.json")

	tests := []struct {
		name         string
		path         string
		allowMissing bool
		wantNil      bool
		wantErr      bool
		wantFlaskMs  float64
	}{
		{
			name:         "empty path returns nil without error",
			path:         "   ",
			allowMissing: false,
			wantNil:      true,
		},
		{
			name:         "valid json loads baseline",
			path:         validPath,
			allowMissing: false,
			wantFlaskMs:  420,
		},
		{
			name:         "missing file with allowMissing returns nil without error",
			path:         missingPath,
			allowMissing: true,
			wantNil:      true,
		},
		{
			name:         "empty file with allowMissing returns nil without error",
			path:         emptyFilePath,
			allowMissing: true,
			wantNil:      true,
		},
		{
			name:         "empty file without allowMissing returns error",
			path:         emptyFilePath,
			allowMissing: false,
			wantErr:      true,
		},
		{
			name:         "missing file without allowMissing returns error",
			path:         missingPath,
			allowMissing: false,
			wantErr:      true,
		},
		{
			name:         "malformed json still errors when allowMissing is true",
			path:         badPath,
			allowMissing: true,
			wantErr:      true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := loadBaselineReport(tc.path, tc.allowMissing)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr=%v", err, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			if tc.wantNil {
				if rep != nil {
					t.Fatalf("got %+v, want nil", rep)
				}
				return
			}
			if rep == nil || rep.Performance.Flask.DurationMs != tc.wantFlaskMs {
				t.Fatalf("got %+v, want Flask.DurationMs=%.1f", rep, tc.wantFlaskMs)
			}
		})
	}
}

func TestCompareBaselineDeltaFormattingTable(t *testing.T) {
	t.Run("mixed improvements, exact threshold, zero prev/cur skips, and accuracy section", func(t *testing.T) {
		prev := FullBenchReport{
			Performance: bench.PerfSuiteResult{
				Flask:        bench.RepoIndexMetric{DurationMs: 500, PeakRSSMB: 50},
				Go1k:         bench.RepoIndexMetric{DurationMs: 1000, PeakRSSMB: 100},
				MCPQueries:   bench.LatencySummary{P95Ms: 4.0},
				BinarySizeMB: 0, // absent in older baseline
			},
		}
		cur := FullBenchReport{
			Corpus:  "custom",
			Targets: bench.DefaultSLATargets(),
			Performance: bench.PerfSuiteResult{
				Flask:        bench.RepoIndexMetric{DurationMs: 400, PeakRSSMB: 50}, // -20.0% OK
				Go1k:         bench.RepoIndexMetric{DurationMs: 1250, PeakRSSMB: 0}, // +25.0% REGRESSED; cur==0 skipped
				MCPQueries:   bench.LatencySummary{P95Ms: 4.8},                      // exact +20.0% boundary -> OK
				BinarySizeMB: 18,                                                    // prev==0 -> skipped (no +Inf%)
			},
			Accuracy: &bench.AccuracyReport{
				Corpus:           "custom",
				GroundTruthEdges: 10,
				MatchedCertain:   9,
				PrecisionCertain: 0.90,
				Recall:           0.90,
				StrongTierRatio:  0.90,
			},
		}

		deltas, breaches := CompareBaseline(cur, prev, 0.20)
		if len(deltas) != 4 {
			t.Fatalf("expected 4 deltas (skipping prev==0 and cur==0), got %d (%+v)", len(deltas), deltas)
		}
		if len(breaches) != 1 || breaches[0] != "go_1k_index_ms regressed +25.0% (1000.00 -> 1250.00)" {
			t.Fatalf("unexpected breaches: %v", breaches)
		}

		cur.BaselineDeltas = deltas
		cur.RegressionBreaches = breaches
		md := RenderMarkdownReport(cur)

		for _, want := range []string{
			"## 2. Accuracy Validation vs SCIP Compiler Oracle",
			"| custom | 10 | 9 | 90.0% | 90.0% | 90.0% |",
			"## 4. Release-over-Release Baseline Comparison",
			"| flask_index_ms | 500.00 | 400.00 | -20.0% | OK |",
			"| flask_rss_mb | 50.00 | 50.00 | +0.0% | OK |",
			"| go_1k_index_ms | 1000.00 | 1250.00 | +25.0% | REGRESSED |",
			"| mcp_query_p95_ms | 4.00 | 4.80 | +20.0% | OK |",
		} {
			if !strings.Contains(md, want) {
				t.Fatalf("missing %q in markdown:\n%s", want, md)
			}
		}
		for _, omit := range []string{"go_1k_rss_mb", "binary_size_mb"} {
			if strings.Contains(md, omit) {
				t.Fatalf("did not expect skipped metric %q in markdown:\n%s", omit, md)
			}
		}
	})

	t.Run("empty JSON object baseline yields zero deltas and omits section 4", func(t *testing.T) {
		emptyObjPath := filepath.Join(t.TempDir(), "empty-obj.json")
		if err := os.WriteFile(emptyObjPath, []byte("{}"), 0o600); err != nil {
			t.Fatalf("write empty json object: %v", err)
		}
		prev, err := loadBaselineReport(emptyObjPath, true)
		if err != nil || prev == nil {
			t.Fatalf("loadBaselineReport({}) = (%+v, %v), want non-nil, nil", prev, err)
		}
		cur := FullBenchReport{
			Corpus:      "custom",
			Targets:     bench.DefaultSLATargets(),
			Performance: bench.PerfSuiteResult{Flask: bench.RepoIndexMetric{DurationMs: 400}},
		}
		deltas, breaches := CompareBaseline(cur, *prev, 0.20)
		if len(deltas) != 0 || len(breaches) != 0 {
			t.Fatalf("expected 0 deltas/breaches, got deltas=%+v breaches=%v", deltas, breaches)
		}
		cur.BaselineDeltas = deltas
		md := RenderMarkdownReport(cur)
		if strings.Contains(md, "Release-over-Release Baseline Comparison") {
			t.Fatalf("did not expect section 4 when baseline has no metrics:\n%s", md)
		}
	})
}

func TestSelectSCIPIndexerAndDominantLanguage(t *testing.T) {
	cases := []struct {
		name     string
		corpus   string
		files    []string
		wantBin  string
		wantArgs []string
	}{
		{
			name:     "synthetic python keeps project version",
			corpus:   "flask-synth",
			wantBin:  "scip-python",
			wantArgs: []string{"index", "--project-name", ".", "--project-version", "0.0.0-synthetic", "."},
		},
		{
			name:     "custom ruby",
			corpus:   "custom",
			files:    []string{"lib/sinatra/base.rb", "lib/sinatra/show_exceptions.rb"},
			wantBin:  "scip-ruby",
			wantArgs: []string{},
		},
		{
			name:     "custom csharp",
			corpus:   "custom",
			files:    []string{"src/CsvHelper/CsvReader.cs"},
			wantBin:  "scip-dotnet",
			wantArgs: []string{"index"},
		},
		{
			name:     "custom javascript",
			corpus:   "custom",
			files:    []string{"lib/axios.js", "lib/core/Axios.mjs"},
			wantBin:  "scip-typescript",
			wantArgs: []string{"index"},
		},
		{
			name:     "custom typescript",
			corpus:   "custom",
			files:    []string{"src/index.ts", "src/types.tsx"},
			wantBin:  "scip-typescript",
			wantArgs: []string{"index"},
		},
		{
			name:     "custom rust",
			corpus:   "custom",
			files:    []string{"src/lib.rs"},
			wantBin:  "rust-analyzer",
			wantArgs: []string{"scip", "."},
		},
		{
			name:     "custom java",
			corpus:   "custom",
			files:    []string{"gson/src/main/java/com/google/gson/Gson.java"},
			wantBin:  "scip-java",
			wantArgs: []string{"index"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, rel := range tc.files {
				full := filepath.Join(dir, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
					t.Fatalf("MkdirAll: %v", err)
				}
				if err := os.WriteFile(full, []byte("// stub\n"), 0o600); err != nil {
					t.Fatalf("WriteFile: %v", err)
				}
			}

			gotBin, gotArgs := selectSCIPIndexer(dir, tc.corpus)
			if gotBin != tc.wantBin {
				t.Fatalf("selectSCIPIndexer bin = %q, want %q", gotBin, tc.wantBin)
			}
			wantArgs := append([]string(nil), tc.wantArgs...)
			if tc.wantBin == "scip-python" {
				wantArgs[2] = filepath.Base(dir)
			}
			if len(gotArgs) != len(wantArgs) {
				t.Fatalf("selectSCIPIndexer args = %v, want %v", gotArgs, wantArgs)
			}
			for i := range wantArgs {
				if gotArgs[i] != wantArgs[i] {
					t.Fatalf("args[%d] = %q, want %q (all=%v)", i, gotArgs[i], wantArgs[i], gotArgs)
				}
			}
		})
	}
}

func TestMarkdownReportAccuracyTables(t *testing.T) {
	md := RenderMarkdownReport(FullBenchReport{Accuracy: &bench.AccuracyReport{
		Corpus: "ruby", GroundTruthEdges: 8, MatchedCertain: 6,
		PrecisionCertain: 1, Recall: 0.75, F1: 0.8571, StrongTierRatio: 0.9,
		FilePairs: bench.FilePairAccuracy{Truth: 4, Predicted: 5, Matched: 3, Precision: 0.6, Recall: 0.75},
	}})
	want := "| ruby | 8 | 6 | 100.0% | 75.0% | 90.0% | 0.8571 | 3/4 (60.0% / 75.0%) |"
	if !strings.Contains(md, want) {
		t.Fatalf("expected %q in rendered markdown report:\n%s", want, md)
	}
}
