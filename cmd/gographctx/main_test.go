package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/roshankumar0036singh/gographctx/internal/mcp"
	"github.com/roshankumar0036singh/gographctx/internal/storage"
)

func createCLIFixtureRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/clitest\n\ngo 1.22\n",
		"pkg/repo.go": `package pkg
type Store struct{}
func NewStore() *Store { return &Store{} }
func (s *Store) Fetch(id string) string { return id }
`,
		"cmd/app/main.go": `package main
import "example.com/clitest/pkg"
func main() {
	s := pkg.NewStore()
	_ = s.Fetch("42")
}
`,
	}
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("MkdirAll failed: %v", err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("WriteFile failed: %v", err)
		}
	}
	return root
}

func writeSnapshotBundle(t *testing.T, path string, snapshot []byte) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create test bundle: %v", err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: storage.SnapshotFileName, Mode: 0o600, Size: int64(len(snapshot))}); err != nil {
		t.Fatalf("write bundle header: %v", err)
	}
	if _, err := tw.Write(snapshot); err != nil {
		t.Fatalf("write bundle snapshot: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close bundle tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close bundle gzip: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close test bundle: %v", err)
	}
}

func writeCorruptTrailingWALFrame(t *testing.T, path string) (int64, []byte) {
	t.Helper()
	wal, err := storage.OpenWAL(path, storage.WALOptions{})
	if err != nil {
		t.Fatalf("open WAL: %v", err)
	}
	if _, err := wal.AppendRemoveFile("pkg/first.go"); err != nil {
		t.Fatalf("append valid WAL frame: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat WAL after valid frame: %v", err)
	}
	validEnd := info.Size()
	if _, err := wal.AppendRemoveFile("pkg/last.go"); err != nil {
		t.Fatalf("append trailing WAL frame: %v", err)
	}
	if err := wal.Close(); err != nil {
		t.Fatalf("close WAL: %v", err)
	}
	walBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read WAL: %v", err)
	}
	walBytes[len(walBytes)-1] ^= 0xff
	if err := os.WriteFile(path, walBytes, 0o600); err != nil {
		t.Fatalf("write corrupted WAL: %v", err)
	}
	return validEnd, walBytes
}

func TestCLICommandsEndToEnd(t *testing.T) {
	repo := createCLIFixtureRepo(t)
	cfgFile := filepath.Join(repo, "custom.ggctxrc")
	if err := os.WriteFile(cfgFile, []byte("workers = 2\ncompress_snapshots = true\n"), 0o600); err != nil {
		t.Fatalf("WriteFile config failed: %v", err)
	}

	// 1. version (text and json)
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"version"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("version failed (%d): %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "gographctx v"+Version) {
		t.Fatalf("unexpected version output: %q", out.String())
	}

	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"version", "--format", "json"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("version json failed (%d): %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), `"version"`) {
		t.Fatalf("unexpected json version output: %q", out.String())
	}

	// 2. stats before index fails cleanly
	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"stats", repo}, nil, &out, &errOut); code == 0 {
		t.Fatalf("expected non-zero exit when stats runs before indexing")
	}

	// 3. index <repo> --config ... --workers 2 --format json
	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"index", repo, "--config", cfgFile, "--workers", "2", "--format", "json", "--verbose"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("index failed (%d): %s", code, errOut.String())
	}
	var idxPayload map[string]any
	if err := json.Unmarshal(out.Bytes(), &idxPayload); err != nil {
		t.Fatalf("unmarshal index json failed: %v\n%s", err, out.String())
	}

	// 4. stats <repo> --format text and --format json
	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"stats", repo, "--format", "text"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("stats text failed (%d): %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "GoGraphCtx Index Stats") || !strings.Contains(out.String(), "Languages:") {
		t.Fatalf("unexpected stats output:\n%s", out.String())
	}

	// 5. index --force
	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"index", "--force", repo}, nil, &out, &errOut); code != 0 {
		t.Fatalf("index --force failed (%d): %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "GoGraphCtx Index Summary") {
		t.Fatalf("unexpected index text output:\n%s", out.String())
	}

	// 6. query find_symbol & get_callers (json & text)
	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"query", "find_symbol", "--path", repo, "--symbol", "Fetch", "--format", "json"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("query find_symbol failed (%d): %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "pkg::Store::Fetch") {
		t.Fatalf("query find_symbol missing Fetch:\n%s", out.String())
	}

	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"query", "get_callers", "--path", repo, "--args", `{"symbol":"pkg::Store::Fetch"}`, "--format", "text"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("query get_callers failed (%d): %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "cmd/app::main") {
		t.Fatalf("query get_callers missing cmd/app::main:\n%s", out.String())
	}

	// 7. serve <repo> over stdio pipes
	mcpIn := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"repo_overview","arguments":{}}}`,
	}, "\n") + "\n"
	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"serve", repo}, strings.NewReader(mcpIn), &out, &errOut); code != 0 {
		t.Fatalf("serve failed (%d): %s", code, errOut.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 || !strings.Contains(lines[2], "node_count") {
		t.Fatalf("unexpected serve stdout:\n%s", out.String())
	}

	// 8. watch <repo> with stdin MCP session terminating cleanly on EOF
	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"watch", repo, "--verbose"}, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"), &out, &errOut); code != 0 {
		t.Fatalf("watch failed (%d): %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), `"id":1`) {
		t.Fatalf("expected watch MCP ping reply, got:\n%s", out.String())
	}

	// 9. Error exit codes on invalid subcommand/flags
	if code := run(context.Background(), []string{"bogus"}, nil, io.Discard, io.Discard); code != 2 {
		t.Fatalf("expected exit 2 on unknown command, got %d", code)
	}
}

func TestHTTPRemoteBindGuardAndTokenConfiguration(t *testing.T) {
	missingRepo := filepath.Join(t.TempDir(), "missing")
	for _, command := range []string{"serve", "watch"} {
		t.Run(command+" rejects unauthenticated remote bind", func(t *testing.T) {
			var out, errOut bytes.Buffer
			code := run(context.Background(), []string{command, "--http", "0.0.0.0:8765", missingRepo}, nil, &out, &errOut)
			if code != 2 || !strings.Contains(errOut.String(), "refusing non-loopback HTTP bind") {
				t.Fatalf("remote bind result = (%d, %q), want a bind guard rejection", code, errOut.String())
			}
		})
	}

	tests := []struct {
		name  string
		env   string
		flags []string
	}{
		{name: "environment token", env: "env-secret"},
		{name: "flag token", flags: []string{"--auth-token", "flag-secret"}},
		{name: "explicit insecure override", flags: []string{"--allow-insecure-remote"}},
	}
	for _, tt := range tests {
		t.Run(tt.name+" passes guard", func(t *testing.T) {
			t.Setenv("GGCTX_HTTP_TOKEN", tt.env)
			args := []string{"serve", "--http", "0.0.0.0:8765"}
			args = append(args, tt.flags...)
			args = append(args, missingRepo)
			var out, errOut bytes.Buffer
			code := run(context.Background(), args, nil, &out, &errOut)
			if code == 2 || strings.Contains(errOut.String(), "refusing non-loopback HTTP bind") {
				t.Fatalf("configuration was rejected by the bind guard: code=%d stderr=%q", code, errOut.String())
			}
		})
	}
}

func TestQueryShorthandMapsAllNewTools(t *testing.T) {
	repo := createCLIFixtureRepo(t)
	files := map[string]string{
		"pkg/other.go": `package pkg
