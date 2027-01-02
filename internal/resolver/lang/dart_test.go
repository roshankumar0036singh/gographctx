package lang_test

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

// dartRepo writes files into a temporary repository that can be re-indexed.
type dartRepo struct {
	t    *testing.T
	root string
}

func newDartRepo(t *testing.T, files map[string]string) dartRepo {
	r := dartRepo{t: t, root: t.TempDir()}
	for rel, src := range files {
		r.write(rel, src)
	}
	return r
}

func (r dartRepo) write(rel, src string) {
	r.t.Helper()
	full := filepath.Join(r.root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		r.t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(full, []byte(src), 0o600); err != nil {
		r.t.Fatalf("WriteFile: %v", err)
	}
}

// index returns the call and hierarchy edges between symbols, written as
// "file:Type.name -KIND-> file:Type.name", and the status of unresolved calls.
func (r dartRepo) index(force bool) (edges []string, status map[string]graph.CallStatus) {
	r.t.Helper()
	res, err := pipeline.IndexRepository(context.Background(), r.root, config.DefaultConfig(), pipeline.IndexOptions{Force: force})
	if err != nil {
		r.t.Fatalf("IndexRepository: %v", err)
	}
	if len(res.Errors) != 0 {
		r.t.Fatalf("index errors: %v", res.Errors)
	}
	status = map[string]graph.CallStatus{}
	res.Graph.View(func(v *graph.ReadView) {
		label := func(n graph.Node) string {
			parts := strings.Split(n.QName, "::")
			if len(parts) > 1 {
				parts = parts[1:]
			}
			return n.File + ":" + strings.Join(parts, ".")
		}
		for _, source := range v.AllNodes() {
			for _, target := range v.AllNodes() {
				for _, kind := range []graph.EdgeKind{graph.EdgeCalls, graph.EdgeLikelyCalls, graph.EdgeInherits, graph.EdgeImplements} {
					if v.HasEdge(source.UID, target.UID, kind) {
						edges = append(edges, label(source)+" -"+kind.String()+"-> "+label(target))
					}
				}
			}
		}
		for _, cs := range v.GetCallSites() {
			status[cs.CalleeExpr] = cs.Status
		}
	})
	slices.Sort(edges)
	return edges, status
}

func assertDartEdges(t *testing.T, got []string, want ...string) {
	t.Helper()
	slices.Sort(want)
	for _, edge := range want {
		if !slices.Contains(got, edge) {
			t.Errorf("missing edge %s", edge)
		}
	}
	for _, edge := range got {
		if !slices.Contains(want, edge) {
			t.Errorf("unexpected edge %s", edge)
		}
	}
}

func TestDartFlutterWidgetTree(t *testing.T) {
	const screen = `import 'package:flutter/material.dart';
import 'package:shop/widgets.dart';
import '../model/item.dart' as models;

class CartScreen extends StatefulWidget {
  const CartScreen({super.key});
  @override
  State<CartScreen> createState() => _CartState();
}

class _CartState extends State<CartScreen> {
  final models.Repo repo = models.Repo();

  @override
  void initState() {
    super.initState();
    _reload();
  }

  void _reload() => setState(() {});

  @override
  Widget build(BuildContext context) {
    final items = repo.load();
    final first = models.Item.fromJson({});
    return Column(children: [ItemTile(item: first), const Footer.compact()]);
  }
}
`
	repo := newDartRepo(t, map[string]string{
		"app/pubspec.yaml":            "name: shop\ndependencies:\n  flutter:\n    sdk: flutter\n",
		"app/lib/screens/cart.dart":   screen,
		"app/lib/widgets.dart":        "export 'src/tile.dart';\nexport 'src/footer.dart' show Footer;\n",
		"app/lib/src/tile.dart":       "import 'package:flutter/material.dart';\nclass ItemTile extends StatelessWidget {\n  const ItemTile({required this.item});\n  final Object item;\n  Widget build(BuildContext context) => Text('x');\n}\n",
		"app/lib/src/footer.dart":     "class Footer {\n  const Footer.compact();\n}\n",
		"app/lib/model/item.dart":     "class Item {\n  Item();\n  factory Item.fromJson(Map<String, dynamic> json) => Item();\n}\nclass Repo {\n  List<Item> load() => [];\n}\n",
		"app/.dart_tool/ignored.dart": "void ignored() {}\n",
	})
	const cart = "app/lib/screens/cart.dart:"
	const item = "app/lib/model/item.dart:"
	want := []string{
		cart + "CartScreen.createState -CALLS-> " + cart + "_CartState",
		cart + "_CartState.initState -CALLS-> " + cart + "_CartState._reload",
		cart + "_CartState.build -CALLS-> " + item + "Repo.load",
		cart + "_CartState.build -CALLS-> " + item + "Item.fromJson",
		cart + "_CartState.build -CALLS-> app/lib/src/tile.dart:ItemTile.ItemTile",
		cart + "_CartState.build -CALLS-> app/lib/src/footer.dart:Footer.compact",
		cart + "_CartState -CALLS-> " + item + "Repo",
		item + "Item.fromJson -CALLS-> " + item + "Item.Item",
	}
	edges, status := repo.index(true)
	assertDartEdges(t, edges, want...)
	for _, external := range []string{"super.initState", "setState", "Column", "Text"} {
		if status[external] != graph.CallStatusExternal {
			t.Errorf("status[%q] = %v, want external", external, status[external])
		}
	}

	// An incremental run parses only the edited caller; the barrel, the pubspec,
	// and the target classes come from disk and the stored graph.
	repo.write("app/lib/screens/cart.dart", screen+"// edited\n")
	edges, _ = repo.index(false)
	assertDartEdges(t, edges, want...)
}

func TestDartMixinLinearizationAndSuper(t *testing.T) {
	const subclass = `import 'base.dart';
import 'mixins.dart';
class Repo extends Base with First, Second implements Sink {
  Repo() : super.named(1);
  Repo.other() : this();
  void close() {}
  void run() {
    save();
    log();
    this.only();
    super.log();
  }
}
`
	repo := newDartRepo(t, map[string]string{
		"lib/base.dart": `class Base {
  Base.named(int x);
  void save() {}
  void log() {}
  void only() {}
}
abstract class Sink {
  void close();
}
`,
		"lib/mixins.dart": `import 'base.dart';
mixin First on Base {
  void save() { super.save(); }
  void log() {}
}
mixin Second on Base {
  void log() { super.log(); }
}
`,
		"lib/repo.dart": subclass,
	})
	const base, mixins, source = "lib/base.dart:", "lib/mixins.dart:", "lib/repo.dart:"
	want := []string{
		source + "Repo -INHERITS-> " + base + "Base",
		source + "Repo -INHERITS-> " + mixins + "First",
		source + "Repo -INHERITS-> " + mixins + "Second",
		source + "Repo -IMPLEMENTS-> " + base + "Sink",
		source + "Repo.Repo -CALLS-> " + base + "Base.named",
		source + "Repo.other -CALLS-> " + source + "Repo.Repo",
		source + "Repo.run -CALLS-> " + mixins + "First.save",
		source + "Repo.run -CALLS-> " + mixins + "Second.log",
		source + "Repo.run -CALLS-> " + base + "Base.only",
		mixins + "First.save -CALLS-> " + base + "Base.save",
		mixins + "Second.log -CALLS-> " + base + "Base.log",
	}
	edges, _ := repo.index(true)
	assertDartEdges(t, edges, want...)
	repo.write("lib/repo.dart", subclass+"// edited\n")
	edges, _ = repo.index(false)
	assertDartEdges(t, edges, want...)
}

func TestDartLibrariesExtensionsAndInference(t *testing.T) {
	const entry = `import 'util.dart';
import 'other.dart' hide log;
import 'dart:math';

final api = Api.create();

Future<void> main(String name, void Function() done) async {
  final user = await api.fetch();
  user.greet();
  for (final each in api.all()) { each.greet(); }
  for (User u in api.all()) { u.greet(); }
  name.shout();
  'x'.toString();
  log();
  fromPart();
  _hidden();
  done();
  max(1, 2);
  unknown.greet();
}
`
	repo := newDartRepo(t, map[string]string{
		"lib/util.dart": `library util;
part 'util_part.dart';
class Api {
  static Api create() => Api();
  Future<User> fetch() async => User();
  List<User> all() => [];
}
class User { void greet() {} }
extension Shout on String { String shout() => toUpperCase(); }
void _hidden() {}
void log() {}
`,
		"lib/util_part.dart": `part of 'util.dart';
void fromPart() { _hidden(); }
`,
		"lib/other.dart": "void log() {}\nclass Other { void greet() {} }\n",
		"lib/main.dart":  entry,
	})
	const util, part, main = "lib/util.dart:", "lib/util_part.dart:", "lib/main.dart:"
	edges, status := repo.index(true)
	want := []string{
		util + "Api.create -CALLS-> " + util + "Api",
		util + "Api.fetch -CALLS-> " + util + "User",
		part + "fromPart -CALLS-> " + util + "_hidden",
		main + "main -CALLS-> " + util + "Api.fetch",
		main + "main -CALLS-> " + util + "Api.all",
		main + "main -CALLS-> " + util + "User.greet",
		main + "main -CALLS-> " + util + "Shout.shout",
		main + "main -CALLS-> " + util + "log",
		main + "main -CALLS-> " + part + "fromPart",
		// The top-level initializer is attributed to the file.
		"lib/main.dart:mod:lib/main.dart -CALLS-> " + util + "Api.create",
	}
	assertDartEdges(t, edges, want...)
	if status["max"] != graph.CallStatusExternal {
		t.Errorf("status[max] = %v, want external", status["max"])
	}
	// A private name of another library and a function value stay unresolved.
	for _, expr := range []string{"_hidden", "done", "unknown.greet"} {
		if got := status[expr]; got != graph.CallStatusUnresolved {
			t.Errorf("status[%q] = %v, want unresolved", expr, got)
		}
	}
	repo.write("lib/main.dart", entry+"// edited\n")
	edges, _ = repo.index(false)
	assertDartEdges(t, edges, want...)
}

func TestDartConflictingImportsAreAmbiguous(t *testing.T) {
	repo := newDartRepo(t, map[string]string{
		"lib/a.dart":    "void run() {}\n",
		"lib/b.dart":    "void run() {}\n",
		"lib/main.dart": "import 'a.dart';\nimport 'b.dart';\nvoid main() { run(); }\n",
	})
	edges, status := repo.index(true)
	assertDartEdges(t, edges)
	if status["run"] != graph.CallStatusAmbiguous {
		t.Errorf("status[run] = %v, want ambiguous", status["run"])
	}
}

func TestDartDuplicatePackageNames(t *testing.T) {
	files := map[string]string{}
	for _, dir := range []string{"one", "two"} {
		files[dir+"/pubspec.yaml"] = "name: app\n"
		files[dir+"/lib/a.dart"] = "void run() {}\n"
		files[dir+"/test/a_test.dart"] = "import 'package:app/a.dart';\nvoid main() { run(); }\n"
	}
	edges, _ := newDartRepo(t, files).index(true)
	assertDartEdges(t, edges,
		"one/test/a_test.dart:main -CALLS-> one/lib/a.dart:run",
		"two/test/a_test.dart:main -CALLS-> two/lib/a.dart:run",
	)
}
