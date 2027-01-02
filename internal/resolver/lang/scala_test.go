package lang_test

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	parserlang "github.com/roshankumar0036singh/gographctx/internal/parser/lang"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
	"github.com/roshankumar0036singh/gographctx/internal/resolver"
	resolverlang "github.com/roshankumar0036singh/gographctx/internal/resolver/lang"
)

type scalaResolutionReport struct {
	calls   map[string]string
	methods map[string]string
	links   []string
	types   map[string]map[string]resolver.TypeInfo
	imports map[string][]resolver.ResolvedImport
}

func resolveScala(t *testing.T, sources map[string]string) scalaResolutionReport {
	t.Helper()
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })

	p, err := parserlang.NewScalaParser(mgr)
	if err != nil {
		t.Fatalf("NewScalaParser: %v", err)
	}

	g := graph.New()
	var files []*parser.ParsedFile
	for path, src := range sources {
		pf, err := p.Parse(context.Background(), path, []byte(src))
		if err != nil {
			t.Fatalf("Parse(%s): err=%v", path, err)
		}
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatalf("AddParsedFileToGraph(%s): %v", path, err)
		}
		files = append(files, pf)
	}

	reg := resolver.NewRegistry()
	reg.MustRegister(resolverlang.NewScalaResolver())

	rep := scalaResolutionReport{
		calls:   make(map[string]string),
		methods: make(map[string]string),
		types:   make(map[string]map[string]resolver.TypeInfo),
		imports: make(map[string][]resolver.ResolvedImport),
	}

	g.View(func(v *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: v}
		rc.IndexFiles(files)
		for _, pf := range files {
			fr, err := reg.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatalf("ResolveFile(%s): %v", pf.Path, err)
			}
			rep.types[pf.Path] = fr.Types
			rep.imports[pf.Path] = fr.Imports
			for _, c := range fr.Resolved {
				if err := c.Validate(); err != nil {
					t.Errorf("invalid resolved call in %s: %v", pf.Path, err)
				}
				target, ok := v.GetNode(c.TargetUID)
				if !ok {
					t.Errorf("target %s is not in the graph", c.TargetQName)
				}
				key := c.CallerQName + ">" + target.Name + "@" + strconv.Itoa(int(c.Line))
				rep.calls[key] = c.Tier.String() + " " + c.TargetQName + "/" + strconv.Itoa(len(target.Params))
				rep.methods[key] = c.Method
			}
			for _, u := range fr.Unresolved {
				if err := u.Validate(); err != nil {
					t.Errorf("invalid unresolved call in %s: %v", pf.Path, err)
				}
				callee := u.CalleeExpr[strings.LastIndex(u.CalleeExpr, ".")+1:]
				key := u.CallerQName + ">" + callee + "@" + strconv.Itoa(int(u.Line))
				rep.calls[key] = u.Status.String()
			}
			for _, l := range fr.Links {
				if err := l.Validate(); err != nil {
					t.Errorf("invalid link in %s: %v", pf.Path, err)
				}
				rep.links = append(rep.links, l.SourceQName+" "+l.Kind.String()+" "+l.TargetQName)
			}
			for _, ref := range fr.References {
				if err := ref.Validate(); err != nil {
					t.Errorf("invalid reference in %s: %v", pf.Path, err)
				}
			}
		}
	})

	slices.Sort(rep.links)
	return rep
}

func checkScalaCalls(t *testing.T, got, want map[string]string) {
	t.Helper()
	for k, w := range want {
		if got[k] != w {
			t.Errorf("call %s = %q, want %q", k, got[k], w)
		}
	}
	if t.Failed() {
		t.Logf("all calls: %v", got)
	}
}

