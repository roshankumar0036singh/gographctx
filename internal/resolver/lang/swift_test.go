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

// resolveSwift parses and resolves a set of files. Calls are keyed by
// "Caller>callee@line" and links are "Source INHERITS Target", with QNames
// free of their directory scope.
func resolveSwift(t *testing.T, sources map[string]string) (calls map[string]string, links []string) {
	t.Helper()
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	p, err := parserlang.NewSwiftParser(mgr)
	if err != nil {
		t.Fatalf("NewSwiftParser: %v", err)
	}

	g := graph.New()
	var files []*parser.ParsedFile
	paths := make([]string, 0, len(sources))
	for path := range sources {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	for _, path := range paths {
		pf, err := p.Parse(context.Background(), path, []byte(sources[path]))
		if err != nil || pf.HasSyntaxErrors {
			t.Fatalf("Parse(%s): err=%v syntax=%v", path, err, pf.ParseErrors)
		}
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatalf("AddParsedFileToGraph(%s): %v", path, err)
		}
		files = append(files, pf)
	}

	reg := resolver.NewRegistry()
	reg.MustRegister(resolverlang.NewSwiftResolver())
	short := func(qname string) string {
		if _, rest, ok := strings.Cut(qname, "::"); ok {
			return rest
		}
		return qname
	}
	calls = map[string]string{}
	g.View(func(v *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: v}
		rc.IndexFiles(files)
		for _, pf := range files {
			fr, err := reg.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatalf("ResolveFile(%s): %v", pf.Path, err)
			}
			for _, c := range fr.Resolved {
				if err := c.Validate(); err != nil {
					t.Errorf("invalid resolved call: %v", err)
				}
				target, ok := v.GetNode(c.TargetUID)
				if !ok {
					t.Errorf("target %s is not in the graph", c.TargetQName)
				}
				key := short(c.CallerQName) + ">" + target.Name + "@" + strconv.Itoa(int(c.Line))
				calls[key] = c.Tier.String() + " " + short(c.TargetQName) + "/" + strconv.Itoa(len(target.Params)) + ":L" + strconv.Itoa(int(target.StartLine))
			}
			for _, u := range fr.Unresolved {
				if err := u.Validate(); err != nil {
					t.Errorf("invalid unresolved call: %v", err)
				}
				callee := u.CalleeExpr[strings.LastIndex(u.CalleeExpr, ".")+1:]
				calls[short(u.CallerQName)+">"+callee+"@"+strconv.Itoa(int(u.Line))] = u.Status.String()
			}
			for _, l := range fr.Links {
				if err := l.Validate(); err != nil {
					t.Errorf("invalid link: %v", err)
				}
				links = append(links, short(l.SourceQName)+" "+l.Kind.String()+" "+short(l.TargetQName))
			}
		}
	})
	slices.Sort(links)
	return calls, links
}

func checkSwiftCalls(t *testing.T, calls map[string]string, want map[string]string) {
	t.Helper()
	for key, w := range want {
		if got := calls[key]; got != w {
			t.Errorf("%s = %q, want %q", key, got, w)
		}
	}
}

