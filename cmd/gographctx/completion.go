package main

import (
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/roshankumar0036singh/gographctx/internal/mcp"
)

var (
	completionSubcommands = []string{
		"index",
		"serve",
		"watch",
		"query",
		"stats",
		"export",
		"import",
		"clean",
		"doctor",
		"completion",
		"version",
		"help",
	}
	completionShells = []string{"bash", "zsh", "fish", "powershell"}
	commonFlagNames  = []string{"--config", "--force", "--workers", "--format", "--verbose", "--help"}
)

func runCompletion(args []string, out io.Writer, errOut io.Writer) int {
	fs := flag.NewFlagSet("completion", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Usage = func() {
		printCompletionUsage(errOut)
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	if fs.NArg() != 1 {
		printCompletionUsage(errOut)
		return 2
	}

	shell := strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	script, ok := buildCompletionScript(shell)
	if !ok {
		_, _ = fmt.Fprintf(errOut, "unsupported shell %q (expected bash, zsh, fish, or powershell)\n\n", fs.Arg(0))
		printCompletionUsage(errOut)
		return 2
	}

	_, _ = io.WriteString(out, script)
	return 0
}

func printCompletionUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, `Usage:
  gographctx completion <bash|zsh|fish|powershell>

Generate a shell completion script for gographctx.

Supported shells:
  bash          Bourne Again SHell
  zsh           Z shell
  fish          Friendly Interactive SHell
  powershell    PowerShell
`)
}

func registeredToolNames() []string {
	defs := mcp.AllToolDefinitions()
	names := make([]string, 0, len(defs))
	for _, d := range defs {
		names = append(names, d.Name)
	}
	return names
}

func buildCompletionScript(shell string) (string, bool) {
	tools := registeredToolNames()
	switch shell {
	case "bash":
		return buildBashCompletion(tools), true
	case "zsh":
		return buildZshCompletion(tools), true
	case "fish":
		return buildFishCompletion(tools), true
	case "powershell":
		return buildPowerShellCompletion(tools), true
	default:
		return "", false
	}
}

func buildBashCompletion(tools []string) string {
	subcmds := strings.Join(completionSubcommands, " ")
	shells := strings.Join(completionShells, " ")
	toolList := strings.Join(tools, " ")
	flags := strings.Join(commonFlagNames, " ")

	return fmt.Sprintf(`# bash completion for gographctx
_gographctx_completions() {
    local cur prev cmd
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev=""
    if [[ ${COMP_CWORD} -gt 0 ]]; then
        prev="${COMP_WORDS[COMP_CWORD-1]}"
    fi
    cmd=""
    if [[ ${COMP_CWORD} -ge 1 ]]; then
        cmd="${COMP_WORDS[1]}"
    fi

    if [[ ${COMP_CWORD} -eq 1 ]]; then
        if [[ "${cur}" == -* ]]; then
            COMPREPLY=( $(compgen -W "--help --version -h -v" -- "${cur}") )
        else
            COMPREPLY=( $(compgen -W "%s" -- "${cur}") )
        fi
        return 0
    fi

    if [[ "${cur}" == -* ]]; then
        COMPREPLY=( $(compgen -W "%s" -- "${cur}") )
        return 0
    fi

    case "${cmd}" in
        query)
            if [[ ${COMP_CWORD} -eq 2 ]] || [[ "${prev}" == "query" ]]; then
                COMPREPLY=( $(compgen -W "%s" -- "${cur}") )
                return 0
            fi
            ;;
        completion)
            if [[ ${COMP_CWORD} -eq 2 ]] || [[ "${prev}" == "completion" ]]; then
                COMPREPLY=( $(compgen -W "%s" -- "${cur}") )
                return 0
            fi
            ;;
    esac

    COMPREPLY=( $(compgen -f -- "${cur}") )
    return 0
}

complete -F _gographctx_completions gographctx
`, subcmds, flags, toolList, shells)
}

