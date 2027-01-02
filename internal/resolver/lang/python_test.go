package lang_test

import (
	"context"
	"strings"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	parserlang "github.com/roshankumar0036singh/gographctx/internal/parser/lang"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
	"github.com/roshankumar0036singh/gographctx/internal/resolver"
	resolverlang "github.com/roshankumar0036singh/gographctx/internal/resolver/lang"
)

func TestPythonResolverFlaskStylePackages(t *testing.T) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	defer mgr.Close()

	reg := parser.NewRegistry()
	if _, err := parserlang.RegisterPython(reg, mgr); err != nil {
		t.Fatalf("RegisterPython failed: %v", err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatalf("NewCoordinator failed: %v", err)
	}

	batch, err := coord.ParseFiles(context.Background(), []parser.FileInput{
		{
			Path: "app/__init__.py",
			Source: []byte(`from .models import BaseModel, Order
from .storage import make_store
`),
		},
		{
			Path: "app/models.py",
			Source: []byte(`class BaseModel:
    def validate(self) -> bool:
        return True

class Order(BaseModel):
    def __init__(self, order_id: str):
        self.order_id = order_id

    def save(self) -> bool:
        return self.validate()
`),
		},
		{
			Path: "app/storage/__init__.py",
			Source: []byte(`from .cache import MemoryCache

def make_store() -> MemoryCache:
    return MemoryCache()
`),
		},
		{
			Path: "app/storage/cache.py",
			Source: []byte(`from ..models import Order

class MemoryCache:
    def put(self, order: Order) -> None:
        _ = order.save()

    def get(self, key: str) -> str:
        return key
`),
		},
		{
			Path: "app/api/__init__.py",
			Source: []byte(`def sanitize(raw: str) -> str:
    return raw.strip()
`),
		},
		{
			Path: "app/api/helpers.py",
			Source: []byte(`def format_tag(name: str) -> str:
    return name.lower()

def log_metric(metric: str) -> None:
    _ = format_tag(metric)
`),
		},
		{
			Path: "app/api/routes.py",
			Source: []byte(`import json
from . import sanitize
from .helpers import *
from .. import Order
from ..storage.cache import MemoryCache as Cache
from ..storage import make_store

try:
    from .helpers import log_metric as record_metric
except ImportError:
    from external_metrics import record_metric

class BaseHandler:
    def audit(self, msg: str) -> None:
        record_metric(msg)

class OrderHandler(BaseHandler):
    def __init__(self, cache: Cache):
        self.cache = cache

    @classmethod
    def create(cls):
        store = make_store()
        return cls(store)

    def audit(self, msg: str) -> None:
        super().audit(msg)
        self.persist(msg)

    def persist(self, key: str) -> str:
        return self.cache.get(key)

    def handle(self, order_id: str) -> Order:
        clean = sanitize(order_id)
        order = Order(clean)
        self.cache.put(order)
        self.audit(format_tag(clean))
        _ = json.dumps({"id": clean})
        return order
`),
		},
	})
	if err != nil || len(batch.Errors) > 0 {
		t.Fatalf("ParseFiles failed: err=%v errs=%v", err, batch.Errors)
	}

	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatalf("AddParsedFileToGraph(%q) failed: %v", pf.Path, err)
		}
	}

	resReg := resolver.NewRegistry()
	resReg.MustRegister(resolverlang.NewPythonResolver())

	resByFile := make(map[string]*resolver.FileResolution, len(batch.Files))
	g.View(func(view *graph.ReadView) {
		rc := &resolver.ResolutionContext{
			View:      view,
			NameIndex: batch.NameIndex,
		}
		rc.IndexFiles(batch.Files)

		for _, pf := range batch.Files {
			fr, err := resReg.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatalf("ResolveFile(%q) failed: %v", pf.Path, err)
			}
			for _, rcCall := range fr.Resolved {
				if err := rcCall.Validate(); err != nil {
					t.Errorf("invalid ResolvedCall in %s: %v", pf.Path, err)
				}
			}
			for _, ucCall := range fr.Unresolved {
				if err := ucCall.Validate(); err != nil {
					t.Errorf("invalid UnresolvedCall in %s: %v", pf.Path, err)
				}
			}
			resByFile[pf.Path] = fr
		}
	})

	routesRes := resByFile["app/api/routes.py"]
	if routesRes == nil {
		t.Fatalf("missing resolution for app/api/routes.py")
	}

	hasResolved := func(fr *resolver.FileResolution, targetQName string, tier graph.ResolutionTier) bool {
		for _, rcCall := range fr.Resolved {
			if rcCall.TargetQName == targetQName && rcCall.Tier == tier {
				return true
			}
		}
		return false
	}

	// Verify relative imports, __init__.py re-exports, wildcard (*), conditional import,
	// super(), self.x, cls(), and inferred cache attribute receiver methods:
	checks := []struct {
		target string
		tier   graph.ResolutionTier
		desc   string
	}{
		{"app.api.helpers::log_metric", resolver.TierQualifiedImport, "conditional import alias record_metric"},
		{"app.storage::make_store", resolver.TierQualifiedImport, "relative __init__ import make_store()"},
		{"app.api.routes::BaseHandler::audit", resolver.TierSelf, "super().audit()"},
		{"app.api.routes::OrderHandler::persist", resolver.TierSelf, "self.persist()"},
		{"app.storage.cache::MemoryCache::get", resolver.TierReceiverType, "self.cache.get()"},
		{"app.api::sanitize", resolver.TierQualifiedImport, "from . import sanitize (__init__.py)"},
		{"app.models::Order::__init__", resolver.TierQualifiedImport, "re-exported Order from .. (__init__.py)"},
		{"app.storage.cache::MemoryCache::put", resolver.TierReceiverType, "self.cache.put()"},
		{"app.api.routes::OrderHandler::audit", resolver.TierSelf, "self.audit()"},
		{"app.api.helpers::format_tag", resolver.TierQualifiedImport, "wildcard from .helpers import *"},
	}
	for _, chk := range checks {
		if !hasResolved(routesRes, chk.target, chk.tier) {
			t.Errorf("routes.py missing %s (%s @ tier %s); resolved=%+v unresolved=%+v",
				chk.desc, chk.target, chk.tier, routesRes.Resolved, routesRes.Unresolved)
		}
	}

	// Verify inherited method on self in app/models.py (`Order.save()` -> `self.validate()`).
	modelsRes := resByFile["app/models.py"]
	if !hasResolved(modelsRes, "app.models::BaseModel::validate", resolver.TierSelf) {
		t.Fatalf("models.py expected TierSelf inherited validate(), got resolved=%+v", modelsRes.Resolved)
	}

	// Verify cross-file parameter type inference in app/storage/cache.py (`order.save()` -> `Order::save`).
	cacheRes := resByFile["app/storage/cache.py"]
	if !hasResolved(cacheRes, "app.models::Order::save", resolver.TierReceiverType) {
		t.Fatalf("cache.py expected TierReceiverType Order::save, got resolved=%+v unresolved=%+v", cacheRes.Resolved, cacheRes.Unresolved)
	}

	// Verify external json.dumps classification.
	var sawJSONExternal bool
	for _, uc := range routesRes.Unresolved {
		if uc.CalleeExpr == "json.dumps" && uc.Status == graph.CallStatusExternal {
			sawJSONExternal = true
		}
	}
	if !sawJSONExternal {
		t.Fatalf("expected json.dumps classified as CallStatusExternal; unresolved=%+v", routesRes.Unresolved)
	}

	// Check strong-tier internal resolution rate across all files (>=85% exit criterion).
	totalInternal := 0
	strongInternal := 0
	for _, fr := range resByFile {
		for _, rcCall := range fr.Resolved {
			totalInternal++
			if rcCall.Tier <= resolver.TierSamePackage {
				strongInternal++
			}
		}
		for _, ucCall := range fr.Unresolved {
			if ucCall.Status == graph.CallStatusExternal {
				continue
			}
			totalInternal++
		}
	}
	if totalInternal == 0 || float64(strongInternal)/float64(totalInternal) < 0.85 {
		t.Fatalf("expected >=85%% internal call resolution rate, got %d/%d", strongInternal, totalInternal)
	}
}

