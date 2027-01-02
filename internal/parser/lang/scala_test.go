package lang

import (
	"context"
	"slices"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
)

func parseScalaSnippet(t *testing.T, path, src string) *parser.ParsedFile {
	t.Helper()
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	defer mgr.Close()

	p, err := NewScalaParser(mgr)
	if err != nil {
		t.Fatalf("NewScalaParser failed: %v", err)
	}
	if p.Language() != treesitter.LangScala {
		t.Fatalf("Language() = %q, want %q", p.Language(), treesitter.LangScala)
	}
	if !slices.Equal(p.Extensions(), []string{".scala", ".sc"}) {
		t.Fatalf("Extensions() = %v, want [.scala .sc]", p.Extensions())
	}

	pf, err := p.Parse(context.Background(), path, []byte(src))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	return pf
}

func TestScalaParserPackagesAndImports(t *testing.T) {
	src := `package com.example
package spark

import scala.collection.mutable.ListBuffer
import scala.util.{Try, Success => Ok, Failure => _}
import org.apache.spark.sql._
import cats.implicits.*
import java.time.{Instant as Ts, Duration}
import com.foo.{Bar, _}

class Pipeline
`

	pf := parseScalaSnippet(t, "src/main/scala/com/example/spark/Pipeline.scala", src)
	if pf.HasErrors() {
		t.Fatalf("unexpected parse errors: %v", pf.ParseErrors)
	}
	if pf.Package != "com.example.spark" {
		t.Fatalf("Package = %q, want com.example.spark", pf.Package)
	}

	// Verify exact set of imports (Failure => _ must be excluded).
	byPath := make(map[string]parser.ParsedImport)
	for _, imp := range pf.Imports {
		byPath[imp.Path+"|"+imp.Alias] = imp
	}

	if imp, ok := byPath["scala.collection.mutable.ListBuffer|"]; !ok || imp.IsWildcard {
		t.Errorf("missing simple import ListBuffer: %+v", pf.Imports)
	}
	if imp, ok := byPath["scala.util|"]; !ok || !slices.Equal(imp.Names, []string{"Try"}) {
		t.Errorf("expected grouped import scala.util.{Try}, got %+v", imp)
	}
	if imp, ok := byPath["scala.util.Success|Ok"]; !ok || imp.Alias != "Ok" {
		t.Errorf("expected aliased import Success => Ok, got %+v", pf.Imports)
	}
	if _, hidden := byPath["scala.util.Failure|_"]; hidden {
		t.Errorf("hidden import Failure => _ must not be recorded")
	}
	if imp, ok := byPath["org.apache.spark.sql|"]; !ok || !imp.IsWildcard {
		t.Errorf("expected wildcard import org.apache.spark.sql._, got %+v", imp)
	}
	if imp, ok := byPath["cats.implicits|"]; !ok || !imp.IsWildcard {
		t.Errorf("expected Scala 3 wildcard import cats.implicits.*, got %+v", imp)
	}
	if imp, ok := byPath["java.time.Instant|Ts"]; !ok || imp.Alias != "Ts" {
		t.Errorf("expected Scala 3 aliased import Instant as Ts, got %+v", pf.Imports)
	}
	if imp, ok := byPath["java.time|"]; !ok || !slices.Equal(imp.Names, []string{"Duration"}) {
		t.Errorf("expected grouped import java.time.{Duration}, got %+v", imp)
	}
	if imp, ok := byPath["com.foo|"]; !ok || !imp.IsWildcard || !slices.Equal(imp.Names, []string{"Bar"}) {
		t.Errorf("expected mixed grouped+wildcard import com.foo.{Bar, _}, got %+v", imp)
	}
}

