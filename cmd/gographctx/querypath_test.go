package main

import (
	"bytes"
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/mcp"
)

// Windows-style input is plain text here, so these cases run on every OS.
func TestQueryPath(t *testing.T) {
	const root = `C:\work\repo`

	// What the MCP handler ends up looking for after queryPath.
	inside := []struct{ name, root, raw string }{
		{"backslashes", root, `a\b\c.go`},
		{"dot slash", root, `./a/b/c.go`},
		{"dot backslash", root, `.\a\b\c.go`},
		{"absolute", root, `C:\work\repo\a\b\c.go`},
		{"lower-case drive", root, `c:\work\repo\a\b\c.go`},
		{"lower-case root drive", `c:\work\repo`, `C:\work\repo\a\b\c.go`},
		{"forward slashes", root, `C:/work/repo/a/b/c.go`},
		{"extended prefix", root, `\\?\C:\work\repo\a\b\c.go`},
		{"extended prefix, lower-case drive", root, `\\?\c:\work\repo\a\b\c.go`},
		{"extended prefix on both", `\\?\C:\work\repo`, `\\?\C:\work\repo\a\b\c.go`},
		{"extended prefix on root only", `\\?\C:\work\repo`, `C:\work\repo\a\b\c.go`},
		{"UNC", `\\server\share\repo`, `\\?\UNC\server\share\repo\a\b\c.go`},
	}
	for _, tt := range inside {
		t.Run(tt.name, func(t *testing.T) {
			if got := mcp.StripRepoPath(tt.root, queryPath(tt.root, tt.raw)); got != "a/b/c.go" {
				t.Errorf("queryPath(%q, %q) resolves to %q, want a/b/c.go", tt.root, tt.raw, got)
			}
		})
	}

	unchanged := []string{
		"",
		"*",
		"pkg",
		"example.com/clitest/pkg",
		"pkg::Store::Fetch",
		"a::b",
		"Type.Method",
		"0123456789abcdef0123456789abcdef",
		`App\Models\User`,
		`odd\name.go`, // a legal file name on Linux
		`C:\work\repo-other\a\b\c.go`,
		`D:\work\repo\a\b\c.go`,
		`\\?\D:\work\repo\a\b\c.go`,
		`\\?\D:\..\a\b\c.go`,
		`\\server\share\a\b\c.go`,
	}
	for _, raw := range unchanged {
		if got := queryPath(root, raw); got != raw {
			t.Errorf("queryPath(%q, %q) = %q, want it unchanged", root, raw, got)
		}
	}
}

func TestQueryAcceptsWindowsStylePaths(t *testing.T) {
	repo := createCLIFixtureRepo(t)

	paths := map[string]string{
		"backslashes":   `pkg\repo.go`,
		"dot slash":     "./pkg/repo.go",
		"dot backslash": `.\pkg\repo.go`,
	}
	dirs := map[string]string{
		"backslash directory": `.\pkg\`,
	}
	// Drive letters only exist in a real repo root on Windows.
	if runtime.GOOS == "windows" {
		abs := filepath.Join(repo, "pkg", "repo.go")
		lower := strings.ToLower(abs[:1]) + abs[1:]
		upper := strings.ToUpper(abs[:1]) + abs[1:]
		paths["upper-case drive"] = upper
		paths["lower-case drive"] = lower
		paths["extended prefix"] = `\\?\` + upper
		paths["extended prefix, lower-case drive"] = `\\?\` + lower
		dirs["absolute directory"] = filepath.Join(repo, "pkg")
		dirs["extended prefix directory"] = `\\?\` + filepath.Join(repo, "pkg")
	}

	query := func(t *testing.T, args ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		args = append([]string{"query"}, args...)
		args = append(args, "--path", repo)
		if code := run(context.Background(), args, nil, &out, &errOut); code != 0 {
			t.Fatalf("run(%q) = %d: %s", args, code, errOut.String())
		}
		return out.String()
	}

	for name, p := range paths {
		t.Run(name, func(t *testing.T) {
			if got := query(t, "file_outline", "--file", p); !strings.Contains(got, "pkg::Store::Fetch") {
				t.Errorf("file_outline --file %s did not find the file:\n%s", p, got)
			}
			if got := query(t, "file_outline", p); !strings.Contains(got, "pkg::Store::Fetch") {
				t.Errorf("file_outline %s did not find the file:\n%s", p, got)
			}
			if got := query(t, "get_callers", "Fetch", "--file", p); !strings.Contains(got, "cmd/app::main") {
				t.Errorf("get_callers --file %s did not find the caller:\n%s", p, got)
			}
			deps := query(t, "get_dependencies", "--target", p)
			if !strings.Contains(deps, `"matched_files": 1`) {
				t.Errorf("get_dependencies --target %s did not match one file:\n%s", p, deps)
			}
		})
	}
	for name, p := range dirs {
		t.Run(name, func(t *testing.T) {
			if got := query(t, "get_dependencies", "--target", p); !strings.Contains(got, `"matched_files": 1`) {
				t.Errorf("get_dependencies --target %s did not match one file:\n%s", p, got)
			}
		})
	}
}