func TestPythonResolverScopeAndClsGuards(t *testing.T) {
	ctx := context.Background()
	sources := map[string]string{
		"pkg/testing.py": `class CustomClient:
    def __init__(self, app):
        self.app = app
`,
		"pkg/app.py": `class App:
    test_client_class = None

    def __init__(self, name: str):
        self.name = name

    @classmethod
    def from_env(cls):
        return cls("env")

    @classmethod
    def overridden(cls):
        cls = object
        return cls("bad")

    def test_client(self):
        cls = self.test_client_class
        if cls is None:
            from .testing import CustomClient as cls
        return cls(self)
`,
		"tests/test_reqctx.py": `def module_helper(x):
    return x

def test_builtin_not_hijacked():
    items = [1, 2]
    _ = module_helper(items)
    return set(items)

def test_other():
    def set():
        return "route"
    return set()

def test_nested_enclosing():
    def inner():
        return 1
    return inner()
`,
	}

	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	defer mgr.Close()

	reg := parser.NewRegistry()
	if _, err := parserlang.RegisterPython(reg, mgr); err != nil {
		t.Fatalf("RegisterPython failed: %v", err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatalf("NewCoordinator failed: %v", err)
	}

	var inputs []parser.FileInput
	for path, src := range sources {
		inputs = append(inputs, parser.FileInput{Path: path, Source: []byte(src)})
	}
	batch, err := coord.ParseFiles(ctx, inputs)
	if err != nil || len(batch.Errors) > 0 {
		t.Fatalf("ParseFiles failed: err=%v errs=%v", err, batch.Errors)
	}

	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatalf("AddParsedFileToGraph(%q) failed: %v", pf.Path, err)
		}
	}

	resReg := resolver.NewRegistry()
	resReg.MustRegister(resolverlang.NewPythonResolver())

	resByFile := make(map[string]*resolver.FileResolution, len(batch.Files))
	g.View(func(view *graph.ReadView) {
		rc := &resolver.ResolutionContext{
			View:      view,
			NameIndex: batch.NameIndex,
		}
		rc.IndexFiles(batch.Files)

		for _, pf := range batch.Files {
			fr, err := resReg.ResolveFile(ctx, pf, rc)
			if err != nil {
				t.Fatalf("ResolveFile(%q) failed: %v", pf.Path, err)
			}
			resByFile[pf.Path] = fr
		}
	})

	hasResolved := func(fr *resolver.FileResolution, targetQName string, tier graph.ResolutionTier) bool {
		if fr == nil {
			return false
		}
		for _, rcCall := range fr.Resolved {
			if rcCall.TargetQName == targetQName && rcCall.Tier == tier {
				return true
			}
		}
		return false
	}

	appRes := resByFile["pkg/app.py"]
	if !hasResolved(appRes, "pkg.app::App::__init__", resolver.TierSelf) {
		t.Fatalf("expected @classmethod from_env cls() to resolve to App::__init__, got %+v", appRes.Resolved)
	}
	for _, call := range appRes.Resolved {
		if call.CallerQName == "pkg.app::App::test_client" && call.TargetQName == "pkg.app::App::__init__" {
			t.Fatalf("test_client() cls(...) must NOT resolve to App::__init__: %+v", call)
		}
		if call.CallerQName == "pkg.app::App::overridden" && call.TargetQName == "pkg.app::App::__init__" {
			t.Fatalf("overridden() cls(...) must NOT resolve to App::__init__: %+v", call)
		}
	}

	reqRes := resByFile["tests/test_reqctx.py"]
	for _, call := range reqRes.Resolved {
		if call.CallerQName == "tests.test_reqctx::test_builtin_not_hijacked" && strings.HasSuffix(call.TargetQName, "::set") {
			t.Fatalf("test_builtin_not_hijacked set(...) must NOT link to test_other::set: %+v", call)
		}
	}
	var sawBuiltinSet bool
	for _, uc := range reqRes.Unresolved {
		if uc.CallerQName == "tests.test_reqctx::test_builtin_not_hijacked" && uc.CalleeExpr == "set" && uc.Status == graph.CallStatusExternal {
			sawBuiltinSet = true
		}
	}
	if !sawBuiltinSet {
		t.Fatalf("expected set(items) to classify as builtin external; unresolved=%+v", reqRes.Unresolved)
	}
	if !hasResolved(reqRes, "tests.test_reqctx::module_helper", resolver.TierLocal) {
		t.Fatalf("expected module_helper() in same file to resolve, got %+v", reqRes.Resolved)
	}
	if !hasResolved(reqRes, "tests.test_reqctx::test_other::set", resolver.TierLocal) {
		t.Fatalf("expected test_other::set() nested in same enclosing function to resolve, got %+v", reqRes.Resolved)
	}
	if !hasResolved(reqRes, "tests.test_reqctx::test_nested_enclosing::inner", resolver.TierLocal) {
		t.Fatalf("expected inner() nested in enclosing scope to resolve, got %+v", reqRes.Resolved)
	}
}