func TestScalaParserTypesCompanionsTraitsAndEnums(t *testing.T) {
	src := `package com.example.domain

type UserId = Long
type Result[A] = Either[String, A]

sealed trait Event {
  def id: UserId
}

trait Logging {
  def log(msg: String): Unit = println(msg)
}

@deprecated("legacy")
case class User(id: UserId, name: String) extends Event with Logging {
  val active: Boolean = true
  private var retries: Int = 0

  def this(name: String) = this(0L, name)

  def greet[T](prefix: String)(suffix: T): String = {
    log(prefix)
    prefix
  }

  private def secret(): Unit = ()
}

object User {
  val DefaultName: String = "anon"
  def apply(name: String): User = new User(1L, name)
  def create(id: UserId, name: String): User = User(id, name)
}

object StandaloneService {
  def ping(): String = "pong"
}

enum Color {
  case Red, Green, Blue
}

package object helpers {
  def clamp(v: Int): Int = v
}
`

	pf := parseScalaSnippet(t, "src/User.scala", src)
	if pf.HasErrors() {
		t.Fatalf("unexpected parse errors: %v", pf.ParseErrors)
	}

	// Type aliases
	if len(pf.TypeAliases) != 2 {
		t.Fatalf("TypeAliases = %d, want 2: %+v", len(pf.TypeAliases), pf.TypeAliases)
	}
	if pf.TypeAliases[0].QName != "com.example.domain::UserId" || pf.TypeAliases[0].UnderlyingType != "Long" {
		t.Errorf("unexpected UserId alias: %+v", pf.TypeAliases[0])
	}
	if !slices.Equal(pf.TypeAliases[1].TypeParams, []string{"A"}) {
		t.Errorf("expected Result[A] type param, got %+v", pf.TypeAliases[1].TypeParams)
	}

	// Classes / Traits / Companion Object / Standalone Object / Enum / Package Object
	classByQName := make(map[string]parser.ParsedClass)
	for _, cls := range pf.Classes {
		classByQName[cls.QName] = cls
	}

	event, ok := classByQName["com.example.domain::Event"]
	if !ok || event.Kind != graph.KindInterface || !slices.Contains(event.Decorators, "sealed") {
		t.Errorf("unexpected Event trait: %+v", event)
	}

	userCls, ok := classByQName["com.example.domain::User"]
	if !ok || userCls.Kind != graph.KindClass {
		t.Fatalf("missing User class: %+v", classByQName)
	}
	if !slices.Equal(userCls.Bases, []string{"Event", "Logging"}) {
		t.Errorf("User.Bases = %v, want [Event Logging]", userCls.Bases)
	}
	if !slices.Contains(userCls.Decorators, "case") || !slices.Contains(userCls.Decorators, "deprecated") {
		t.Errorf("User.Decorators = %v, want case and deprecated", userCls.Decorators)
	}
	if len(userCls.Fields) != 4 {
		t.Errorf("User.Fields = %d, want 4 (id, name, active, retries): %+v", len(userCls.Fields), userCls.Fields)
	}

	// Companion object uses "$" QName suffix and carries "companion" decorator.
	userObj, ok := classByQName["com.example.domain::User$"]
	if !ok || userObj.Kind != graph.KindModule || userObj.Name != "User" {
		t.Fatalf("missing companion object User$: %+v", classByQName)
	}
	if !slices.Contains(userObj.Decorators, "companion") || !slices.Contains(userObj.Decorators, "object") {
		t.Errorf("User$.Decorators = %v, want object and companion", userObj.Decorators)
	}

	// Standalone object keeps plain QName without "$".
	standalone, ok := classByQName["com.example.domain::StandaloneService"]
	if !ok || standalone.Kind != graph.KindModule || slices.Contains(standalone.Decorators, "companion") {
		t.Errorf("unexpected StandaloneService object: %+v", standalone)
	}

	// Scala 3 enum
	color, ok := classByQName["com.example.domain::Color"]
	if !ok || color.Kind != graph.KindEnum || len(color.Fields) != 3 {
		t.Errorf("unexpected Color enum: %+v", color)
	}

	// Package object
	pkgObj, ok := classByQName["com.example.domain.helpers"]
	if !ok || pkgObj.Kind != graph.KindModule || !slices.Contains(pkgObj.Decorators, "package_object") {
		t.Errorf("unexpected package object: %+v", pkgObj)
	}

	// Methods and visibility
	fnByQName := make(map[string]parser.ParsedFunction)
	for _, fn := range pf.Functions {
		fnByQName[fn.QName] = fn
	}

	greet, ok := fnByQName["com.example.domain::User::greet"]
	if !ok || !greet.IsMethod || !greet.Exported {
		t.Fatalf("unexpected greet method: %+v", greet)
	}
	if !slices.Equal(greet.TypeParams, []string{"T"}) || len(greet.Params) != 2 || greet.ReturnType != "String" {
		t.Errorf("unexpected greet signature details: tp=%v params=%+v rt=%q", greet.TypeParams, greet.Params, greet.ReturnType)
	}

	secret, ok := fnByQName["com.example.domain::User::secret"]
	if !ok || secret.Exported {
		t.Errorf("expected private method secret to have Exported=false: %+v", secret)
	}

	ctor, ok := fnByQName["com.example.domain::User::this"]
	if !ok || !ctor.IsConstructor || !ctor.IsMethod {
		t.Errorf("expected auxiliary constructor this: %+v", ctor)
	}

	applyFn, ok := fnByQName["com.example.domain::User$::apply"]
	if !ok || !applyFn.IsMethod || applyFn.ReceiverType != "User" {
		t.Errorf("expected companion apply method on User$: %+v", applyFn)
	}
}