func TestScalaResolverCompanionApplyDesugaring(t *testing.T) {
	rep := resolveScala(t, map[string]string{
		"src/main/scala/com/acme/User.scala": `package com.acme

class User(val name: String, val age: Int) {
  def this(name: String) = this(name, 0)
  def greet(): String = name
}

object User {
  def apply(name: String): User = new User(name, 0)
  def apply(name: String, age: Int): User = new User(name, age)
  def guest(): User = User("guest")
}

case class Order(id: Int, item: String)

trait Factory[T] {
  def apply(code: String): T
}

class Widget(val code: String)
object Widget extends Factory[Widget] {
  override def apply(code: String): Widget = new Widget(code)
}

class Handler {
  def apply(req: String): String = req
}
`,
		"src/main/scala/com/acme/Main.scala": `package com.acme

object Main {
  def run(): Unit = {
    val u1 = User("alice")
    val u2 = User("bob", 30)
    val u3 = User.apply("carol")
    val u4 = new User("dave")
    val o = Order(1, "book")
    val w = Widget("w1")
    val h = new Handler()
    h("ping")
    u1.greet()
    u2.greet()
  }
}
`,
	})

	checkScalaCalls(t, rep.calls, map[string]string{
		"com.acme::Main::run>apply@5":    "same package com.acme::User$::apply/1",
		"com.acme::Main::run>apply@6":    "same package com.acme::User$::apply/2",
		"com.acme::Main::run>apply@7":    "same package com.acme::User$::apply/1",
		"com.acme::Main::run>this@8":     "same package com.acme::User::this/1",
		"com.acme::Main::run>Order@9":    "same package com.acme::Order/0",
		"com.acme::Main::run>apply@10":   "same package com.acme::Widget$::apply/1",
		"com.acme::Main::run>Handler@11": "same package com.acme::Handler/0",
		"com.acme::Main::run>apply@12":   "receiver type com.acme::Handler::apply/1",
		"com.acme::Main::run>greet@13":   "receiver type com.acme::User::greet/0",
		"com.acme::Main::run>greet@14":   "receiver type com.acme::User::greet/0",
	})

	if got := rep.methods["com.acme::Main::run>apply@5"]; got != "scala_companion_apply_desugar" {
		t.Errorf("method for User(alice) = %q, want scala_companion_apply_desugar", got)
	}
	if got := rep.methods["com.acme::Main::run>Order@9"]; got != "scala_case_class_apply" {
		t.Errorf("method for Order(1, book) = %q, want scala_case_class_apply", got)
	}
}

func TestScalaResolverTraitLinearizationDiamond(t *testing.T) {
	rep := resolveScala(t, map[string]string{
		"src/main/scala/com/acme/Traits.scala": `package com.acme

trait Base {
  def log(): String = "base"
  def rootOnly(): String = "root"
}

trait Alpha extends Base {
  override def log(): String = "alpha"
  def alphaOnly(): String = "a"
}

trait Beta extends Base {
  override def log(): String = "beta"
}

class ServiceAB extends Alpha with Beta {
  def callThis(): String = this.log()
  def callSuper(): String = super.log()
  def callAlpha(): String = alphaOnly()
  def callRoot(): String = rootOnly()
}

class ServiceBA extends Beta with Alpha {
  def callThis(): String = this.log()
  def callSuper(): String = super.log()
}

object Runner {
  def demo(ab: ServiceAB, ba: ServiceBA): Unit = {
    ab.log()
    ba.log()
    ab.alphaOnly()
    ab.rootOnly()
  }
}
`,
	})

	checkScalaCalls(t, rep.calls, map[string]string{
		"com.acme::ServiceAB::callThis>log@18":        "self receiver com.acme::Beta::log/0",
		"com.acme::ServiceAB::callSuper>log@19":       "self receiver com.acme::Beta::log/0",
		"com.acme::ServiceAB::callAlpha>alphaOnly@20": "self receiver com.acme::Alpha::alphaOnly/0",
		"com.acme::ServiceAB::callRoot>rootOnly@21":   "self receiver com.acme::Base::rootOnly/0",
		"com.acme::ServiceBA::callThis>log@25":        "self receiver com.acme::Alpha::log/0",
		"com.acme::ServiceBA::callSuper>log@26":       "self receiver com.acme::Alpha::log/0",
		"com.acme::Runner::demo>log@31":               "receiver type com.acme::Beta::log/0",
		"com.acme::Runner::demo>log@32":               "receiver type com.acme::Alpha::log/0",
		"com.acme::Runner::demo>alphaOnly@33":         "receiver type com.acme::Alpha::alphaOnly/0",
		"com.acme::Runner::demo>rootOnly@34":          "receiver type com.acme::Base::rootOnly/0",
	})

	wantLinks := []string{
		"com.acme::Alpha INHERITS com.acme::Base",
		"com.acme::Beta INHERITS com.acme::Base",
		"com.acme::ServiceAB IMPLEMENTS com.acme::Alpha",
		"com.acme::ServiceAB IMPLEMENTS com.acme::Beta",
		"com.acme::ServiceBA IMPLEMENTS com.acme::Alpha",
		"com.acme::ServiceBA IMPLEMENTS com.acme::Beta",
	}
	if !slices.Equal(rep.links, wantLinks) {
		t.Errorf("links = %v, want %v", rep.links, wantLinks)
	}
}