func TestPythonClassLevelAndModuleChainedCalls(t *testing.T) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	defer mgr.Close()

	reg := parser.NewRegistry()
	if _, err := parserlang.RegisterPython(reg, mgr); err != nil {
		t.Fatalf("RegisterPython failed: %v", err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatalf("NewCoordinator failed: %v", err)
	}

	batch, err := coord.ParseFiles(context.Background(), []parser.FileInput{
		{
			Path: "requests.py",
			Source: []byte(`class PreparedRequest:
    def send(self) -> None:
        pass

class Request:
    def __init__(self, method: str):
        self.method = method

    def prepare(self) -> PreparedRequest:
        return PreparedRequest()

class OtherReq:
    def prepare(self) -> None:
        pass
`),
		},
		{
			Path: "server.py",
			Source: []byte(`class Server:
    @staticmethod
    def basic_response_server(status: int) -> None:
        pass

class FakeServer:
    @staticmethod
    def basic_response_server(status: int) -> None:
        pass
`),
		},
		{
			Path: "test_client.py",
			Source: []byte(`import requests
import server
from server import Server

def test_positive():
    requests.Request("GET").prepare()
    Server.basic_response_server(200)
    server.Server.basic_response_server(200)

def test_shadowed(Server):
    Server.basic_response_server(404)
`),
		},
	})
	if err != nil || len(batch.Errors) > 0 {
		t.Fatalf("ParseFiles failed: err=%v errs=%v", err, batch.Errors)
	}

	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatalf("AddParsedFileToGraph failed: %v", err)
		}
	}
	rr := resolver.NewRegistry()
	rr.MustRegister(resolverlang.NewPythonResolver())

	g.View(func(v *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: v, NameIndex: batch.NameIndex}
		rc.IndexFiles(batch.Files)
		for _, pf := range batch.Files {
			if pf.Path != "test_client.py" {
				continue
			}
			fr, err := rr.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatalf("ResolveFile failed: %v", err)
			}
			want := map[uint32]string{
				6: "requests::Request::prepare",
				7: "server::Server::basic_response_server",
				8: "server::Server::basic_response_server",
			}
			for _, rcCall := range fr.Resolved {
				if rcCall.Line == 11 {
					t.Fatalf("negative: shadowed Server param must NOT resolve to server::Server: %+v", rcCall)
				}
				if w, ok := want[rcCall.Line]; ok && rcCall.TargetQName == w {
					delete(want, rcCall.Line)
				}
			}
			if len(want) > 0 {
				t.Fatalf("missing resolved edges: %+v; resolved=%+v", want, fr.Resolved)
			}
		}
	})
}