func TestScalaParserCallsInfixGenericsAndLocalVars(t *testing.T) {
	src := `package com.example.app

class Worker {
  def run(raw: String): String = {
    val svc = new com.pkg.Client[String]("url")
    val alt = Helper(raw)
    val parsed = parse[User](raw)
    val fetched = svc.fetch[User](1)
    val filtered = items filter isValid map transform
    val sum = 1 + 2 * 3
    this.finish(fetched)
    filtered.mkString(",")
  }
}
`

	pf := parseScalaSnippet(t, "src/Worker.scala", src)
	if pf.HasErrors() {
		t.Fatalf("unexpected parse errors: %v", pf.ParseErrors)
	}

	hasCall := func(callee, receiver, qualifier string, isMethod, isCtor bool, typeArgs []string) bool {
		for _, c := range pf.Calls {
			if c.CalleeName == callee &&
				c.ReceiverName == receiver &&
				c.Qualifier == qualifier &&
				c.IsMethodCall == isMethod &&
				c.IsConstructor == isCtor &&
				slices.Equal(c.TypeArgNames, typeArgs) {
				return true
			}
		}
		return false
	}

	if !hasCall("Client", "", "com.pkg", false, true, []string{"String"}) {
		t.Errorf("missing generic constructor call new com.pkg.Client[String]; calls=%+v", pf.Calls)
	}
	if !hasCall("Helper", "", "", false, false, nil) {
		t.Errorf("missing companion apply call Helper(raw); calls=%+v", pf.Calls)
	}
	if !hasCall("parse", "", "", false, false, []string{"User"}) {
		t.Errorf("missing generic call parse[User](raw); calls=%+v", pf.Calls)
	}
	if !hasCall("fetch", "svc", "", true, false, []string{"User"}) {
		t.Errorf("missing generic method call svc.fetch[User](1); calls=%+v", pf.Calls)
	}
	if !hasCall("filter", "items", "", true, false, nil) {
		t.Errorf("missing infix call items filter isValid; calls=%+v", pf.Calls)
	}
	if !hasCall("map", "", "", true, false, nil) {
		t.Errorf("missing chained infix call map transform; calls=%+v", pf.Calls)
	}
	if !hasCall("finish", "this", "", true, false, nil) {
		t.Errorf("missing this.finish call; calls=%+v", pf.Calls)
	}
	if !hasCall("mkString", "filtered", "", true, false, nil) {
		t.Errorf("missing filtered.mkString call; calls=%+v", pf.Calls)
	}
	for _, c := range pf.Calls {
		if c.CalleeName == "+" || c.CalleeName == "*" {
			t.Errorf("symbolic operator %q must not be recorded as a call", c.CalleeName)
		}
	}

	// Verify LocalVars for Track B type inference.
	lvByName := make(map[string]parser.ParsedLocalVar)
	for _, lv := range pf.LocalVars {
		lvByName[lv.Name] = lv
	}
	if lv := lvByName["svc"]; lv.InitCallee != "Client" || !lv.IsConstructor {
		t.Errorf("expected svc LocalVar with InitCallee=Client IsConstructor=true, got %+v", lv)
	}
	if lv := lvByName["alt"]; lv.InitCallee != "Helper" || !lv.IsConstructor {
		t.Errorf("expected alt LocalVar with InitCallee=Helper IsConstructor=true, got %+v", lv)
	}
	if lv := lvByName["fetched"]; lv.InitReceiver != "svc" || lv.InitCallee != "fetch" {
		t.Errorf("expected fetched LocalVar with InitReceiver=svc InitCallee=fetch, got %+v", lv)
	}
}

func TestScalaParserErrorHandlingAndDeterminism(t *testing.T) {
	if _, err := NewScalaParser(nil); err == nil {
		t.Fatal("expected error for nil Manager")
	}

	src := `package com.example

object Broken {
  def incomplete(x: Int = {
`
	pf := parseScalaSnippet(t, "Broken.scala", src)
	if !pf.HasSyntaxErrors || len(pf.ParseErrors) == 0 {
		t.Fatalf("expected syntax errors for malformed Scala source, got %+v", pf)
	}

	// Determinism across repeated parses.
	valid := `package p
import a.{Z, A, M}
class C { def f() = { g(); h() } }
`
	pf1 := parseScalaSnippet(t, "C.scala", valid)
	pf2 := parseScalaSnippet(t, "C.scala", valid)
	if !slices.Equal(pf1.Imports[0].Names, []string{"A", "M", "Z"}) {
		t.Errorf("expected sorted grouped import names, got %v", pf1.Imports[0].Names)
	}
	if len(pf1.Calls) != len(pf2.Calls) || len(pf1.Functions) != len(pf2.Functions) {
		t.Fatalf("non-deterministic parse output")
	}
}
