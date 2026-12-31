package lang_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	parserlang "github.com/roshankumar0036singh/gographctx/internal/parser/lang"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
	"github.com/roshankumar0036singh/gographctx/internal/resolver"
	resolverlang "github.com/roshankumar0036singh/gographctx/internal/resolver/lang"
)

func TestGoQualifiedFactoryReturnTypes(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.test/shop\n\ngo 1.22\n"), 0600); err != nil {
		t.Fatal(err)
	}
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	reg := parser.NewRegistry()
	if _, err := parserlang.RegisterGo(reg, mgr); err != nil {
		t.Fatal(err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatal(err)
	}
	batch, err := coord.ParseFiles(context.Background(), []parser.FileInput{
		{Path: "inner/item.go", Source: []byte("package inner\ntype Item struct{}\nfunc (Item) Work() {}\n")},
		{Path: "wrong/item.go", Source: []byte("package wrong\ntype Item struct{}\nfunc (Item) Work() {}\n")},
		{Path: "factory/factory.go", Source: []byte(`package factory
 import actual "example.test/shop/inner"
 type Product struct{}
 func (Product) Work() {}
 func Open() *Product { return &Product{} }
 func Make() *actual.Item { return &actual.Item{} }
 func Pair() (error, *actual.Item) { return nil, &actual.Item{} }
 `)},
		{Path: "cmd/app/main.go", Source: []byte(`package main
 import (
   "example.test/shop/factory"
   actual "example.test/shop/wrong"
 )
 type Local struct{}
 func (Local) Work() {}
 func Open() *Local { return &Local{} }
 func Run() {
   a := factory.Open()
   a.Work()
   b := factory.Make()
   b.Work()
   _, c := factory.Pair()
   c.Work()
   d := actual.Item{}
   d.Work()
   e := Open()
   e.Work()
 }
 type LocalFactory struct{}
 func (LocalFactory) Open() *Local { return &Local{} }
 func Shadow(factory LocalFactory) {
   x := factory.Open()
   x.Work()
 }
 `)},
	})
	if err != nil || batch.HasErrors() {
		t.Fatalf("parse: %v %v", err, batch.Errors)
	}
	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatal(err)
		}
	}
	rr := resolver.NewRegistry()
	rr.MustRegister(resolverlang.NewGoResolver())
	g.View(func(v *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: v, NameIndex: batch.NameIndex, RepoRoot: repo}
		rc.IndexFiles(batch.Files)
		for _, pf := range batch.Files {
			if pf.Path != "cmd/app/main.go" {
				continue
			}
			fr, err := rr.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatal(err)
			}
			want := map[uint32]string{11: "factory::Product::Work", 13: "inner::Item::Work", 15: "inner::Item::Work", 17: "wrong::Item::Work", 19: "cmd/app::Local::Work", 25: "cmd/app::Local::Work"}
			for _, call := range fr.Resolved {
				if target, ok := want[call.Line]; ok {
					if call.TargetQName != target || call.EdgeKind != graph.EdgeCalls {
						t.Errorf("line %d want %s, got %+v", call.Line, target, call)
					}
					delete(want, call.Line)
				}
			}
			if len(want) > 0 {
				t.Errorf("missing %+v; resolved=%+v unresolved=%+v", want, fr.Resolved, fr.Unresolved)
			}
		}
	})
}