func TestPythonCrossFileSelfAttrChain(t *testing.T) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	defer mgr.Close()

	reg := parser.NewRegistry()
	if _, err := parserlang.RegisterPython(reg, mgr); err != nil {
		t.Fatalf("RegisterPython failed: %v", err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatalf("NewCoordinator failed: %v", err)
	}

	batch, err := coord.ParseFiles(context.Background(), []parser.FileInput{
		{
			Path: "base.py",
			Source: []byte(`class Body:
    def read(self) -> str:
        return ""

class PreparedRequest:
    def __init__(self):
        self.body = Body()

class RequestBase:
    def __init__(self):
        self.prep = PreparedRequest()

class BaseTransport:
    def send(self) -> str:
        return ""
`),
		},
		{
			Path: "models.py",
			Source: []byte(`from base import BaseTransport, PreparedRequest, RequestBase

class Request(RequestBase):
    pass

class EmptyReq:
    def __init__(self):
        self.body = None

class Adapter(BaseTransport):
    pass

class Session:
    def get_adapter(self):
        return Adapter()
`),
		},
		{
			Path: "caller.py",
			Source: []byte(`from base import PreparedRequest
from models import Request, EmptyReq, Session

def go():
    prep = PreparedRequest()
    prep.body.read()
    r = Request()
    r.prep.body.read()
    e = EmptyReq()
    e.body.read()
    session = Session()
    session.get_adapter().send()
    unknown.prep.body.read()
`),
		},
	})
	if err != nil || len(batch.Errors) > 0 {
		t.Fatalf("ParseFiles failed: err=%v errs=%v", err, batch.Errors)
	}

	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatalf("AddParsedFileToGraph failed: %v", err)
		}
	}
	rr := resolver.NewRegistry()
	rr.MustRegister(resolverlang.NewPythonResolver())

	g.View(func(v *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: v, NameIndex: batch.NameIndex}
		rc.IndexFiles(batch.Files)
		for _, pf := range batch.Files {
			if pf.Path != "caller.py" {
				continue
			}
			fr, err := rr.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatalf("ResolveFile failed: %v", err)
			}
			foundReads := map[uint32]string{
				6:  "base::Body::read",
				8:  "base::Body::read",
				12: "base::BaseTransport::send",
			}
			for _, c := range fr.Resolved {
				for line, target := range foundReads {
					if c.Line == line && c.TargetQName == target {
						delete(foundReads, line)
						if line == 12 &&
							(c.Tier != resolver.TierTypeNarrowed || c.EdgeKind != graph.EdgeLikelyCalls) {
							t.Fatalf("unannotated get_adapter() inference must emit TierTypeNarrowed/LIKELY_CALLS, got %+v", c)
						}
					}
				}
				if c.TargetQName == "base::Body::read" && (c.Line == 10 || c.Line == 13) {
					t.Fatalf("negative: None or untyped look-alike receiver must not resolve: %+v", c)
				}
			}
			if len(foundReads) > 0 {
				t.Fatalf("missing chained or inherited attribute calls %+v; resolved=%+v unresolved=%+v", foundReads, fr.Resolved, fr.Unresolved)
			}
		}
	})
}

