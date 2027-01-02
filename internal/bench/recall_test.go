package bench

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/config"
	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/pipeline"
)

func writeRecallFixtureFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("MkdirAll(%s): %v", full, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("WriteFile(%s): %v", full, err)
		}
	}
}

func assertRecallAccuracy(t *testing.T, corpus string, repoDir string, truth []CallEdgeTruth, minPrecision, minRecall float64) AccuracyReport {
	t.Helper()
	res, err := pipeline.IndexRepository(context.Background(), repoDir, config.DefaultConfig(), pipeline.IndexOptions{Force: true})
	if err != nil {
		t.Fatalf("%s IndexRepository failed: %v", corpus, err)
	}
	rep := EvaluateGraphAccuracy(corpus, res.Graph, truth)
	t.Logf("%s accuracy: ground_truth=%d matched_certain=%d matched_total=%d precision=%.3f recall=%.3f strong=%.3f unresolved=%d",
		corpus, rep.GroundTruthEdges, rep.MatchedCertain, rep.MatchedWithLikely,
		rep.PrecisionOverall, rep.Recall, rep.StrongTierRatio, rep.UnresolvedCallSites)
	if len(rep.FalsePositives) > 0 {
		t.Logf("%s false positives: %v", corpus, rep.FalsePositives)
	}
	if len(rep.FalseNegatives) > 0 {
		t.Logf("%s false negatives: %v", corpus, rep.FalseNegatives)
	}
	if rep.Recall < minRecall {
		res.Graph.View(func(v *graph.ReadView) {
			for _, cs := range v.GetCallSites() {
				t.Logf("%s unresolved site: %s:%d expr=%q key=%q status=%s reason=%q", corpus, cs.File, cs.Line, cs.CalleeExpr, cs.LookupKey, cs.Status, cs.Reason)
			}
		})
	}
	if rep.PrecisionOverall < minPrecision {
		t.Fatalf("%s precision %.3f < %.3f (FPs: %v)", corpus, rep.PrecisionOverall, minPrecision, rep.FalsePositives)
	}
	if rep.Recall < minRecall {
		t.Fatalf("%s recall %.3f < %.3f (FNs: %v)", corpus, rep.Recall, minRecall, rep.FalseNegatives)
	}
	return rep
}