func TestGoEmbeddedSelectorAndPackageVarChain(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.test/gin\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	reg := parser.NewRegistry()
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	if _, err := parserlang.RegisterGo(reg, mgr); err != nil {
		t.Fatal(err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatal(err)
	}
	batch, err := coord.ParseFiles(context.Background(), []parser.FileInput{
		{Path: "codec/codec.go", Source: []byte("package codec\ntype API interface { Marshal(v any) }\nvar Default API\n")},
		{Path: "web/engine.go", Source: []byte("package web\ntype RouterGroup struct{}\nfunc (RouterGroup) Use() {}\ntype Other struct{}\nfunc (Other) Keep() {}\ntype Engine struct { RouterGroup }\n")},
		{Path: "cmd/app/main.go", Source: []byte(`package main
import (
  "example.test/gin/codec"
  "example.test/gin/web"
)
type Shadow struct{}
func (Shadow) Marshal(v any) {}
type FakeCodec struct{ Default Shadow }
func Run(e *web.Engine) {
  e.RouterGroup.Use()
  codec.Default.Marshal(nil)
  u := web.Other{}
  u.Use()
}
func RunShadowed() {
  codec := FakeCodec{}
  codec.Default.Marshal(nil)
}
`)},
	})
	if err != nil || batch.HasErrors() {
		t.Fatalf("parse: %v %v", err, batch.Errors)
	}
	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatal(err)
		}
	}
	rr := resolver.NewRegistry()
	rr.MustRegister(resolverlang.NewGoResolver())
	g.View(func(v *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: v, NameIndex: batch.NameIndex, RepoRoot: repo}
		rc.IndexFiles(batch.Files)
		for _, pf := range batch.Files {
			if pf.Path != "cmd/app/main.go" {
				continue
			}
			fr, err := rr.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatal(err)
			}
			want := map[uint32]string{10: "web::RouterGroup::Use", 11: "codec::API::Marshal", 17: "cmd/app::Shadow::Marshal"}
			for _, call := range fr.Resolved {
				if call.Line == 13 {
					t.Errorf("negative: u.Use() on unrelated web.Other unexpectedly resolved to %+v", call)
				}
				if target, ok := want[call.Line]; ok {
					if call.TargetQName != target || call.EdgeKind != graph.EdgeCalls {
						t.Errorf("line %d want %s, got %+v", call.Line, target, call)
					}
					delete(want, call.Line)
				}
			}
			if len(want) > 0 {
				t.Errorf("missing %+v; resolved=%+v unresolved=%+v", want, fr.Resolved, fr.Unresolved)
			}
		}
	})
}

func TestGoOnceValueAndBuildTagDisambiguation(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.test/gin\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	reg := parser.NewRegistry()
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	if _, err := parserlang.RegisterGo(reg, mgr); err != nil {
		t.Fatal(err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatal(err)
	}
	batch, err := coord.ParseFiles(context.Background(), []parser.FileInput{
		{Path: "binding/binding.go", Source: []byte("package binding\nfunc validate(obj any) error { return nil }\nfunc Bind(obj any) error { return validate(obj) }\n")},
		{Path: "binding/binding_nomsgpack.go", Source: []byte("//go:build nomsgpack\n\npackage binding\nfunc validate(obj any) error { return nil }\n")},
		{Path: "ginS/gins.go", Source: []byte(`package ginS
import "sync"
type Engine struct{}
func (Engine) Run(addr ...string) {}
type Other struct{}
var engineOnce = sync.OnceValue(func() *Engine { return &Engine{} })
var otherOnce = sync.OnceValue(func() *Other { return &Other{} })
func Start() {
  engineOnce().Run(":8080")
  otherOnce().Run(":8080")
}
`)},
	})
	if err != nil || batch.HasErrors() {
		t.Fatalf("parse: %v %v", err, batch.Errors)
	}
	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatal(err)
		}
	}
	rr := resolver.NewRegistry()
	rr.MustRegister(resolverlang.NewGoResolver())
	g.View(func(v *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: v, NameIndex: batch.NameIndex, RepoRoot: repo}
		rc.IndexFiles(batch.Files)
		valNodes := v.GetByQName("binding::validate")
		if len(valNodes) != 2 {
			t.Fatalf("expected 2 distinct binding::validate nodes (default + nomsgpack), got %d: %+v", len(valNodes), valNodes)
		}
		for _, pf := range batch.Files {
			fr, err := rr.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatal(err)
			}
			switch pf.Path {
			case "binding/binding.go":
				found := false
				for _, call := range fr.Resolved {
					if call.Line == 3 && call.TargetQName == "binding::validate" {
						targetNode, ok := v.GetNode(call.TargetUID)
						if !ok || targetNode.File != "binding/binding.go" {
							t.Fatalf("expected Bind -> binding/binding.go::validate, got file=%q (%+v)", targetNode.File, call)
						}
						found = true
					}
				}
				if !found {
					t.Fatalf("missing Bind -> validate edge; resolved=%+v", fr.Resolved)
				}
			case "ginS/gins.go":
				foundRun := false
				for _, call := range fr.Resolved {
					if call.Line == 10 {
						t.Fatalf("negative: otherOnce().Run() unexpectedly resolved to %+v", call)
					}
					if call.Line == 9 && call.TargetQName == "ginS::Engine::Run" {
						foundRun = true
					}
				}
				if !foundRun {
					t.Fatalf("missing engineOnce().Run() -> ginS::Engine::Run; resolved=%+v unresolved=%+v", fr.Resolved, fr.Unresolved)
				}
			}
		}
	})
}