func TestPythonRepoWideClassFallbackEmitsLikelyCallsTier(t *testing.T) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("treesitter.NewManager: %v", err)
	}
	defer mgr.Close()

	reg := parser.NewRegistry()
	if _, err := parserlang.RegisterPython(reg, mgr); err != nil {
		t.Fatalf("RegisterPython: %v", err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatalf("NewCoordinator: %v", err)
	}
	batch, err := coord.ParseFiles(context.Background(), []parser.FileInput{
		{
			Path: "pkg_a/store.py",
			Source: []byte(`class UnimportedClient:
    def fetch_data(self):
        return 1
`),
		},
		{
			Path: "pkg_b/caller.py",
			Source: []byte(`def run(c: UnimportedClient, other):
    c.fetch_data()
    other.fetch_data()
`),
		},
	})
	if err != nil || len(batch.Errors) > 0 {
		t.Fatalf("ParseFiles failed: err=%v errs=%v", err, batch.Errors)
	}

	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatalf("AddParsedFileToGraph failed: %v", err)
		}
	}
	rr := resolver.NewRegistry()
	rr.MustRegister(resolverlang.NewPythonResolver())

	g.View(func(v *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: v, NameIndex: batch.NameIndex}
		rc.IndexFiles(batch.Files)
		for _, pf := range batch.Files {
			if pf.Path != "pkg_b/caller.py" {
				continue
			}
			fr, err := rr.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatalf("ResolveFile failed: %v", err)
			}
			var gotLikely bool
			for _, c := range fr.Resolved {
				if c.Line == 3 {
					t.Fatalf("negative: untyped other.fetch_data() must not resolve: %+v", c)
				}
				if c.Line == 2 && c.TargetQName == "pkg_a.store::UnimportedClient::fetch_data" {
					if c.Tier != resolver.TierTypeNarrowed || c.EdgeKind != graph.EdgeLikelyCalls {
						t.Fatalf("expected repo-wide fallback to emit TierTypeNarrowed/LIKELY_CALLS, got tier=%d kind=%s: %+v", c.Tier, c.EdgeKind, c)
					}
					gotLikely = true
				}
			}
			if !gotLikely {
				t.Fatalf("expected c.fetch_data() fallback to emit LIKELY_CALLS; resolved=%+v", fr.Resolved)
			}
		}
	})
}

func TestPythonPropertyReceiverTypes(t *testing.T) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("treesitter.NewManager: %v", err)
	}
	defer mgr.Close()

	reg := parser.NewRegistry()
	if _, err := parserlang.RegisterPython(reg, mgr); err != nil {
		t.Fatalf("RegisterPython: %v", err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatalf("NewCoordinator: %v", err)
	}
	batch, err := coord.ParseFiles(context.Background(), []parser.FileInput{
		{
			Path: "models.py",
			Source: []byte(`class Client:
    def send(self):
        pass

class Service:
    @property
    def client(self) -> Client:
        return Client()

    @property
    def inferred_client(self):
        return Client()

    def method_client(self) -> Client:
        return Client()

    @descriptor
    def descriptor_client(self) -> Client:
        return Client()
`),
		},
		{
			Path: "caller.py",
			Source: []byte(`from models import Service

def run(service: Service):
    service.client.send()
    service.inferred_client.send()
    service.method_client.send()
    service.descriptor_client.send()
`),
		},
	})
	if err != nil || len(batch.Errors) > 0 {
		t.Fatalf("ParseFiles: err=%v errs=%v", err, batch.Errors)
	}

	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatalf("AddParsedFileToGraph(%q): %v", pf.Path, err)
		}
	}
	rr := resolver.NewRegistry()
	rr.MustRegister(resolverlang.NewPythonResolver())

	g.View(func(v *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: v, NameIndex: batch.NameIndex}
		rc.IndexFiles(batch.Files)
		for _, pf := range batch.Files {
			if pf.Path != "caller.py" {
				continue
			}
			fr, err := rr.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatalf("ResolveFile: %v", err)
			}
			want := map[uint32]graph.ResolutionTier{
				4: resolver.TierReceiverType,
				5: resolver.TierTypeNarrowed,
			}
			for _, call := range fr.Resolved {
				if call.TargetQName != "models::Client::send" {
					continue
				}
				if tier, ok := want[call.Line]; !ok {
					t.Errorf("look-alike descriptor/method unexpectedly resolved at line %d: %+v", call.Line, call)
				} else if call.Tier != tier || (tier == resolver.TierTypeNarrowed && call.EdgeKind != graph.EdgeLikelyCalls) {
					t.Errorf("line %d resolved with tier/kind %s/%s, want tier %s: %+v", call.Line, call.Tier, call.EdgeKind, tier, call)
				} else {
					delete(want, call.Line)
				}
				if call.Tier == resolver.TierTypeNarrowed && call.EdgeKind == graph.EdgeCalls {
					t.Errorf("speculative property inference must not emit CALLS: %+v", call)
				}
			}
			if len(want) > 0 {
				t.Errorf("missing property receiver calls at lines %v; resolved=%+v unresolved=%+v", want, fr.Resolved, fr.Unresolved)
			}
		}
	})
}

