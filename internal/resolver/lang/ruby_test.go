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

func TestRubyResolverConstructorsInstanceReceiversAndCrossFileNamespaces(t *testing.T) {
	files := []*parser.ParsedFile{
		{
			Path:     "lib/sinatra/base.rb",
			Package:  "lib/sinatra",
			Language: "ruby",
			Classes: []parser.ParsedClass{
				{Name: "Sinatra", QName: "lib/sinatra::Sinatra", Kind: graph.KindModule, StartLine: 1},
				{Name: "Base", QName: "lib/sinatra::Sinatra::Base", Kind: graph.KindClass, StartLine: 2},
			},
			Functions: []parser.ParsedFunction{
				{Name: "initialize", QName: "lib/sinatra::Sinatra::Base::initialize", Kind: graph.KindFunction, ReceiverType: "Base", IsMethod: true, IsConstructor: true, StartLine: 3},
				{Name: "run!", QName: "lib/sinatra::Sinatra::Base::run!", Kind: graph.KindFunction, Receiver: "self", ReceiverType: "Base", IsMethod: true, StartLine: 5},
				{Name: "call", QName: "lib/sinatra::Sinatra::Base::call", Kind: graph.KindFunction, ReceiverType: "Base", IsMethod: true, StartLine: 7},
			},
		},
		{
			Path:     "app/server.rb",
			Package:  "app",
			Language: "ruby",
			Imports: []parser.ParsedImport{
				{Path: "../lib/sinatra/base", IsRelative: true, Line: 1},
			},
			Classes: []parser.ParsedClass{
				{Name: "Server", QName: "app::Server", Kind: graph.KindClass, StartLine: 3},
			},
			Functions: []parser.ParsedFunction{
				{Name: "initialize", QName: "app::Server::initialize", Kind: graph.KindFunction, ReceiverType: "Server", IsMethod: true, IsConstructor: true, StartLine: 4},
				{Name: "start", QName: "app::Server::start", Kind: graph.KindFunction, ReceiverType: "Server", IsMethod: true, StartLine: 8},
			},
			LocalVars: []parser.ParsedLocalVar{
				{ScopeQName: "app::Server::initialize", Name: "@base", InitReceiver: "Sinatra::Base", InitCallee: "new", IsConstructor: true, Line: 5},
				{ScopeQName: "app::Server::start", Name: "local_base", InitReceiver: "Sinatra::Base", InitCallee: "new", IsConstructor: true, Line: 9},
			},
			Calls: []parser.ParsedCall{
				{CallerQName: "app::Server::initialize", CalleeName: "new", ReceiverName: "Sinatra::Base", IsMethodCall: true, Line: 5},
				{CallerQName: "app::Server::start", CalleeName: "new", ReceiverName: "Sinatra::Base", IsMethodCall: true, Line: 9},
				{CallerQName: "app::Server::start", CalleeName: "call", ReceiverName: "local_base", IsMethodCall: true, Line: 10},
				{CallerQName: "app::Server::start", CalleeName: "call", ReceiverName: "@base", IsMethodCall: true, Line: 11},
				{CallerQName: "app::Server::start", CalleeName: "call", ReceiverName: "Sinatra::Base.new", IsMethodCall: true, Line: 12},
				{CallerQName: "app::Server::start", CalleeName: "run!", ReceiverName: "Sinatra::Base", IsMethodCall: true, Line: 13},
			},
		},
	}

	res := resolveRubyFiles(t, files...)["app/server.rb"]
	assertRubyResolved(t, res, "lib/sinatra::Sinatra::Base::initialize", resolver.TierQualifiedImport)
	assertRubyResolved(t, res, "lib/sinatra::Sinatra::Base::call", resolver.TierReceiverType)
	assertRubyResolved(t, res, "lib/sinatra::Sinatra::Base::run!", resolver.TierQualifiedImport)

	// Verify both local_base.call and @base.call resolved (at least 3 TierReceiverType calls: local_base, @base, Sinatra::Base.new).
	recvTypeCount := 0
	for _, c := range res.Resolved {
		if c.TargetQName == "lib/sinatra::Sinatra::Base::call" && c.Tier == resolver.TierReceiverType {
			recvTypeCount++
		}
	}
	if recvTypeCount != 3 {
		t.Fatalf("expected 3 TierReceiverType calls (local_base, @base, Sinatra::Base.new), got %d: %+v", recvTypeCount, res.Resolved)
	}
}