func TestGoInterfaceImplementerLikelyCalls(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.test/iface\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	reg := parser.NewRegistry()
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	if _, err := parserlang.RegisterGo(reg, mgr); err != nil {
		t.Fatal(err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatal(err)
	}
	batch, err := coord.ParseFiles(context.Background(), []parser.FileInput{
		{Path: "app/runner.go", Source: []byte(`package app
type Runner interface {
  Run()
}
type Worker struct{}
func (Worker) Run() {}
type Unrelated struct{}
func (Unrelated) Ping() {}
func Start(r Runner) {
  r.Run()
}
`)},
	})
	if err != nil || batch.HasErrors() {
		t.Fatalf("parse: %v %v", err, batch.Errors)
	}
	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatal(err)
		}
	}
	rr := resolver.NewRegistry()
	rr.MustRegister(resolverlang.NewGoResolver())
	var implEdge graph.Edge
	g.View(func(v *graph.ReadView) {
		workers := v.GetByQName("app::Worker")
		runners := v.GetByQName("app::Runner")
		if len(workers) == 1 && len(runners) == 1 {
			implEdge = graph.Edge{Source: workers[0].UID, Target: runners[0].UID, Kind: graph.EdgeImplements, Tier: resolver.TierStructural}
		}
	})
	if implEdge.Source.IsZero() || implEdge.Target.IsZero() {
		t.Fatalf("missing Worker or Runner nodes")
	}
	if err := g.AddEdge(implEdge); err != nil {
		t.Fatal(err)
	}
	g.View(func(v *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: v, NameIndex: batch.NameIndex, RepoRoot: repo}
		rc.IndexFiles(batch.Files)
		fr, err := rr.ResolveFile(context.Background(), batch.Files[0], rc)
		if err != nil {
			t.Fatal(err)
		}
		var gotIface, gotWorker bool
		for _, c := range fr.Resolved {
			if c.TargetQName == "app::Unrelated::Ping" {
				t.Fatalf("negative: unexpected edge to Unrelated: %+v", c)
			}
			if c.TargetQName == "app::Runner::Run" && c.EdgeKind == graph.EdgeCalls {
				gotIface = true
			}
			if c.TargetQName == "app::Worker::Run" && c.EdgeKind == graph.EdgeLikelyCalls && c.Tier == resolver.TierTypeNarrowed {
				gotWorker = true
			}
		}
		if !gotIface || !gotWorker {
			t.Fatalf("expected CALLS to Runner::Run (%v) and LIKELY_CALLS to Worker::Run (%v); resolved=%+v", gotIface, gotWorker, fr.Resolved)
		}
	})
}