func TestPythonAllImports(t *testing.T) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	reg := parser.NewRegistry()
	if _, err := parserlang.RegisterPython(reg, mgr); err != nil {
		t.Fatal(err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatal(err)
	}
	res := resolver.NewRegistry()
	res.MustRegister(resolverlang.NewPythonResolver())
	const listed = "__all__ = ['shown', '_private']"
	const star = "from .m import *"
	for _, tc := range []struct {
		name, all, init, imports, call, want, stub string
		missingStub                                bool
	}{
		{"listed", listed, "", star, "shown", "shown", "", false},
		{"hidden", listed, "", star, "hidden", "", "", false},
		{"explicit", listed, "", "from .m import hidden", "hidden", "hidden", "", false},
		{"qualified", listed, "", "import app.m as m", "m.hidden", "hidden", "", false},
		{"inner", listed, star, "from app import hidden", "hidden", "", "", false},
		{"outer", "", star + "\n" + listed, "from app import *", "hidden", "", "", false},
		{"empty", "__all__ = []", "", star, "shown", "", "", false},
		{"absent", "", "", star, "hidden", "hidden", "", false},
		{"dynamic", "__all__ = names", "", star, "hidden", "hidden", "", false},
		{"underscore", listed, "", star, "_private", "_private", "", false},
		{"both exclude", listed, "", star, "hidden", "", listed, false},
		{"stub includes", listed, "", star, "hidden", "hidden", "__all__ = ['hidden']", false},
		{"source includes", "__all__ = ['hidden']", "", star, "hidden", "hidden", listed, false},
		{"stub absent exports", listed, "", star, "hidden", "hidden", "x: int", false},
		{"stub dynamic", listed, "", star, "hidden", "hidden", "__all__ = names", false},
		{"both empty", "__all__ = []", "", star, "hidden", "", "__all__ = []", false},
		{"stub unavailable", listed, "", star, "hidden", "hidden", listed, true},
		{"explicit via package", "", star + "\n" + listed, "from app import hidden", "hidden", "hidden", "", false},
		{"underscore absent", "", "", star, "_private", "_private", "", false},
		{"second wildcard", listed, "from .m import hidden", star + "\nfrom app import *", "hidden", "hidden", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			inputs := []parser.FileInput{
				{Path: "app/m.py", Source: []byte(tc.all + "\ndef shown(): pass\ndef hidden(): pass\ndef _private(): pass\n")},
				{Path: "app/__init__.py", Source: []byte(tc.init + "\n")},
				{Path: "app/u.py", Source: []byte(tc.imports + "\ndef run():\n    " + tc.call + "()\n")},
			}
			if tc.stub != "" {
				inputs = append(inputs, parser.FileInput{Path: "app/m.pyi", Source: []byte(tc.stub + "\n")})
			}
			batch, err := coord.ParseFiles(ctx, inputs)
			if err != nil {
				t.Fatal(err)
			}
			if len(batch.Errors) > 0 {
				t.Fatal(batch.Errors)
			}
			g := graph.New()
			for _, pf := range batch.Files {
				if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
					t.Fatal(err)
				}
			}
			g.View(func(view *graph.ReadView) {
				rc := &resolver.ResolutionContext{View: view, NameIndex: batch.NameIndex}
				rc.IndexFiles(batch.Files)
				if tc.stub != "" && len(batch.NameIndex.FilesForPackage("app.m")) != 2 {
					t.Fatal("expected both source and stub in module index")
				}
				if tc.missingStub {
					delete(rc.Files, "app/m.pyi")
				}
				fr, err := res.ResolveFile(ctx, rc.LookupFile("app/u.py"), rc)
				if err != nil {
					t.Fatal(err)
				}
				if tc.want == "" {
					if len(fr.Unresolved) != 1 || len(fr.Resolved) != 0 {
						t.Fatalf("expected unresolved, got %+v", fr.Resolved)
					}
				} else if len(fr.Resolved) != 1 || fr.Resolved[0].TargetQName != "app.m::"+tc.want {
					t.Fatalf("expected %s, got %+v", tc.want, fr)
				}
			})
		})
	}
}