func TestCrossLanguageRecallAndPrecision(t *testing.T) {
	t.Run("Python_FlaskLayout_Modules_Decorators_Constructors_ForLoops_With_CallableAlias", func(t *testing.T) {
		dir := t.TempDir()
		writeRecallFixtureFiles(t, dir, map[string]string{
			"src/miniapp/__init__.py": `from .app import Flask, render_template
from .blueprints import Blueprint
`,
			"src/miniapp/blueprints.py": `class Blueprint:
    def __init__(self, name: str):
        self.name = name

    def before_request(self, fn):
        return fn
`,
			"src/miniapp/helpers.py": `def clean_input(v: str) -> str:
    return v

def login_required(fn):
    return fn

class InputValidator:
    def __call__(self, v: str) -> str:
        return clean_input(v)
`,
			"src/miniapp/app.py": `from .helpers import clean_input

def render_template(name: str) -> str:
    return clean_input(name)

class OrderItem:
    def process(self) -> str:
        return clean_input("item")

class TestClient:
    def get(self, path: str) -> str:
        return clean_input(path)

class Flask:
    def __init__(self, import_name: str):
        self.import_name = import_name

    def errorhandler(self, code: int):
        def dec(fn):
            return fn
        return dec

    def test_client(self) -> TestClient:
        return TestClient()

    def iter_orders(self) -> list[OrderItem]:
        return [OrderItem()]
`,
			"src/miniapp/views.py": `import miniapp
from miniapp import Flask, Blueprint
from .helpers import clean_input, login_required, InputValidator

app = Flask("miniapp")
bp = Blueprint("main")

@app.errorhandler(400)
@login_required
def handle_bad_request(err: str) -> str:
    fn = clean_input
    validator = InputValidator()
    for order in app.iter_orders():
        order.process()
    rendered = miniapp.render_template(fn(err))
    return validator(rendered)
`,
			"tests/test_views.py": `from miniapp.views import app

def test_home():
    with app.test_client() as client:
        return client.get("/")
`,
		})

		truth := []CallEdgeTruth{
			{CallerFile: "src/miniapp/helpers.py", CallerName: "__call__", CalleeFile: "src/miniapp/helpers.py", CalleeName: "clean_input", Category: "plain"},
			{CallerFile: "src/miniapp/app.py", CallerName: "render_template", CalleeFile: "src/miniapp/helpers.py", CalleeName: "clean_input", Category: "plain"},
			{CallerFile: "src/miniapp/app.py", CallerName: "process", CalleeFile: "src/miniapp/helpers.py", CalleeName: "clean_input", Category: "plain"},
			{CallerFile: "src/miniapp/app.py", CallerName: "get", CalleeFile: "src/miniapp/helpers.py", CalleeName: "clean_input", Category: "plain"},
			{CallerFile: "src/miniapp/app.py", CallerName: "test_client", CalleeFile: "src/miniapp/app.py", CalleeName: "TestClient", Category: "constructor"},
			{CallerFile: "src/miniapp/app.py", CallerName: "iter_orders", CalleeFile: "src/miniapp/app.py", CalleeName: "OrderItem", Category: "constructor"},
			{CallerFile: "src/miniapp/views.py", CallerName: "<module>", CalleeFile: "src/miniapp/app.py", CalleeName: "__init__", Category: "constructor"},
			{CallerFile: "src/miniapp/views.py", CallerName: "<module>", CalleeFile: "src/miniapp/blueprints.py", CalleeName: "__init__", Category: "constructor"},
			{CallerFile: "src/miniapp/views.py", CallerName: "<module>", CalleeFile: "src/miniapp/app.py", CalleeName: "errorhandler", Category: "decorator"},
			{CallerFile: "src/miniapp/views.py", CallerName: "<module>", CalleeFile: "src/miniapp/helpers.py", CalleeName: "login_required", Category: "decorator"},
			{CallerFile: "src/miniapp/views.py", CallerName: "handle_bad_request", CalleeFile: "src/miniapp/helpers.py", CalleeName: "clean_input", Category: "plain"},
			{CallerFile: "src/miniapp/views.py", CallerName: "handle_bad_request", CalleeFile: "src/miniapp/app.py", CalleeName: "iter_orders", Category: "var_or_module"},
			{CallerFile: "src/miniapp/views.py", CallerName: "handle_bad_request", CalleeFile: "src/miniapp/app.py", CalleeName: "process", Category: "var_or_module"},
			{CallerFile: "src/miniapp/views.py", CallerName: "handle_bad_request", CalleeFile: "src/miniapp/app.py", CalleeName: "render_template", Category: "var_or_module"},
			{CallerFile: "src/miniapp/views.py", CallerName: "handle_bad_request", CalleeFile: "src/miniapp/helpers.py", CalleeName: "InputValidator", Category: "constructor"},
			{CallerFile: "src/miniapp/views.py", CallerName: "handle_bad_request", CalleeFile: "src/miniapp/helpers.py", CalleeName: "__call__", Category: "var_or_module"},
			{CallerFile: "tests/test_views.py", CallerName: "test_home", CalleeFile: "src/miniapp/app.py", CalleeName: "test_client", Category: "var_or_module"},
			{CallerFile: "tests/test_views.py", CallerName: "test_home", CalleeFile: "src/miniapp/app.py", CalleeName: "get", Category: "var_or_module"},
		}
		rep := assertRecallAccuracy(t, "python-flask-recall", dir, truth, 0.95, 1.00)
		if rep.LibraryTruthEdges == 0 || rep.TestTruthEdges == 0 {
			t.Fatalf("expected library/test split populated, got %+v", rep)
		}
	})

	t.Run("Go_PackageVars_MultiReturn_Range_Chained_CallableAlias", func(t *testing.T) {
		dir := t.TempDir()
		writeRecallFixtureFiles(t, dir, map[string]string{
			"go.mod": "module example.com/demo\n\ngo 1.22\n",
			"store/store.go": `package store

type Repo struct{}

func (r *Repo) Save() error { return nil }

type Client struct {
	repo *Repo
}

func (c *Client) Repo() *Repo { return c.repo }

func MakeClient() *Client { return &Client{repo: &Repo{}} }

func NewClient() (*Client, error) { return &Client{repo: &Repo{}}, nil }

func ListClients() []*Client { return []*Client{MakeClient()} }
`,
			"app/main.go": `package app

import "example.com/demo/store"

var defaultClient = store.MakeClient()

func Helper() error { return nil }

func Run() {
	fn := Helper
	_ = fn()
	_ = defaultClient.Repo().Save()
	cli, err := store.NewClient()
	if err == nil {
		_ = cli.Repo().Save()
	}
	for _, item := range store.ListClients() {
		_ = item.Repo().Save()
	}
}
`,
		})

		truth := []CallEdgeTruth{
			{CallerFile: "store/store.go", CallerName: "ListClients", CalleeFile: "store/store.go", CalleeName: "MakeClient", Category: "plain"},
			{CallerFile: "app/main.go", CallerName: "<module>", CalleeFile: "store/store.go", CalleeName: "MakeClient", Category: "var_or_module"},
			{CallerFile: "app/main.go", CallerName: "Run", CalleeFile: "app/main.go", CalleeName: "Helper", Category: "plain"},
			{CallerFile: "app/main.go", CallerName: "Run", CalleeFile: "store/store.go", CalleeName: "NewClient", Category: "var_or_module"},
			{CallerFile: "app/main.go", CallerName: "Run", CalleeFile: "store/store.go", CalleeName: "ListClients", Category: "var_or_module"},
			{CallerFile: "app/main.go", CallerName: "Run", CalleeFile: "store/store.go", CalleeName: "Repo", Category: "var_or_module"},
			{CallerFile: "app/main.go", CallerName: "Run", CalleeFile: "store/store.go", CalleeName: "Save", Category: "var_or_module"},
		}
		assertRecallAccuracy(t, "go-recall", dir, truth, 0.95, 1.00)
	})

	t.Run("TypeScript_ModuleCalls_Decorators_DestructuredFactory_JSX_CallableAlias", func(t *testing.T) {
		dir := t.TempDir()
		writeRecallFixtureFiles(t, dir, map[string]string{
			"repo.ts": `export class Repo {
  save(): void {}
}

export class Service {
  repo: Repo = new Repo();
  getRepo(): Repo {
    return this.repo;
  }
}
`,
			"di.tsx": `import { Service } from "./repo";

export function Injectable(_target: unknown): void {}

export function sanitize(v: string): string {
  return v;
}

export function createService(): Service {
  return new Service();
}

export function Badge(): null {
  return null;
}

export function Panel(): null {
  return <Badge />;
}
`,
			"main.ts": `import { Injectable, createService, sanitize } from "./di";

@Injectable
export class Controller {}

const svc = createService();
svc.getRepo().save();

export function handle(v: string): string {
  const { getRepo, repo } = createService();
  getRepo();
  repo.save();
  const fn = sanitize;
  return fn(v);
}
`,
		})

		truth := []CallEdgeTruth{
			{CallerFile: "repo.ts", CallerName: "repo", CalleeFile: "repo.ts", CalleeName: "Repo", Category: "constructor"},
			{CallerFile: "di.tsx", CallerName: "createService", CalleeFile: "repo.ts", CalleeName: "Service", Category: "constructor"},
			{CallerFile: "di.tsx", CallerName: "Panel", CalleeFile: "di.tsx", CalleeName: "Badge", Category: "constructor"},
			{CallerFile: "main.ts", CallerName: "<module>", CalleeFile: "di.tsx", CalleeName: "Injectable", Category: "decorator"},
			{CallerFile: "main.ts", CallerName: "<module>", CalleeFile: "di.tsx", CalleeName: "createService", Category: "plain"},
			{CallerFile: "main.ts", CallerName: "<module>", CalleeFile: "repo.ts", CalleeName: "getRepo", Category: "var_or_module"},
			{CallerFile: "main.ts", CallerName: "<module>", CalleeFile: "repo.ts", CalleeName: "save", Category: "var_or_module"},
			{CallerFile: "main.ts", CallerName: "handle", CalleeFile: "di.tsx", CalleeName: "createService", Category: "plain"},
			{CallerFile: "main.ts", CallerName: "handle", CalleeFile: "repo.ts", CalleeName: "getRepo", Category: "plain"},
			{CallerFile: "main.ts", CallerName: "handle", CalleeFile: "repo.ts", CalleeName: "save", Category: "var_or_module"},
			{CallerFile: "main.ts", CallerName: "handle", CalleeFile: "di.tsx", CalleeName: "sanitize", Category: "plain"},
		}
		assertRecallAccuracy(t, "typescript-recall", dir, truth, 0.95, 0.95)
	})

	t.Run("Rust_IfLet_ForLoop_MatchArms_UFCS_BuilderChain_Unwrap_CallableAlias", func(t *testing.T) {
		dir := t.TempDir()
		writeRecallFixtureFiles(t, dir, map[string]string{
			"Cargo.toml": "[package]\nname = \"demo\"\nversion = \"0.1.0\"\nedition = \"2021\"\n",
			"src/lib.rs": `pub struct Client;
pub struct Builder;

pub trait Connectable {
    fn connect(&self);
}

impl Builder {
    pub fn build(self) -> Client {
        Client
    }
}

impl Connectable for Client {
    fn connect(&self) {}
}

impl Client {
    pub fn builder() -> Builder {
        Builder
    }
}

pub fn make_client() -> Option<Client> {
    Some(Client)
}

pub fn list_clients() -> Vec<Client> {
    vec![]
}

pub fn helper() {}

pub fn run() {
    if let Some(c) = make_client() {
        c.connect();
    }
    for c in list_clients() {
        c.connect();
    }
    match make_client() {
        Some(m) => m.connect(),
        None => {}
    }
    <Client as Connectable>::connect(&Client);
    let built = Client::builder().build();
    built.connect();
    let unwrapped = make_client().unwrap();
    unwrapped.connect();
    let fn_ref = helper;
    fn_ref();
}
`,
		})

		truth := []CallEdgeTruth{
			{CallerFile: "src/lib.rs", CallerName: "run", CalleeFile: "src/lib.rs", CalleeName: "make_client", Category: "plain"},
			{CallerFile: "src/lib.rs", CallerName: "run", CalleeFile: "src/lib.rs", CalleeName: "list_clients", Category: "plain"},
			{CallerFile: "src/lib.rs", CallerName: "run", CalleeFile: "src/lib.rs", CalleeName: "builder", Category: "constructor"},
			{CallerFile: "src/lib.rs", CallerName: "run", CalleeFile: "src/lib.rs", CalleeName: "build", Category: "var_or_module"},
			{CallerFile: "src/lib.rs", CallerName: "run", CalleeFile: "src/lib.rs", CalleeName: "connect", Category: "var_or_module"},
			{CallerFile: "src/lib.rs", CallerName: "run", CalleeFile: "src/lib.rs", CalleeName: "helper", Category: "plain"},
		}
		assertRecallAccuracy(t, "rust-recall", dir, truth, 0.95, 1.00)
	})

	t.Run("Java_TryWithResources_EnhancedFor_BuilderChain_DI_MethodRefs", func(t *testing.T) {
		dir := t.TempDir()
		writeRecallFixtureFiles(t, dir, map[string]string{
			"src/main/java/demo/Order.java": `package demo;

public class Order {
    public void validate() {}
}
`,
			"src/main/java/demo/Builder.java": `package demo;

public class Builder {
    public Client build() {
        return new Client();
    }
}
`,
			"src/main/java/demo/Client.java": `package demo;

public class Client {
    public static Builder builder() {
        return new Builder();
    }
    public void send() {}
}
`,
			"src/main/java/demo/OrderService.java": `package demo;

public class OrderService {
    public void process(Order o) {
        o.validate();
    }
}
`,
			"src/main/java/demo/App.java": `package demo;

import java.util.List;
import java.util.function.Consumer;
import java.util.function.Supplier;

public class App {
    @Autowired
    private OrderService svc;

    public void run(List<Order> orders) {
        try (Client c = Client.builder().build()) {
            c.send();
        }
        var built = Client.builder().build();
        built.send();
        for (Order o : orders) {
            svc.process(o);
        }
        Supplier<Order> ctor = Order::new;
        Consumer<Order> proc = svc::process;
    }
}
`,
		})

		truth := []CallEdgeTruth{
			{CallerFile: "src/main/java/demo/Builder.java", CallerName: "build", CalleeFile: "src/main/java/demo/Client.java", CalleeName: "Client", Category: "constructor"},
			{CallerFile: "src/main/java/demo/Client.java", CallerName: "builder", CalleeFile: "src/main/java/demo/Builder.java", CalleeName: "Builder", Category: "constructor"},
			{CallerFile: "src/main/java/demo/OrderService.java", CallerName: "process", CalleeFile: "src/main/java/demo/Order.java", CalleeName: "validate", Category: "var_or_module"},
			{CallerFile: "src/main/java/demo/App.java", CallerName: "run", CalleeFile: "src/main/java/demo/Client.java", CalleeName: "builder", Category: "var_or_module"},
			{CallerFile: "src/main/java/demo/App.java", CallerName: "run", CalleeFile: "src/main/java/demo/Builder.java", CalleeName: "build", Category: "var_or_module"},
			{CallerFile: "src/main/java/demo/App.java", CallerName: "run", CalleeFile: "src/main/java/demo/Client.java", CalleeName: "send", Category: "var_or_module"},
			{CallerFile: "src/main/java/demo/App.java", CallerName: "run", CalleeFile: "src/main/java/demo/OrderService.java", CalleeName: "process", Category: "var_or_module"},
			{CallerFile: "src/main/java/demo/App.java", CallerName: "run", CalleeFile: "src/main/java/demo/Order.java", CalleeName: "Order", Category: "constructor"},
		}
		assertRecallAccuracy(t, "java-recall", dir, truth, 0.95, 1.00)
	})
}