func TestGoInterfaceImplementerDispatchWithoutPrebuiltImplementsEdge(t *testing.T) {
	repo := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/app\n\ngo 1.22\n",
		"app/iface.go": `package app

type Runner interface {
	Run()
}

type Worker struct{}

func (w *Worker) Run() {}

func Dispatch(r Runner) {
	r.Run()
}
`,
	}
	for rel, content := range files {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	reg := parser.NewRegistry()
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	if _, err := parserlang.RegisterGo(reg, mgr); err != nil {
		t.Fatal(err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatal(err)
	}
	batch, err := coord.ParseFiles(context.Background(), []parser.FileInput{
		{Path: "app/iface.go", Source: []byte(files["app/iface.go"])},
	})
	if err != nil || batch.HasErrors() {
		t.Fatalf("parse errors: %v %+v", err, batch.Errors)
	}
	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatal(err)
		}
	}
	rr := resolver.NewRegistry()
	rr.MustRegister(resolverlang.NewGoResolver())
	g.View(func(v *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: v, NameIndex: batch.NameIndex, RepoRoot: repo}
		rc.IndexFiles(batch.Files)
		fr, err := rr.ResolveFile(context.Background(), batch.Files[0], rc)
		if err != nil {
			t.Fatal(err)
		}
		var gotIface, gotWorker bool
		for _, c := range fr.Resolved {
			if c.TargetQName == "app::Runner::Run" && c.EdgeKind == graph.EdgeCalls {
				gotIface = true
			}
			if c.TargetQName == "app::Worker::Run" && c.EdgeKind == graph.EdgeLikelyCalls {
				gotWorker = true
			}
		}
		if !gotIface || !gotWorker {
			t.Fatalf("expected CALLS to Runner::Run (%v) and LIKELY_CALLS to Worker::Run (%v) without prebuilt EdgeImplements; resolved=%+v", gotIface, gotWorker, fr.Resolved)
		}
	})
}

func TestGoFuncLiteralParamAndBuildTagDisambiguation(t *testing.T) {
	repo := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/app\n\ngo 1.22\n",
		"gin/logger.go": `package gin

type ResponseWriter interface {
	Status() int
}

type Context struct {
	Writer ResponseWriter
}

func MakeHandler() func(*Context) {
	return func(c *Context) {
		_ = c.Writer.Status()
	}
}

func Unrelated(x any) {
	_ = x.Status()
}
`,
		"binding/binding.go": `package binding

func validate(obj any) error { return nil }
`,
		"binding/binding_nomsgpack.go": `//go:build nomsgpack

package binding

func validate(obj any) error { return nil }
`,
		"binding/json.go": `package binding

func BindJSON(obj any) error {
	return validate(obj)
}
`,
	}
	var inputs []parser.FileInput
	for rel, content := range files {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if rel != "go.mod" {
			inputs = append(inputs, parser.FileInput{Path: rel, Source: []byte(content)})
		}
	}
	reg := parser.NewRegistry()
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	if _, err := parserlang.RegisterGo(reg, mgr); err != nil {
		t.Fatal(err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatal(err)
	}
	batch, err := coord.ParseFiles(context.Background(), inputs)
	if err != nil || batch.HasErrors() {
		t.Fatalf("parse errors: %v %+v", err, batch.Errors)
	}
	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatal(err)
		}
	}
	rr := resolver.NewRegistry()
	rr.MustRegister(resolverlang.NewGoResolver())
	g.View(func(v *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: v, NameIndex: batch.NameIndex, RepoRoot: repo}
		rc.IndexFiles(batch.Files)

		for _, pf := range batch.Files {
			fr, err := rr.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatal(err)
			}
			switch pf.Path {
			case "gin/logger.go":
				var gotStatus bool
				for _, c := range fr.Resolved {
					if c.CallerQName == "gin::MakeHandler" && c.TargetQName == "gin::ResponseWriter::Status" {
						gotStatus = true
					}
					if c.CallerQName == "gin::Unrelated" {
						t.Fatalf("negative: Unrelated should not resolve Status: %+v", c)
					}
				}
				if !gotStatus {
					t.Fatalf("expected MakeHandler func_literal param c.Writer.Status() to resolve; resolved=%+v", fr.Resolved)
				}
			case "binding/json.go":
				var gotValidate bool
				for _, c := range fr.Resolved {
					if c.CallerQName == "binding::BindJSON" && c.TargetQName == "binding::validate" {
						gotValidate = true
					}
				}
				if !gotValidate {
					t.Fatalf("expected cross-file binding::validate to resolve via default build tag filtering; resolved=%+v unresolved=%+v", fr.Resolved, fr.Unresolved)
				}
			}
		}
	})
}