type Other struct{}
func (o *Other) Fetch(id string) string { return id }
`,
		"pkg/unused.go": `package pkg
func orphan() {}
`,
		"pkg/excluded.go": `package pkg
func unrelatedOrphan() {}
`,
	}
	for rel, content := range files {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("WriteFile(%s) failed: %v", rel, err)
		}
	}

	tests := []struct {
		name    string
		args    []string
		want    string
		wantNot string
	}{
		{
			name: "get_hierarchy positional symbol, file and depth flags",
			args: []string{"get_hierarchy", "Store", "--file", "pkg/repo.go", "--depth", "2"},
			want: `"pkg::Store"`,
		},
		{
			name: "find_references symbol and file flags",
			args: []string{"find_references", "--symbol", "Fetch", "--file", "pkg/repo.go"},
			want: `"pkg::Store::Fetch"`,
		},
		{
			name: "get_symbol_source symbol and file flags",
			args: []string{"get_symbol_source", "--symbol", "Fetch", "--file", "pkg/repo.go"},
			want: `func (s *Store) Fetch(id string) string`,
		},
		{
			name:    "find_dead_code positional file pattern",
			args:    []string{"find_dead_code", "pkg/unused.go"},
			want:    `"pkg/unused.go"`,
			wantNot: `"pkg/excluded.go"`,
		},
		{
			name:    "find_dead_code file flag",
			args:    []string{"find_dead_code", "--file", "pkg/unused.go"},
			want:    `"pkg/unused.go"`,
			wantNot: `"pkg/excluded.go"`,
		},
		{
			name: "get_dependencies positional target",
			args: []string{"get_dependencies", "pkg"},
			want: `"target": "pkg"`,
		},
		{
			name: "trace_path from and to flags",
			args: []string{"trace_path", "--from", "cmd/app::main", "--to", "pkg::Store::Fetch"},
			want: `"reachable": true`,
		},
		{
			name: "trace_path depth flag",
			args: []string{"trace_path", "--from", "cmd/app::main", "--to", "pkg::Store::Fetch", "--depth", "2"},
			want: `"max_depth": 2`,
		},
		{
			name: "get_dependencies target flag",
			args: []string{"get_dependencies", "--target", "pkg"},
			want: `"target": "pkg"`,
		},
		{
			name: "trace_path positional endpoints",
			args: []string{"trace_path", "cmd/app::main", "pkg::Store::Fetch"},
			want: `"reachable": true`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := append([]string{"query"}, tt.args...)
			args = append(args, "--path", repo, "--format", "json")
			var out, errOut bytes.Buffer
			if code := run(context.Background(), args, nil, &out, &errOut); code != 0 {
				t.Fatalf("query failed (%d): %s", code, errOut.String())
			}
			if !strings.Contains(out.String(), tt.want) {
				t.Fatalf("query output missing %q:\n%s", tt.want, out.String())
			}
			if tt.wantNot != "" && strings.Contains(out.String(), tt.wantNot) {
				t.Fatalf("query output unexpectedly includes %q:\n%s", tt.wantNot, out.String())
			}
		})
	}

}

func TestQueryNewToolsRejectMissingRequiredArguments(t *testing.T) {
	repo := createCLIFixtureRepo(t)
	tests := []struct {
		name string
		want string
	}{
		{name: "get_hierarchy", want: "symbol is required"},
		{name: "find_references", want: "symbol is required"},
		{name: "get_symbol_source", want: "symbol is required"},
		{name: "trace_path", want: "from_symbol and to_symbol are required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			code := run(context.Background(), []string{"query", tt.name, "--path", repo}, nil, &out, &errOut)
			if code != 2 {
				t.Fatalf("expected exit code 2, got %d; stderr=%s", code, errOut.String())
			}
			if !strings.Contains(errOut.String(), tt.want) {
				t.Fatalf("expected error %q, got %q", tt.want, errOut.String())
			}
		})
	}
}

func TestCLIBinaryStartupUnderTarget(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping compiled binary startup check in -short mode")
	}
	binName := "gographctx_test_bin"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)
	buildCmd := exec.Command("go", "build", "-o", binPath, ".")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, out)
	}

	// Warm OS page cache with first run, then verify cold-command latency well under 50ms budget
	// (allowing generous headroom on slow CI runners while ensuring zero heavy runtime init at CLI entry).
	_ = exec.Command(binPath, "version").Run()
	start := time.Now()
	out, err := exec.Command(binPath, "version").CombinedOutput()
	elapsed := time.Since(start)
	if err != nil || !strings.Contains(string(out), "gographctx v") {
		t.Fatalf("binary version failed: err=%v out=%s", err, out)
	}
	t.Logf("CLI `version` execution took %v", elapsed)
	if elapsed > 250*time.Millisecond {
		t.Fatalf("CLI startup unexpectedly slow: %v", elapsed)
	}
}

func TestRunExportImportBundle(t *testing.T) {
	srcRepo := createCLIFixtureRepo(t)
	ctx := context.Background()

	var idxOut, idxErr strings.Builder
	if code := run(ctx, []string{"index", srcRepo, "--format", "json"}, nil, &idxOut, &idxErr); code != 0 {
		t.Fatalf("index failed (%d): %s", code, idxErr.String())
	}

	bundlePath := filepath.Join(t.TempDir(), "demo.ggctx.tar.gz")
	var expOut, expErr strings.Builder
	if code := run(ctx, []string{"export", srcRepo, "--out", bundlePath, "--format", "json"}, nil, &expOut, &expErr); code != 0 {
		t.Fatalf("export failed (%d): %s", code, expErr.String())
	}
	if !strings.Contains(expOut.String(), "bundle_path") {
		t.Fatalf("unexpected export output: %s", expOut.String())
	}

	dstRepo := t.TempDir()
	var impOut, impErr strings.Builder
	if code := run(ctx, []string{"import", bundlePath, dstRepo, "--format", "json"}, nil, &impOut, &impErr); code != 0 {
		t.Fatalf("import failed (%d): %s", code, impErr.String())
	}
	if _, err := os.Stat(filepath.Join(dstRepo, ".ggctx", "index.ggctx")); err != nil {
		t.Fatalf("expected imported snapshot in dstRepo: %v", err)
	}

	var stOut, stErr strings.Builder
	if code := run(ctx, []string{"stats", dstRepo, "--format", "json"}, nil, &stOut, &stErr); code != 0 {
		t.Fatalf("stats on imported repo failed (%d): %s", code, stErr.String())
	}
}

func TestRunClean(t *testing.T) {
	ctx := context.Background()

	t.Run("no-op when store does not exist", func(t *testing.T) {
		repo := createCLIFixtureRepo(t)
		var out, errOut strings.Builder
		if code := run(ctx, []string{"clean", repo}, nil, &out, &errOut); code != 0 {
			t.Fatalf("clean missing store failed (%d): %s", code, errOut.String())
		}
		if !strings.Contains(out.String(), "nothing to clean") {
			t.Fatalf("unexpected clean output: %q", out.String())
		}
	})

	t.Run("removes default and custom data_dir store cleanly", func(t *testing.T) {
		repo := createCLIFixtureRepo(t)
		cfgFile := filepath.Join(repo, "custom.ggctxrc")
		if err := os.WriteFile(cfgFile, []byte("data_dir = \".custom_ggctx\"\n"), 0o600); err != nil {
			t.Fatalf("WriteFile config failed: %v", err)
		}
		var idxOut, idxErr strings.Builder
		if code := run(ctx, []string{"index", repo, "--config", cfgFile}, nil, &idxOut, &idxErr); code != 0 {
			t.Fatalf("index failed (%d): %s", code, idxErr.String())
		}
		storeDir := filepath.Join(repo, ".custom_ggctx")
		if _, err := os.Stat(filepath.Join(storeDir, "index.ggctx")); err != nil {
			t.Fatalf("expected index.ggctx in custom store: %v", err)
		}
		// Simulate WAL file presence as well.
		if err := os.WriteFile(filepath.Join(storeDir, "index.wal"), []byte{}, 0o600); err != nil {
			t.Fatalf("WriteFile wal failed: %v", err)
		}

		var out, errOut strings.Builder
		if code := run(ctx, []string{"clean", repo, "--config", cfgFile, "--format", "json"}, nil, &out, &errOut); code != 0 {
			t.Fatalf("clean failed (%d): %s", code, errOut.String())
		}
		var payload cleanReport
		if err := json.Unmarshal([]byte(out.String()), &payload); err != nil {
			t.Fatalf("unmarshal clean JSON failed: %v\n%s", err, out.String())
		}
		if !payload.Existed || !payload.RemovedDir || len(payload.RemovedFiles) < 2 {
			t.Fatalf("unexpected clean report: %+v", payload)
		}
		if _, err := os.Stat(storeDir); !os.IsNotExist(err) {
			t.Fatalf("expected custom store dir to be removed, stat err=%v", err)
		}
	})

	t.Run("refuses when unexpected files exist in store dir", func(t *testing.T) {
		repo := createCLIFixtureRepo(t)
		storeDir := filepath.Join(repo, ".ggctx")
		if err := os.MkdirAll(storeDir, 0o755); err != nil {
			t.Fatalf("MkdirAll failed: %v", err)
		}
		keepFile := filepath.Join(storeDir, "notes.txt")
		if err := os.WriteFile(keepFile, []byte("keep"), 0o600); err != nil {
			t.Fatalf("WriteFile failed: %v", err)
		}
		var out, errOut strings.Builder
		if code := run(ctx, []string{"clean", repo}, nil, &out, &errOut); code == 0 {
			t.Fatalf("expected clean to fail when unexpected files exist")
		}
		if _, err := os.Stat(keepFile); err != nil {
			t.Fatalf("expected unexpected file to remain untouched: %v", err)
		}
	})

	t.Run("text output on populated store", func(t *testing.T) {
		repo := createCLIFixtureRepo(t)
		var idxOut, idxErr strings.Builder
		if code := run(ctx, []string{"index", repo}, nil, &idxOut, &idxErr); code != 0 {
			t.Fatalf("index failed (%d): %s", code, idxErr.String())
		}
		var out, errOut strings.Builder
		if code := run(ctx, []string{"clean", repo}, nil, &out, &errOut); code != 0 {
			t.Fatalf("clean text failed (%d): %s", code, errOut.String())
		}
		if !strings.Contains(out.String(), "Cleaned ") || !strings.Contains(out.String(), "removed ") || !strings.Contains(out.String(), "index.ggctx") {
			t.Fatalf("unexpected clean text output: %q", out.String())
		}
	})

	t.Run("non-existent target path returns non-zero", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "does-not-exist")
		var out, errOut strings.Builder
		if code := run(ctx, []string{"clean", missing}, nil, &out, &errOut); code != 1 {
			t.Fatalf("expected exit code 1 for missing path, got %d", code)
		}
	})

	t.Run("force cleans default store dir when .ggctxrc is broken", func(t *testing.T) {
		repo := createCLIFixtureRepo(t)
		var idxOut, idxErr strings.Builder
		if code := run(ctx, []string{"index", repo}, nil, &idxOut, &idxErr); code != 0 {
			t.Fatalf("index failed (%d): %s", code, idxErr.String())
		}
		if err := os.WriteFile(filepath.Join(repo, ".ggctxrc"), []byte("{broken"), 0o600); err != nil {
			t.Fatalf("WriteFile .ggctxrc failed: %v", err)
		}
		var out, errOut strings.Builder
		if code := run(ctx, []string{"clean", "--force", repo}, nil, &out, &errOut); code != 0 {
			t.Fatalf("clean --force failed (%d): %s", code, errOut.String())
		}
		if _, err := os.Stat(filepath.Join(repo, ".ggctx")); !os.IsNotExist(err) {
			t.Fatalf("expected .ggctx to be removed under --force, err=%v", err)
		}
	})
}

func TestRunDoctor(t *testing.T) {
	ctx := context.Background()

	t.Run("healthy unindexed and indexed repo in text and json", func(t *testing.T) {
		repo := createCLIFixtureRepo(t)
		if err := os.WriteFile(filepath.Join(repo, ".ggctxignore"), []byte("*.tmp\n"), 0o600); err != nil {
			t.Fatalf("WriteFile .ggctxignore failed: %v", err)
		}

		t.Run("doctor repair requires explicit flag and valid snapshot", func(t *testing.T) {
			t.Run("without repair leaves corrupt WAL untouched", func(t *testing.T) {
				repo := createCLIFixtureRepo(t)
				var indexOut, indexErr bytes.Buffer
				if code := run(context.Background(), []string{"index", repo}, nil, &indexOut, &indexErr); code != 0 {
					t.Fatalf("index failed (%d): %s", code, indexErr.String())
				}
				walPath := filepath.Join(repo, ".ggctx", storage.WALFileName)
				_, corruptWAL := writeCorruptTrailingWALFrame(t, walPath)

				var out, errOut bytes.Buffer
				if code := run(context.Background(), []string{"doctor", repo, "--format", "json"}, nil, &out, &errOut); code != 1 {
					t.Fatalf("doctor should report corrupt WAL (code=%d): %s", code, errOut.String())
				}
				var report doctorReport
				if err := json.Unmarshal(out.Bytes(), &report); err != nil {
					t.Fatalf("decode doctor report: %v\n%s", err, out.String())
				}
				if report.Healthy || report.Snapshot.Valid || !strings.Contains(report.Snapshot.Error, "CRC mismatch") {
					t.Fatalf("doctor did not report corrupt WAL: %+v", report.Snapshot)
				}
				if got, err := os.ReadFile(walPath); err != nil || !bytes.Equal(got, corruptWAL) {
					t.Fatalf("doctor without --repair changed WAL: err=%v", err)
				}
			})

			t.Run("repair truncates corrupt tail after snapshot verification", func(t *testing.T) {
				repo := createCLIFixtureRepo(t)
				var indexOut, indexErr bytes.Buffer
				if code := run(context.Background(), []string{"index", repo}, nil, &indexOut, &indexErr); code != 0 {
					t.Fatalf("index failed (%d): %s", code, indexErr.String())
				}
				walPath := filepath.Join(repo, ".ggctx", storage.WALFileName)
				validEnd, _ := writeCorruptTrailingWALFrame(t, walPath)

				var out, errOut bytes.Buffer
				if code := run(context.Background(), []string{"doctor", repo, "--repair", "--format", "json"}, nil, &out, &errOut); code != 0 {
					t.Fatalf("doctor --repair failed (%d): %s\n%s", code, errOut.String(), out.String())
				}
				var report doctorReport
				if err := json.Unmarshal(out.Bytes(), &report); err != nil {
					t.Fatalf("decode doctor repair report: %v\n%s", err, out.String())
				}
				if !report.Healthy || !report.Snapshot.Valid || !report.Snapshot.WALRepaired || report.Snapshot.WALFramesApplied != 1 {
					t.Fatalf("unexpected repaired doctor report: %+v", report.Snapshot)
				}
				info, err := os.Stat(walPath)
				if err != nil {
					t.Fatalf("stat repaired WAL: %v", err)
				}
				if info.Size() != validEnd {
					t.Fatalf("expected repaired WAL size %d, got %d", validEnd, info.Size())
				}
				g, _, err := storage.ReadSnapshot(filepath.Join(repo, ".ggctx", storage.SnapshotFileName))
				if err != nil {
					t.Fatalf("verified snapshot after repair: %v", err)
				}
				if result, err := storage.ReplayWAL(walPath, g, false); err != nil || result.FramesApplied != 1 {
					t.Fatalf("repaired WAL should pass strict CRC32C replay: result=%+v err=%v", result, err)
				}
			})

			t.Run("invalid snapshot prevents repair and preserves both files", func(t *testing.T) {
				repo := createCLIFixtureRepo(t)
				var indexOut, indexErr bytes.Buffer
				if code := run(context.Background(), []string{"index", repo}, nil, &indexOut, &indexErr); code != 0 {
					t.Fatalf("index failed (%d): %s", code, indexErr.String())
				}
				storeDir := filepath.Join(repo, ".ggctx")
				snapshotPath := filepath.Join(storeDir, storage.SnapshotFileName)
				walPath := filepath.Join(storeDir, storage.WALFileName)
				_, corruptWAL := writeCorruptTrailingWALFrame(t, walPath)

				snapshotBytes, err := os.ReadFile(snapshotPath)
				if err != nil {
					t.Fatalf("read snapshot: %v", err)
				}
				snapshotBytes[len(snapshotBytes)-1] ^= 0xff
				if err := os.WriteFile(snapshotPath, snapshotBytes, 0o600); err != nil {
					t.Fatalf("corrupt snapshot checksum: %v", err)
				}
				corruptSnapshot := bytes.Clone(snapshotBytes)

				var out, errOut bytes.Buffer
				if code := run(context.Background(), []string{"doctor", repo, "--repair", "--format", "json"}, nil, &out, &errOut); code != 1 {
					t.Fatalf("doctor --repair should reject invalid snapshot (code=%d): %s", code, errOut.String())
				}
				var report doctorReport
				if err := json.Unmarshal(out.Bytes(), &report); err != nil {
					t.Fatalf("decode doctor report: %v\n%s", err, out.String())
				}
				if report.Healthy || report.Snapshot.Valid || !strings.Contains(report.Snapshot.Error, storage.ErrChecksumMismatch.Error()) {
					t.Fatalf("doctor did not report failed snapshot checksum: %+v", report.Snapshot)
				}
				if got, err := os.ReadFile(snapshotPath); err != nil || !bytes.Equal(got, corruptSnapshot) {
					t.Fatalf("repair modified invalid snapshot: err=%v", err)
				}
				if got, err := os.ReadFile(walPath); err != nil || !bytes.Equal(got, corruptWAL) {
					t.Fatalf("repair modified WAL with invalid snapshot: err=%v", err)
				}
			})
		})
		if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("dist/\n"), 0o600); err != nil {
			t.Fatalf("WriteFile .gitignore failed: %v", err)
		}

		// Before indexing: healthy=true, snapshot not indexed yet.
		var out, errOut strings.Builder
		if code := run(ctx, []string{"doctor", repo}, nil, &out, &errOut); code != 0 {
			t.Fatalf("doctor before index failed (%d): %s", code, errOut.String())
		}
		text := out.String()
		if !strings.Contains(text, "gographctx v"+Version) || !strings.Contains(text, ".ggctxignore=present") || !strings.Contains(text, `"mcpServers"`) || !strings.Contains(text, repo) {
			t.Fatalf("unexpected doctor text output:\n%s", text)
		}

		// Index and re-run doctor --format json.
		var idxOut, idxErr strings.Builder
		if code := run(ctx, []string{"index", repo}, nil, &idxOut, &idxErr); code != 0 {
			t.Fatalf("index failed (%d): %s", code, idxErr.String())
		}

		out.Reset()
		errOut.Reset()
		if code := run(ctx, []string{"doctor", repo, "--format", "json"}, nil, &out, &errOut); code != 0 {
			t.Fatalf("doctor after index failed (%d): %s", code, errOut.String())
		}
		var rep doctorReport
		if err := json.Unmarshal([]byte(out.String()), &rep); err != nil {
			t.Fatalf("unmarshal doctor JSON failed: %v\n%s", err, out.String())
		}
		if !rep.Healthy || !rep.Config.Valid || !rep.Ignore.Valid || !rep.Ignore.GGctxIgnoreExists || !rep.Ignore.GitignoreExists || !rep.Snapshot.Exists || !rep.Snapshot.Valid || rep.Snapshot.NodeCount == 0 {
			t.Fatalf("unexpected healthy doctor report: %+v", rep)
		}
	})

	t.Run("invalid config returns non-zero", func(t *testing.T) {
		repo := createCLIFixtureRepo(t)
		if err := os.WriteFile(filepath.Join(repo, ".ggctxrc"), []byte("{invalid json"), 0o600); err != nil {
			t.Fatalf("WriteFile .ggctxrc failed: %v", err)
		}
		var out, errOut strings.Builder
		if code := run(ctx, []string{"doctor", repo, "--format", "json"}, nil, &out, &errOut); code == 0 {
			t.Fatalf("expected doctor to return non-zero on invalid config")
		}
		var rep doctorReport
		if err := json.Unmarshal([]byte(out.String()), &rep); err != nil {
			t.Fatalf("unmarshal doctor JSON failed: %v\n%s", err, out.String())
		}
		if rep.Healthy || rep.Config.Valid || rep.Config.Error == "" {
			t.Fatalf("expected invalid config in doctor report: %+v", rep)
		}
	})

	t.Run("corrupt snapshot returns non-zero", func(t *testing.T) {
		repo := createCLIFixtureRepo(t)
		var idxOut, idxErr strings.Builder
		if code := run(ctx, []string{"index", repo}, nil, &idxOut, &idxErr); code != 0 {
			t.Fatalf("index failed (%d): %s", code, idxErr.String())
		}
		snapPath := filepath.Join(repo, ".ggctx", "index.ggctx")
		if err := os.WriteFile(snapPath, []byte("corrupted-snapshot-bytes"), 0o600); err != nil {
			t.Fatalf("WriteFile corrupt snapshot failed: %v", err)
		}

		var out, errOut strings.Builder
		if code := run(ctx, []string{"doctor", repo, "--format", "json"}, nil, &out, &errOut); code == 0 {
			t.Fatalf("expected doctor to return non-zero on corrupt snapshot")
		}
		var rep doctorReport
		if err := json.Unmarshal([]byte(out.String()), &rep); err != nil {
			t.Fatalf("unmarshal doctor JSON failed: %v\n%s", err, out.String())
		}
		if rep.Healthy || !rep.Snapshot.Exists || rep.Snapshot.Valid || rep.Snapshot.Error == "" {
			t.Fatalf("expected corrupt snapshot in doctor report: %+v", rep)
		}
	})

	t.Run("help lists clean and doctor", func(t *testing.T) {
		var out, errOut strings.Builder
		if code := run(ctx, []string{"help"}, nil, &out, &errOut); code != 0 {
			t.Fatalf("help failed (%d): %s", code, errOut.String())
		}
		if !strings.Contains(out.String(), "clean [path]") || !strings.Contains(out.String(), "doctor [path]") {
			t.Fatalf("usage missing clean/doctor:\n%s", out.String())
		}
	})

	t.Run("read-only guarantee does not create index.wal", func(t *testing.T) {
		repo := createCLIFixtureRepo(t)
		var idxOut, idxErr strings.Builder
		if code := run(ctx, []string{"index", repo}, nil, &idxOut, &idxErr); code != 0 {
			t.Fatalf("index failed (%d): %s", code, idxErr.String())
		}
		walPath := filepath.Join(repo, ".ggctx", "index.wal")
		_ = os.Remove(walPath)

		var out, errOut strings.Builder
		if code := run(ctx, []string{"doctor", repo, "--format", "json"}, nil, &out, &errOut); code != 0 {
			t.Fatalf("doctor failed (%d): %s", code, errOut.String())
		}
		if _, err := os.Stat(walPath); !os.IsNotExist(err) {
			t.Fatalf("doctor must not create index.wal, stat err=%v", err)
		}
	})

	t.Run("non-existent target path returns non-zero", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "does-not-exist")
		var out, errOut strings.Builder
		if code := run(ctx, []string{"doctor", missing}, nil, &out, &errOut); code != 1 {
			t.Fatalf("expected exit code 1 for missing path, got %d", code)
		}
	})

	t.Run("orphan index.wal without snapshot returns non-zero", func(t *testing.T) {
		repo := createCLIFixtureRepo(t)
		storeDir := filepath.Join(repo, ".ggctx")
		if err := os.MkdirAll(storeDir, 0o755); err != nil {
			t.Fatalf("MkdirAll failed: %v", err)
		}
		if err := os.WriteFile(filepath.Join(storeDir, "index.wal"), []byte{}, 0o600); err != nil {
			t.Fatalf("WriteFile wal failed: %v", err)
		}
		var out, errOut strings.Builder
		if code := run(ctx, []string{"doctor", repo, "--format", "json"}, nil, &out, &errOut); code != 1 {
			t.Fatalf("expected exit code 1 for orphan WAL, got %d", code)
		}
		var rep doctorReport
		if err := json.Unmarshal([]byte(out.String()), &rep); err != nil {
			t.Fatalf("unmarshal doctor JSON failed: %v\n%s", err, out.String())
		}
		if rep.Healthy || rep.Snapshot.Valid || !strings.Contains(rep.Snapshot.Error, "orphan WAL") {
			t.Fatalf("unexpected report for orphan WAL: %+v", rep)
		}
	})

	t.Run("preserves explicit --config in MCPConfig snippet", func(t *testing.T) {
		repo := createCLIFixtureRepo(t)
		cfgFile := filepath.Join(repo, "custom.ggctxrc")
		if err := os.WriteFile(cfgFile, []byte("data_dir = \".custom_ggctx\"\n"), 0o600); err != nil {
			t.Fatalf("WriteFile config failed: %v", err)
		}
		var out, errOut strings.Builder
		if code := run(ctx, []string{"doctor", repo, "--config", cfgFile, "--format", "json"}, nil, &out, &errOut); code != 0 {
			t.Fatalf("doctor failed (%d): %s", code, errOut.String())
		}
		var rep doctorReport
		if err := json.Unmarshal([]byte(out.String()), &rep); err != nil {
			t.Fatalf("unmarshal doctor JSON failed: %v\n%s", err, out.String())
		}
		servers, ok := rep.MCPConfig["mcpServers"].(map[string]any)
		if !ok {
			t.Fatalf("missing mcpServers in MCPConfig: %+v", rep.MCPConfig)
		}
		ggctxCfg, ok := servers["gographctx"].(map[string]any)
		if !ok {
			t.Fatalf("missing gographctx in mcpServers: %+v", servers)
		}
		args, ok := ggctxCfg["args"].([]any)
		if !ok {
			t.Fatalf("missing args in gographctx MCPConfig: %+v", ggctxCfg)
		}
		if !slices.Contains(args, any("--config")) || !slices.Contains(args, any(cfgFile)) {
			t.Fatalf("expected MCPConfig args to include --config %s, got %v", cfgFile, args)
		}
	})

	t.Run("zero-byte index.wal with valid snapshot is healthy", func(t *testing.T) {
		repo := createCLIFixtureRepo(t)
		var idxOut, idxErr strings.Builder
		if code := run(ctx, []string{"index", repo}, nil, &idxOut, &idxErr); code != 0 {
			t.Fatalf("index failed (%d): %s", code, idxErr.String())
		}
		walPath := filepath.Join(repo, ".ggctx", "index.wal")
		if err := os.WriteFile(walPath, []byte{}, 0o600); err != nil {
			t.Fatalf("WriteFile zero-byte wal failed: %v", err)
		}
		var out, errOut strings.Builder
		if code := run(ctx, []string{"doctor", repo, "--format", "json"}, nil, &out, &errOut); code != 0 {
			t.Fatalf("doctor on zero-byte wal failed (%d): %s", code, errOut.String())
		}
		var rep doctorReport
		if err := json.Unmarshal([]byte(out.String()), &rep); err != nil {
			t.Fatalf("unmarshal doctor JSON failed: %v\n%s", err, out.String())
		}
		if !rep.Healthy || !rep.Snapshot.Exists || !rep.Snapshot.Valid {
			t.Fatalf("expected healthy report with zero-byte wal, got %+v", rep)
		}
	})

	t.Run("wal stat error returns non-zero", func(t *testing.T) {
		repo := createCLIFixtureRepo(t)
		storeDir := filepath.Join(repo, ".ggctx")
		if err := os.MkdirAll(storeDir, 0o755); err != nil {
			t.Fatalf("MkdirAll failed: %v", err)
		}
		walPath := filepath.Join(storeDir, "index.wal")
		if err := os.Symlink(walPath, walPath); err != nil {
			t.Skipf("symlink not supported: %v", err)
		}
		var out, errOut strings.Builder
		if code := run(ctx, []string{"doctor", repo, "--format", "json"}, nil, &out, &errOut); code != 1 {
			t.Fatalf("expected exit code 1 on wal stat ELOOP, got %d", code)
		}
		var rep doctorReport
		if err := json.Unmarshal([]byte(out.String()), &rep); err != nil {
			t.Fatalf("unmarshal doctor JSON failed: %v\n%s", err, out.String())
		}
		if rep.Healthy || rep.Snapshot.Valid || rep.Snapshot.Error == "" {
			t.Fatalf("expected unhealthy report on wal stat error: %+v", rep)
		}
	})
}

func TestIncompatibleSnapshotHintsAndDoctorReadOnly(t *testing.T) {
	repo := createCLIFixtureRepo(t)
	var idxOut, idxErr bytes.Buffer
	if code := run(context.Background(), []string{"index", repo}, nil, &idxOut, &idxErr); code != 0 {
		t.Fatalf("initial index failed (%d): %s", code, idxErr.String())
	}

	storeDir := filepath.Join(repo, ".ggctx")
	snapshotPath := filepath.Join(storeDir, storage.SnapshotFileName)
	snapshot, err := os.ReadFile(snapshotPath)
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	binary.LittleEndian.PutUint32(snapshot[8:12], storage.FormatVersion+1)
	if err := os.WriteFile(snapshotPath, snapshot, 0o600); err != nil {
		t.Fatalf("write incompatible snapshot: %v", err)
	}
	originalSnapshot := bytes.Clone(snapshot)

	walPath := filepath.Join(storeDir, storage.WALFileName)
	if err := os.Remove(walPath); err != nil {
		t.Fatalf("remove WAL before read-only doctor check: %v", err)
	}

	bundlePath := filepath.Join(t.TempDir(), "incompatible.tar.gz")
	writeSnapshotBundle(t, bundlePath, snapshot)
	importTarget := t.TempDir()
	tests := []struct {
		name string
		args []string
	}{
		{name: "query", args: []string{"query", "find_symbol", "--path", repo}},
		{name: "serve startup", args: []string{"serve", repo}},
		{name: "watch startup", args: []string{"watch", "--no-mcp", repo}},
		{name: "stats", args: []string{"stats", repo}},
		{name: "export", args: []string{"export", repo, "--out", filepath.Join(t.TempDir(), "index.tar.gz")}},
		{name: "import", args: []string{"import", bundlePath, importTarget}},
		{name: "index without force", args: []string{"index", repo}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			if code := run(context.Background(), tt.args, bytes.NewReader(nil), &out, &errOut); code == 0 {
				t.Fatalf("expected incompatible snapshot to fail; stdout=%s", out.String())
			}
			for _, want := range []string{
				"snapshot format version",
				"supported versions:",
				"gographctx index --force",
			} {
				if !strings.Contains(errOut.String(), want) {
					t.Fatalf("error output missing %q: %s", want, errOut.String())
				}
			}
		})
	}

	var doctorOut, doctorErr bytes.Buffer
	if code := run(context.Background(), []string{"doctor", repo, "--format", "json"}, nil, &doctorOut, &doctorErr); code != 1 {
		t.Fatalf("doctor should report incompatible snapshot (code=%d): %s", code, doctorErr.String())
	}
	var report doctorReport
	if err := json.Unmarshal(doctorOut.Bytes(), &report); err != nil {
		t.Fatalf("decode doctor report: %v\n%s", err, doctorOut.String())
	}
	if report.Healthy || report.Snapshot.Valid ||
		!strings.Contains(report.Snapshot.Error, "snapshot format version") ||
		!strings.Contains(report.Snapshot.Error, "gographctx index --force") {
		t.Fatalf("doctor report should include the actionable version error: %+v", report.Snapshot)
	}
	if _, err := os.Stat(walPath); !os.IsNotExist(err) {
		t.Fatalf("doctor must not create index.wal, stat err=%v", err)
	}
	if got, err := os.ReadFile(snapshotPath); err != nil || !bytes.Equal(got, originalSnapshot) {
		t.Fatalf("doctor modified the incompatible snapshot: err=%v", err)
	}

	var forceOut, forceErr bytes.Buffer
	if code := run(context.Background(), []string{"index", "--force", repo}, nil, &forceOut, &forceErr); code != 0 {
		t.Fatalf("index --force should rebuild incompatible snapshot (%d): %s", code, forceErr.String())
	}
	if _, _, err := storage.ReadSnapshot(snapshotPath); err != nil {
		t.Fatalf("rebuilt snapshot is still unreadable: %v", err)
	}
}

func TestCLISubcommandsQuietFlag(t *testing.T) {
	ctx := context.Background()
	repo := createCLIFixtureRepo(t)

	// index --quiet --verbose should suppress both stdout summary and stderr verbose logs.
	var out, errOut strings.Builder
	if code := run(ctx, []string{"index", "--quiet", "--verbose", repo}, nil, &out, &errOut); code != 0 {
		t.Fatalf("index --quiet failed with code %d: %s", code, errOut.String())
	}
	if out.Len() != 0 || errOut.Len() != 0 {
		t.Fatalf("expected no output for index --quiet, got out=%q err=%q", out.String(), errOut.String())
	}

	// export -q
	out.Reset()
	errOut.Reset()
	bundle := filepath.Join(t.TempDir(), "out.ggctx.tar.gz")
	if code := run(ctx, []string{"export", "-q", "--out", bundle, repo}, nil, &out, &errOut); code != 0 {
		t.Fatalf("export -q failed with code %d: %s", code, errOut.String())
	}
	if out.Len() != 0 || errOut.Len() != 0 {
		t.Fatalf("expected no output for export -q, got out=%q err=%q", out.String(), errOut.String())
	}

	// stats --quiet
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"stats", "--quiet", repo}, nil, &out, &errOut); code != 0 {
		t.Fatalf("stats --quiet failed with code %d: %s", code, errOut.String())
	}
	if out.Len() != 0 || errOut.Len() != 0 {
		t.Fatalf("expected no output for stats --quiet, got out=%q err=%q", out.String(), errOut.String())
	}

	// doctor --quiet
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"doctor", "--quiet", repo}, nil, &out, &errOut); code != 0 {
		t.Fatalf("doctor --quiet failed with code %d: %s", code, errOut.String())
	}
	if out.Len() != 0 || errOut.Len() != 0 {
		t.Fatalf("expected no output for doctor --quiet, got out=%q err=%q", out.String(), errOut.String())
	}

	// clean -q
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"clean", "-q", repo}, nil, &out, &errOut); code != 0 {
		t.Fatalf("clean -q failed with code %d: %s", code, errOut.String())
	}
	if out.Len() != 0 || errOut.Len() != 0 {
		t.Fatalf("expected no output for clean -q, got out=%q err=%q", out.String(), errOut.String())
	}
}

func TestCLIFlagErrors(t *testing.T) {
	repo := t.TempDir()
	missing := filepath.Join(repo, "missing.rc")
	for _, tc := range []struct {
		name    string
		args    []string
		code    int
		message string
	}{
		{"no command", nil, 2, "Usage"},
		{"unknown command", []string{"invalid"}, 2, "unknown command"},
		{"unknown flag", []string{"version", "--unknown"}, 2, "flag provided but not defined: -unknown"},
		{"missing value", []string{"version", "--format"}, 2, "flag needs an argument: -format"},
		{"unsupported format", []string{"index", repo, "--format", "xml"}, 2, "invalid --format"},
		{"invalid worker count", []string{"index", repo, "--workers", "many"}, 2, "invalid value"},
		{"missing config", []string{"index", repo, "--config", missing}, 1, "missing.rc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(t.Context(), tc.args, strings.NewReader(""), &stdout, &stderr)
			if code != tc.code || stdout.Len() != 0 || !strings.Contains(stderr.String(), tc.message) {
				t.Fatalf("got exit %d, stdout %q, stderr %q; want exit %d, empty stdout and stderr containing %q",
					code, stdout.String(), stderr.String(), tc.code, tc.message)
			}
		})
	}
}

func TestWorkerFlagPrecedence(t *testing.T) {
	repo := t.TempDir()
	path := filepath.Join(repo, "custom.rc")
	if err := os.WriteFile(path, []byte("workers = 2"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GGCTX_WORKERS", "3")
	for _, tc := range []struct{ flag, want int }{{0, 3}, {4, 4}} {
		cfg, err := loadRepoConfig(repo, commonFlags{configPath: path, workers: tc.flag})
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Workers != tc.want {
			t.Errorf("workers flag %d: got %d, want %d", tc.flag, cfg.Workers, tc.want)
		}
	}
}

// The display name alone is ambiguous. The interface call should disappear
// from a strict query without removing the concrete caller of the same name.
func TestQueryMixedCallersWithSameName(t *testing.T) {
	repo := createCLIFixtureRepo(t)
	for path, source := range map[string]string{
		"pkg/job.go": `package pkg