func TestScalaResolverImportsTypeInferenceAndInfix(t *testing.T) {
	rep := resolveScala(t, map[string]string{
		"src/main/scala/com/acme/model/Models.scala": `package com.acme.model

class Account(val id: String) {
  def verify(): Boolean = true
}

object Account {
  def apply(id: String): Account = new Account(id)
}

class Repository {
  def fetch(id: String): Account = Account(id)
}

object Repository {
  def apply(): Repository = new Repository()
}
`,
		"src/main/scala/com/acme/util/Helpers.scala": `package com.acme.util

object Helpers {
  def normalize(s: String): String = s
}
`,
		"src/main/scala/com/acme/app/Controller.scala": `package com.acme.app

import com.acme.model.{Account => Acc, Repository}
import com.acme.util.Helpers._
import org.apache.spark.sql.SparkSession

class Controller(val repo: Repository) {
  type PrimaryAcc = Acc

  def handle(id: String): Boolean = {
    val clean = normalize(id)
    val acc = repo fetch clean
    val direct = Acc(clean)
    val typed: PrimaryAcc = direct
    println(clean)
    SparkSession.builder()
    acc.verify()
    typed.verify()
  }
}
`,
	})

	checkScalaCalls(t, rep.calls, map[string]string{
		"com.acme.app::Controller::handle>normalize@11": "module resolution com.acme.util::Helpers::normalize/1",
		"com.acme.app::Controller::handle>fetch@12":     "receiver type com.acme.model::Repository::fetch/1",
		"com.acme.app::Controller::handle>apply@13":     "qualified import com.acme.model::Account$::apply/1",
		"com.acme.app::Controller::handle>println@15":   "external",
		"com.acme.app::Controller::handle>builder@16":   "external",
		"com.acme.app::Controller::handle>verify@17":    "receiver type com.acme.model::Account::verify/0",
		"com.acme.app::Controller::handle>verify@18":    "receiver type com.acme.model::Account::verify/0",
	})

	imps := rep.imports["src/main/scala/com/acme/app/Controller.scala"]
	internalCount, externalCount := 0, 0
	for _, imp := range imps {
		if imp.IsExternal {
			externalCount++
		} else {
			internalCount++
		}
	}
	if internalCount < 2 || externalCount != 1 {
		t.Errorf("imports internal=%d external=%d (all=%+v)", internalCount, externalCount, imps)
	}
}

func TestScalaResolverPackageObjectAndQualifiedCompanion(t *testing.T) {
	rep := resolveScala(t, map[string]string{
		"src/main/scala/com/acme/core/package.scala": `package com.acme

package object core {
  def formatTag(s: String): String = s
}
`,
		"src/main/scala/com/acme/core/Item.scala": `package com.acme.core

class Item(val tag: String) {
  def label(): String = formatTag(tag)
}

object Item {
  def apply(tag: String): Item = new Item(tag)
}
`,
		"src/main/scala/com/acme/client/App.scala": `package com.acme.client

object App {
  def start(): String = {
    val item = com.acme.core.Item("v1")
    item.label()
  }
}
`,
	})

	checkScalaCalls(t, rep.calls, map[string]string{
		"com.acme.core::Item::label>formatTag@4": "same package com.acme.core::formatTag/1",
		"com.acme.client::App::start>apply@5":    "qualified import com.acme.core::Item$::apply/1",
		"com.acme.client::App::start>label@6":    "receiver type com.acme.core::Item::label/0",
	})
}

func TestScalaResolverCyclicTraitHierarchyDoesNotHang(t *testing.T) {
	rep := resolveScala(t, map[string]string{
		"src/main/scala/com/acme/Cycle.scala": `package com.acme

trait Left extends Right {
  def ping(): Unit = ()
}

trait Right extends Left {
  def run(): Unit = this.ping()
}
`,
	})

	checkScalaCalls(t, rep.calls, map[string]string{
		"com.acme::Right::run>ping@8": "self receiver com.acme::Left::ping/0",
	})
}

func TestScalaResolverChainedInferenceAndAnnotations(t *testing.T) {
	rep := resolveScala(t, map[string]string{
		"src/main/scala/com/acme/Chain.scala": `package com.acme

class Audited extends scala.annotation.StaticAnnotation

class Store {
  def load(): Session = new Session()
}

object Store {
  def apply(): Store = new Store()
}

class Session {
  def commit(): Unit = ()
}

@Audited
class Worker {
  val store: Store = Store()

  def execute(): Unit = {
    val s = this.store.load()
    s.commit()
  }
}
`,
	})

	checkScalaCalls(t, rep.calls, map[string]string{
		"com.acme::Worker::execute>load@22":   "receiver type com.acme::Store::load/0",
		"com.acme::Worker::execute>commit@23": "receiver type com.acme::Session::commit/0",
	})

	if !slices.Contains(rep.links, "com.acme::Worker DECORATED_BY com.acme::Audited") {
		t.Errorf("expected DECORATED_BY link for @Audited, got links=%v", rep.links)
	}
}
