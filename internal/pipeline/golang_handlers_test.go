package pipeline_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/config"
	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/pipeline"
)

func TestIndexRepository_GoRegisteredHandlers(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"go.mod": "module ex\n\ngo 1.22\n",
		"main.go": `package main

import (
	"net/http"

	"ex/handlers"
	"github.com/gin-gonic/gin"
	"github.com/spf13/cobra"
)

type server struct{}

func (s *server) list(c *gin.Context) {}

func health(w http.ResponseWriter, r *http.Request)  {}
func adapted(w http.ResponseWriter, r *http.Request) {}
func plain()                                         {}
func consume(f func())                               {}
func unused()                                        {}

var root = &cobra.Command{RunE: runRoot}

func runRoot(cmd *cobra.Command, args []string) error { return nil }

func setup() {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", health)
	mux.Handle("/adapted", http.HandlerFunc(adapted))
	r := gin.New()
	s := &server{}
	r.GET("/list", s.list)
	r.POST("/items", handlers.Create)
	consume(plain)
}
`,
		"handlers/handlers.go": `package handlers

func Create() {}
`,
	}
	for name, body := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	res, err := pipeline.IndexRepository(context.Background(), root, config.DefaultConfig(), pipeline.IndexOptions{Force: true})
	if err != nil {
		t.Fatal(err)
	}
	g := res.Graph

	var got []string
	for _, n := range g.FindDeadCode(graph.DeadCodeQuery{IncludeExported: true, IncludeLikely: true, Kinds: []graph.NodeKind{graph.KindFunction}}).Nodes {
		got = append(got, n.QName)
	}
	// setup has no caller; every registered handler must be absent.
	if want := []string{"main::unused", "main::setup"}; !slices.Equal(got, want) {
		t.Errorf("dead code = %v, want %v", got, want)
	}

	likelyCallers := func(qname string) int {
		t.Helper()
		nodes := g.GetByQName(qname)
		if len(nodes) != 1 {
			t.Fatalf("%s: got %d nodes", qname, len(nodes))
		}
		count := 0
		for _, e := range g.GetIncomingEdges(nodes[0].UID) {
			if e.Kind == graph.EdgeLikelyCalls {
				count++
			}
		}
		return count
	}
	for _, q := range []string{"main::health", "main::adapted", "main::server::list", "handlers::Create", "main::runRoot"} {
		if n := likelyCallers(q); n != 1 {
			t.Errorf("%s: %d LIKELY_CALLS edges, want 1", q, n)
		}
	}
	// A function value passed to an ordinary call is not a registration.
	if n := likelyCallers("main::plain"); n != 0 {
		t.Errorf("main::plain: %d LIKELY_CALLS edges, want 0", n)
	}
}
