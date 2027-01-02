package lang

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
)

func parseKotlin(t *testing.T, path, src string) *parser.ParsedFile {
	t.Helper()
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	kp, err := RegisterKotlin(parser.NewRegistry(), mgr)
	if err != nil {
		t.Fatalf("RegisterKotlin: %v", err)
	}
	pf, err := kp.Parse(context.Background(), path, []byte(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if pf.HasErrors() {
		t.Fatalf("unexpected syntax errors: %v", pf.ParseErrors)
	}
	return pf
}

// kotlinCalls renders calls as "caller Receiver.name/arity", with a trailing
// "?" for references, whose arity is unknown.
func kotlinCalls(pf *parser.ParsedFile) []string {
	var out []string
	for _, c := range pf.Calls {
		name := c.CalleeName
		if c.ReceiverName != "" {
			name = c.ReceiverName + "." + name
		}
		s := fmt.Sprintf("%s %s/%d", strings.TrimPrefix(c.CallerQName, "app::"), name, c.ArgumentCount)
		if c.IsDynamic {
			s += "?"
		}
		out = append(out, s)
	}
	return out
}

func kotlinClasses(pf *parser.ParsedFile) []string {
	var out []string
	for _, c := range pf.Classes {
		out = append(out, fmt.Sprintf("%s %s %v %v %v", c.QName, c.Kind, c.Decorators, c.Bases, c.Implements))
	}
	return out
}

func TestKotlinParserMetadata(t *testing.T) {
	if _, err := NewKotlinParser(nil); !errors.Is(err, ErrNilTreeSitterManager) {
		t.Fatalf("NewKotlinParser(nil) = %v", err)
	}
	var nilParser *KotlinParser
	if _, err := nilParser.Parse(context.Background(), "a.kt", nil); !errors.Is(err, ErrNilTreeSitterManager) {
		t.Fatalf("nil Parse = %v", err)
	}
	if exts := nilParser.Extensions(); !slices.Equal(exts, []string{".kt", ".kts"}) {
		t.Fatalf("Extensions = %v", exts)
	}
}

func TestKotlinParserPackageAndImports(t *testing.T) {
	pf := parseKotlin(t, "src/App.kt", `package com.example.app

import io.ktor.server.application.Application
import kotlinx.coroutines.*
import com.example.data.Repo as Store
`)
	if pf.Package != "com.example.app" {
		t.Errorf("package = %q", pf.Package)
	}
	want := []parser.ParsedImport{
		{Path: "io.ktor.server.application", Names: []string{"Application"}, Line: 3},
		{Path: "kotlinx.coroutines", IsWildcard: true, Line: 4},
		{Path: "com.example.data", Names: []string{"Repo"}, Alias: "Store", Line: 5},
	}
	if !reflect.DeepEqual(pf.Imports, want) {
		t.Errorf("imports = %+v\nwant %+v", pf.Imports, want)
	}
	if pf := parseKotlin(t, "lib/util/A.kt", "class A\n"); pf.Classes[0].QName != "lib/util::A" {
		t.Errorf("default package QName = %q", pf.Classes[0].QName)
	}
}

func TestKotlinParserTypes(t *testing.T) {
	pf := parseKotlin(t, "src/User.kt", `package app

@Serializable
data class User(val id: Int, private var name: String, raw: Int) : Base(id), Named<String> {
    val upper: String
        get() = name.uppercase()

    companion object {
        const val MAX = 1
        fun create(): User = User(1, "a", 2)
    }
}

class Wrapper(impl: Named) : Named by impl {
    companion object Factory
}

sealed interface Shape : Drawable

enum class Color { RED, GREEN }

private object Registry {
    fun clear() {}
}

typealias Handler = (Int) -> Unit
`)
	want := []string{
		fmt.Sprintf("app::User %s [@Serializable data] [Base] [Named]", graph.KindClass),
		fmt.Sprintf("app::User::Companion %s [companion] [] []", graph.KindClass),
		fmt.Sprintf("app::Wrapper %s [] [] [Named]", graph.KindClass),
		fmt.Sprintf("app::Wrapper::Factory %s [companion] [] []", graph.KindClass),
		fmt.Sprintf("app::Shape %s [sealed] [Drawable] []", graph.KindInterface),
		fmt.Sprintf("app::Color %s [] [] []", graph.KindEnum),
		fmt.Sprintf("app::Registry %s [object] [] []", graph.KindClass),
	}
	if got := kotlinClasses(pf); !slices.Equal(got, want) {
		t.Fatalf("classes =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	var fields []string
	for _, c := range pf.Classes {
		for _, f := range c.Fields {
			fields = append(fields, fmt.Sprintf("%s %s %t", f.QName, f.Type, f.Exported))
		}
	}
	wantFields := []string{
		"app::User::id Int true",
		"app::User::name String false",
		"app::User::upper String true",
		"app::User::Companion::MAX  true",
		"app::Color::RED Color true",
		"app::Color::GREEN Color true",
	}
	if !slices.Equal(fields, wantFields) {
		t.Errorf("fields = %q\nwant %q", fields, wantFields)
	}
	wantCalls := []string{
		"User Base/1",
		"User::upper name.uppercase/0",
		"User::Companion::create User/3",
	}
	if got := kotlinCalls(pf); !slices.Equal(got, wantCalls) {
		t.Errorf("calls = %q, want %q", got, wantCalls)
	}
	if len(pf.TypeAliases) != 1 || pf.TypeAliases[0].UnderlyingType != "(Int) -> Unit" {
		t.Errorf("type aliases = %+v", pf.TypeAliases)
	}
}

// The grammar reads `object Name {}` as an infix expression in some positions.
func TestKotlinParserLeadingObject(t *testing.T) {
	pf := parseKotlin(t, "src/R.kt", `object Registry {
    val cache = Cache()
    fun get(key: String) = cache.find(key)
}
`)
	if got, want := kotlinClasses(pf), []string{fmt.Sprintf("src::Registry %s [object] [] []", graph.KindClass)}; !slices.Equal(got, want) {
		t.Errorf("classes = %q, want %q", got, want)
	}
	if len(pf.Functions) != 1 || pf.Functions[0].QName != "src::Registry::get" {
		t.Errorf("functions = %+v", pf.Functions)
	}
	if got, want := kotlinCalls(pf), []string{"src::Registry::cache Cache/0", "src::Registry::get cache.find/1"}; !slices.Equal(got, want) {
		t.Errorf("calls = %q, want %q", got, want)
	}
}

func TestKotlinParserFunctions(t *testing.T) {
	pf := parseKotlin(t, "src/F.kt", `package app

class Service(private val repo: Repo) {
    constructor(url: String) : this(Repo(url))

    suspend fun load(id: Int = 0, vararg tags: String): User? {
        fun local() = helper()
        return repo.find(id)
    }

    private fun Int.twice() = this * 2
}

fun String.shout(times: Int): String = uppercase().repeat(times)
fun <T> List<T?>.second(): T? = this[1]
fun Foo.Companion.make() = Foo()

val Int.doubled: Int
    get() = times(2)
`)
	var funcs []string
	for _, f := range pf.Functions {
		funcs = append(funcs, fmt.Sprintf("%s %q %s %t", f.QName, f.Signature, f.ReceiverType, f.Exported))
	}
	want := []string{
		`app::Service::Service "constructor(url: String)" Service true`,
		`app::Service::load "fun load(id: Int, vararg tags: String): User?" Service true`,
		`app::Service::Int::twice "fun Int.twice()" Int false`,
		`app::String::shout "fun String.shout(times: Int): String" String true`,
		`app::List::second "fun List.second(): T?" List true`,
		`app::Foo.Companion::make "fun Foo.Companion.make()" Foo.Companion true`,
	}
	if !slices.Equal(funcs, want) {
		t.Fatalf("functions =\n%s\nwant\n%s", strings.Join(funcs, "\n"), strings.Join(want, "\n"))
	}
	load := pf.Functions[1]
	wantParams := []graph.Param{{Name: "id", Type: "Int", Optional: true}, {Name: "tags", Type: "String", Variadic: true}}
	if !load.IsAsync || !reflect.DeepEqual(load.Params, wantParams) {
		t.Errorf("load = async %t params %+v", load.IsAsync, load.Params)
	}
	wantCalls := []string{
		"Service::Service Repo/1",
		"Service::load helper/0",
		"Service::load repo.find/1",
		"String::shout uppercase().repeat/1",
		"String::shout uppercase/0",
		"Foo.Companion::make Foo/0",
		"Int::doubled times/1",
	}
	if got := kotlinCalls(pf); !slices.Equal(got, wantCalls) {
		t.Errorf("calls =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(wantCalls, "\n"))
	}
}

func TestKotlinParserCallsAndLocals(t *testing.T) {
	pf := parseKotlin(t, "src/C.kt", `package app

fun run(u: User?) {
    val repo: Repo = Repo()
    val user = repo.find<User>(1)
    u?.profile!!.refresh()
    items.map { it.id() }.filter(User::isValid)
    routing { get("/x") { call.respond(1) } }
    retry(3) { ping() }
    1 shl 2
    listener = object : Listener(this) {
        override fun on() { handle() }
    }
    forEach(::println)
}
`)
	want := []string{
		"run Repo/0",
		"run repo.find/1",
		"run u.profile.refresh/0",
		"run items.map().filter/1",
		"run items.map/1",
		"run it.id/0",
		"run User.isValid/0?",
		"run routing/1",
		"run get/2",
		"run call.respond/1",
		"run retry/2",
		"run ping/0",
		"run 1.shl/1",
		"run Listener/1",
		"run handle/0",
		"run forEach/1",
		"run println/0?",
	}
	if got := kotlinCalls(pf); !slices.Equal(got, want) {
		t.Errorf("calls =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	wantLocals := []parser.ParsedLocalVar{
		{ScopeQName: "app::run", Name: "repo", ExplicitType: "Repo", InitCallee: "Repo", Line: 4},
		{ScopeQName: "app::run", Name: "user", InitReceiver: "repo", InitCallee: "find", Line: 5},
	}
	if !reflect.DeepEqual(pf.LocalVars, wantLocals) {
		t.Errorf("locals = %+v", pf.LocalVars)
	}
	if len(pf.Functions) != 1 {
		t.Errorf("anonymous object members recorded: %+v", pf.Functions)
	}
}

// Annotated function types are common in Compose and must not lose symbols.
func TestKotlinParserAnnotatedFunctionType(t *testing.T) {
	pf := parseKotlin(t, "src/UI.kt", `package app

@Composable
fun Button(
    text: @Composable () -> Unit,
    icon: @Composable (() -> Unit)? = null,
) {
    Row { text() }
}
`)
	if len(pf.Functions) != 1 || pf.Functions[0].EndLine != 9 {
		t.Fatalf("functions = %+v", pf.Functions)
	}
	if got := pf.Functions[0].Params[0].Type; got != "() -> Unit" {
		t.Errorf("type = %q", got)
	}
	if got, want := kotlinCalls(pf), []string{"Button Row/1", "Button text/0"}; !slices.Equal(got, want) {
		t.Errorf("calls = %q, want %q", got, want)
	}
}
