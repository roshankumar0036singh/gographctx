package lang_test

import (
	"context"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	parserlang "github.com/roshankumar0036singh/gographctx/internal/parser/lang"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
	"github.com/roshankumar0036singh/gographctx/internal/resolver"
	resolverlang "github.com/roshankumar0036singh/gographctx/internal/resolver/lang"
)

func TestJavaStreamLambdaTypes(t *testing.T) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	reg := parser.NewRegistry()
	if _, err := parserlang.RegisterJava(reg, mgr); err != nil {
		t.Fatal(err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatal(err)
	}
	batch, err := coord.ParseFiles(context.Background(), []parser.FileInput{
		{Path: "a/Customer.java", Source: []byte("package a;\npublic class Customer {\n  public void ping() {}\n}\n")},
		{Path: "a/Order.java", Source: []byte("package a;\npublic class Order {\n  public boolean open() { return true; }\n  public Customer customer() { return null; }\n}\n")},
		{Path: "a/App.java", Source: []byte(`package a;
import java.util.List;
import java.util.Map;

public class App {
  private List<Order> orders;

  void chain() {
    orders.stream().filter(o -> o.open()).map(o -> o.customer()).forEach(c -> c.ping());
  }
  void refs(List<Order> list) {
    list.stream().map(Order::customer).forEach(x -> x.ping());
  }
  void unknown(Map<String, Order> byId, List<Order> list) {
    list.stream().map(o -> helper(o)).forEach(u -> u.ping());
    byId.forEach(v -> v.open());
  }
  Object helper(Order o) { return o; }
}
`)},
	})
	if err != nil || len(batch.Errors) > 0 {
		t.Fatalf("ParseFiles failed: err=%v errs=%v", err, batch.Errors)
	}
	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatal(err)
		}
	}
	resReg := resolver.NewRegistry()
	resReg.MustRegister(resolverlang.NewJavaResolver())

	got := map[string]bool{}
	g.View(func(view *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: view, NameIndex: batch.NameIndex}
		rc.IndexFiles(batch.Files)
		for _, pf := range batch.Files {
			fr, err := resReg.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range fr.Resolved {
				got[c.CallerQName+" -> "+c.TargetQName] = true
			}
		}
	})

	for _, want := range []string{
		"a::App::chain -> a::Order::open",
		"a::App::chain -> a::Order::customer",
		"a::App::chain -> a::Customer::ping",
		"a::App::refs -> a::Customer::ping",
	} {
		if !got[want] {
			t.Errorf("missing %s; got %v", want, got)
		}
	}
	for _, not := range []string{"a::App::unknown -> a::Customer::ping", "a::App::unknown -> a::Order::open"} {
		if got[not] {
			t.Errorf("must stay unresolved: %s", not)
		}
	}
}
