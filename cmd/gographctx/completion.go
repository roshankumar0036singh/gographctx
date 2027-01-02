package main

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/roshankumar0036singh/gographctx/internal/mcp"
)

type completionCommand struct {
	name  string
	flags []string
}

// commonCompletionFlags mirrors registerCommonFlags.
var commonCompletionFlags = []string{"--config", "--force", "--format", "--quiet", "--verbose", "--workers", "-q"}

// completionCommandTable feeds all four scripts. Tests compare it with the
// dispatch in run and with each command's FlagSet.
var completionCommandTable = []completionCommand{
	{"index", commonCompletionFlags},
	{"serve", withCommonFlags("--allow-insecure-remote", "--auth-token", "--cors-origin", "--http")},
	{"watch", withCommonFlags("--allow-insecure-remote", "--auth-token", "--cors-origin", "--http", "--no-mcp")},
	{"query", withCommonFlags("--args", "--depth", "--file", "--from", "--limit", "--path", "--symbol", "--target", "--to")},
	{"stats", withCommonFlags("--audit", "--by-language", "--by-tier", "--lang")},
	{"export", withCommonFlags("--include", "--out")},
	{"import", commonCompletionFlags},
	{"clean", commonCompletionFlags},
	{"doctor", commonCompletionFlags},
	{"version", []string{"--format"}},
	{"completion", []string{"--help", "-h"}},
	{"help", nil},
}

// completionTopFlags are accepted in place of a command.
var completionTopFlags = []string{"--help", "--version", "-h", "-v"}

func withCommonFlags(flags ...string) []string {
	return slices.Concat(commonCompletionFlags, flags)
}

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
	var commands []string
	var bashFlags, zshFlags, fishFlags, powershellFlags strings.Builder
	for _, command := range completionCommandTable {
		commands = append(commands, command.name)
		if len(command.flags) == 0 {
			continue
		}
		joined := strings.Join(command.flags, " ")
		_, _ = fmt.Fprintf(&bashFlags, "            %s) candidates=\"%s\" ;;\n", command.name, joined)
		_, _ = fmt.Fprintf(&zshFlags, "            %s) compadd -- %s ;;\n", command.name, joined)
		_, _ = fmt.Fprintf(&powershellFlags, "        '%s' = '%s'\n", command.name, joined)
		for _, flag := range command.flags {
			_, _ = fmt.Fprintf(&fishFlags, "complete -c gographctx -n '__fish_seen_subcommand_from %s' %s\n", command.name, fishFlag(flag))
		}
	}
	for _, flag := range completionTopFlags {
		_, _ = fmt.Fprintf(&fishFlags, "complete -c gographctx -n '__fish_use_subcommand' %s\n", fishFlag(flag))
	}

	replacer := strings.NewReplacer(
		"@COMMANDS@", strings.Join(commands, " "),
		"@TOPFLAGS@", strings.Join(completionTopFlags, " "),
		"@TOOLS@", strings.Join(tools, " "),
		"@SHELLS@", completionShells,
		"@BASHFLAGS@", bashFlags.String(),
		"@ZSHFLAGS@", zshFlags.String(),
		"@FISHFLAGS@", fishFlags.String(),
		"@POWERSHELLFLAGS@", powershellFlags.String(),
	)
	if _, err := io.WriteString(out, replacer.Replace(script)); err != nil {
		_, _ = fmt.Fprintf(errOut, "write completion: %v\n", err)
		return 1
	}
	return 0
}

// fishFlag renders "--name" as "-l name" and "-n" as "-s n".
func fishFlag(flag string) string {
	if long, ok := strings.CutPrefix(flag, "--"); ok {
		return "-l " + long
	}
	return "-s " + strings.TrimPrefix(flag, "-")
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
    if [[ "$cur" == -* ]]; then
        candidates=""
        if [[ "$COMP_CWORD" -eq 1 ]]; then
            candidates="@TOPFLAGS@"
        else
            case "${COMP_WORDS[1]}" in
@BASHFLAGS@            esac
        fi
    fi
    if [[ -n "$candidates" ]]; then
        while IFS= read -r candidate; do
            COMPREPLY+=("$candidate")
        done < <(compgen -W "$candidates" -- "$cur")
    fi
}
complete -o default -F _gographctx gographctx
`

const zshCompletion = `_gographctx() {
    if [[ "$PREFIX" == -* ]]; then
        if (( CURRENT == 2 )); then
            compadd -- @TOPFLAGS@
            return
        fi
        case "${words[2]}" in
@ZSHFLAGS@            *) _files ;;
        esac
        return
    fi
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
@FISHFLAGS@`

const powershellCompletion = `Register-ArgumentCompleter -Native -CommandName gographctx,gographctx.exe -ScriptBlock {
    param($wordToComplete, $commandAst, $cursorPosition)
    $prefixStart = $cursorPosition - $wordToComplete.Length
    $before = @($commandAst.CommandElements | Where-Object { $_.Extent.EndOffset -le $prefixStart })
    $candidates = @()
    $flags = @{
@POWERSHELLFLAGS@    }
    if ($wordToComplete.StartsWith('-')) {
        if ($before.Count -eq 1) {
            $candidates = '@TOPFLAGS@' -split ' '
        } elseif ($before.Count -gt 1 -and $flags.ContainsKey([string]$before[1].Value)) {
            $candidates = $flags[[string]$before[1].Value] -split ' '
        }
    } elseif ($before.Count -eq 1) {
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