func TestPythonConditionalBindingsAndExternalReceiverGuards(t *testing.T) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("treesitter.NewManager: %v", err)
	}
	defer mgr.Close()

	reg := parser.NewRegistry()
	if _, err := parserlang.RegisterPython(reg, mgr); err != nil {
		t.Fatalf("RegisterPython: %v", err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatalf("NewCoordinator: %v", err)
	}

	batch, err := coord.ParseFiles(context.Background(), []parser.FileInput{
		{
			Path: "cookies.py",
			Source: []byte(`import copy

class RequestsCookieJar:
    def copy(self) -> "RequestsCookieJar":
        return RequestsCookieJar()

    def set_cookie(self, cookie):
        pass

def _copy_cookie_jar(jar):
    new_jar = copy.copy(jar)
    for cookie in jar:
        new_jar.set_cookie(copy.copy(cookie))
    return new_jar
`),
		},
		{
			Path: "auth.py",
			Source: []byte(`def build_digest_header(algo: str):
    hash_utf8 = None
    if algo == "MD5":
        def md5_utf8(x: str) -> str:
            return x
        hash_utf8 = md5_utf8
    elif algo == "SHA-512":
        def sha512_utf8(x: str) -> str:
            return x
        hash_utf8 = sha512_utf8

    def KD(s: str) -> str:
        return hash_utf8(s)

    return hash_utf8("payload")
`),
		},
		{
			Path: "adapters.py",
			Source: []byte(`try:
    from urllib3.contrib.socks import SOCKSProxyManager
except ImportError:
    def SOCKSProxyManager(*args, **kwargs):
        return None

def proxy_manager_for():
    return SOCKSProxyManager()
`),
		},
		{
			Path: "compat.py",
			Source: []byte(`from urllib.request import proxy_bypass
`),
		},
		{
			Path: "utils.py",
			Source: []byte(`import sys
from .compat import proxy_bypass

if sys.platform == "win32":
    def proxy_bypass(host: str) -> bool:
        return False

def should_bypass_proxies(host: str) -> bool:
    return proxy_bypass(host)
`),
		},
		{
			Path: "exceptions.py",
			Source: []byte(`class RequestException(Exception):
    def __init__(self, msg: str):
        self.msg = msg

class InvalidURL(RequestException):
    pass
`),
		},
		{
			Path: "urls.py",
			Source: []byte(`from .exceptions import InvalidURL

def validate(url: str):
    if not url:
        raise InvalidURL("empty")
`),
		},
	})
	if err != nil || len(batch.Errors) > 0 {
		t.Fatalf("ParseFiles: err=%v errs=%v", err, batch.Errors)
	}

	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatalf("AddParsedFileToGraph(%q): %v", pf.Path, err)
		}
	}
	rr := resolver.NewRegistry()
	rr.MustRegister(resolverlang.NewPythonResolver())

	resByFile := make(map[string]*resolver.FileResolution, len(batch.Files))
	g.View(func(v *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: v, NameIndex: batch.NameIndex}
		rc.IndexFiles(batch.Files)
		for _, pf := range batch.Files {
			fr, err := rr.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatalf("ResolveFile(%q): %v", pf.Path, err)
			}
			resByFile[pf.Path] = fr
		}
	})

	for _, c := range resByFile["cookies.py"].Resolved {
		if c.CallerQName == "cookies::_copy_cookie_jar" {
			t.Fatalf("copy.copy(jar) in _copy_cookie_jar must not hijack RequestsCookieJar.set_cookie: %+v", c)
		}
	}
	for _, c := range resByFile["auth.py"].Resolved {
		if strings.HasSuffix(c.TargetQName, "sha512_utf8") || strings.HasSuffix(c.TargetQName, "md5_utf8") {
			t.Fatalf("multi-branch conditional callable hash_utf8 must not resolve to a single branch: %+v", c)
		}
	}
	ambAuth := 0
	for _, u := range resByFile["auth.py"].Unresolved {
		if u.CalleeExpr == "hash_utf8" && u.Status == graph.CallStatusAmbiguous && len(u.Candidates) == 2 {
			ambAuth++
		}
	}
	if ambAuth != 2 {
		t.Fatalf("expected 2 ambiguous hash_utf8 call sites with 2 candidates each, got %d (unresolved=%+v)", ambAuth, resByFile["auth.py"].Unresolved)
	}
	if len(resByFile["adapters.py"].Resolved) != 0 {
		t.Fatalf("except ImportError fallback SOCKSProxyManager must not resolve over try import: %+v", resByFile["adapters.py"].Resolved)
	}
	if len(resByFile["utils.py"].Resolved) != 0 {
		t.Fatalf("conditional platform proxy_bypass competing with import must not emit CALLS: %+v", resByFile["utils.py"].Resolved)
	}
	var gotInvalidURL bool
	for _, c := range resByFile["urls.py"].Resolved {
		if c.TargetQName == "exceptions::RequestException::__init__" {
			t.Fatalf("InvalidURL() subclass without own __init__ must not collapse onto RequestException::__init__: %+v", c)
		}
		if c.TargetQName == "exceptions::InvalidURL" && c.Tier == resolver.TierQualifiedImport {
			gotInvalidURL = true
		}
	}
	if !gotInvalidURL {
		t.Fatalf("expected InvalidURL() to resolve to subclass node exceptions::InvalidURL; resolved=%+v", resByFile["urls.py"].Resolved)
	}
}

