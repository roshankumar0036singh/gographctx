package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/mcp"
)

func TestFindSymbolRegexAndDirectory(t *testing.T) {
	h := mcp.NewHandler(buildMockHandlerGraph(t), mcp.FormatterConfig{RepoRoot: "C:/repo/demo"})
	find := func(args string) []string {
		t.Helper()
		raw, err := h.HandleCall(context.Background(), "find_symbol", json.RawMessage(args))
		if err != nil {
			t.Fatalf("find_symbol %s: %v", args, err)
		}
		var env struct {
			Data struct {
				Symbols []struct {
					Name string `json:"name"`
				} `json:"symbols"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, s := range env.Data.Symbols {
			names = append(names, s.Name)
		}
		slices.Sort(names)
		return names
	}

	for _, tc := range []struct {
		args string
		want []string
	}{
		{`{"regex":"^(Save|Process)$"}`, []string{"Process", "Save"}},
		{`{"regex":"^save$"}`, nil},
		{`{"regex":"(?i)^save$"}`, []string{"Save"}},
		{`{"regex":"^(Save|Process)$","name":"Proc"}`, []string{"Process"}},
		{`{"directory":"api"}`, []string{"api/handler.py", "handle_order"}},
		{`{"directory":"C:\\repo\\demo\\api\\","kind":"Function"}`, []string{"handle_order"}},
		{`{"directory":"ap"}`, nil},
		{`{"directory":".","regex":"^handle_"}`, []string{"handle_order"}},
		{`{"directory":"pkg","regex":"^handle_"}`, nil},
	} {
		if got := find(tc.args); !slices.Equal(got, tc.want) {
			t.Errorf("find_symbol %s = %v, want %v", tc.args, got, tc.want)
		}
	}

	_, err := h.HandleCall(context.Background(), "find_symbol", json.RawMessage(`{"regex":"("}`))
	if !errors.Is(err, mcp.ErrInvalidArgs) || !strings.Contains(err.Error(), `invalid regex "("`) {
		t.Fatalf("invalid regex error = %v", err)
	}
}
