package bench

import (
	"context"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/config"
	"github.com/roshankumar0036singh/gographctx/internal/pipeline"
)

func TestPhase30PerformanceSLAs(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping heavy 1000-file Go + incremental SLA suite under -short")
	}

	workDir := t.TempDir()
	binName := "gographctx"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	cliBin := filepath.Join(workDir, binName)
	buildCmd := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w", "-o", cliBin, "../../cmd/gographctx")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build gographctx CLI binary failed: %v\n%s", err, out)
	}

	res, err := RunPerfSuite(context.Background(), workDir, cliBin, "")
	if err != nil {
		t.Fatalf("RunPerfSuite failed: %v", err)
	}
	t.Logf("Binary size: %.2fMB, CLI cold startup: %.2fms", res.BinarySizeMB, res.CLIStartupMs)
	t.Logf("Flask (83 .py files): %.2fms, RSS %.2fMB, nodes=%d, edges=%d, strong=%.1f%%",
		res.Flask.DurationMs, res.Flask.PeakRSSMB, res.Flask.Nodes, res.Flask.Edges, res.Flask.StrongTierPct)
	t.Logf("Go-1k (1000 .go files): %.2fms, RSS %.2fMB, nodes=%d, edges=%d",
		res.Go1k.DurationMs, res.Go1k.PeakRSSMB, res.Go1k.Nodes, res.Go1k.Edges)
	t.Logf("Incremental body p50=%.2fms (p95=%.2fms); export p50=%.2fms (p95=%.2fms)",
		res.IncrementalBody.P50Ms, res.IncrementalBody.P95Ms, res.IncrementalExport.P50Ms, res.IncrementalExport.P95Ms)
	t.Logf("MCP queries p50=%.2fms, p95=%.2fms, p99=%.2fms",
		res.MCPQueries.P50Ms, res.MCPQueries.P95Ms, res.MCPQueries.P99Ms)

	t.Logf("Snapshot (KB): Flask %.1f, Go-1k %.1f", res.Flask.SnapshotKB(), res.Go1k.SnapshotKB())
	for _, m := range []RepoIndexMetric{res.Flask, res.Go1k} {
		if m.PeakRSSMB <= 0 || m.SnapshotBytes <= 0 {
			t.Fatalf("%s: expected non-zero footprint, got RSS %.2fMB, snapshot %d bytes", m.Corpus, m.PeakRSSMB, m.SnapshotBytes)
		}
	}

	targets := DefaultSLATargets()
	if breaches := CheckSLAs(res, targets); len(breaches) > 0 {
		t.Fatalf("Phase 30 SLA breaches: %v", breaches)
	}
}

// Runs under -short so every OS in the unit matrix checks that both measurements work.
func TestMeasureRepoIndexFootprint(t *testing.T) {
	dir := t.TempDir()
	if err := GenerateFlaskScalePythonCorpus(dir, 5); err != nil {
		t.Fatalf("GenerateFlaskScalePythonCorpus: %v", err)
	}
	_, m, err := measureRepoIndex(context.Background(), "flask-5", dir, "")
	if err != nil {
		t.Fatalf("measureRepoIndex: %v", err)
	}
	if m.PeakRSSMB <= 0 || m.SnapshotBytes <= 0 {
		t.Fatalf("expected non-zero footprint, got RSS %.2fMB, snapshot %d bytes", m.PeakRSSMB, m.SnapshotBytes)
	}
}

func TestCheckSLAsSnapshotBudgets(t *testing.T) {
	targets := DefaultSLATargets()
	over := func(kb float64) RepoIndexMetric {
		return RepoIndexMetric{SnapshotBytes: int64(kb*1024) + 1}
	}
	res := PerfSuiteResult{Flask: over(targets.MaxFlaskSnapshotKB), Go1k: over(targets.MaxGo1kSnapshotKB)}
	breaches := strings.Join(CheckSLAs(res, targets), "; ")
	for _, want := range []string{"Flask snapshot", "Go-1k snapshot"} {
		if !strings.Contains(breaches, want) {
			t.Errorf("expected %q breach, got %q", want, breaches)
		}
	}
}

func BenchmarkFlaskScale83PythonFiles(b *testing.B) {
	dir := b.TempDir()
	if err := GenerateFlaskScalePythonCorpus(dir, 83); err != nil {
		b.Fatalf("GenerateFlaskScalePythonCorpus: %v", err)
	}
	cfg := config.DefaultConfig()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := pipeline.IndexRepository(context.Background(), dir, cfg, pipeline.IndexOptions{Force: true})
		if err != nil {
			b.Fatalf("IndexRepository: %v", err)
		}
		if res.Stats.IndexedFiles != 83 {
			b.Fatalf("expected 83 indexed files, got %d", res.Stats.IndexedFiles)
		}
	}
}

func BenchmarkGo1000Files(b *testing.B) {
	dir := b.TempDir()
	if err := GenerateGoMonorepoCorpus(dir, 1000); err != nil {
		b.Fatalf("GenerateGoMonorepoCorpus: %v", err)
	}
	cfg := config.DefaultConfig()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := pipeline.IndexRepository(context.Background(), dir, cfg, pipeline.IndexOptions{Force: true})
		if err != nil {
			b.Fatalf("IndexRepository: %v", err)
		}
		if res.Stats.IndexedFiles < 1000 {
			b.Fatalf("expected >=1000 indexed files, got %d", res.Stats.IndexedFiles)
		}
	}
}