func TestSwiftResolverProtocolsAndInheritance(t *testing.T) {
	calls, links := resolveSwift(t, map[string]string{"Sources/Shapes/Shapes.swift": `protocol Shape {
    func area() -> Double
    func describe() -> String
}

extension Shape {
    func describe() -> String {
        let value = area()
        return "area \(value)"
    }
}

protocol Named: Shape {
    var name: String { get }
}

class Base {
    let title: String
    init(title: String) {
        self.title = title
    }
    func greet() -> String {
        return title
    }
}

final class Circle: Base, Named {
    let radius: Double
    var name: String { "circle" }
    init(radius: Double) {
        self.radius = radius
        super.init(title: "circle")
    }
    func area() -> Double {
        return radius * radius * 3.14
    }
    func show() -> String {
        let text = describe()
        let size = String(radius)
        return self.greet() + text + size
    }
}

struct Square: Shape {
    let side: Double
    func area() -> Double { side * side }
    func describe() -> String { "square" }
    static func unit() -> Square {
        return Square(side: 1)
    }
}

func total(_ shapes: [Shape]) -> Double {
    let square = Square.unit()
    let circle = Circle(radius: 2)
    print(square.describe())
    print(circle.describe())
    let sum = circle.area()
    return sum + square.area()
}

func report(shape: any Shape) -> String {
    return shape.describe()
}
`})

	checkSwiftCalls(t, calls, map[string]string{
		// A bare call in a protocol extension dispatches to the requirement.
		"Shape::describe>area@8": "self receiver Shape::area/0:L2",
		"Circle::init>init@32":   "local definition Base::init/1:L19",
		// The protocol-extension default applies to a conforming class...
		"Circle::show>describe@38": "self receiver Shape::describe/0:L7",
		"Circle::show>String@39":   "external",
		"Circle::show>greet@40":    "self receiver Base::greet/0:L22",
		// ...a struct without an init gets its memberwise initializer...
		"Square::unit>Square@49": "local definition Square/0:L44",
		"total>unit@54":          "local definition Square::unit/0:L48",
		"total>init@55":          "local definition Circle::init/1:L30",
		// ...and a type's own method overrides the default.
		"total>describe@56": "receiver type Square::describe/0:L47",
		"total>describe@57": "receiver type Shape::describe/0:L7",
		"total>area@58":     "receiver type Circle::area/0:L34",
		"total>print@56":    "external",
		// Through a protocol-typed value, the requirement is the target.
		"report>describe@63": "receiver type Shape::describe/0:L3",
	})
	want := []string{"Circle INHERITS Base", "Circle INHERITS Named", "Named INHERITS Shape", "Square INHERITS Shape"}
	if !slices.Equal(links, want) {
		t.Errorf("links = %q, want %q", links, want)
	}
}

func TestSwiftResolverExtensionsAndLabels(t *testing.T) {
	calls, links := resolveSwift(t, map[string]string{
		"Sources/App/Models/User.swift": `import Foundation

struct User {
    let name: String
    func greet() -> String {
        return "hi " + name
    }
}

protocol Greeter {
    func greet() -> String
}
`,
		"Sources/App/Extensions/User+Format.swift": `import Foundation

extension User: Greeter, Codable {
    func formatted(with lead: String) -> String {
        let text = greet()
        return lead + text
    }
}
`,
		"Sources/App/Services/Repo.swift": `import Foundation

final class Repo {
    static let shared = Repo()
    init() {}
    func find(id: Int) -> User? { nil }
    func find(name: String) -> User? { nil }
    func load(_ key: String, retries: Int = 3, completion: @escaping (User) -> Void) {}
    func log(_ parts: String...) {}
    func put(_ value: Int) {}
    func put(_ value: String) {}
}

enum Logger {
    static func log(_ message: String, level: Int = 0) {}
}

func makeRepo() -> Repo {
    return Repo()
}
`,
		"Sources/App/Services/Service.swift": `import Foundation
import Vapor

final class Service {
    let repo: Repo
    init(repo: Repo) {
        self.repo = repo
    }
    func run(user: User) -> String {
        Logger.log("run")
        repo.find(id: 1)
        self.repo.find(name: "a")
        repo.load("k") { user in
            print(user.greet())
        }
        repo.log("a", "b", "c")
        let other = User(name: "n")
        let data = try? JSONEncoder().encode(other)
        URLSession.shared.dataTask(with: URL(string: "x")!)
        repo.put(1)
        repo.find(key: 2)
        makeRepo().find(id: 3)
        let label = other.greet()
        return user.formatted(with: ">") + label
    }
    static func make() -> Service {
        return Service(repo: Repo())
    }
    static func shared() -> Service {
        return make()
    }
}
`,
	})

	checkSwiftCalls(t, calls, map[string]string{
		// An extension in another directory is merged into its type.
		"User::formatted>greet@5":   "self receiver User::greet/0:L5",
		"Service::run>formatted@24": "receiver type User::formatted/1:L4",
		"Service::run>greet@23":     "receiver type User::greet/0:L5",
		"Repo::shared>init@4":       "local definition Repo::init/0:L5",
		// Static calls, defaulted and variadic parameters, trailing closures.
		"Service::run>log@10":   "same package Logger::log/2:L15",
		"Service::run>log@16":   "receiver type Repo::log/1:L9",
		"Service::run>load@13":  "receiver type Repo::load/3:L8",
		"Service::run>greet@14": "receiver type User::greet/0:L5",
		// Argument labels pick the overload, through a property or self.
		"Service::run>find@11": "receiver type Repo::find/1:L6",
		"Service::run>find@12": "receiver type Repo::find/1:L7",
		"Service::run>find@21": "unresolved",
		"Service::run>put@20":  "ambiguous",
		// The result of a call is typed by the declared return type.
		"Service::run>makeRepo@22": "same package makeRepo/0:L18",
		"Service::run>find@22":     "receiver type Repo::find/1:L6",
		"Service::run>User@17":     "module resolution User/0:L3",
		"Service::shared>make@30":  "self receiver Service::make/0:L26",
		// Foundation stays external.
		"Service::run>print@14":       "external",
		"Service::run>JSONEncoder@18": "external",
		"Service::run>encode@18":      "external",
		"Service::run>URL@19":         "external",
		"Service::run>dataTask@19":    "external",
	})
	// The conformance on the extension links the type; Codable is external.
	if want := []string{"User INHERITS Greeter"}; !slices.Equal(links, want) {
		t.Errorf("links = %q, want %q", links, want)
	}
}

