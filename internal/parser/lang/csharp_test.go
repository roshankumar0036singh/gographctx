package lang_test

import (
	"context"
	"errors"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser/lang"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
)

func TestCSharpDeclarations(t *testing.T) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	p, err := lang.NewCSharpParser(mgr)
	if err != nil {
		t.Fatal(err)
	}
	source := []byte(`using Model = Project.Data;
namespace Project.Api;
public record Entry(int Id);
public interface ISink { void Save(Entry value); }
public class Handler : ISink {
    readonly ISink sink;
    public Handler(ISink sink) { this.sink = sink; }
    public string Label { get; set; }
    public void Save(Entry value) { sink.Save(value); }
}`)
	f, err := p.Parse(context.Background(), "Handler.cs", source)
	if err != nil {
		t.Fatal(err)
	}
	if f.HasSyntaxErrors || f.Package != "Project.Api" || len(f.Imports) != 1 || f.Imports[0].Path != "Project.Data" || f.Imports[0].Alias != "Model" {
		t.Fatalf("invalid header: %+v", f)
	}
	if len(f.Classes) != 3 || f.Classes[1].Kind != graph.KindInterface || len(f.Classes[0].Fields) != 1 || f.Classes[0].Fields[0].Name != "Id" {
		t.Fatalf("types: %+v", f.Classes)
	}
	c := f.Classes[2]
	if len(c.Fields) != 2 || c.Fields[1].Name != "Label" || c.Fields[1].Type != "string" || len(c.Bases) != 1 || c.Bases[0] != "ISink" {
		t.Fatalf("handler: %+v", c)
	}
	if len(f.Functions) != 6 || !f.Functions[0].IsConstructor || !f.Functions[2].IsConstructor || len(f.Calls) != 1 || f.Calls[0].CallerQName != "Project.Api::Handler::Save" || f.Calls[0].ArgumentCount != 1 {
		t.Fatalf("functions: %+v calls: %+v", f.Functions, f.Calls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = p.Parse(ctx, "Handler.cs", source); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}

func TestCSharpCallersAndParameters(t *testing.T) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	p, err := lang.NewCSharpParser(mgr)
	if err != nil {
		t.Fatal(err)
	}
	f, err := p.Parse(context.Background(), "C.cs", []byte(`class C {
 int Value {get {return Read();} init {Write(value);}}
 int this[int i] {get {return Read();}}
 public static C operator +(C a,C b) => Add(a,b);
 void Run(int n=1, params string[] names) {void Local(){Log();} Local();}
 }`))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"C::get_Value": true, "C::init_Value": true, "C::get_Item": true, "C::operator +": true, "C::Run::Local": true, "C::Run": true}
	for _, call := range f.Calls {
		delete(want, call.CallerQName)
	}
	for _, fn := range f.Functions {
		if fn.Name == "" {
			t.Fatal("empty member")
		}
		if fn.Name == "Run" && (len(fn.Params) != 2 || !fn.Params[0].Optional || !fn.Params[1].Variadic) {
			t.Errorf("params %+v", fn.Params)
		}
	}
	if len(want) > 0 {
		t.Errorf("missing %v", want)
	}
}

func TestCSharpRecoveredNames(t *testing.T) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	p, err := lang.NewCSharpParser(mgr)
	if err != nil {
		t.Fatal(err)
	}
	f, err := p.Parse(context.Background(), "Recovered.cs", []byte(`namespace N {
 class C { void Print(string[] types) {
#if DEBUG
 Log($"value {types[0]}");
#else
 Log("other");
#endif
 } }
 }`))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range f.Classes {
		if c.Name == "" {
			t.Fatal("empty class")
		}
	}
	for _, fn := range f.Functions {
		if fn.Name == "" {
			t.Fatal("empty member")
		}
	}
}