func TestGoInterfaceManyImplementersAndEmbeddedInterface(t *testing.T) {
	repo := t.TempDir()
	src := `package render

type BaseWriter interface {
	WriteContentType()
}

type Render interface {
	BaseWriter
	Render() error
}

type AsciiJSON struct{}
func (AsciiJSON) WriteContentType() {}
func (AsciiJSON) Render() error { return nil }

type Data struct{}
func (Data) WriteContentType() {}
func (Data) Render() error { return nil }

type HTML struct{}
func (HTML) WriteContentType() {}
func (HTML) Render() error { return nil }

type IndentedJSON struct{}
func (IndentedJSON) WriteContentType() {}
func (IndentedJSON) Render() error { return nil }

type JSON struct{}
func (JSON) WriteContentType() {}
func (JSON) Render() error { return nil }

type XML struct{}
func (XML) WriteContentType() {}
func (XML) Render() error { return nil }

type YAML struct{}
func (YAML) WriteContentType() {}
func (YAML) Render() error { return nil }

type Plain struct{}
func (Plain) Render() error { return nil } // missing WriteContentType

func ContextRender(r Render) error {
	return r.Render()
}
`
	reg := parser.NewRegistry()
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	if _, err := parserlang.RegisterGo(reg, mgr); err != nil {
		t.Fatal(err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatal(err)
	}
	batch, err := coord.ParseFiles(context.Background(), []parser.FileInput{{Path: "render/render.go", Source: []byte(src)}})
	if err != nil || batch.HasErrors() {
		t.Fatalf("parse errors: %v %+v", err, batch.Errors)
	}
	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatal(err)
		}
	}
	rr := resolver.NewRegistry()
	rr.MustRegister(resolverlang.NewGoResolver())
	g.View(func(v *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: v, NameIndex: batch.NameIndex, RepoRoot: repo}
		rc.IndexFiles(batch.Files)
		fr, err := rr.ResolveFile(context.Background(), batch.Files[0], rc)
		if err != nil {
			t.Fatal(err)
		}
		var gotJSON, gotYAML bool
		for _, c := range fr.Resolved {
			if c.TargetQName == "render::Plain::Render" {
				t.Fatalf("negative: Plain does not implement BaseWriter and must not get LIKELY_CALLS: %+v", c)
			}
			if c.TargetQName == "render::JSON::Render" && c.EdgeKind == graph.EdgeLikelyCalls {
				gotJSON = true
			}
			if c.TargetQName == "render::YAML::Render" && c.EdgeKind == graph.EdgeLikelyCalls {
				gotYAML = true
			}
		}
		if !gotJSON || !gotYAML {
			t.Fatalf("expected LIKELY_CALLS for JSON (%v) and YAML (%v) past old cap of 5; resolved=%+v", gotJSON, gotYAML, fr.Resolved)
		}
	})
}