func TestSwiftResolverNestedTypesAndExternalExtensions(t *testing.T) {
	calls, links := resolveSwift(t, map[string]string{"Sources/Kit/Kit.swift": `struct Outer {
    struct Inner {
        static func make() -> Inner {
            return Inner()
        }
        func ping() {}
    }
    func build() {
        Inner.make()
    }
}

extension String {
    func shouted() -> String {
        return uppercased()
    }
}

func useKit() {
    Outer.Inner.make().ping()
    let word: String = "a"
    word.shouted()
    word.lowercased()
}
`})

	checkSwiftCalls(t, calls, map[string]string{
		"Outer::Inner::make>Inner@4":    "local definition Outer::Inner/0:L2",
		"Outer::build>make@9":           "local definition Outer::Inner::make/0:L3",
		"useKit>make@20":                "local definition Outer::Inner::make/0:L3",
		"useKit>ping@20":                "receiver type Outer::Inner::ping/0:L6",
		"String::shouted>uppercased@15": "external",
		"useKit>shouted@22":             "receiver type String::shouted/0:L14",
		"useKit>lowercased@23":          "external",
	})
	if len(links) != 0 {
		t.Errorf("links = %q, want none", links)
	}
}

func TestSwiftResolverImports(t *testing.T) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	p, err := parserlang.NewSwiftParser(mgr)
	if err != nil {
		t.Fatalf("NewSwiftParser: %v", err)
	}
	g := graph.New()
	sources := map[string]string{
		"Sources/Core/Model.swift": "public struct Model {}\n",
		"Sources/App/main.swift":   "import Foundation\nimport Core\n",
	}
	var app *parser.ParsedFile
	for path, src := range sources {
		pf, err := p.Parse(context.Background(), path, []byte(src))
		if err != nil {
			t.Fatalf("Parse(%s): %v", path, err)
		}
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatalf("AddParsedFileToGraph(%s): %v", path, err)
		}
		if strings.HasSuffix(path, "main.swift") {
			app = pf
		}
	}
	g.View(func(v *graph.ReadView) {
		imports, err := resolverlang.NewSwiftResolver().ResolveImports(context.Background(), app, &resolver.ResolutionContext{View: v})
		if err != nil || len(imports) != 2 {
			t.Fatalf("ResolveImports = %v, %v", imports, err)
		}
		if !imports[0].IsExternal || imports[0].ImportPath != "Foundation" {
			t.Errorf("Foundation import = %+v, want external", imports[0])
		}
		if imports[1].IsExternal || imports[1].TargetPackage != "Sources/Core" {
			t.Errorf("Core import = %+v, want Sources/Core", imports[1])
		}
	})
}