type Runner interface{ Run() }
type Worker struct{}
func (Worker) Run() {}
func Start(r Runner) { r.Run() }
`,
		"cmd/app/job.go": `package main
import "example.com/clitest/pkg"
func Start(w pkg.Worker) { w.Run() }
`,
	} {
		if err := os.WriteFile(filepath.Join(repo, filepath.FromSlash(path)), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	query := func(args string) map[string]mcp.CallEdgeSummary {
		t.Helper()
		var out, stderr bytes.Buffer
		if code := run(context.Background(), []string{"query", "get_callers", "--path", repo, "--args", args, "--format", "json"}, nil, &out, &stderr); code != 0 {
			t.Fatalf("get_callers (%d): %s", code, stderr.String())
		}
		var result struct {
			Data struct{ Callers []mcp.CallEdgeSummary }
		}
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		byName := make(map[string]mcp.CallEdgeSummary)
		for _, caller := range result.Data.Callers {
			if caller.Symbol.UID == "" || len(caller.Sites) == 0 {
				t.Fatalf("missing caller identity or call site: %+v", caller)
			}
			byName[caller.Symbol.QName] = caller
		}
		return byName
	}
	all := query(`{"symbol":"pkg::Worker::Run"}`)
	direct, inferred := all["cmd/app::Start"], all["pkg::Start"]
	if len(all) != 2 || direct.Symbol.UID == inferred.Symbol.UID || direct.EdgeKind != "CALLS" || inferred.EdgeKind != "LIKELY_CALLS" {
		t.Fatalf("expected distinct concrete and interface callers: %+v", all)
	}
	strict := query(`{"symbol":"pkg::Worker::Run","include_likely":false}`)
	if len(strict) != 1 || strict["cmd/app::Start"].Symbol.UID != direct.Symbol.UID {
		t.Fatalf("strict query should retain only the concrete caller: %+v", strict)
	}
}