func TestCSharpSkipsNameofCalls(t *testing.T) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	p, err := lang.NewCSharpParser(mgr)
	if err != nil {
		t.Fatal(err)
	}
	f, err := p.Parse(context.Background(), "Nameof.cs", []byte(`class Guard {
 void Check(string value) {
  var label = nameof(value);
  Log(label);
 }
 void Log(string msg) {}
}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range f.Calls {
		if call.CalleeName == "nameof" {
			t.Fatalf("nameof(...) should not be recorded as a call: %+v", call)
		}
	}
	if len(f.Calls) != 1 || f.Calls[0].CalleeName != "Log" {
		t.Fatalf("expected only Log call, got %+v", f.Calls)
	}
}

func TestCSharpParserModernSyntaxAndPreprocessorBranches(t *testing.T) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	p, err := lang.NewCSharpParser(mgr)
	if err != nil {
		t.Fatal(err)
	}
	src := `namespace Acme.Csv;

public interface IComp<T> { void Run(); }

public sealed class Widget {
    public static Widget Default { get; } = new(1);

    public Widget(int mode) {}

    public string this[int index] => Lookup(index);

    public int Run<T>(T value) where T : struct, IComp<T> {
#if FAST_PATH
        var dt = Parse<DateTime>("2026-01-01");
        if (dt.Year > 0) {
            return FastCompute(dt);
        } else if (value.ToString() != "") {
            return 1;
        }
#else
        return SlowCompute();
#endif
    }

    public bool CheckConditionalAndOut(Widget? pool, string[] items) {
        pool?.FastCompute(DateTime.Now);
        foreach (var item in items) {
            Lookup(item.Length);
        }
        return HelperOut(out Unsafe.As<int, Guid>(ref pool));
    }

    private string Lookup(int i) => "";
    private int FastCompute(DateTime d) => 1;
    private int SlowCompute() => 0;
}
`
	f, err := p.Parse(context.Background(), "Widget.cs", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if f.Package != "Acme.Csv" {
		t.Fatalf("Package = %q, want Acme.Csv", f.Package)
	}
	seenCallee := map[string]uint32{}
	for _, fn := range f.Functions {
		if fn.Name == "if" || fn.Name == "else" {
			t.Fatalf("unexpected keyword function emitted: %+v", fn)
		}
	}
	var sawConstraint, sawArgType, sawCondRecv, sawOutMerged bool
	for _, c := range f.Calls {
		seenCallee[c.CalleeName] = c.Line
		if c.CalleeName == "Parse" && c.HasTypeArgs {
			seenCallee["Parse<DateTime>"] = c.Line
		}
		if c.CalleeName == "FastCompute" && c.ReceiverName == "pool" {
			sawCondRecv = true
		}
		if c.CalleeName == "HelperOut" && c.ArgumentCount == 1 && len(c.ArgTypes) == 1 && c.ArgTypes[0] == "out Guid" {
			sawOutMerged = true
		}
	}
	for _, lv := range f.LocalVars {
		if lv.ScopeQName == "Acme.Csv::Widget::Run" && lv.Name == "default(T)" && lv.ExplicitType == "IComp" {
			sawConstraint = true
		}
	}
	for _, fn := range f.Functions {
		if fn.Name == "FastCompute" && len(fn.Params) == 1 {
			sawArgType = true
		}
	}
	if seenCallee["FastCompute"] == 0 || seenCallee["SlowCompute"] == 0 {
		t.Fatalf("expected both #if and #else calls extracted, got %+v", seenCallee)
	}
	if seenCallee["Lookup"] == 0 {
		t.Fatalf("expected expression-bodied indexer call Lookup, got %+v", seenCallee)
	}
	if seenCallee["Parse<DateTime>"] == 0 {
		t.Fatalf("expected generic Parse<DateTime> call extracted, got %+v", seenCallee)
	}
	if seenCallee["Widget"] == 0 {
		t.Fatalf("expected property initializer new(1) constructor call extracted, got %+v", seenCallee)
	}
	if !sawConstraint || !sawArgType || !sawCondRecv || !sawOutMerged {
		t.Fatalf("expected constraint=%v params=%v condRecv=%v outMerged=%v", sawConstraint, sawArgType, sawCondRecv, sawOutMerged)
	}
}

func FuzzParseCSharp(f *testing.F) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { _ = mgr.Close() })

	p, err := lang.NewCSharpParser(mgr)
	if err != nil {
		f.Fatal(err)
	}

	f.Add([]byte{})
	f.Add([]byte(`namespace Acme.App;
public class Greeter {
	public string Format(string name, int count) {
#if DEBUG
		return $"hello {$"{name}:{count}"}";
#elif TRACE
		return $@"trace {name}
line2";
#else
		return $"hi {name}";
#endif
	}
}`))
	f.Add([]byte(`#if FOO
class A { void M() { Log($"x {1 + 2} \"y\""); } }
#else
class B { int this[int i] => i; }
#endif`))
	f.Add([]byte("#if UNCLOSED\nclass Broken { string s = $\"unterminated {a + ;"))

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64*1024 {
			return
		}
		_, _ = p.Parse(context.Background(), "Fuzz.cs", data)
	})
}