func TestRealWorldRecallAbove80AndLowFalsePositives(t *testing.T) {
	t.Run("Python_UntypedFactories_PytestFixtures_Shadowing_And_MockShield", func(t *testing.T) {
		dir := t.TempDir()
		writeRecallFixtureFiles(t, dir, map[string]string{
			"src/shop/__init__.py": `from .app import Flask, create_app
from .models import Order
`,
			"src/shop/models.py": `class Order:
    def process(self) -> str:
        return "ok"

def get_orders() -> list[Order]:
    return [Order()]
`,
			"src/shop/config.py": `class Config:
    def get(self, key: str) -> str:
        return key
`,
			"src/shop/auth.py": `def get(token: str) -> str:
    return token

def ping() -> str:
    return "auth"
`,
			"src/shop/app.py": `from .config import Config
from .models import Order

class TestClient:
    def get(self, path: str) -> str:
        return path

class Flask:
    def test_client(self):
        return TestClient()

    def boot(self) -> tuple[TestClient, Config]:
        return (TestClient(), Config())

def create_app():
    return Flask()
`,
			"src/shop/runner.py": `from .app import create_app
from .models import get_orders
from . import auth

def run_all(kwargs: dict, auth_client: TestClientLike = None):
    app = create_app()
    client, cfg = app.boot()
    _ = cfg.get("env")
    _ = [o.process() for o in get_orders()]
    _ = kwargs.get("missing")
    _ = dict().get("missing")
    _ = client.get("/health")

class TestClientLike:
    def ping(self) -> str:
        return "local"

def check_shadow():
    # Local variable auth shadows "from . import auth"; must resolve to TestClientLike.ping, not auth.ping.
    auth = TestClientLike()
    return auth.ping()
`,
			"tests/conftest.py": `import pytest
from shop.app import create_app

@pytest.fixture
def app():
    return create_app()

@pytest.fixture
def client(app):
    return app.test_client()
`,
			"tests/test_routes.py": `def test_checkout(client):
    return client.get("/checkout")
`,
		})

		truth := []CallEdgeTruth{
			{CallerFile: "src/shop/models.py", CallerName: "get_orders", CalleeFile: "src/shop/models.py", CalleeName: "Order", Category: "constructor"},
			{CallerFile: "src/shop/app.py", CallerName: "test_client", CalleeFile: "src/shop/app.py", CalleeName: "TestClient", Category: "constructor"},
			{CallerFile: "src/shop/app.py", CallerName: "boot", CalleeFile: "src/shop/app.py", CalleeName: "TestClient", Category: "constructor"},
			{CallerFile: "src/shop/app.py", CallerName: "boot", CalleeFile: "src/shop/config.py", CalleeName: "Config", Category: "constructor"},
			{CallerFile: "src/shop/app.py", CallerName: "create_app", CalleeFile: "src/shop/app.py", CalleeName: "Flask", Category: "constructor"},
			{CallerFile: "src/shop/runner.py", CallerName: "run_all", CalleeFile: "src/shop/app.py", CalleeName: "create_app", Category: "plain"},
			{CallerFile: "src/shop/runner.py", CallerName: "run_all", CalleeFile: "src/shop/app.py", CalleeName: "boot", Category: "var_or_module"},
			{CallerFile: "src/shop/runner.py", CallerName: "run_all", CalleeFile: "src/shop/config.py", CalleeName: "get", Category: "var_or_module"},
			{CallerFile: "src/shop/runner.py", CallerName: "run_all", CalleeFile: "src/shop/models.py", CalleeName: "get_orders", Category: "plain"},
			{CallerFile: "src/shop/runner.py", CallerName: "run_all", CalleeFile: "src/shop/models.py", CalleeName: "process", Category: "var_or_module"},
			{CallerFile: "src/shop/runner.py", CallerName: "run_all", CalleeFile: "src/shop/app.py", CalleeName: "get", Category: "var_or_module"},
			{CallerFile: "src/shop/runner.py", CallerName: "check_shadow", CalleeFile: "src/shop/runner.py", CalleeName: "TestClientLike", Category: "constructor"},
			{CallerFile: "src/shop/runner.py", CallerName: "check_shadow", CalleeFile: "src/shop/runner.py", CalleeName: "ping", Category: "var_or_module"},
			{CallerFile: "tests/conftest.py", CallerName: "app", CalleeFile: "src/shop/app.py", CalleeName: "create_app", Category: "plain"},
			{CallerFile: "tests/conftest.py", CallerName: "client", CalleeFile: "src/shop/app.py", CalleeName: "test_client", Category: "var_or_module"},
			{CallerFile: "tests/test_routes.py", CallerName: "test_checkout", CalleeFile: "src/shop/app.py", CalleeName: "get", Category: "var_or_module"},
		}
		rep := assertRecallAccuracy(t, "python-realworld", dir, truth, 0.975, 0.85)
		if rep.TestRecall < 0.85 {
			t.Fatalf("expected python tests/ pytest fixture recall >= 0.85, got %.3f", rep.TestRecall)
		}
	})

	t.Run("Python_MultiLevelHierarchy_DottedAnnotations_And_ScopedPytestFixtures", func(t *testing.T) {
		dir := t.TempDir()
		writeRecallFixtureFiles(t, dir, map[string]string{
			"src/flask/sansio/scaffold.py": `import typing as t

def setupmethod(f):
    return f

class Scaffold:
    @setupmethod
    def route(self, rule: str, **options: t.Any):
        def decorator(f):
            return f
        return decorator

    @setupmethod
    def errorhandler(self, code_or_exception):
        def decorator(f):
            return f
        return decorator

    @t.overload
    def template_filter(self, name: str): ...

    @setupmethod
    def template_filter(self, name=None):
        return name
`,
			"src/flask/sansio/app.py": `from .scaffold import Scaffold

class App(Scaffold):
    pass
`,
			"src/flask/sansio/blueprints.py": `from .scaffold import Scaffold

class Blueprint(Scaffold):
    pass
`,
			"src/flask/app.py": `from .sansio.app import App

class AppContext:
    def __enter__(self):
        return self

class TestClient:
    def get(self, path: str) -> str:
        return path

class Flask(App):
    def app_context(self) -> AppContext:
        return AppContext()

    def test_client(self):
        return TestClient()
`,
			"src/flask/blueprints.py": `from .sansio.blueprints import Blueprint as SansioBlueprint

class Blueprint(SansioBlueprint):
    pass
`,
			"src/flask/__init__.py": `from .app import Flask as Flask
from .blueprints import Blueprint as Blueprint
`,
			"examples/tutorial/tests/conftest.py": `import pytest
from flask import Flask

@pytest.fixture
def app():
    return Flask(__name__)
`,
			"tests/conftest.py": `import pytest
from flask import Flask

@pytest.fixture
def app():
    app = Flask("test")
    return app

@pytest.fixture
def client(app):
    return app.test_client()

@pytest.fixture
def app_ctx(app):
    with app.app_context() as ctx:
        yield ctx
`,
			"tests/test_handlers.py": `import pytest
import flask
from flask import Blueprint

@pytest.fixture(name="async_app")
def _async_app():
    return flask.Flask(__name__)

def test_routes_and_errors(app, client, async_app):
    bp = Blueprint("bp", __name__)

    @app.errorhandler(404)
    def not_found(e):
        return "missing"

    @app.route("/ok")
    def ok():
        return "ok"

    @bp.errorhandler(500)
    def bp_err(e):
        return "err"

    @async_app.route("/async")
    def async_ok():
        return "async"

    _ = app.template_filter("upper")
    return client.get("/ok")

def test_dotted_annotation(app_typed: flask.Flask):
    @app_typed.errorhandler(400)
    def bad(e):
        return "bad"

class TestScopedHandlers:
    @pytest.fixture()
    def app(self, app):
        return app

    def test_scoped(self, app, client):
        @app.errorhandler(403)
        def forbidden(e):
            return "forbidden"
        return client.get("/forbidden")
`,
		})

		truth := []CallEdgeTruth{
			{CallerFile: "src/flask/sansio/scaffold.py", CallerName: "scaffold", CalleeFile: "src/flask/sansio/scaffold.py", CalleeName: "setupmethod", Category: "decorator"},
			{CallerFile: "src/flask/app.py", CallerName: "app_context", CalleeFile: "src/flask/app.py", CalleeName: "AppContext", Category: "constructor"},
			{CallerFile: "src/flask/app.py", CallerName: "test_client", CalleeFile: "src/flask/app.py", CalleeName: "TestClient", Category: "constructor"},
			{CallerFile: "examples/tutorial/tests/conftest.py", CallerName: "app", CalleeFile: "src/flask/app.py", CalleeName: "Flask", Category: "constructor"},
			{CallerFile: "tests/conftest.py", CallerName: "app", CalleeFile: "src/flask/app.py", CalleeName: "Flask", Category: "constructor"},
			{CallerFile: "tests/conftest.py", CallerName: "client", CalleeFile: "src/flask/app.py", CalleeName: "test_client", Category: "var_or_module"},
			{CallerFile: "tests/conftest.py", CallerName: "app_ctx", CalleeFile: "src/flask/app.py", CalleeName: "app_context", Category: "var_or_module"},
			{CallerFile: "tests/test_handlers.py", CallerName: "_async_app", CalleeFile: "src/flask/app.py", CalleeName: "Flask", Category: "constructor"},
			{CallerFile: "tests/test_handlers.py", CallerName: "test_routes_and_errors", CalleeFile: "src/flask/blueprints.py", CalleeName: "Blueprint", Category: "constructor"},
			{CallerFile: "tests/test_handlers.py", CallerName: "test_routes_and_errors", CalleeFile: "src/flask/sansio/scaffold.py", CalleeName: "errorhandler", Category: "decorator"},
			{CallerFile: "tests/test_handlers.py", CallerName: "test_routes_and_errors", CalleeFile: "src/flask/sansio/scaffold.py", CalleeName: "route", Category: "decorator"},
			{CallerFile: "tests/test_handlers.py", CallerName: "test_routes_and_errors", CalleeFile: "src/flask/sansio/scaffold.py", CalleeName: "template_filter", Category: "var_or_module"},
			{CallerFile: "tests/test_handlers.py", CallerName: "test_routes_and_errors", CalleeFile: "src/flask/app.py", CalleeName: "get", Category: "var_or_module"},
			{CallerFile: "tests/test_handlers.py", CallerName: "test_dotted_annotation", CalleeFile: "src/flask/sansio/scaffold.py", CalleeName: "errorhandler", Category: "decorator"},
			{CallerFile: "tests/test_handlers.py", CallerName: "test_scoped", CalleeFile: "src/flask/sansio/scaffold.py", CalleeName: "errorhandler", Category: "decorator"},
			{CallerFile: "tests/test_handlers.py", CallerName: "test_scoped", CalleeFile: "src/flask/app.py", CalleeName: "get", Category: "var_or_module"},
		}
		rep := assertRecallAccuracy(t, "python-flask-hierarchy-fixtures", dir, truth, 0.975, 0.90)
		if rep.TestRecall < 0.90 {
			t.Fatalf("expected flask hierarchy & pytest fixture recall >= 0.90, got %.3f", rep.TestRecall)
		}
	})

	t.Run("Python_ClsRebindGuard_And_LexicalScopeBuiltinProtection", func(t *testing.T) {
		dir := t.TempDir()
		writeRecallFixtureFiles(t, dir, map[string]string{
			"src/app.py": `class FlaskClient:
    def __init__(self, app):
        self.app = app

class App:
    test_client_class = None

    def __init__(self, name: str):
        self.name = name

    @classmethod
    def from_env(cls):
        return cls("env")

    def test_client(self):
        cls = self.test_client_class
        if cls is None:
            from .app import FlaskClient as cls
        return cls(self)
`,
			"tests/test_reqctx.py": `def test_req():
    result = [1, 2, 3]
    return set(result)

def test_session_cookie():
    def set():
        return "ok"
    return set()
`,
		})

		truth := []CallEdgeTruth{
			{CallerFile: "src/app.py", CallerName: "from_env", CalleeFile: "src/app.py", CalleeName: "__init__", Category: "constructor"},
			{CallerFile: "tests/test_reqctx.py", CallerName: "test_session_cookie", CalleeFile: "tests/test_reqctx.py", CalleeName: "set", Category: "plain"},
		}
		assertRecallAccuracy(t, "python-cls-and-scope-guards", dir, truth, 1.0, 1.0)
	})

	t.Run("Go_Assertions_TypeSwitch_And_PackageShadowing", func(t *testing.T) {
		dir := t.TempDir()
		writeRecallFixtureFiles(t, dir, map[string]string{
			"go.mod": "module example.com/realgo\n\ngo 1.22\n",
			"store/store.go": `package store

type Client struct{}

func (c *Client) Save() error { return nil }

func Save() error { return nil }
`,
			"handler/handler.go": `package handler

import "example.com/realgo/store"

type LocalStore struct{}

func (l *LocalStore) Save() error { return nil }

func UseShadowAndAssert(store *LocalStore, raw any) {
	// Shadowed local store must resolve to LocalStore::Save, NOT package store::Save.
	_ = store.Save()
	if cli, ok := raw.(*LocalStore); ok {
		_ = cli.Save()
	}
	switch s := raw.(type) {
	case *LocalStore:
		_ = s.Save()
	}
}

func UseImportedClient(raw any) {
	if c, ok := raw.(*store.Client); ok {
		_ = c.Save()
	}
}
`,
		})
		truth := []CallEdgeTruth{
			{CallerFile: "handler/handler.go", CallerName: "UseShadowAndAssert", CalleeFile: "handler/handler.go", CalleeName: "Save", Category: "var_or_module"},
			{CallerFile: "handler/handler.go", CallerName: "UseImportedClient", CalleeFile: "store/store.go", CalleeName: "Save", Category: "var_or_module"},
		}
		assertRecallAccuracy(t, "go-realworld", dir, truth, 0.975, 0.90)
	})

	t.Run("JS_TS_UnannotatedFactory_OptionalChain_Cast_And_NamespaceShadowing", func(t *testing.T) {
		dir := t.TempDir()
		writeRecallFixtureFiles(t, dir, map[string]string{
			"api.ts": `export class Client {
  save(): void {}
}
export function save(): void {}
`,
			"factory.js": `import { Client } from "./api";
export function makeClient() {
  return new Client();
}
`,
			"consumer.ts": `import * as api from "./api";
import { makeClient } from "./factory";

class LocalApi {
  save(): void {}
}

export function run(raw: unknown): void {
  const c = makeClient();
  c?.save();
  const typed = raw as LocalApi;
  typed.save();
  const api = new LocalApi();
  api.save();
  console.log("done");
}
`,
		})
		truth := []CallEdgeTruth{
			{CallerFile: "factory.js", CallerName: "makeClient", CalleeFile: "api.ts", CalleeName: "Client", Category: "constructor"},
			{CallerFile: "consumer.ts", CallerName: "run", CalleeFile: "factory.js", CalleeName: "makeClient", Category: "plain"},
			{CallerFile: "consumer.ts", CallerName: "run", CalleeFile: "api.ts", CalleeName: "save", Category: "var_or_module"},
			{CallerFile: "consumer.ts", CallerName: "run", CalleeFile: "consumer.ts", CalleeName: "LocalApi", Category: "constructor"},
			{CallerFile: "consumer.ts", CallerName: "run", CalleeFile: "consumer.ts", CalleeName: "save", Category: "var_or_module"},
		}
		assertRecallAccuracy(t, "ts-js-realworld", dir, truth, 0.975, 0.90)
	})

	t.Run("Rust_AsyncAwaitQuestion_CloneChain", func(t *testing.T) {
		dir := t.TempDir()
		writeRecallFixtureFiles(t, dir, map[string]string{
			"Cargo.toml": "[package]\nname = \"demo_async\"\nversion = \"0.1.0\"\nedition = \"2021\"\n",
			"src/lib.rs": `pub struct Client;

impl Client {
    pub fn clone_handle(&self) -> Client { Client }
    pub fn connect(&self) {}
}

pub async fn open_client() -> Result<Client, ()> {
    Ok(Client)
}

pub async fn run() {
    open_client().await?.connect();
    let c = open_client().await?;
    c.clone().connect();
    let s = String::new();
    let _ = s.len();
}
`,
		})
		truth := []CallEdgeTruth{
			{CallerFile: "src/lib.rs", CallerName: "run", CalleeFile: "src/lib.rs", CalleeName: "open_client", Category: "plain"},
			{CallerFile: "src/lib.rs", CallerName: "run", CalleeFile: "src/lib.rs", CalleeName: "connect", Category: "var_or_module"},
		}
		assertRecallAccuracy(t, "rust-realworld", dir, truth, 0.975, 0.90)
	})

	t.Run("Java_Records_Cast_Shadowing_And_OverloadArity", func(t *testing.T) {
		dir := t.TempDir()
		writeRecallFixtureFiles(t, dir, map[string]string{
			"src/main/java/demo/Client.java": `package demo;

public class Client {
    public void send() {}
    public void send(String msg) {}
}
`,
			"src/main/java/demo/Order.java": `package demo;

public record Order(Client client) {}
`,
			"src/main/java/demo/Runner.java": `package demo;

public class Runner {
    public void run(Order order, Object raw) {
        order.client().send();
        Client c = (Client) raw;
        c.send("hi");
    }
}
`,
		})
		truth := []CallEdgeTruth{
			{CallerFile: "src/main/java/demo/Runner.java", CallerName: "run", CalleeFile: "src/main/java/demo/Order.java", CalleeName: "client", Category: "var_or_module"},
			{CallerFile: "src/main/java/demo/Runner.java", CallerName: "run", CalleeFile: "src/main/java/demo/Client.java", CalleeName: "send", Category: "var_or_module"},
		}
		assertRecallAccuracy(t, "java-realworld", dir, truth, 0.975, 0.90)
	})

	t.Run("CSharp_CsvHelperStyle_Interfaces_Extensions_Constructors", func(t *testing.T) {
		dir := t.TempDir()
		writeRecallFixtureFiles(t, dir, map[string]string{
			"src/CsvHelper/IReader.cs": `namespace CsvHelper {
    public interface IReader {
        void Read();
    }
    public record CsvRow(int Index) {
        public void Validate() {}
    }
    public class CsvParser {
        public CsvParser(string path) {}
        public void Next() {}
    }
}
`,
			"src/CsvHelper/Extensions.cs": `namespace CsvHelper {
    public static class RowExtensions {
        public static void Normalize(this CsvRow row) {}
    }
}
`,
			"src/CsvHelper/Runner.cs": `using CsvHelper;
namespace App {
    public class Runner {
        private readonly IReader reader;
        public Runner(IReader r) { this.reader = r; }
        public void Run(CsvRow row) {
            this.reader.Read();
            row.Validate();
            row.Normalize();
            var p = new CsvParser("data.csv");
            p.Next();
        }
    }
}
`,
		})
		truth := []CallEdgeTruth{
			{CallerFile: "src/CsvHelper/Runner.cs", CallerName: "Run", CalleeFile: "src/CsvHelper/IReader.cs", CalleeName: "Read", Category: "var_or_module"},
			{CallerFile: "src/CsvHelper/Runner.cs", CallerName: "Run", CalleeFile: "src/CsvHelper/IReader.cs", CalleeName: "Validate", Category: "var_or_module"},
			{CallerFile: "src/CsvHelper/Runner.cs", CallerName: "Run", CalleeFile: "src/CsvHelper/Extensions.cs", CalleeName: "Normalize", Category: "var_or_module"},
			{CallerFile: "src/CsvHelper/Runner.cs", CallerName: "Run", CalleeFile: "src/CsvHelper/IReader.cs", CalleeName: "CsvParser", Category: "constructor"},
			{CallerFile: "src/CsvHelper/Runner.cs", CallerName: "Run", CalleeFile: "src/CsvHelper/IReader.cs", CalleeName: "Next", Category: "var_or_module"},
		}
		assertRecallAccuracy(t, "csharp-csvhelper", dir, truth, 0.975, 0.90)
	})

	t.Run("Ruby_SinatraStyle_Inheritance_Mixins_And_SelfCalls", func(t *testing.T) {
		dir := t.TempDir()
		writeRecallFixtureFiles(t, dir, map[string]string{
			"app/helpers.rb": `module Helpers
  def format_status(code)
    "status:#{code}"
  end
end
`,
			"app/app.rb": `require_relative "helpers"

class Base
  include Helpers

  def dispatch
    handle()
  end

  def handle
    format_status(200)
  end
end

class App < Base
  def run
    dispatch()
  end
end
`,
		})
		truth := []CallEdgeTruth{
			{CallerFile: "app/app.rb", CallerName: "dispatch", CalleeFile: "app/app.rb", CalleeName: "handle", Category: "plain"},
			{CallerFile: "app/app.rb", CallerName: "handle", CalleeFile: "app/helpers.rb", CalleeName: "format_status", Category: "mixin"},
			{CallerFile: "app/app.rb", CallerName: "run", CalleeFile: "app/app.rb", CalleeName: "dispatch", Category: "inheritance"},
		}
		assertRecallAccuracy(t, "ruby-sinatra", dir, truth, 0.975, 0.90)
	})
}