func TestGoCobraPatternsPackageVarDottedRangeAndExternalFlags(t *testing.T) {
	repo := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/cobra\n\ngo 1.22\n",
		"command.go": `package cobra

import flag "example.com/external/pflag"

type Command struct {
	commands []*Command
	flags    *flag.FlagSet
}

func (c *Command) Name() string { return "" }
func (c *Command) Flags() *flag.FlagSet { return c.flags }
func RemoveCompCmd(rootCmd *Command) {
	for _, cmd := range rootCmd.commands {
		_ = cmd.Name()
	}
}
`,
		"doc/vars.go": `package doc

import "example.com/cobra"

var echoCmd = &cobra.Command{}
`,
		"doc/use_test.go": `package doc

import (
	"bytes"
	"testing"
)

func TestUse(t *testing.T, err error, x any) {
	_ = echoCmd.Name()
	_ = len(echoCmd.Name())
	buf := new(bytes.Buffer)
	_ = buf.String()
	_ = err.Error()
	_ = echoCmd.Flags().String()
	_ = x.Name()
}
`,
	}
	var inputs []parser.FileInput
	for rel, content := range files {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if rel != "go.mod" {
			inputs = append(inputs, parser.FileInput{Path: rel, Source: []byte(content)})
		}
	}
	reg := parser.NewRegistry()
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	if _, err := parserlang.RegisterGo(reg, mgr); err != nil {
		t.Fatal(err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatal(err)
	}
	batch, err := coord.ParseFiles(context.Background(), inputs)
	if err != nil || batch.HasErrors() {
		t.Fatalf("parse errors: %v %+v", err, batch.Errors)
	}
	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatal(err)
		}
	}
	rr := resolver.NewRegistry()
	rr.MustRegister(resolverlang.NewGoResolver())
	g.View(func(v *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: v, NameIndex: batch.NameIndex, RepoRoot: repo}
		rc.IndexFiles(batch.Files)
		for _, pf := range batch.Files {
			fr, err := rr.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatal(err)
			}
			switch pf.Path {
			case "command.go":
				var gotCmdName bool
				for _, c := range fr.Resolved {
					if c.CallerQName == "cobra::RemoveCompCmd" && c.TargetQName == "cobra::Command::Name" {
						gotCmdName = true
					}
				}
				if !gotCmdName {
					t.Fatalf("expected dotted range loop cmd.Name() to resolve; resolved=%+v", fr.Resolved)
				}
			case "doc/use_test.go":
				var gotEchoName, gotFlags bool
				for _, c := range fr.Resolved {
					if c.Line == 15 {
						t.Fatalf("negative: untyped x.Name() must not resolve: %+v", c)
					}
					if c.CallerQName == "doc::TestUse" && c.TargetQName == "cobra::Command::Name" {
						gotEchoName = true
					}
					if c.CallerQName == "doc::TestUse" && c.TargetQName == "cobra::Command::Flags" {
						gotFlags = true
					}
				}
				if !gotEchoName || !gotFlags {
					t.Fatalf("expected cross-file echoCmd.Name() (%v) and echoCmd.Flags() (%v) to resolve; resolved=%+v", gotEchoName, gotFlags, fr.Resolved)
				}
				extLines := map[uint32]bool{}
				var unresX bool
				for _, u := range fr.Unresolved {
					if u.Status == graph.CallStatusExternal {
						extLines[u.Line] = true
					}
					if u.CalleeExpr == "x.Name" && u.Status == graph.CallStatusUnresolved {
						unresX = true
					}
				}
				for _, ln := range []uint32{10, 12, 13, 14} {
					if !extLines[ln] {
						t.Fatalf("expected external status at line %d; unresolved=%+v", ln, fr.Unresolved)
					}
				}
				if !unresX {
					t.Fatalf("expected x.Name() to remain CallStatusUnresolved; unresolved=%+v", fr.Unresolved)
				}
			}
		}
	})
}

