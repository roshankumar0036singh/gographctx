package lang_test

import (
	"context"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	"github.com/roshankumar0036singh/gographctx/internal/resolver"
	resolverlang "github.com/roshankumar0036singh/gographctx/internal/resolver/lang"
)

func resolveRubyFiles(t *testing.T, files ...*parser.ParsedFile) map[string]*resolver.FileResolution {
	t.Helper()
	g := graph.New()
	for _, file := range files {
		if err := resolverlang.AddParsedFileToGraph(g, file); err != nil {
			t.Fatalf("AddParsedFileToGraph(%q): %v", file.Path, err)
		}
	}

	registry := resolver.NewRegistry()
	registry.MustRegister(resolverlang.NewRubyResolver())
	results := make(map[string]*resolver.FileResolution, len(files))
	g.View(func(view *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: view}
		rc.IndexFiles(files)
		for _, file := range files {
			result, err := registry.ResolveFile(context.Background(), file, rc)
			if err != nil {
				t.Fatalf("ResolveFile(%q): %v", file.Path, err)
			}
			results[file.Path] = result
		}
	})
	return results
}

func TestRubyResolverNamespacesSelfSuperAndMixins(t *testing.T) {
	files := []*parser.ParsedFile{
		{
			Path:     "app/constants.rb",
			Package:  "app",
			Language: "ruby",
			Classes: []parser.ParsedClass{
				{Name: "Foo", QName: "app::Foo", Kind: graph.KindModule, StartLine: 1},
				{Name: "Bar", QName: "app::Foo::Bar", Kind: graph.KindClass, StartLine: 2},
				{Name: "Base", QName: "app::Base", Kind: graph.KindClass, StartLine: 5},
				{Name: "Audit", QName: "app::Audit", Kind: graph.KindModule, StartLine: 8},
			},
			Functions: []parser.ParsedFunction{
				{Name: "call", QName: "app::Foo::Bar::call", Kind: graph.KindFunction, ReceiverType: "Bar", IsMethod: true, StartLine: 3},
				{Name: "audit", QName: "app::Base::audit", Kind: graph.KindFunction, ReceiverType: "Base", IsMethod: true, StartLine: 6},
				{Name: "track", QName: "app::Audit::track", Kind: graph.KindFunction, ReceiverType: "Audit", IsMethod: true, StartLine: 9},
			},
		},
		{
			Path:     "app/order.rb",
			Package:  "app",
			Language: "ruby",
			Classes: []parser.ParsedClass{
				{Name: "Order", QName: "app::Order", Kind: graph.KindClass, StartLine: 1, Bases: []string{"Base", "Audit"}},
			},
			Functions: []parser.ParsedFunction{
				{Name: "run", QName: "app::Order::run", Kind: graph.KindFunction, ReceiverType: "Order", IsMethod: true, StartLine: 2},
				{Name: "persist", QName: "app::Order::persist", Kind: graph.KindFunction, ReceiverType: "Order", IsMethod: true, StartLine: 8},
				{Name: "track_it", QName: "app::Order::track_it", Kind: graph.KindFunction, ReceiverType: "Order", IsMethod: true, StartLine: 10},
			},
			Calls: []parser.ParsedCall{
				{CallerQName: "app::Order::run", CalleeName: "persist", ReceiverName: "self", IsMethodCall: true, Line: 3},
				{CallerQName: "app::Order::run", CalleeName: "audit", ReceiverName: "super", IsMethodCall: true, Line: 4},
				{CallerQName: "app::Order::run", CalleeName: "persist", Line: 5},
				{CallerQName: "app::Order::track_it", CalleeName: "track", ReceiverName: "self", IsMethodCall: true, Line: 11},
			},
		},
		{
			Path:     "app/use.rb",
			Package:  "app",
			Language: "ruby",
			Functions: []parser.ParsedFunction{
				{Name: "run", QName: "app::use", Kind: graph.KindFunction, StartLine: 1},
			},
			Calls: []parser.ParsedCall{
				{CallerQName: "app::use", CalleeName: "call", ReceiverName: "Foo::Bar", IsMethodCall: true, Line: 2},
				{CallerQName: "app::use", CalleeName: "call", ReceiverName: "Bar", Qualifier: "Foo", IsMethodCall: true, Line: 3},
			},
		},
	}

	results := resolveRubyFiles(t, files...)
	assertRubyResolved(t, results["app/use.rb"], "app::Foo::Bar::call", resolver.TierQualifiedImport)
	order := results["app/order.rb"]
	assertRubyResolved(t, order, "app::Order::persist", resolver.TierSelf)
	assertRubyResolved(t, order, "app::Base::audit", resolver.TierSelf)
	assertRubyResolved(t, order, "app::Audit::track", resolver.TierSelf)
	assertRubyLink(t, order.Links, "app::Order", "app::Base")
	assertRubyLink(t, order.Links, "app::Order", "app::Audit")
}