// TestCSharpCuratedAccuracy runs in short mode. The truth list is written by hand from
// C# binding rules. The tool does not know which symbols are defined, so the truth is
// the union of the NET and !NET builds. Caller names are distinct and competing
// declarations sit in different files, so picking the wrong one shows up.
//
// Six cases the extractor gets wrong today are not in this gate. They are kept in
// TestCSharpKnownGaps below.
func TestCSharpCuratedAccuracy(t *testing.T) {
	dir := t.TempDir()
	writeRecallFixtureFiles(t, dir, map[string]string{
		"src/Shop/IPriced.cs": `namespace Shop {
    public interface IPriced {
        int Price();
    }
}
`,
		"src/Shop/Entity.cs": `namespace Shop {
    public abstract class Entity {
        public void Touch() {}
    }
}
`,
		"src/Shop/Book.cs": `namespace Shop {
    public class Book : Entity, IPriced {
        public int Price() { return 10; }
    }
}
`,
		"src/Shop/Game.cs": `namespace Shop {
    public class Game : Entity, IPriced {
        public int Price() { return 60; }
    }
}
`,
		// Calls to constrained generic methods. Member calls made through a constraint
		// are in TestCSharpKnownGaps.
		"src/Shop/Register.cs": `namespace Shop {
    public class Register {
        public int Quote<T>(T item) where T : IPriced {
            return 0;
        }
        public void Refresh<T>(T item) where T : Entity {
        }
        public int QuoteBook(Book book) {
            return book.Price();
        }
        public void ExplicitTypeArgument() {
            Quote<Book>(new Book());
        }
        public void InferredTypeArgument() {
            Refresh(new Game());
        }
    }
}
`,
		// Partial class: overloads and calls cross the two parts.
		"src/Shop/Ledger.cs": `namespace Shop {
    public partial class Ledger {
        public void Record(int amount) {}
        public void Post(int amount) {
            Record(amount);
        }
        public void Close() {
            Flush();
        }
    }
}
`,
		"src/Shop/Ledger.Text.cs": `namespace Shop {
    public partial class Ledger {
        public void Record(string memo) {}
        public void Flush() {}
        public void Reopen() {
            Close();
        }
    }
}
`,
		"src/Shop/Desk.cs": `namespace Shop {
    public class Desk {
        public void SaleAmount(Ledger ledger) {
            ledger.Record(5);
        }
        public void SaleMemo(Ledger ledger) {
            ledger.Record("gift");
        }
        public void SaleVariable(Ledger ledger, string memo) {
            ledger.Record(memo);
        }
        public void SaleComputed(Ledger ledger) {
            var cents = Cents();
        }
        private int Cents() { return 250; }
    }
}
`,
		// Overload selection by parameter type and by arity.
		"src/Shop/Printer.Books.cs": `namespace Shop {
    public partial class Printer {
        public void Print(Book book) {}
        public void Feed(int lines) {}
    }
}
`,
		"src/Shop/Printer.Games.cs": `namespace Shop {
    public partial class Printer {
        public void Print(Game game) {}
        public void Feed() {}
    }
}
`,
		"src/Shop/Press.cs": `namespace Shop {
    public class Press {
        public void PrintBook(Printer printer) {
            var book = new Book();
            printer.Print(book);
        }
        public void PrintGame(Printer printer) {
            printer.Print(new Game());
        }
        public void FeedNone(Printer printer) {
            printer.Feed();
        }
        public void FeedOne(Printer printer) {
            printer.Feed(1);
        }
    }
}
`,
		// Optional parameters: an overload that needs no default wins over one that does.
		"src/Shop/Mailer.cs": `namespace Shop {
    public partial class Mailer {
        public void Send(string to, int retries = 3) {}
        public void Log(string message) {}
    }
}
`,
		"src/Shop/Mailer.Levels.cs": `namespace Shop {
    public partial class Mailer {
        public void Log(string message, int level = 0) {}
        public static void Reset(bool hard = false) {}
    }
}
`,
		"src/Shop/Clerk.cs": `namespace Shop {
    public class Clerk {
        public void NotifyDefault(Mailer mailer) {
            mailer.Send("a@example.com");
        }
        public void NotifyRetry(Mailer mailer) {
            mailer.Send("a@example.com", 5);
        }
        public void NotifyNamed(Mailer mailer) {
            mailer.Send("a@example.com", retries: 1);
        }
        public void LogPlain(Mailer mailer) {
            mailer.Log("sent");
        }
        public void LogLevel(Mailer mailer) {
            mailer.Log("sent", 2);
        }
        public void ResetDefault() {
            Mailer.Reset();
        }
    }
}
`,
		// #if / #else: one Clock per build, and each caller must bind to its own.
		"src/Shop/Clock.Net.cs": `#if NET
namespace Shop {
    public static class Clock {
        public static void Tick() {}
    }
}
#endif
`,
		"src/Shop/Clock.Legacy.cs": `#if !NET
namespace Shop {
    public static class Clock {
        public static void Tick() {}
    }
}
#endif
`,
		"src/Shop/Scheduler.cs": `namespace Shop {
    public class Scheduler {
#if NET
        public void StartModern() {
            Clock.Tick();
        }
#else
        public void StartLegacy() {
            Clock.Tick();
        }
#endif
        public void Boot() {
#if NET
            WarmModern();
#else
            WarmLegacy();
#endif
        }
        private void WarmModern() {}
        private void WarmLegacy() {}
    }
}
`,
		// Negative cases: only Fill may produce an edge. The other calls share a name
		// with a method here but target .NET or a dynamic receiver.
		"src/Shop/Basket.cs": `using System;
using System.Collections.Generic;
using System.IO;
namespace Shop {
    public class Basket {
        public void Add(int sku) {}
        public void Trim() {}
        public void WriteLine(string text) {}
        public void Fill() {
            Add(7);
        }
        public void Collect(List<int> ids) {
            ids.Add(1);
        }
        public string Clean(string raw) {
            return raw.Trim();
        }
        public void Shout() {
            Console.WriteLine("x");
        }
        public void Late(dynamic target) {
            target.Record(1);
        }
        public void Drain(Stream stream) {
            stream.Flush();
        }
    }
}
`,
	})

	edge := func(callerFile, caller, calleeFile, callee, category string) CallEdgeTruth {
		return CallEdgeTruth{CallerFile: "src/Shop/" + callerFile, CallerName: caller, CalleeFile: "src/Shop/" + calleeFile, CalleeName: callee, Category: category}
	}
	truth := []CallEdgeTruth{
		edge("Register.cs", "QuoteBook", "Book.cs", "Price", "var_or_module"),
		edge("Register.cs", "ExplicitTypeArgument", "Register.cs", "Quote", "generic"),
		edge("Register.cs", "ExplicitTypeArgument", "Book.cs", "Book", "constructor"),
		edge("Register.cs", "InferredTypeArgument", "Register.cs", "Refresh", "generic"),
		edge("Register.cs", "InferredTypeArgument", "Game.cs", "Game", "constructor"),

		edge("Ledger.cs", "Post", "Ledger.cs", "Record", "partial"),
		edge("Ledger.cs", "Close", "Ledger.Text.cs", "Flush", "partial"),
		edge("Ledger.Text.cs", "Reopen", "Ledger.cs", "Close", "partial"),

		edge("Desk.cs", "SaleAmount", "Ledger.cs", "Record", "overload"),
		edge("Desk.cs", "SaleMemo", "Ledger.Text.cs", "Record", "overload"),
		edge("Desk.cs", "SaleVariable", "Ledger.Text.cs", "Record", "overload"),
		edge("Desk.cs", "SaleComputed", "Desk.cs", "Cents", "plain"),

		edge("Press.cs", "PrintBook", "Book.cs", "Book", "constructor"),
		edge("Press.cs", "PrintBook", "Printer.Books.cs", "Print", "overload"),
		edge("Press.cs", "PrintGame", "Game.cs", "Game", "constructor"),
		edge("Press.cs", "PrintGame", "Printer.Games.cs", "Print", "overload"),
		edge("Press.cs", "FeedNone", "Printer.Games.cs", "Feed", "overload"),
		edge("Press.cs", "FeedOne", "Printer.Books.cs", "Feed", "overload"),

		edge("Clerk.cs", "NotifyDefault", "Mailer.cs", "Send", "optional"),
		edge("Clerk.cs", "NotifyRetry", "Mailer.cs", "Send", "optional"),
		edge("Clerk.cs", "NotifyNamed", "Mailer.cs", "Send", "optional"),
		edge("Clerk.cs", "LogPlain", "Mailer.cs", "Log", "optional"),
		edge("Clerk.cs", "LogLevel", "Mailer.Levels.cs", "Log", "optional"),
		edge("Clerk.cs", "ResetDefault", "Mailer.Levels.cs", "Reset", "optional"),

		edge("Scheduler.cs", "StartModern", "Clock.Net.cs", "Tick", "preprocessor"),
		edge("Scheduler.cs", "StartLegacy", "Clock.Legacy.cs", "Tick", "preprocessor"),
		edge("Scheduler.cs", "Boot", "Scheduler.cs", "WarmModern", "preprocessor"),
		edge("Scheduler.cs", "Boot", "Scheduler.cs", "WarmLegacy", "preprocessor"),

		edge("Basket.cs", "Fill", "Basket.cs", "Add", "plain"),
	}
	assertRecallAccuracy(t, "csharp-curated", dir, truth, 0.90, 0.95)
}

