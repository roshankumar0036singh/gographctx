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

func TestCSharpExtensionUsingScope(t *testing.T) {
	root := t.TempDir()
	for path, source := range map[string]string{
		"Model.cs": `namespace Domain { public class Order {} }`,
		"Helpers.cs": `using Domain;
namespace Tools {
 public static class Imported { public static void Archive(this Order o) {} }
 public static class Sibling { public static void Purge(this Order o) {} }
}
namespace Second {
 public static class Extra { public static void Stamp(this Order o) {} }
}`,
		"Parent.cs": `using Domain;
namespace App;
public static class Shared { public static void Audit(this Order o) {} }`,
		"Static.cs": `using Domain;
using static Tools.Imported;
namespace Web;
public class StaticCaller {
 public void Run(Order o) { o.Archive(); o.Purge(); }
}`,
		"Using.cs": `using Domain;
using Second;
namespace Web;
public class UsingCaller {
 public void Run(Order o) { o.Stamp(); o.Archive(); o.Audit(); }
}`,
		"Nested.cs": `using Domain;
namespace App.Services;
public class ChildCaller {
 public void Run(Order o) { o.Audit(); }
}`,
		"Blocks.cs": `using Domain;
namespace Left {
 public static class LeftExtensions { public static void Tag(this Order o) {} }
}
namespace Right {
 public class BlockCaller { public void Run(Order o) { o.Tag(); } }
}`,
	} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	res, err := pipeline.IndexRepository(context.Background(), root, config.DefaultConfig(), pipeline.IndexOptions{Force: true})
	if err != nil {
		t.Fatal(err)
	}
	res.Graph.View(func(v *graph.ReadView) {
		node := func(q string) graph.UID {
			n, err := v.GetUniqueByQName(q)
			if err != nil {
				t.Fatalf("%s: %v", q, err)
			}
			return n.UID
		}
		for _, tc := range []struct {
			caller, target string
			want           bool
		}{
			{"Web::StaticCaller::Run", "Tools::Imported::Archive", true},
			{"Web::StaticCaller::Run", "Tools::Sibling::Purge", false},
			{"Web::UsingCaller::Run", "Second::Extra::Stamp", true},
			{"Web::UsingCaller::Run", "Tools::Imported::Archive", false},
			{"Web::UsingCaller::Run", "App::Shared::Audit", false},
			{"App.Services::ChildCaller::Run", "App::Shared::Audit", true},
			{"Right::BlockCaller::Run", "Left::LeftExtensions::Tag", false},
		} {
			if got := v.HasEdge(node(tc.caller), node(tc.target), graph.EdgeCalls); got != tc.want {
				t.Errorf("%s -> %s = %v, want %v", tc.caller, tc.target, got, tc.want)
			}
		}
	})
}
