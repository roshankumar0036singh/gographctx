package main

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/roshankumar0036singh/gographctx/internal/mcp"
)

const completionCommands = "index serve watch query stats export import clean doctor version completion help"
const completionShells = "bash zsh fish powershell"
const completionUsage = "Usage: gographctx completion <bash|zsh|fish|powershell>"

func runCompletion(args []string, out, errOut io.Writer) int {
	if len(args) != 1 {
		_, _ = fmt.Fprintln(errOut, completionUsage)
		return 2
	}
	if args[0] == "-h" || args[0] == "--help" {
		_, _ = fmt.Fprintln(out, completionUsage)
		return 0
	}

	var script string
	switch args[0] {
	case "bash":
		script = bashCompletion
	case "zsh":
		script = zshCompletion
	case "fish":
		script = fishCompletion
	case "powershell":
		script = powershellCompletion
	default:
		_, _ = fmt.Fprintf(errOut, "unsupported shell %q\n%s\n", args[0], completionUsage)
		return 2
	}

	definitions := mcp.AllToolDefinitions()
	tools := make([]string, 0, len(definitions))
	for _, tool := range definitions {
		tools = append(tools, tool.Name)
	}
	slices.Sort(tools)
	replacer := strings.NewReplacer(
		"@COMMANDS@", completionCommands,
		"@TOOLS@", strings.Join(tools, " "),
		"@SHELLS@", completionShells,
	)
	if _, err := io.WriteString(out, replacer.Replace(script)); err != nil {
		_, _ = fmt.Fprintf(errOut, "write completion: %v\n", err)
		return 1
	}
	return 0
}

const bashCompletion = `_gographctx() {
    local cur="${COMP_WORDS[COMP_CWORD]}" candidates="" candidate
    COMPREPLY=()
    case "$COMP_CWORD" in
        1) candidates="@COMMANDS@" ;;
        2)
            case "${COMP_WORDS[1]}" in
                query) candidates="@TOOLS@" ;;
                completion) candidates="@SHELLS@" ;;
            esac
            ;;
    esac
    if [[ -n "$candidates" ]]; then
        while IFS= read -r candidate; do
            COMPREPLY+=("$candidate")
        done < <(compgen -W "$candidates" -- "$cur")
    fi
}
complete -o default -F _gographctx gographctx
`

const zshCompletion = `_gographctx() {
    case "$CURRENT" in
        2) compadd -- @COMMANDS@ ;;
        3)
            case "${words[2]}" in
                query) compadd -- @TOOLS@ ;;
                completion) compadd -- @SHELLS@ ;;
                *) _files ;;
            esac
            ;;
        *) _files ;;
    esac
}
compdef _gographctx gographctx
`

const fishCompletion = `complete -c gographctx -n '__fish_use_subcommand' -f -a '@COMMANDS@'
complete -c gographctx -n 'test (count (commandline -opc)) -eq 2; and __fish_seen_subcommand_from query' -f -a '@TOOLS@'
complete -c gographctx -n 'test (count (commandline -opc)) -eq 2; and __fish_seen_subcommand_from completion' -f -a '@SHELLS@'
`

const powershellCompletion = `Register-ArgumentCompleter -Native -CommandName gographctx,gographctx.exe -ScriptBlock {
    param($wordToComplete, $commandAst, $cursorPosition)
    $prefixStart = $cursorPosition - $wordToComplete.Length
    $before = @($commandAst.CommandElements | Where-Object { $_.Extent.EndOffset -le $prefixStart })
    $candidates = @()
    if ($before.Count -eq 1) {
        $candidates = '@COMMANDS@' -split ' '
    } elseif ($before.Count -eq 2) {
        switch ($before[1].Value) {
            'query' { $candidates = '@TOOLS@' -split ' ' }
            'completion' { $candidates = '@SHELLS@' -split ' ' }
        }
    }
    foreach ($candidate in $candidates) {
        if ($candidate.StartsWith($wordToComplete, [StringComparison]::OrdinalIgnoreCase)) {
            [System.Management.Automation.CompletionResult]::new($candidate, $candidate, 'ParameterValue', $candidate)
        }
    }
}
`
