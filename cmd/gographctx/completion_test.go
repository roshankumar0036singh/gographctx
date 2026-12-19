package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/mcp"
)

func TestCLICompletion(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		t.Run(shell, func(t *testing.T) {
			var out, errOut bytes.Buffer
			if code := run(context.Background(), []string{"completion", shell}, nil, &out, &errOut); code != 0 {
				t.Fatalf("completion failed (%d): %s", code, errOut.String())
			}
			if errOut.Len() != 0 || out.Len() == 0 {
				t.Fatalf("unexpected completion output: stdout=%q stderr=%q", out.String(), errOut.String())
			}
			for _, cmd := range []string{"index", "serve", "watch", "query", "stats", "export", "import", "clean", "doctor", "version", "completion"} {
				if !strings.Contains(out.String(), cmd) {
					t.Errorf("missing command %q", cmd)
				}
			}
			for _, tool := range mcp.AllToolDefinitions() {
				if !strings.Contains(out.String(), tool.Name) {
					t.Errorf("missing MCP tool %q", tool.Name)
				}
			}
			for _, candidate := range []string{"bash", "zsh", "fish", "powershell"} {
				if !strings.Contains(out.String(), candidate) {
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
