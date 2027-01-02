package config

import (
	"errors"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestDefaultIgnorePatternsAndCrossPlatformPaths(t *testing.T) {
	m := DefaultIgnoreMatcher()

	ignored := []string{
		".git/",
		".git/config",
		"node_modules/lodash/index.js",
		"pkg/node_modules/x.js",
		"vendor/github.com/pkg/mod.go",
		"src/__pycache__/main.cpython-312.pyc",
		"dist/bundle.js",
		"build/output.bin",
		"target/debug/app",
		".venv/lib/site.py",
		".ggctx/index.ggctx",
		`pkg\node_modules\win.js`,
		`./build/app.exe`,
	}
	for _, p := range ignored {
		if !m.ShouldIgnore(p) {
			t.Errorf("ShouldIgnore(%q) = false, want true", p)
		}
	}

	kept := []string{
		"main.go",
		"internal/graph/graph.go",
		"pkg/builder/build.go", // contains "build" as substring, NOT a "build" dir
		"build",                // regular file named "build" should NOT match dir-only "build/"
		"src/target.go",
		".gitignore",
	}
	for _, p := range kept {
		if m.ShouldIgnore(p) {
			t.Errorf("ShouldIgnore(%q) = true, want false", p)
		}
	}

	// Explicit directory flag matches directory-only rule
	if !m.ShouldIgnorePath("build", true) {
		t.Fatal("ShouldIgnorePath(\"build\", true) should be true for build/ rule")
	}
	if m.ShouldIgnorePath("build", false) {
		t.Fatal("ShouldIgnorePath(\"build\", false) should be false for build/ rule")
	}

	// Nil matcher safety
	var nilMatcher *IgnoreMatcher
	if nilMatcher.ShouldIgnore("a.go") {
		t.Fatal("nil IgnoreMatcher should return false")
	}
}

func TestGitignoreSemanticsGlobsNegationAndChildScoping(t *testing.T) {
	rules := `
# Comments and blank lines should be ignored

*.log
!important.log
/root_only.txt
docs/generated/
**/temp/*.go
a/**/**/z.py
[0-9]?.tmp
[!a-z]_file.txt
\#literal_hash.txt
\!literal_bang.txt
trailing\   
lead_space  \ 
`
	m, err := ParseIgnoreRules("", rules)
	if err != nil {
		t.Fatalf("ParseIgnoreRules failed: %v", err)
	}

	cases := []struct {
		path  string
		isDir bool
		want  bool
	}{
		// Negation overrides earlier wildcard
		{"debug.log", false, true},
		{"sub/debug.log", false, true},
		{"important.log", false, false},
		{"sub/important.log", false, false},

		// Anchored root rule vs nested
		{"root_only.txt", false, true},
		{"sub/root_only.txt", false, false},

		// Directory-only anchored rule
		{"docs/generated", true, true},
		{"docs/generated", false, false},
		{"docs/generated/api.md", false, true},
		{"other/docs/generated/api.md", false, false},

		// Double-star globs (leading & middle)
		{"temp/a.go", false, true},
		{"pkg/sub/temp/b.go", false, true},
		{"pkg/sub/temp/b.py", false, false},
		{"a/z.py", false, true},
		{"a/b/z.py", false, true},
		{"a/b/c/z.py", false, true},

		// Character classes & '?'
		{"1a.tmp", false, true},
		{"1ab.tmp", false, false},
		{"9_file.txt", false, true},
		{"a_file.txt", false, false},

		// Escaped # and ! and trailing space edge cases
		{"#literal_hash.txt", false, true},
		{"!literal_bang.txt", false, true},
		{"trailing ", false, true},
		{"trailing", false, false},
		{"lead_space   ", false, true},
		{"lead_space  ", false, false},
	}
	for _, tc := range cases {
		if got := m.ShouldIgnorePath(tc.path, tc.isDir); got != tc.want {
			t.Errorf("ShouldIgnorePath(%q, isDir=%v) = %v, want %v", tc.path, tc.isDir, got, tc.want)
		}
	}

	if got := stripTrailingUnescapedSpaces(`two_bs\\ `); got != `two_bs\\` {
		t.Fatalf("stripTrailingUnescapedSpaces(even backslashes) = %q, want %q", got, `two_bs\\`)
	}
	if got := stripTrailingUnescapedSpaces(`one_bs\   `); got != `one_bs ` {
		t.Fatalf("stripTrailingUnescapedSpaces(escaped + trailing spaces) = %q, want %q", got, `one_bs `)
	}

	// Excluded ancestor directory blocks re-inclusion of nested files
	dirM, err := NewIgnoreMatcher([]string{"out/", "!out/keep.go"})
	if err != nil {
		t.Fatal(err)
	}
	if !dirM.ShouldIgnore("out/keep.go") {
		t.Fatal("excluded parent dir out/ must keep out/keep.go ignored")
	}

	// Whereas out/* allows re-inclusion because out itself is not excluded
	starM, err := NewIgnoreMatcher([]string{"out/*", "!out/keep.go"})
	if err != nil {
		t.Fatal(err)
	}
	if starM.ShouldIgnore("out/keep.go") {
		t.Fatal("!out/keep.go should un-ignore under non-excluded parent out/*")
	}
	if !starM.ShouldIgnore("out/drop.go") {
		t.Fatal("out/drop.go should remain ignored")
	}

	// Child ignore matcher scoping
	child, err := m.Child("pkg/sub", []string{"!debug.log", "*.gen.go"})
	if err != nil {
		t.Fatal(err)
	}
	if child.ShouldIgnore("pkg/sub/debug.log") {
		t.Fatal("child negation !debug.log should apply inside pkg/sub")
	}
	if !child.ShouldIgnore("pkg/other/debug.log") {
		t.Fatal("child negation under pkg/sub must not affect pkg/other")
	}
	if !child.ShouldIgnore("pkg/sub/deep/foo.gen.go") {
		t.Fatal("child rule *.gen.go should match under pkg/sub")
	}
	if child.ShouldIgnore("root.gen.go") {
		t.Fatal("child rule *.gen.go must not affect files outside pkg/sub")
	}
}

func TestTrailingGlobstarKeepsPrefixTraversable(t *testing.T) {
	type check struct {
		path  string
		isDir bool
		want  bool
	}
	cases := []struct {
		name, baseDir, rules string
		checks               []check
	}{
		{
			"descendants", "", "out/**\n!out/keep.go",
			[]check{{"out", true, false}, {"out/keep.go", false, false},
				{"out/drop.go", false, true}, {"out/sub", true, true},
				{"out/sub/nested.go", false, true}, {"pkg/out/drop.go", false, false}},
		},
		{
			"anchored", "", "/out/**\n!/out/keep.go",
			[]check{{"out", true, false}, {"out/keep.go", false, false},
				{"out/drop.go", false, true}, {"pkg/out", true, false}},
		},
		{
			"scoped", "pkg", "out/**\n!out/keep.go",
			[]check{{"pkg/out", true, false}, {"pkg/out/keep.go", false, false},
				{"pkg/out/drop.go", false, true}, {"other/out/drop.go", false, false}},
		},
		{
			"middle and trailing", "", "a/**/b/**\n!a/**/b/keep.go",
			[]check{{"a/b", true, false}, {"a/b/keep.go", false, false},
				{"a/b/drop.go", false, true}, {"a/x/b", true, false},
				{"a/x/b/keep.go", false, false}, {"a/x/b/drop.go", false, true}},
		},
		{
			"consecutive globstars", "", "out/**/**\n!out/keep.go",
			[]check{{"out", true, false}, {"out/keep.go", false, false},
				{"out/drop.go", false, true}},
		},
		{
			"directory only", "", "out/**/\n!out/sub/",
			[]check{{"out", true, false}, {"out/file.go", false, false},
				{"out/sub", true, false}, {"out/sub/file.go", false, false},
				{"out/sub/deep", true, true}},
		},
		{
			"last match wins", "", "out/**\n!out/keep.go\nout/keep.go\n!out/keep.go",
			[]check{{"out", true, false}, {"out/keep.go", false, false}, {"out/drop.go", false, true}},
		},
		{
			"later exclusion wins", "", "out/**\n!out/keep.go\nout/keep.go",
			[]check{{"out", true, false}, {"out/keep.go", false, true}},
		},
		{
			"explicit ancestor exclusion", "", "out/\n!out/keep.go",
			[]check{{"out", true, true}, {"out/keep.go", false, true}},
		},
		{
			"standalone globstar", "", "**/**",
			[]check{{"top", true, true}, {"top/file.go", false, true}, {"file.go", false, true}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, err := ParseIgnoreRules(tc.baseDir, tc.rules)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range tc.checks {
				if got := m.ShouldIgnorePath(c.path, c.isDir); got != c.want {
					t.Errorf("ShouldIgnorePath(%q, %v) = %v, want %v", c.path, c.isDir, got, c.want)
				}
			}
		})
	}
}

func TestLoadRepoIgnoreMatcherLayeringAndErrors(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("*.tmp\n!keep.tmp\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".ggctxignore"), []byte("*.generated.go\nkeep.tmp\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultConfig()
	m, err := LoadRepoIgnoreMatcher(dir, cfg)
	if err != nil {
		t.Fatalf("LoadRepoIgnoreMatcher failed: %v", err)
	}
	if !m.ShouldIgnore("foo.tmp") || !m.ShouldIgnore("keep.tmp") || !m.ShouldIgnore("api.generated.go") {
		t.Fatal(".ggctxignore did not layer on top of .gitignore")
	}
	if !m.ShouldIgnore("node_modules/a.js") {
		t.Fatal("default ignores missing from LoadRepoIgnoreMatcher")
	}

	// UseGitignore = false skips .gitignore
	cfg.UseGitignore = false
	mNoGit, err := LoadRepoIgnoreMatcher(dir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if mNoGit.ShouldIgnore("foo.tmp") {
		t.Fatal("UseGitignore=false should not load .gitignore")
	}
	if !mNoGit.ShouldIgnore("api.generated.go") {
		t.Fatal("UseGitignore=false should still load .ggctxignore")
	}

	// Custom DataDir ignored automatically
	cfg.DataDir = ".my_index"
	mCustom, err := LoadRepoIgnoreMatcher(dir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !mCustom.ShouldIgnore(".my_index/index.ggctx") {
		t.Fatal("custom DataDir should be ignored automatically")
	}

	// Invalid bracket glob pattern rejected cleanly
	if _, err := NewIgnoreMatcher([]string{"[unclosed"}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig on malformed ignore pattern, got %v", err)
	}

	// ChildFromFile missing file returns parent cleanly
	same, err := m.ChildFromFile("sub", filepath.Join(dir, "nonexistent.ignore"))
	if err != nil || same != m {
		t.Fatalf("ChildFromFile missing file = (%v, %v)", same, err)
	}
}

// TestNestedIgnoreNegationMatrix layers per-directory ignore files the way the
// discovery walk does. Each expectation is also checked against git when present.
func TestNestedIgnoreNegationMatrix(t *testing.T) {
	cases := []struct {
		name    string
		files   map[string]string // directory ("" for root) -> .gitignore content
		ignored []string
		kept    []string
	}{
		{
			"child re-includes a file the root excludes",
			map[string]string{"": "*.log", "pkg": "!keep.log"},
			[]string{"a.log", "pkg/a.log", "other/keep.log"},
			[]string{"pkg/keep.log", "pkg/sub/keep.log"},
		},
		{
			"child excludes a file the root re-includes",
			map[string]string{"": "*.log\n!keep.log", "pkg": "keep.log"},
			[]string{"pkg/keep.log", "pkg/sub/keep.log"},
			[]string{"keep.log", "other/keep.log"},
		},
		{
			"deepest file wins over three levels",
			map[string]string{"": "*.gen", "a": "!*.gen", "a/b": "*.gen"},
			[]string{"x.gen", "a/b/x.gen", "a/b/c/x.gen"},
			[]string{"a/x.gen", "a/c/x.gen"},
		},
		{
			"child cannot re-include below an excluded directory",
			map[string]string{"": "out/", "out": "!keep.go"},
			[]string{"out/keep.go"},
			[]string{"main.go"},
		},
		{
			"child re-includes a directory the root excludes",
			map[string]string{"": "gen/", "pkg": "!gen/"},
			[]string{"gen/a.go", "other/gen/a.go"},
			[]string{"pkg/gen/a.go", "pkg/sub/gen/a.go"},
		},
		{
			"leading slash anchors to the child directory",
			map[string]string{"pkg": "/local.go"},
			[]string{"pkg/local.go"},
			[]string{"local.go", "pkg/sub/local.go"},
		},
		{
			"middle slash anchors to the child directory",
			map[string]string{"pkg": "sub/*.go\n!sub/keep.go"},
			[]string{"pkg/sub/a.go"},
			[]string{"pkg/sub/keep.go", "sub/a.go", "pkg/x/sub/a.go"},
		},
		{
			"leading globstar stays inside the child directory",
			map[string]string{"pkg": "**/tmp/\n!**/keep/tmp/"},
			[]string{"pkg/tmp/a", "pkg/x/tmp/a"},
			[]string{"tmp/a", "pkg/keep/tmp/a"},
		},
		{
			"child negation after a root trailing globstar",
			map[string]string{"": "dist/**", "dist": "!types.d.ts"},
			[]string{"dist/a.js", "dist/sub/a.js", "dist/sub/types.d.ts"},
			[]string{"dist/types.d.ts"},
		},
		{
			"directory-only negation restores traversal but not files",
			map[string]string{"": "data/**", "data": "!*/"},
			[]string{"data/a.csv", "data/sub/a.csv"},
			[]string{"main.go"},
		},
		{
			"allowlist in a child directory",
			map[string]string{"web": "*\n!*/\n!*.ts\n!.gitignore"},
			[]string{"web/a.js", "web/src/a.js"},
			[]string{"a.js", "web/a.ts", "web/src/a.ts"},
		},
		{
			"sibling rules do not leak",
			map[string]string{"a": "*.txt", "ab": "!*.txt\n*.md"},
			[]string{"a/x.txt", "ab/x.md"},
			[]string{"ab/x.txt", "a/x.md", "x.txt", "x.md"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			write := func(rel, content string) {
				full := filepath.Join(root, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			dirs := make([]string, 0, len(tc.files))
			for dir, content := range tc.files {
				dirs = append(dirs, dir)
				write(path.Join(dir, ".gitignore"), content+"\n")
			}
			sort.Strings(dirs) // parents before children

			m := &IgnoreMatcher{}
			for _, dir := range dirs {
				next, err := m.ChildFromFile(dir, filepath.Join(root, filepath.FromSlash(dir), ".gitignore"))
				if err != nil {
					t.Fatal(err)
				}
				m = next
			}
			for _, p := range tc.ignored {
				write(p, "")
				if !m.ShouldIgnorePath(p, false) {
					t.Errorf("ShouldIgnorePath(%q) = false, want true", p)
				}
			}
			for _, p := range tc.kept {
				write(p, "")
				if m.ShouldIgnorePath(p, false) {
					t.Errorf("ShouldIgnorePath(%q) = true, want false", p)
				}
			}

			t.Run("git", func(t *testing.T) {
				listed := gitUntracked(t, root)
				for _, p := range tc.ignored {
					if listed[p] {
						t.Errorf("git does not ignore %q", p)
					}
				}
				for _, p := range tc.kept {
					if !listed[p] {
						t.Errorf("git ignores %q", p)
					}
				}
			})
		})
	}
}

// gitUntracked returns the files git would add in a fresh repository at root,
// without the user's or system's git configuration.
func gitUntracked(t *testing.T, root string) map[string]bool {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	run := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "core.excludesFile=" + os.DevNull}, args...)...)
		cmd.Env = []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "GIT_") {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return string(out)
	}
	run("init", "-q")
	listed := map[string]bool{}
	for _, p := range strings.Split(run("ls-files", "--others", "--exclude-standard", "-z"), "\x00") {
		listed[p] = true
	}
	return listed
}
