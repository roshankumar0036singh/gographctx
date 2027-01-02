package pipeline_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/config"
	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/pipeline"
)

func TestElixirPhoenixIndexRepository(t *testing.T) {
	root := t.TempDir()
	write := func(rel, src string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("MkdirAll(%q): %v", full, err)
		}
		if err := os.WriteFile(full, []byte(src), 0o600); err != nil {
			t.Fatalf("WriteFile(%q): %v", full, err)
		}
	}
	controller := `defmodule ShopWeb.ItemController do
  alias Shop.Catalog

  def show(conn, %{"id" => id}) do
    item = Catalog.get_item(id)
    render(conn, :show, item: item)
  end
end
`
	write("lib/shop/catalog.ex", `defmodule Shop.Catalog do
  def get_item(id, opts \\ []), do: {id, opts}
end
`)
	write("lib/shop_web/controllers/item_controller.ex", controller)
	write("test/shop/catalog_test.exs", `defmodule Shop.CatalogTest do
  def run, do: Shop.Catalog.get_item(1)
end
`)
	write("deps/phoenix/lib/phoenix.ex", "defmodule Phoenix do\nend\n")
	write("_build/dev/lib/generated.ex", "defmodule Generated do\nend\n")

	check := func(opts pipeline.IndexOptions) {
		t.Helper()
		res, err := pipeline.IndexRepository(context.Background(), root, config.DefaultConfig(), opts)
		if err != nil {
			t.Fatalf("IndexRepository: %v", err)
		}
		if len(res.Errors) != 0 {
			t.Fatalf("unexpected index errors: %v", res.Errors)
		}
		if got := res.Discovery.Stats.CountByLang["elixir"]; got != 3 {
			t.Fatalf("CountByLang[elixir] = %d, want 3 (files=%+v)", got, res.Discovery.Files)
		}
		res.Graph.View(func(v *graph.ReadView) {
			byName := func(name string) graph.Node {
				for _, n := range v.GetByName(name) {
					if n.Kind == graph.KindFunction {
						return n
					}
				}
				t.Fatalf("function %q not indexed", name)
				return graph.Node{}
			}
			target := byName("get_item")
			for _, caller := range []string{"show", "run"} {
				if !v.HasEdge(byName(caller).UID, target.UID, graph.EdgeCalls) {
					t.Errorf("missing CALLS edge %s -> get_item (force=%v)", caller, opts.Force)
				}
			}
		})
	}

	check(pipeline.IndexOptions{Force: true})
	// An incremental run resolves the edited caller against the stored context,
	// including its default argument.
	write("lib/shop_web/controllers/item_controller.ex", controller+"# edited\n")
	check(pipeline.IndexOptions{})
}