func TestRubyResolverExternalStdlibGemAndLookAlikeSafety(t *testing.T) {
	files := []*parser.ParsedFile{
		{
			Path:     "app/local_file.rb",
			Package:  "app",
			Language: "ruby",
			Classes: []parser.ParsedClass{
				// Local look-alike class named "File" must NOT be treated as stdlib File.
				{Name: "File", QName: "app::File", Kind: graph.KindClass, StartLine: 1},
			},
			Functions: []parser.ParsedFunction{
				{Name: "read", QName: "app::File::read", Kind: graph.KindFunction, Receiver: "self", ReceiverType: "File", IsMethod: true, StartLine: 2},
			},
		},
		{
			Path:     "app/service.rb",
			Package:  "app",
			Language: "ruby",
			Imports: []parser.ParsedImport{
				{Path: "nokogiri", Line: 1},
			},
			Classes: []parser.ParsedClass{
				{Name: "Service", QName: "app::Service", Kind: graph.KindClass, StartLine: 3},
			},
			Functions: []parser.ParsedFunction{
				{Name: "run", QName: "app::Service::run", Kind: graph.KindFunction, ReceiverType: "Service", IsMethod: true, StartLine: 4},
			},
			Calls: []parser.ParsedCall{
				{CallerQName: "app::Service::run", CalleeName: "parse", ReceiverName: "JSON", IsMethodCall: true, Line: 5},
				{CallerQName: "app::Service::run", CalleeName: "HTML", ReceiverName: "Nokogiri", IsMethodCall: true, Line: 6},
				{CallerQName: "app::Service::run", CalleeName: "puts", IsMethodCall: false, Line: 7},
				{CallerQName: "app::Service::run", CalleeName: "read", ReceiverName: "File", IsMethodCall: true, Line: 8},
				{CallerQName: "app::Service::run", CalleeName: "send", ReceiverName: "self", IsMethodCall: true, IsDynamic: true, Line: 9},
				{CallerQName: "app::Service::run", CalleeName: "mystery", ReceiverName: "unknown_obj", IsMethodCall: true, Line: 10},
			},
		},
	}

	res := resolveRubyFiles(t, files...)["app/service.rb"]
	// Look-alike local File.read must resolve to app::File::read, NOT CallStatusExternal.
	assertRubyResolved(t, res, "app::File::read", resolver.TierQualifiedImport)

	statusByExpr := make(map[string]graph.CallStatus, len(res.Unresolved))
	for _, uc := range res.Unresolved {
		statusByExpr[uc.CalleeExpr] = uc.Status
	}
	for _, extExpr := range []string{"JSON.parse", "Nokogiri.HTML", "puts"} {
		if statusByExpr[extExpr] != graph.CallStatusExternal {
			t.Errorf("expected %s to have CallStatusExternal, got %q (unresolved=%+v)", extExpr, statusByExpr[extExpr], res.Unresolved)
		}
	}
	for _, unresExpr := range []string{"self.send", "unknown_obj.mystery"} {
		if statusByExpr[unresExpr] != graph.CallStatusUnresolved {
			t.Errorf("expected %s to remain CallStatusUnresolved, got %q (unresolved=%+v)", unresExpr, statusByExpr[unresExpr], res.Unresolved)
		}
	}
}

func TestRubyResolverExternalEdgeCases(t *testing.T) {
	files := []*parser.ParsedFile{
		{
			Path:     "app/worker.rb",
			Package:  "app",
			Language: "ruby",
			Functions: []parser.ParsedFunction{
				{Name: "run", QName: "app::Worker::run", Kind: graph.KindFunction, ReceiverType: "Worker", IsMethod: true, StartLine: 1},
			},
			Calls: []parser.ParsedCall{
				{CallerQName: "app::Worker::run", CalleeName: "read", ReceiverName: "::File", IsMethodCall: true, Line: 2},
				{CallerQName: "app::Worker::run", CalleeName: "parse", ReceiverName: "CGI", IsMethodCall: true, Line: 3},
				{CallerQName: "app::Worker::run", CalleeName: "sqrt", ReceiverName: "Math", IsMethodCall: true, Line: 4},
				{CallerQName: "app::Worker::run", CalleeName: "new", ReceiverName: "Random", IsMethodCall: true, Line: 5},
			},
		},
	}
	res := resolveRubyFiles(t, files...)["app/worker.rb"]
	statusByExpr := make(map[string]graph.CallStatus, len(res.Unresolved))
	for _, uc := range res.Unresolved {
		statusByExpr[uc.CalleeExpr] = uc.Status
	}
	for _, expr := range []string{"File.read", "CGI.parse", "Math.sqrt", "Random.new"} {
		if statusByExpr[expr] != graph.CallStatusExternal {
			t.Errorf("expected %s to have CallStatusExternal, got %q (unresolved=%+v)", expr, statusByExpr[expr], res.Unresolved)
		}
	}

	// A File defined on a lexical parent scope (Outer::File, caller already
	// inside Outer::Inner) is still a local class, not the stdlib File.
	nested := []*parser.ParsedFile{
		{
			Path:     "app/outer_file.rb",
			Package:  "app",
			Language: "ruby",
			Classes: []parser.ParsedClass{
				{Name: "File", QName: "app::Outer::File", Kind: graph.KindClass, StartLine: 1},
			},
		},
		{
			Path:     "app/inner.rb",
			Package:  "app::Outer::Inner",
			Language: "ruby",
			Functions: []parser.ParsedFunction{
				{Name: "run", QName: "app::Outer::Inner::run", Kind: graph.KindFunction, ReceiverType: "Inner", IsMethod: true, StartLine: 1},
			},
			Calls: []parser.ParsedCall{
				{CallerQName: "app::Outer::Inner::run", CalleeName: "read", ReceiverName: "File", IsMethodCall: true, Line: 2},
			},
		},
	}
	innerRes := resolveRubyFiles(t, nested...)["app/inner.rb"]
	for _, uc := range innerRes.Unresolved {
		if uc.CalleeExpr == "File.read" && uc.Status != graph.CallStatusUnresolved {
			t.Errorf("parent-scope File.read status = %s, want %s", uc.Status, graph.CallStatusUnresolved)
		}
	}
}