func buildZshCompletion(tools []string) string {
	var b strings.Builder
	b.WriteString("#compdef gographctx\n\n")
	b.WriteString("_gographctx() {\n")
	b.WriteString("    local -a subcommands tools shells\n")
	b.WriteString("    subcommands=(\n")
	for _, cmd := range completionSubcommands {
		fmt.Fprintf(&b, "        '%s'\n", cmd)
	}
	b.WriteString("    )\n")
	b.WriteString("    tools=(\n")
	for _, tool := range tools {
		fmt.Fprintf(&b, "        '%s'\n", tool)
	}
	b.WriteString("    )\n")
	b.WriteString("    shells=(\n")
	for _, sh := range completionShells {
		fmt.Fprintf(&b, "        '%s'\n", sh)
	}
	b.WriteString("    )\n\n")
	b.WriteString(`    if (( CURRENT == 2 )); then
        _describe 'command' subcommands
        return
    fi

    case "${words[2]}" in
        query)
            if (( CURRENT == 3 )); then
                _describe 'mcp tool' tools
                return
            fi
            ;;
        completion)
            if (( CURRENT == 3 )); then
                _describe 'shell' shells
                return
            fi
            ;;
    esac

    _files
}

compdef _gographctx gographctx
`)
	return b.String()
}

func buildFishCompletion(tools []string) string {
	var b strings.Builder
	b.WriteString("# fish completion for gographctx\n")
	b.WriteString("complete -c gographctx -e\n\n")

	for _, cmd := range completionSubcommands {
		fmt.Fprintf(&b, "complete -c gographctx -f -n '__fish_use_subcommand' -a '%s'\n", cmd)
	}
	b.WriteString("\n")

	for _, tool := range tools {
		fmt.Fprintf(&b, "complete -c gographctx -f -n '__fish_seen_subcommand_from query' -a '%s'\n", tool)
	}
	b.WriteString("\n")

	for _, sh := range completionShells {
		fmt.Fprintf(&b, "complete -c gographctx -f -n '__fish_seen_subcommand_from completion' -a '%s'\n", sh)
	}
	b.WriteString("\n")

	b.WriteString("complete -c gographctx -l config -d 'Path to .ggctxrc config file' -r\n")
	b.WriteString("complete -c gographctx -l force -d 'Force full re-index'\n")
	b.WriteString("complete -c gographctx -l workers -d 'Worker concurrency override' -x\n")
	b.WriteString("complete -c gographctx -l format -d 'Output format: json or text' -x -a 'json text'\n")
	b.WriteString("complete -c gographctx -l verbose -d 'Verbose logging to stderr'\n")
	b.WriteString("complete -c gographctx -s h -l help -d 'Show help'\n")
	return b.String()
}

func buildPowerShellCompletion(tools []string) string {
	quoteList := func(items []string) string {
		quoted := make([]string, len(items))
		for i, item := range items {
			quoted[i] = "'" + item + "'"
		}
		return strings.Join(quoted, ", ")
	}

	return fmt.Sprintf(`# PowerShell completion for gographctx
Register-ArgumentCompleter -Native -CommandName 'gographctx' -ScriptBlock {
    param($wordToComplete, $commandAst, $cursorPosition)

    $subcommands = @(%s)
    $tools = @(%s)
    $shells = @(%s)
    $flags = @(%s)

    $tokens = @($commandAst.CommandElements | ForEach-Object { $_.Extent.Text })
    $tokenCount = $tokens.Count
    if ([string]::IsNullOrEmpty($wordToComplete)) {
        $argIndex = $tokenCount
    } else {
        $argIndex = $tokenCount - 1
    }

    $candidates = @()
    if ($wordToComplete -like '-*') {
        $candidates = $flags
    } elseif ($argIndex -le 1) {
        $candidates = $subcommands
    } elseif ($tokens.Count -ge 2) {
        switch ($tokens[1]) {
            'query' {
                if ($argIndex -eq 2) { $candidates = $tools }
            }
            'completion' {
                if ($argIndex -eq 2) { $candidates = $shells }
            }
        }
    }

    $candidates | Where-Object { $_ -like "$wordToComplete*" } | ForEach-Object {
        [System.Management.Automation.CompletionResult]::new($_, $_, 'ParameterValue', $_)
    }
}
`, quoteList(completionSubcommands), quoteList(tools), quoteList(completionShells), quoteList(commonFlagNames))
}