// TestCSharpKnownGaps records the C# calls the extractor gets wrong today. They are
// left out of TestCSharpCuratedAccuracy. Each case asserts the current wrong result,
// so a fix makes it fail; then move the case into the curated fixture.
func TestCSharpKnownGaps(t *testing.T) {
	dir := t.TempDir()
	writeRecallFixtureFiles(t, dir, map[string]string{
		"src/Shop/IPriced.cs": `namespace Shop {
    public interface IPriced {
        int Price();
    }
}
`,
		"src/Shop/Entity.cs": `namespace Shop {
    public abstract class Entity {
        public void Touch() {}
    }
}
`,
		"src/Shop/Register.cs": `namespace Shop {
    public class Register {
        public int Quote<T>(T item) where T : IPriced {
            return item.Price();
        }
        public void Refresh<T>(T item) where T : Entity {
            item.Touch();
        }
    }

    public class Shelf<T> where T : class, IPriced {
        public int Total(T first) {
            return first.Price();
        }
    }
}
`,
		"src/Shop/Ledger.cs": `using System;
namespace Shop {
    public partial class Ledger {
        public void Record(int amount) {}
        public void Tag(string memo) {
            Record(memo);
        }
        public void Replay(Action Flush) {
            Flush();
        }
    }
}
`,
		"src/Shop/Ledger.Text.cs": `namespace Shop {
    public partial class Ledger {
        public void Record(string memo) {}
        public void Flush() {}
    }
}
`,
		"src/Shop/Desk.cs": `namespace Shop {
    public class Desk {
        public void SaleComputed(Ledger ledger) {
            var cents = Cents();
            ledger.Record(cents);
        }
        private int Cents() { return 250; }
    }
}
`,
	})

	res, err := pipeline.IndexRepository(context.Background(), dir, config.DefaultConfig(), pipeline.IndexOptions{Force: true})
	if err != nil {
		t.Fatalf("IndexRepository failed: %v", err)
	}
	gaps := []struct {
		name    string
		caller  string   // qualified name under Shop::
		current []string // what the extractor returns today
		correct []string // what C# binds
	}{
		{"method constraint to an interface is not used to type the receiver", "Register::Quote", nil, []string{"IPriced.cs:Price"}},
		{"method constraint to a base class is not used to type the receiver", "Register::Refresh", nil, []string{"Entity.cs:Touch"}},
		{"class constraint is not used to type the receiver", "Shelf::Total", nil, []string{"IPriced.cs:Price"}},
		{"var set from a method call is not typed when passed to an overload", "Desk::SaleComputed",
			[]string{"Desk.cs:Cents"}, []string{"Desk.cs:Cents", "Ledger.cs:Record"}},
		{"overload in the caller's own partial file wins over the argument type", "Ledger::Tag",
			[]string{"Ledger.cs:Record"}, []string{"Ledger.Text.cs:Record"}},
		{"call to a delegate parameter binds to a method with the same name", "Ledger::Replay",
			[]string{"Ledger.Text.cs:Flush"}, nil},
	}
	for _, gap := range gaps {
		t.Run(gap.name, func(t *testing.T) {
			// Call targets as "file:name", for certain and likely edges.
			var got []string
			res.Graph.View(func(v *graph.ReadView) {
				// A missing caller would let an expected-empty result pass for nothing.
				caller, err := v.GetUniqueByQName("Shop::" + gap.caller)
				if err != nil {
					t.Fatalf("caller %s: %v", gap.caller, err)
				}
				for _, e := range v.AllEdges() {
					if e.Source != caller.UID || (e.Kind != graph.EdgeCalls && e.Kind != graph.EdgeLikelyCalls) {
						continue
					}
					target, ok := v.GetNode(e.Target)
					if ok {
						got = append(got, strings.TrimPrefix(target.File, "src/Shop/")+":"+target.Name)
					}
				}
			})
			slices.Sort(got)
			switch {
			case slices.Equal(got, gap.current):
			case slices.Equal(got, gap.correct):
				t.Fatalf("%s: this now resolves, move it to the curated fixture (got %v)", gap.caller, got)
			default:
				t.Fatalf("%s: result changed: got %v, recorded %v, correct %v", gap.caller, got, gap.current, gap.correct)
			}
		})
	}
}
