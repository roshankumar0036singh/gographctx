package lang

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
)

func parseDart(t *testing.T, path, src string) *parser.ParsedFile {
	t.Helper()
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	p, err := NewDartParser(mgr)
	if err != nil {
		t.Fatalf("NewDartParser: %v", err)
	}
	pf, err := p.Parse(context.Background(), path, []byte(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if pf.HasSyntaxErrors {
		t.Fatalf("unexpected syntax errors: %v", pf.ParseErrors)
	}
	return pf
}

func dartCalls(pf *parser.ParsedFile, caller string) []string {
	var out []string
	for _, c := range pf.Calls {
		if c.CallerQName != caller {
			continue
		}
		name := c.CalleeName
		if c.ReceiverName != "" {
			name = c.ReceiverName + "." + name
		}
		out = append(out, name)
	}
	return out
}

func TestDartDirectives(t *testing.T) {
	pf := parseDart(t, "lib/shop.dart", `library shop;
import 'package:flutter/material.dart';
import '../models/item.dart' as models show Item, Tag;
export 'src/api.dart' hide Secret;
part 'cart.g.dart';
`)
	want := []parser.ParsedImport{
		{Path: "package:flutter/material.dart", Line: 2, IsWildcard: true},
		{Path: "../models/item.dart", Alias: "models", Names: []string{"Item", "Tag"}, Line: 3, IsRelative: true},
		{Path: "src/api.dart", Names: []string{"-Secret"}, Line: 4, IsWildcard: true, IsRelative: true, Exported: true},
		{Path: "cart.g.dart", Alias: "part!", Line: 5, IsRelative: true},
	}
	if len(pf.Imports) != len(want) {
		t.Fatalf("imports = %+v", pf.Imports)
	}
	for i, got := range pf.Imports {
		w := want[i]
		if got.Path != w.Path || got.Alias != w.Alias || !slices.Equal(got.Names, w.Names) || got.Line != w.Line ||
			got.IsWildcard != w.IsWildcard || got.IsRelative != w.IsRelative || got.Exported != w.Exported {
			t.Errorf("import %d = %+v, want %+v", i, got, w)
		}
	}
	part := parseDart(t, "lib/cart.g.dart", "part of 'shop.dart';\n")
	if len(part.Imports) != 1 || part.Imports[0].Alias != "part of!" || part.Imports[0].Path != "shop.dart" {
		t.Errorf("part of imports = %+v", part.Imports)
	}
}

func TestDartDeclarations(t *testing.T) {
	pf := parseDart(t, "lib/a.dart", `class Cart<T> extends Base<T> with Loggable, Disposable implements Comparable<Cart> {
  final Repo repo;
  late final Api api = Api.create();
  const Cart({super.key, required this.repo, int count = 0});
  Cart.named(Repo r) : repo = r;
  factory Cart.fromJson(Map<String, dynamic> json) => Cart(repo: Repo());
  static Future<Cart> load(int id, [String? tag]) async => fetch(id);
  int get size => 0;
  set size(int v) {}
  bool operator ==(Object other) => true;
}
mixin Loggable on Object implements Sink {}
extension StringX on String { String shout() => toUpperCase(); }
extension type Id(int value) {}
abstract class Shape { double area(); }
enum Color { red, green; String label() => name; }
typedef Handler = void Function(int);
class Alias = Object with Loggable;
const version = 1;
final Repo shared = Repo();
void main() {}
`)
	classes := map[string]parser.ParsedClass{}
	for _, c := range pf.Classes {
		classes[c.Name] = c
	}
	cart := classes["Cart"]
	if !slices.Equal(cart.Bases, []string{"Base", "Loggable", "Disposable"}) || !slices.Equal(cart.Implements, []string{"Comparable"}) {
		t.Errorf("Cart bases = %v, implements = %v", cart.Bases, cart.Implements)
	}
	var fields []string
	for _, f := range cart.Fields {
		fields = append(fields, f.Name+":"+f.Type)
	}
	if !slices.Equal(fields, []string{"repo:Repo", "api:Api"}) {
		t.Errorf("fields = %v", fields)
	}
	for name, want := range map[string]struct {
		kind  graph.NodeKind
		form  string
		bases []string
	}{
		"Loggable": {graph.KindInterface, "dart:mixin", []string{"Object"}},
		"StringX":  {graph.KindClass, "dart:extension", []string{"String"}},
		"Id":       {graph.KindClass, "dart:extension_type", nil},
		"Color":    {graph.KindEnum, "", nil},
		"Alias":    {graph.KindClass, "", []string{"Object", "Loggable"}},
	} {
		c, ok := classes[name]
		if !ok || c.Kind != want.kind || !slices.Equal(c.Bases, want.bases) || (want.form != "" && !slices.Contains(c.Decorators, want.form)) {
			t.Errorf("%s = %+v", name, c)
		}
	}

	fns := map[string]parser.ParsedFunction{}
	for _, f := range pf.Functions {
		key := strings.TrimPrefix(f.QName, "lib::")
		if slices.Contains(f.Decorators, "dart:setter") {
			key += "="
		}
		fns[key] = f
	}
	for _, key := range []string{"Cart::Cart", "Cart::named", "Cart::fromJson", "Cart::load", "Cart::size", "Cart::size=",
		"Cart::operator ==", "StringX::shout", "Shape::area", "Color::label", "main"} {
		if _, ok := fns[key]; !ok {
			t.Errorf("missing function %q", key)
		}
	}
	if got := fns["Cart::load"].ReturnType; got != "Future<Cart>" {
		t.Errorf("load return type = %q", got)
	}
	var params []string
	for _, p := range fns["Cart::Cart"].Params {
		s := p.Name + ":" + p.Type
		if p.Optional {
			s += "?"
		}
		params = append(params, s)
	}
	if !slices.Equal(params, []string{"key:?", "repo:", "count:int?"}) {
		t.Errorf("constructor params = %q", params)
	}
	if !fns["Cart::fromJson"].IsConstructor || fns["Cart::load"].IsConstructor {
		t.Errorf("constructor flags wrong")
	}
	if len(pf.TypeAliases) != 1 || pf.TypeAliases[0].Name != "Handler" {
		t.Errorf("type aliases = %+v", pf.TypeAliases)
	}
	var vars []string
	for _, v := range pf.Variables {
		vars = append(vars, v.Name+":"+v.Type)
	}
	if !slices.Equal(vars, []string{"version:", "shared:Repo"}) {
		t.Errorf("variables = %v", vars)
	}
}

func TestDartCallSites(t *testing.T) {
	pf := parseDart(t, "lib/a.dart", `class Screen extends Base {
  Screen.named(int x) : super.make(x) { init(); }
  Screen.other() : this.named(1);
  @override
  Widget build(BuildContext context) {
    final items = repo.load(1, b: 2);
    super.build(context);
    this.helper();
    Model.fromJson({});
    var m = new Model(); const Text('a');
    list.map((e) => e.name).toList();
    a?.b()..c()..d = 1;
    print("v ${repo.total()}");
    var n = List<int>.filled(3, 0);
    return Scaffold(body: Column(children: [ItemTile(item: item), const SizedBox.shrink()]));
  }
  Widget arrow() => Tile();
}
`)
	for caller, want := range map[string][]string{
		"lib::Screen::named": {"super.make", "init"},
		"lib::Screen::other": {"this.named"},
		"lib::Screen::arrow": {"Tile"},
		"lib::Screen::build": {
			"repo.load", "super.build", "this.helper", "Model.fromJson", "Model", "Text",
			"list.map", "list.map().toList", "a.b", "a.b().c", "print", "repo.total", "List.filled",
			"Scaffold", "Column", "ItemTile", "SizedBox.shrink",
		},
	} {
		if got := dartCalls(pf, caller); !slices.Equal(got, want) {
			t.Errorf("%s calls = %q, want %q", caller, got, want)
		}
	}
}

func TestDartSyntaxErrorsAreReported(t *testing.T) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	p, _ := NewDartParser(mgr)
	pf, err := p.Parse(context.Background(), "lib/bad.dart", []byte("class {{{ void ("))
	if err != nil {
		t.Fatal(err)
	}
	if !pf.HasSyntaxErrors {
		t.Fatal("expected HasSyntaxErrors")
	}
}

func TestDartSemicolonClassBodies(t *testing.T) {
	pf := parseDart(t, "lib/a.dart", `sealed class Event {}
final class Fetched extends Event;
class MockRepo extends Mock
    implements Repo;
class Mixed = Object with Loggable;
void main() {}
`)
	var names []string
	for _, c := range pf.Classes {
		names = append(names, c.Name)
	}
	if !slices.Equal(names, []string{"Event", "Fetched", "MockRepo", "Mixed"}) || len(pf.Functions) != 1 {
		t.Errorf("classes = %v, functions = %d", names, len(pf.Functions))
	}
	if pf.Classes[2].StartLine != 3 || !slices.Equal(pf.Classes[2].Implements, []string{"Repo"}) {
		t.Errorf("MockRepo = %+v", pf.Classes[2])
	}
}

func TestDartCommentBeforeArgument(t *testing.T) {
	pf := parseDart(t, "lib/a.dart", `void main() {
  // leading
  run(
    // first argument
    value: build(), // trailing
    other: 'http://example.com',
  );
}
`)
	if got := dartCalls(pf, "lib::main"); !slices.Equal(got, []string{"run", "build"}) {
		t.Errorf("calls = %q", got)
	}
}
