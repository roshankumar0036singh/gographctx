package main

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/mcp"
)

// completionScript returns the script printed by "completion <shell>".
func completionScript(t *testing.T, shell string) string {
	t.Helper()
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"completion", shell}, nil, &out, &errOut); code != 0 {
		t.Fatalf("completion failed (%d): %s", code, errOut.String())
	}
	if errOut.Len() != 0 || out.Len() == 0 {
		t.Fatalf("unexpected completion output: stdout=%q stderr=%q", out.String(), errOut.String())
	}
	return out.String()
}

// dispatchCases reads the case strings of the switches in run (main.go), so a
// newly dispatched command is seen here without updating any list.
func dispatchCases(t *testing.T) (commands, topFlags []string) {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "run" {
			continue
		}
		ast.Inspect(fn, func(node ast.Node) bool {
			clause, ok := node.(*ast.CaseClause)
			if !ok {
				return true
			}
			for _, expr := range clause.List {
				literal, ok := expr.(*ast.BasicLit)
				if !ok {
					t.Fatalf("run has a non-literal case; update dispatchCases")
				}
				value, err := strconv.Unquote(literal.Value)
				if err != nil {
					t.Fatal(err)
				}
				if strings.HasPrefix(value, "-") {
					topFlags = append(topFlags, value)
				} else {
					commands = append(commands, value)
				}
			}
			return true
		})
	}
	if len(commands) == 0 || len(topFlags) == 0 {
		t.Fatal("no dispatch cases found in run")
	}
	return commands, topFlags
}

func sorted(values []string) []string {
	return slices.Sorted(slices.Values(values))
}

func TestCompletionTableMatchesDispatch(t *testing.T) {
	commands, topFlags := dispatchCases(t)

	var listed []string
	for _, command := range completionCommandTable {
		listed = append(listed, command.name)
	}
	if got, want := sorted(listed), sorted(commands); !slices.Equal(got, want) {
		t.Errorf("completion commands = %v, run dispatches %v", got, want)
	}
	if got, want := sorted(completionTopFlags), sorted(topFlags); !slices.Equal(got, want) {
		t.Errorf("completion top-level flags = %v, run dispatches %v", got, want)
	}
}

// TestCompletionTableMatchesFlagSets compares the table with the flag list
// that each command's own FlagSet prints for -h.
func TestCompletionTableMatchesFlagSets(t *testing.T) {
	flagLine := regexp.MustCompile(`(?m)^  -([A-Za-z0-9-]+)`)
	for _, command := range completionCommandTable {
		t.Run(command.name, func(t *testing.T) {
			switch command.name {
			case "help":
				if len(command.flags) != 0 {
					t.Fatalf("help takes no flags, table has %v", command.flags)
				}
				return
			case "completion": // handles its two flags itself, without a FlagSet
				if got := sorted(command.flags); !slices.Equal(got, []string{"--help", "-h"}) {
					t.Fatalf("completion flags = %v", got)
				}
				for _, flag := range command.flags {
					var out, errOut bytes.Buffer
					if code := run(context.Background(), []string{command.name, flag}, nil, &out, &errOut); code != 0 {
						t.Errorf("completion %s exit = %d: %s", flag, code, errOut.String())
					}
				}
				return
			}

			var out, errOut bytes.Buffer
			code := run(context.Background(), []string{command.name, "-h"}, nil, &out, &errOut)
			if code != 2 || !strings.Contains(errOut.String(), "Usage of "+command.name+":") {
				t.Fatalf("no flag usage for %q (exit %d): %s", command.name, code, errOut.String())
			}
			var defined []string
			for _, match := range flagLine.FindAllStringSubmatch(errOut.String(), -1) {
				if len(match[1]) == 1 {
					defined = append(defined, "-"+match[1])
				} else {
					defined = append(defined, "--"+match[1])
				}
			}
			if got, want := sorted(command.flags), sorted(defined); !slices.Equal(got, want) {
				t.Errorf("completion flags = %v, FlagSet defines %v", got, want)
			}
		})
	}
}

// shellCommand returns a command for the first of names that can run, or skips.
func shellCommand(t *testing.T, names []string, probe []string, args ...string) *exec.Cmd {
	t.Helper()
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil && exec.Command(path, probe...).Run() == nil {
			return exec.Command(path, args...)
		}
	}
	t.Skipf("%s not available", strings.Join(names, " or "))
	return nil
}

