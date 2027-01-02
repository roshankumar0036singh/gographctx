package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/roshankumar0036singh/gographctx/internal/config"
	"github.com/roshankumar0036singh/gographctx/internal/pipeline"
)

// maxParseHotspots bounds how many failing files doctor lists.
const maxParseHotspots = 10

type doctorParseStatus struct {
	FilesChecked    int                        `json:"files_checked"`
	FilesWithErrors int                        `json:"files_with_errors"`
	Hotspots        []pipeline.SyntaxErrorFile `json:"hotspots,omitempty"`
	Error           string                     `json:"error,omitempty"`
}

type doctorMCPDrift struct {
	Path   string `json:"path"`
	Server string `json:"server,omitempty"`
	Issue  string `json:"issue"`
}

type doctorMCPStatus struct {
	Checked []string         `json:"checked"`
	Drift   []doctorMCPDrift `json:"drift,omitempty"`
}

type mcpServerEntry struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

func checkParseErrors(ctx context.Context, absRoot string, cfg config.Config) doctorParseStatus {
	checked, bad, err := pipeline.FindSyntaxErrors(ctx, absRoot, cfg)
	if err != nil {
		return doctorParseStatus{Error: err.Error()}
	}
	status := doctorParseStatus{FilesChecked: checked, FilesWithErrors: len(bad)}
	status.Hotspots = bad[:min(len(bad), maxParseHotspots)]
	return status
}

// checkMCPDrift inspects the workspace MCP client configs for gographctx
// entries whose binary or repository path no longer matches this checkout.
func checkMCPDrift(absRoot string) doctorMCPStatus {
	status := doctorMCPStatus{Checked: []string{}}
	for _, rel := range []string{".mcp.json", ".cursor/mcp.json", ".vscode/mcp.json"} {
		raw, err := os.ReadFile(filepath.Join(absRoot, filepath.FromSlash(rel)))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		status.Checked = append(status.Checked, rel)
		var doc struct {
			MCPServers map[string]mcpServerEntry `json:"mcpServers"`
			Servers    map[string]mcpServerEntry `json:"servers"` // VS Code
		}
		if err == nil {
			err = json.Unmarshal(raw, &doc)
		}
		if err != nil {
			status.Drift = append(status.Drift, doctorMCPDrift{Path: rel, Issue: "cannot read as plain JSON: " + err.Error()})
			continue
		}
		for _, servers := range []map[string]mcpServerEntry{doc.MCPServers, doc.Servers} {
			names := make([]string, 0, len(servers))
			for name := range servers {
				names = append(names, name)
			}
			slices.Sort(names)
			for _, name := range names {
				for _, issue := range mcpEntryIssues(absRoot, servers[name]) {
					status.Drift = append(status.Drift, doctorMCPDrift{Path: rel, Server: name, Issue: issue})
				}
			}
		}
	}
	return status
}

// mcpEntryIssues checks a server entry that runs gographctx, either directly or
// through a package runner. Other entries, including containers, are skipped.
func mcpEntryIssues(absRoot string, entry mcpServerEntry) []string {
	expand := strings.NewReplacer("${workspaceFolder}", absRoot).Replace
	command := expand(entry.Command)
	base := strings.TrimSuffix(strings.ToLower(filepath.Base(command)), ".exe")
	direct := base == "gographctx"
	runner := base == "npx" || base == "uvx" || base == "bunx"
	if !direct && !(runner && slices.ContainsFunc(entry.Args, func(a string) bool { return strings.Contains(a, "gographctx") })) {
		return nil
	}

	var issues []string
	if direct && !strings.Contains(command, "${") {
		lookup := command
		// Relative paths such as ./bin/gographctx are relative to the workspace.
		if !filepath.IsAbs(lookup) && strings.ContainsAny(lookup, `/\`) {
			lookup = filepath.Join(absRoot, lookup)
		}
		if _, err := exec.LookPath(lookup); err != nil {
			issues = append(issues, fmt.Sprintf("binary %q not found or not executable", entry.Command))
		}
	}

	start := slices.IndexFunc(entry.Args, func(a string) bool { return a == "serve" || a == "watch" })
	if start < 0 {
		return issues
	}
	rest := entry.Args[start+1:]
	for i := 0; i < len(rest); i++ {
		switch a := rest[i]; {
		case a == "--config" || a == "-config" || a == "--workers" || a == "-workers" ||
			a == "--format" || a == "-format" || a == "--http" || a == "-http" ||
			a == "--auth-token" || a == "-auth-token":
			i++ // skip the flag's value
		case strings.HasPrefix(a, "-"):
		default:
			repo := expand(a)
			if strings.Contains(repo, "${") {
				return issues
			}
			if !filepath.IsAbs(repo) {
				repo = filepath.Join(absRoot, repo)
			}
			if !sameDir(repo, absRoot) {
				issues = append(issues, fmt.Sprintf("repository path %q does not point to %s", a, absRoot))
			}
			return issues
		}
	}
	return issues
}

func sameDir(a, b string) bool {
	ai, aErr := os.Stat(a)
	bi, bErr := os.Stat(b)
	return aErr == nil && bErr == nil && os.SameFile(ai, bi)
}

func writeDoctorWarnings(out io.Writer, r doctorReport) {
	p := r.ParseErrors
	if p.Error != "" {
		_, _ = fmt.Fprintf(out, "  Parse errors : check failed: %s\n", p.Error)
	} else {
		_, _ = fmt.Fprintf(out, "  Parse errors : %d of %d files\n", p.FilesWithErrors, p.FilesChecked)
		for _, f := range p.Hotspots {
			_, _ = fmt.Fprintf(out, "      %s (%d): %s\n", f.File, f.Errors, f.First)
		}
		if more := p.FilesWithErrors - len(p.Hotspots); more > 0 {
			_, _ = fmt.Fprintf(out, "      ... and %d more\n", more)
		}
	}

	m := r.MCPDrift
	if len(m.Checked) == 0 {
		_, _ = fmt.Fprintln(out, "  MCP drift    : no workspace MCP config found")
		return
	}
	_, _ = fmt.Fprintf(out, "  MCP drift    : %d issue(s) in %s\n", len(m.Drift), strings.Join(m.Checked, ", "))
	for _, d := range m.Drift {
		name := d.Path
		if d.Server != "" {
			name += " [" + d.Server + "]"
		}
		_, _ = fmt.Fprintf(out, "      %s: %s\n", name, d.Issue)
	}
}