func TestPythonDynamicReceiverAndFrameworkCallGuards(t *testing.T) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("treesitter.NewManager: %v", err)
	}
	defer mgr.Close()

	reg := parser.NewRegistry()
	if _, err := parserlang.RegisterPython(reg, mgr); err != nil {
		t.Fatalf("RegisterPython: %v", err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatalf("NewCoordinator: %v", err)
	}
	batch, err := coord.ParseFiles(context.Background(), []parser.FileInput{
		{
			Path: "models.py",
			Source: []byte(`class Body:
    def read(self):
        return ""

class Request:
    def __init__(self):
        self.body = Body()

class Adapter:
    def send(self):
        pass

class Session:
    def get_adapter(self) -> Adapter:
        return Adapter()

class Base:
    def commit(self):
        pass

class Child(Base):
    pass

class Other:
    def read(self):
        pass

class EmptyRequest:
    def __init__(self):
        self.body = None
`),
		},
		{
			Path: "caller.py",
			Source: []byte(`from models import Child, EmptyRequest, Request, Session

def run():
    prep = Request()
    prep.body.read()
    session = Session()
    session.get_adapter().send()
    child = Child()
    child.commit()
    empty = EmptyRequest()
    empty.body.read()
    unknown = object()
    unknown.read()
`),
		},
		{
			Path: "deps.py",
			Source: []byte(`def get_db():
    return None
`),
		},
		{
			Path: "fake_fastapi.py",
			Source: []byte(`from mylib import Depends
from deps import get_db

def route(db=Depends(get_db)):
    return db
`),
		},
		{
			Path: "views.py",
			Source: []byte(`def home():
    return "home"
`),
		},
		{
			Path: "urls.py",
			Source: []byte(`from django.urls import path
from views import home

urlpatterns = [path("/", home)]
`),
		},
	})
	if err != nil || len(batch.Errors) > 0 {
		t.Fatalf("ParseFiles failed: err=%v errs=%v", err, batch.Errors)
	}

	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatalf("AddParsedFileToGraph(%q): %v", pf.Path, err)
		}
	}
	rr := resolver.NewRegistry()
	rr.MustRegister(resolverlang.NewPythonResolver())

	resByFile := make(map[string]*resolver.FileResolution, len(batch.Files))
	g.View(func(v *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: v, NameIndex: batch.NameIndex}
		rc.IndexFiles(batch.Files)
		for _, pf := range batch.Files {
			fr, err := rr.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatalf("ResolveFile(%q): %v", pf.Path, err)
			}
			resByFile[pf.Path] = fr
		}
	})

	caller := resByFile["caller.py"]
	if caller == nil {
		t.Fatal("missing caller.py resolution")
	}
	want := map[uint32]struct {
		target string
		tier   graph.ResolutionTier
	}{
		5: {"models::Body::read", resolver.TierReceiverType},
		7: {"models::Adapter::send", resolver.TierReceiverType},
		9: {"models::Base::commit", resolver.TierReceiverType},
	}
	for _, call := range caller.Resolved {
		if expected, ok := want[call.Line]; ok {
			if call.TargetQName != expected.target || call.Tier != expected.tier || call.EdgeKind != graph.EdgeCalls {
				t.Errorf("line %d: got %+v, want %s at %s/CALLS", call.Line, call, expected.target, expected.tier)
			}
			delete(want, call.Line)
		}
		if call.Line == 11 || call.Line == 13 {
			t.Errorf("look-alike receiver at line %d must not resolve: %+v", call.Line, call)
		}
	}
	if len(want) > 0 {
		t.Errorf("missing chained/inherited calls: %+v; resolved=%+v unresolved=%+v", want, caller.Resolved, caller.Unresolved)
	}

	for _, file := range []string{"fake_fastapi.py", "urls.py"} {
		fr := resByFile[file]
		if fr == nil {
			t.Fatalf("missing %s resolution", file)
		}
		for _, call := range fr.Resolved {
			if call.TargetQName == "deps::get_db" || call.TargetQName == "views::home" {
				if call.EdgeKind != graph.EdgeLikelyCalls || call.Tier != resolver.TierTypeNarrowed {
					t.Errorf("%s must not promote framework callback references to CALLS: %+v", file, call)
				}
			}
		}
	}
	for _, call := range resByFile["fake_fastapi.py"].Resolved {
		if call.TargetQName == "deps::get_db" {
			t.Errorf("non-FastAPI Depends look-alike must not infer get_db: %+v", call)
		}
	}
}