func TestCompletionScriptSyntax(t *testing.T) {
	const parsePowerShell = `$errs = $null; ` +
		`[void][System.Management.Automation.Language.Parser]::ParseInput([Console]::In.ReadToEnd(), [ref]$null, [ref]$errs); ` +
		`if ($errs.Count) { $errs | Out-String; exit 1 }`
	version := []string{"--version"}
	for _, tt := range []struct {
		shell       string
		names       []string
		probe, args []string
	}{
		{"bash", []string{"bash"}, version, []string{"-n"}},
		{"zsh", []string{"zsh"}, version, []string{"-n"}},
		{"fish", []string{"fish"}, version, []string{"--no-execute"}},
		{"powershell", []string{"pwsh", "powershell"}, []string{"-NoProfile", "-Command", "exit 0"},
			[]string{"-NoProfile", "-NonInteractive", "-Command", parsePowerShell}},
	} {
		t.Run(tt.shell, func(t *testing.T) {
			cmd := shellCommand(t, tt.names, tt.probe, tt.args...)
			cmd.Stdin = strings.NewReader(completionScript(t, tt.shell))
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("syntax check failed: %v\n%s", err, output)
			}
		})
	}
}

// TestBashCompletionFlags runs the generated function, completing "-" after
// each command and in place of a command.
func TestBashCompletionFlags(t *testing.T) {
	cmd := shellCommand(t, []string{"bash"}, []string{"--version"})
	script := completionScript(t, "bash")
	script += `COMP_WORDS=(gographctx -); COMP_CWORD=1; _gographctx; echo "top:${COMPREPLY[*]}"` + "\n"
	want := []string{"top:" + strings.Join(completionTopFlags, " ")}
	for _, command := range completionCommandTable {
		script += fmt.Sprintf(`COMP_WORDS=(gographctx %[1]s -); COMP_CWORD=2; _gographctx; echo "%[1]s:${COMPREPLY[*]}"`+"\n", command.name)
		want = append(want, command.name+":"+strings.Join(command.flags, " "))
	}

	cmd.Stdin = strings.NewReader(script)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("bash failed: %v\n%s", err, output)
	}
	got := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(output), "\r", "")), "\n")
	if !slices.Equal(got, want) {
		t.Errorf("bash candidates:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestCLICompletion(t *testing.T) {
	markers := map[string]string{
		"bash":       "complete -o default -F _gographctx gographctx",
		"zsh":        "compdef _gographctx gographctx",
		"fish":       "complete -c gographctx",
		"powershell": "Register-ArgumentCompleter -Native",
	}
	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		t.Run(shell, func(t *testing.T) {
			script := completionScript(t, shell)
			if !strings.Contains(script, markers[shell]) {
				t.Errorf("missing shell marker %q", markers[shell])
			}
			if regexp.MustCompile(`@[A-Z]+@`).MatchString(script) {
				t.Error("unreplaced placeholder in script")
			}
			commands, _ := dispatchCases(t)
			for _, cmd := range commands {
				if !strings.Contains(script, cmd) {
					t.Errorf("missing command %q", cmd)
				}
			}
			// Each script must offer every flag under its own command.
			for _, command := range completionCommandTable {
				joined := strings.Join(command.flags, " ")
				var lines []string
				switch {
				case joined == "":
				case shell == "bash":
					lines = []string{command.name + `) candidates="` + joined + `" ;;`}
				case shell == "zsh":
					lines = []string{command.name + ") compadd -- " + joined + " ;;"}
				case shell == "powershell":
					lines = []string{"'" + command.name + "' = '" + joined + "'"}
				case shell == "fish":
					for _, flag := range command.flags {
						option := "-s " + strings.TrimPrefix(flag, "-")
						if long, ok := strings.CutPrefix(flag, "--"); ok {
							option = "-l " + long
						}
						lines = append(lines, "__fish_seen_subcommand_from "+command.name+"' "+option+"\n")
					}
				}
				for _, line := range lines {
					if !strings.Contains(script, line) {
						t.Errorf("missing %q", line)
					}
				}
			}
			for _, tool := range mcp.AllToolDefinitions() {
				if !strings.Contains(script, tool.Name) {
					t.Errorf("missing MCP tool %q", tool.Name)
				}
			}
			for _, candidate := range []string{"bash", "zsh", "fish", "powershell"} {
				if !strings.Contains(script, candidate) {
					t.Errorf("missing shell %q", candidate)
				}
			}
		})
	}
}

func TestCLICompletionInvalidArguments(t *testing.T) {
	for _, args := range [][]string{
		{"completion"}, {"completion", "unknown"}, {"completion", "bash", "extra"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var out, errOut bytes.Buffer
			if code := run(context.Background(), args, nil, &out, &errOut); code != 2 {
				t.Fatalf("exit = %d, want 2", code)
			}
			if out.Len() != 0 || !strings.Contains(errOut.String(), "completion <bash|zsh|fish|powershell>") {
				t.Fatalf("unexpected output: stdout=%q stderr=%q", out.String(), errOut.String())
			}
		})
	}
}