func TestGoInterfaceContainersAndCheckedAssertions(t *testing.T) {
	const src = `package app
type Handler interface { Run() }
type Worker struct{}
func (Worker) Run() {}
type Alternate struct{}
func (Alternate) Run() {}
func Resolve(raw any, outer Alternate, handlers []Handler, plugins map[string]Handler) {
  if outer, ok := raw.(Handler); ok {
    outer.Run() // asserted interface
  }
  outer.Run() // outer concrete value
  if value, ok := raw.(Worker); ok { value.Run() } // asserted concrete value
  value.Run() // out of scope
  if _, ok := raw.(Worker); ok { ok.Run() } // bool is not Worker
  var checked, ok = raw.(Handler)
  if ok { checked.Run() } // checked var declaration
  entry, found := plugins["default"]
  if found { entry.Run() } // map lookup
  plugins["default"].Run() // direct map receiver
  handlers[0].Run() // direct slice receiver
  for _, outer := range handlers {
    outer.Run() // slice range
  }
  outer.Run() // restored after range
  for _, item := range plugins {
    item.Run() // map range
  }
  item.Run() // range variable out of scope
  found.Run() // map lookup result flag
  handlers.Run() // the slice itself has no Run method
  local := make(map[string]Handler)
  local["default"].Run() // locally created map
  for _, local := range local {
    local.Run() // range initializer uses the outer map
  }
  {
    outer, _ := raw.(Worker)
    outer.Run() // inner concrete binding
  }
  outer.Run() // restored after explicit block
}
`
	reg := parser.NewRegistry()
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	if _, err := parserlang.RegisterGo(reg, mgr); err != nil {
		t.Fatal(err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	batch, err := coord.ParseFiles(ctx, []parser.FileInput{{Path: "app/handler.go", Source: []byte(src)}})
	if err != nil || batch.HasErrors() {
		t.Fatalf("parse: %v %+v", err, batch.Errors)
	}
	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatal(err)
		}
	}
	rr := resolver.NewRegistry()
	rr.MustRegister(resolverlang.NewGoResolver())
	g.View(func(view *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: view, NameIndex: batch.NameIndex, RepoRoot: t.TempDir()}
		rc.IndexFiles(batch.Files)
		result, err := rr.ResolveFile(ctx, batch.Files[0], rc)
		if err != nil {
			t.Fatal(err)
		}
		wantByLine := map[uint32]string{
			9: "Handler", 11: "Alternate", 12: "Worker", 16: "Handler",
			18: "Handler", 19: "Handler", 20: "Handler", 22: "Handler",
			24: "Alternate", 26: "Handler", 32: "Handler", 34: "Handler",
			38: "Worker", 40: "Alternate",
		}
		got := make(map[uint32]bool)
		likely := make(map[uint32]map[string]bool)
		for _, call := range result.Resolved {
			want, present := wantByLine[call.Line]
			if !present {
				t.Errorf("unexpected edge at line %d: %+v", call.Line, call)
				continue
			}
			if call.EdgeKind == graph.EdgeLikelyCalls && want == "Handler" {
				if call.Tier != resolver.TierTypeNarrowed {
					t.Errorf("interface implementer tier: %+v", call)
				}
				if likely[call.Line] == nil {
					likely[call.Line] = make(map[string]bool)
				}
				likely[call.Line][call.TargetQName] = true
				continue
			}
			wantTarget := "app::" + want + "::Run"
			if call.TargetQName != wantTarget || call.EdgeKind != graph.EdgeCalls {
				t.Errorf("line %d: got %s (%v), want %s (CALLS)", call.Line, call.TargetQName, call.EdgeKind, wantTarget)
			}
			got[call.Line] = true
		}
		for line, want := range wantByLine {
			if !got[line] {
				t.Errorf("line %d: missing CALLS to %s.Run", line, want)
			}
			if want == "Handler" && (len(likely[line]) != 2 || !likely[line]["app::Worker::Run"] || !likely[line]["app::Alternate::Run"]) {
				t.Errorf("line %d: expected two LIKELY_CALLS implementers, got %v", line, likely[line])
			}
		}
		unresolved := make(map[uint32]bool)
		for _, call := range result.Unresolved {
			if call.Status == graph.CallStatusUnresolved {
				unresolved[call.Line] = true
			}
		}
		for _, line := range []uint32{13, 14, 28, 29, 30} {
			if !unresolved[line] {
				t.Errorf("line %d: expected unresolved call", line)
			}
		}
	})
}