func TestRubyResolverDoesNotResolveDynamicCalls(t *testing.T) {
	files := []*parser.ParsedFile{
		{
			Path:     "app/worker.rb",
			Package:  "app",
			Language: "ruby",
			Classes: []parser.ParsedClass{
				{Name: "Worker", QName: "app::Worker", Kind: graph.KindClass, StartLine: 1},
			},
			Functions: []parser.ParsedFunction{
				{Name: "perform", QName: "app::Worker::perform", Kind: graph.KindFunction, ReceiverType: "Worker", IsMethod: true, StartLine: 2},
			},
		},
		{
			Path:     "app/dynamic.rb",
			Package:  "app",
			Language: "ruby",
			Classes: []parser.ParsedClass{
				{Name: "Runner", QName: "app::Runner", Kind: graph.KindClass, StartLine: 1},
			},
			Functions: []parser.ParsedFunction{
				{Name: "run", QName: "app::Runner::run", Kind: graph.KindFunction, ReceiverType: "Runner", IsMethod: true, StartLine: 2},
				{Name: "perform", QName: "app::Runner::perform", Kind: graph.KindFunction, ReceiverType: "Runner", IsMethod: true, StartLine: 6},
			},
			Calls: []parser.ParsedCall{
				{CallerQName: "app::Runner::run", CalleeName: "perform", ReceiverName: "self", IsMethodCall: true, IsDynamic: true, Line: 3},
				{CallerQName: "app::Runner::run", CalleeName: "perform", ReceiverName: "Worker", IsMethodCall: true, IsDynamic: true, Line: 4},
				{CallerQName: "app::Runner::run", CalleeName: "missing", ReceiverName: "self", IsMethodCall: true, Line: 5},
			},
		},
	}

	result := resolveRubyFiles(t, files...)["app/dynamic.rb"]
	if len(result.Resolved) != 0 {
		t.Fatalf("dynamic or unknown Ruby calls created resolved edges: %+v", result.Resolved)
	}
	if len(result.Unresolved) != 3 {
		t.Fatalf("got %d unresolved calls, want 3: %+v", len(result.Unresolved), result.Unresolved)
	}
	for _, call := range result.Unresolved {
		if call.Status != graph.CallStatusUnresolved || call.Tier != resolver.TierUnresolved {
			t.Errorf("unresolved call has status/tier %s/%s: %+v", call.Status, call.Tier, call)
		}
	}
}

func assertRubyResolved(t *testing.T, result *resolver.FileResolution, target string, tier graph.ResolutionTier) {
	t.Helper()
	if result == nil {
		t.Fatal("missing Ruby file resolution")
	}
	for _, call := range result.Resolved {
		if call.TargetQName == target && call.Tier == tier && call.EdgeKind == graph.EdgeCalls {
			return
		}
	}
	t.Fatalf("missing CALLS to %s at tier %s; resolved=%+v unresolved=%+v", target, tier, result.Resolved, result.Unresolved)
}

func assertRubyLink(t *testing.T, links []resolver.ResolvedLink, source, target string) {
	t.Helper()
	for _, link := range links {
		if link.SourceQName == source && link.TargetQName == target && link.Kind == graph.EdgeInherits {
			return
		}
	}
	t.Fatalf("missing Ruby INHERITS link %s -> %s: %+v", source, target, links)
}
