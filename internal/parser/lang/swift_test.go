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

func parseSwift(t *testing.T, src string) *parser.ParsedFile {
	t.Helper()
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	sp, err := RegisterSwift(parser.NewRegistry(), mgr)
	if err != nil {
		t.Fatalf("RegisterSwift: %v", err)
	}
	pf, err := sp.Parse(context.Background(), "App/Main.swift", []byte(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if pf.HasErrors() {
		t.Fatalf("unexpected syntax errors: %v", pf.ParseErrors)
	}
	return pf
}

// swiftCalls renders calls as "caller Receiver.name(labels)", with a trailing
// "?" for implicit members.
func swiftCalls(pf *parser.ParsedFile) []string {
	var out []string
	for _, c := range pf.Calls {
		name := c.CalleeName
		if c.ReceiverName != "" {
			name = c.ReceiverName + "." + name
		}
		s := strings.TrimPrefix(c.CallerQName, "App::") + " " + name + "("
		for _, label := range c.ArgLabels {
			s += label + ":"
		}
		s += ")"
		if c.IsDynamic {
			s += "?"
		}
		out = append(out, s)
	}
	return out
}

func swiftClasses(pf *parser.ParsedFile) []string {
	var out []string
	for _, c := range pf.Classes {
		out = append(out, fmt.Sprintf("%s %s %v %v %v", c.QName, c.Kind, c.Decorators, c.Bases, c.Implements))
	}
	return out
}

func TestSwiftParserMetadata(t *testing.T) {
	if _, err := NewSwiftParser(nil); !errors.Is(err, ErrNilTreeSitterManager) {
		t.Fatalf("NewSwiftParser(nil) = %v", err)
	}
	var nilParser *SwiftParser
	if _, err := nilParser.Parse(context.Background(), "a.swift", nil); !errors.Is(err, ErrNilTreeSitterManager) {
		t.Fatalf("nil Parse = %v", err)
	}
	if exts := nilParser.Extensions(); !slices.Equal(exts, []string{".swift"}) {
		t.Fatalf("Extensions = %v", exts)
	}
}

func TestSwiftParserImports(t *testing.T) {
	pf := parseSwift(t, `import Foundation
import struct Swift.Array
@testable import MyApp
@_exported import NIOCore
`)
	want := []parser.ParsedImport{
		{Path: "Foundation", IsWildcard: true, Line: 1},
		{Path: "Swift", Names: []string{"Array"}, Line: 2},
		{Path: "MyApp", IsWildcard: true, Line: 3},
		{Path: "NIOCore", IsWildcard: true, Exported: true, Line: 4},
	}
	if !reflect.DeepEqual(pf.Imports, want) {
		t.Errorf("imports = %+v\nwant %+v", pf.Imports, want)
	}
}

func TestSwiftParserTypesAndExtensions(t *testing.T) {
	pf := parseSwift(t, `extension Service: CustomStringConvertible {
    var description: String { describe(self) }
}

public final class Service: Base, Loadable {
    private let repo: Repo
    static var shared = Service()
}

struct Point: Equatable { let x, y: Double }

enum Shape {
    case circle(radius: Double), square
}

protocol Named: AnyObject {
    var name: String { get }
}

actor Bank {}

extension Outer.Inner: Hashable {}

private extension Array where Element: Named {
    func names() -> [String] { [] }
}

typealias Handler = (Int) -> Void
`)
	want := []string{
		fmt.Sprintf("App::Service %s [final] [Base Loadable] [CustomStringConvertible]", graph.KindClass),
		fmt.Sprintf("App::Point %s [] [] [Equatable]", graph.KindStruct),
		fmt.Sprintf("App::Shape %s [] [] []", graph.KindEnum),
		fmt.Sprintf("App::Named %s [] [AnyObject] []", graph.KindInterface),
		fmt.Sprintf("App::Bank %s [actor] [] []", graph.KindClass),
		fmt.Sprintf("App::Outer::Inner %s [extension] [] [Hashable]", graph.KindClass),
		fmt.Sprintf("App::Array %s [extension] [] []", graph.KindClass),
	}
	if got := swiftClasses(pf); !slices.Equal(got, want) {
		t.Fatalf("classes =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	var fields []string
	for _, c := range pf.Classes {
		for _, f := range c.Fields {
			fields = append(fields, fmt.Sprintf("%s %s %t %t", f.QName, f.Type, f.Exported, f.IsStatic))
		}
	}
	wantFields := []string{
		"App::Service::description String true false",
		"App::Service::repo Repo false false",
		"App::Service::shared  true true",
		"App::Point::x Double true false",
		"App::Point::y Double true false",
		"App::Shape::circle Shape true true",
		"App::Shape::square Shape true true",
		"App::Named::name String true false",
	}
	if !slices.Equal(fields, wantFields) {
		t.Errorf("fields = %q\nwant %q", fields, wantFields)
	}
	if fn := pf.Functions[0]; fn.QName != "App::Array::names" || fn.Exported || !slices.Contains(fn.Decorators, "extension") {
		t.Errorf("extension method = %+v", fn)
	}
	if len(pf.TypeAliases) != 1 || pf.TypeAliases[0].UnderlyingType != "(Int) -> Void" {
		t.Errorf("type aliases = %+v", pf.TypeAliases)
	}
}

func TestSwiftParserFunctions(t *testing.T) {
	pf := parseSwift(t, `class Client {
    init(repo: Repo, _ retries: Int = 0) { self.repo = repo }
    deinit { close() }
    func load(id: Int, from source: String) async throws -> User? {
        func local() { helper() }
        return nil
    }
    fileprivate func reset() {}
    subscript(index: Int) -> String { items[index] }
    static func == (a: Client, b: Client) -> Bool { true }
}

func top<T>(_ values: T..., then done: @escaping () -> Void) { done() }
`)
	var funcs []string
	for _, f := range pf.Functions {
		funcs = append(funcs, fmt.Sprintf("%s %q %t %t", f.QName, f.Signature, f.Exported, f.IsConstructor))
	}
	want := []string{
		`App::Client::init "init(repo:_:)" true true`,
		`App::Client::deinit "deinit()" true false`,
		`App::Client::load "func load(id:from:) -> User?" true false`,
		`App::Client::reset "func reset()" false false`,
		`App::Client::subscript "subscript(_:) -> String" true false`,
		`App::Client::== "func ==(a:b:) -> Bool" true false`,
		`App::top "func top(_:then:)" true false`,
	}
	if !slices.Equal(funcs, want) {
		t.Fatalf("functions =\n%s\nwant\n%s", strings.Join(funcs, "\n"), strings.Join(want, "\n"))
	}
	wantParams := []graph.Param{{Name: "repo", Type: "Repo"}, {Name: "retries", Type: "Int", Optional: true}}
	if !reflect.DeepEqual(pf.Functions[0].Params, wantParams) {
		t.Errorf("init params = %+v", pf.Functions[0].Params)
	}
	if !pf.Functions[2].IsAsync {
		t.Error("load is not async")
	}
	if p := pf.Functions[6].Params[0]; !p.Variadic || p.Name != "values" {
		t.Errorf("variadic param = %+v", p)
	}
	wantCalls := []string{"Client::deinit close()", "Client::load helper()", "top done()"}
	if got := swiftCalls(pf); !slices.Equal(got, wantCalls) {
		t.Errorf("calls = %q, want %q", got, wantCalls)
	}
}

func TestSwiftParserLabeledCalls(t *testing.T) {
	pf := parseSwift(t, `func run() async throws {
    let repo: Repo = Repo()
    let user = try await repo.fetch(id: 1, from: "db")
    self.log("x")
    super.init(name: "a")
    user?.profile!.refresh()
    items.map { $0.id() }.forEach(print)
    animate(duration: 1) { fade() } completion: { done() }
    show(.init(title: "t"))
    let first = items[0]
}
`)
	want := []string{
		"run Repo()",
		"run repo.fetch(id:from:)",
		"run self.log(_:)",
		"run super.init(name:)",
		"run user.profile.refresh()",
		"run items.map().forEach(_:)",
		"run items.map(_:)",
		"run $0.id()",
		"run animate(duration:_:completion:)",
		"run fade()",
		"run done()",
		"run show(_:)",
		"run init(title:)?",
	}
	if got := swiftCalls(pf); !slices.Equal(got, want) {
		t.Errorf("calls =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	wantLocals := []parser.ParsedLocalVar{
		{ScopeQName: "App::run", Name: "repo", ExplicitType: "Repo", InitCallee: "Repo", Line: 2},
		{ScopeQName: "App::run", Name: "user", InitReceiver: "repo", InitCallee: "fetch", Line: 3},
	}
	if !reflect.DeepEqual(pf.LocalVars, wantLocals) {
		t.Errorf("locals = %+v", pf.LocalVars)
	}
	if clone := pf.Clone(); &clone.Calls[1].ArgLabels[0] == &pf.Calls[1].ArgLabels[0] {
		t.Error("Clone shares ArgLabels")
	}
}

// Syntax the grammar rejects must not lose the declarations around it.
func TestSwiftParserRewrittenSyntax(t *testing.T) {
	pf := parseSwift(t, `final class Request {
    let handler: @Sendable (Int) -> Void
    private let state: Protected<State?>

    func finish(_ done: @escaping @Sendable () -> Void) -> Result<Void, Error> {
        switch state {
        case .idle: done()
        @unknown default: break
        }
        return .success(())
    }

#if os(Linux)
    #error("unsupported")
#endif
}
`)
	if len(pf.Classes) != 1 || pf.Classes[0].EndLine != 16 {
		t.Fatalf("classes = %+v", pf.Classes)
	}
	// Types are read from the original source.
	if got := pf.Classes[0].Fields[1].Type; got != "Protected<State?>" {
		t.Errorf("field type = %q", got)
	}
	if len(pf.Functions) != 1 || pf.Functions[0].ReturnType != "Result<Void, Error>" {
		t.Fatalf("functions = %+v", pf.Functions)
	}
	if got, want := swiftCalls(pf), []string{"Request::finish done()", "Request::finish success(_:)?"}; !slices.Equal(got, want) {
		t.Errorf("calls = %q, want %q", got, want)
	}
}
