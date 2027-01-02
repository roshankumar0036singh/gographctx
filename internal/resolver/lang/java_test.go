package lang_test

import (
	"context"
	"maps"
	"slices"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	parserlang "github.com/roshankumar0036singh/gographctx/internal/parser/lang"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
	"github.com/roshankumar0036singh/gographctx/internal/resolver"
	resolverlang "github.com/roshankumar0036singh/gographctx/internal/resolver/lang"
)

func TestJavaResolverPackagesHierarchyAndOverloads(t *testing.T) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	defer mgr.Close()

	reg := parser.NewRegistry()
	if _, err := parserlang.RegisterJava(reg, mgr); err != nil {
		t.Fatalf("RegisterJava failed: %v", err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatalf("NewCoordinator failed: %v", err)
	}

	batch, err := coord.ParseFiles(context.Background(), []parser.FileInput{
		{
			Path: "src/main/java/com/example/util/Ids.java",
			Source: []byte(`package com.example.util;

public class Ids {
    public static String nextId() {
        return "ord-1";
    }
}
`),
		},
		{
			Path: "src/main/java/com/example/store/BaseStore.java",
			Source: []byte(`package com.example.store;

public class BaseStore {
    public String connect() {
        return "ok";
    }
}
`),
		},
		{
			Path: "src/main/java/com/example/store/MemoryStore.java",
			Source: []byte(`package com.example.store;

public class MemoryStore extends BaseStore {
    public MemoryStore() {}

    public String save(String id) {
        return super.connect();
    }

    public void notifyItem(String id) {}
    public void notifyItem(int code) {}
    public void notifyItem(String id, boolean urgent) {}
}
`),
		},
		{
			Path: "src/main/java/com/example/orders/Order.java",
			Source: []byte(`package com.example.orders;

public class Order {
    public static class Builder {
        public Order build() {
            return new Order();
        }
    }
}
`),
		},
		{
			Path: "src/main/java/com/example/orders/OrderService.java",
			Source: []byte(`package com.example.orders;

import static com.example.util.Ids.nextId;
import com.example.store.*;
import java.util.Objects;

public class OrderService {
    private final MemoryStore store;

    public OrderService(MemoryStore store) {
        this.store = store;
    }

    public Order placeOrder() {
        String id = Objects.requireNonNull(nextId());
        this.store.save(id);
        this.store.notifyItem(id, true);
        this.store.notifyItem(id);
        Order.Builder b = new Order.Builder();
        return b.build();
    }
}
`),
		},
	})
	if err != nil || len(batch.Errors) > 0 {
		t.Fatalf("ParseFiles failed: err=%v errs=%v", err, batch.Errors)
	}

	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatalf("AddParsedFileToGraph(%q) failed: %v", pf.Path, err)
		}
	}

	resReg := resolver.NewRegistry()
	resReg.MustRegister(resolverlang.NewJavaResolver())

	resByFile := make(map[string]*resolver.FileResolution, len(batch.Files))
	g.View(func(view *graph.ReadView) {
		rc := &resolver.ResolutionContext{
			View:      view,
			NameIndex: batch.NameIndex,
		}
		rc.IndexFiles(batch.Files)

		for _, pf := range batch.Files {
			fr, err := resReg.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatalf("ResolveFile(%q) failed: %v", pf.Path, err)
			}
			for _, rcCall := range fr.Resolved {
				if err := rcCall.Validate(); err != nil {
					t.Errorf("invalid ResolvedCall in %s: %v", pf.Path, err)
				}
			}
			for _, ucCall := range fr.Unresolved {
				if err := ucCall.Validate(); err != nil {
					t.Errorf("invalid UnresolvedCall in %s: %v", pf.Path, err)
				}
			}
			resByFile[pf.Path] = fr
		}
	})

	svcRes := resByFile["src/main/java/com/example/orders/OrderService.java"]
	storeRes := resByFile["src/main/java/com/example/store/MemoryStore.java"]
	if svcRes == nil || storeRes == nil {
		t.Fatalf("missing Java resolutions")
	}

	hasResolved := func(fr *resolver.FileResolution, targetQName string, tier graph.ResolutionTier) bool {
		for _, rcCall := range fr.Resolved {
			if rcCall.TargetQName == targetQName && rcCall.Tier == tier {
				return true
			}
		}
		return false
	}

	// Verify static import, wildcard package field method, arity-disambiguated 2-arg overload,
	// inner class constructor & inner class method (`Order.Builder.build()`):
	checks := []struct {
		target string
		tier   graph.ResolutionTier
		desc   string
	}{
		{"com.example.util::Ids::nextId", resolver.TierQualifiedImport, "static import nextId()"},
		{"com.example.store::MemoryStore::save", resolver.TierReceiverType, "this.store.save(id)"},
		{"com.example.orders::Order::Builder", resolver.TierSamePackage, "new Order.Builder()"},
		{"com.example.orders::Order::Builder::build", resolver.TierReceiverType, "b.build() on inner class"},
	}
	for _, chk := range checks {
		if !hasResolved(svcRes, chk.target, chk.tier) {
			t.Errorf("OrderService.java missing %s (%s @ tier %s); resolved=%+v unresolved=%+v",
				chk.desc, chk.target, chk.tier, svcRes.Resolved, svcRes.Unresolved)
		}
	}

	// Verify 2-arg overload `this.store.notifyItem(id, true)` resolved cleanly at TierReceiverType.
	if !hasResolved(svcRes, "com.example.store::MemoryStore::notifyItem", resolver.TierReceiverType) {
		t.Errorf("expected 2-arg notifyItem(id, true) overload to resolve uniquely; resolved=%+v", svcRes.Resolved)
	}

	// Verify ambiguous 1-arg overload `this.store.notifyItem(id)` emits TierTypeNarrowed CallStatusAmbiguous
	// with 2 candidate UIDs, rather than guessing CALLS.
	var sawAmbiguousOverload, sawExternalObjects bool
	for _, uc := range svcRes.Unresolved {
		if uc.CalleeExpr == "this.store.notifyItem" && uc.Status == graph.CallStatusAmbiguous && uc.Tier == resolver.TierTypeNarrowed && len(uc.Candidates) == 2 {
			sawAmbiguousOverload = true
		}
		if uc.CalleeExpr == "Objects.requireNonNull" && uc.Status == graph.CallStatusExternal {
			sawExternalObjects = true
		}
	}
	if !sawAmbiguousOverload {
		t.Errorf("expected ambiguous 1-arg overload for notifyItem(id); unresolved=%+v", svcRes.Unresolved)
	}
	if !sawExternalObjects {
		t.Errorf("expected java.util.Objects.requireNonNull classified external; unresolved=%+v", svcRes.Unresolved)
	}

	// Verify `super.connect()` inheritance in MemoryStore.java -> BaseStore::connect.
	if !hasResolved(storeRes, "com.example.store::BaseStore::connect", resolver.TierSelf) {
		t.Fatalf("MemoryStore.java expected TierSelf super.connect() -> BaseStore::connect; resolved=%+v", storeRes.Resolved)
	}
}

// resolveCorpus parses and resolves a multi-file fixture. It returns the resolved
// calls as "caller -> target" and the hierarchy links as "source KIND target".
func resolveCorpus(t *testing.T, repoRoot string, lr resolver.LanguageResolver, register func(*parser.Registry, *treesitter.Manager) error, files map[string]string) (calls, links map[string]bool) {
	t.Helper()
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	t.Cleanup(func() { mgr.Close() })

	reg := parser.NewRegistry()
	if err := register(reg, mgr); err != nil {
		t.Fatalf("register parser failed: %v", err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatalf("NewCoordinator failed: %v", err)
	}
	inputs := make([]parser.FileInput, 0, len(files))
	for _, path := range slices.Sorted(maps.Keys(files)) {
		inputs = append(inputs, parser.FileInput{Path: path, Source: []byte(files[path])})
	}
	batch, err := coord.ParseFiles(context.Background(), inputs)
	if err != nil || len(batch.Errors) > 0 {
		t.Fatalf("ParseFiles failed: err=%v errs=%v", err, batch.Errors)
	}

	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatalf("AddParsedFileToGraph(%q) failed: %v", pf.Path, err)
		}
	}
	resReg := resolver.NewRegistry()
	resReg.MustRegister(lr)

	calls, links = map[string]bool{}, map[string]bool{}
	g.View(func(view *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: view, NameIndex: batch.NameIndex, RepoRoot: repoRoot}
		rc.IndexFiles(batch.Files)
		for _, pf := range batch.Files {
			fr, err := resReg.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatalf("ResolveFile(%q) failed: %v", pf.Path, err)
			}
			for _, c := range fr.Resolved {
				calls[c.CallerQName+" -> "+c.TargetQName] = true
			}
			for _, l := range fr.Links {
				links[l.SourceQName+" "+l.Kind.String()+" "+l.TargetQName] = true
			}
		}
	})
	return calls, links
}

// wantEdges fails for every expected edge missing from got.
func wantEdges(t *testing.T, got map[string]bool, want ...string) {
	t.Helper()
	for _, w := range want {
		if !got[w] {
			t.Errorf("missing %q; got %v", w, slices.Sorted(maps.Keys(got)))
		}
	}
}

func TestJavaResolverBuilderChainsAndInterfaceDispatch(t *testing.T) {
	calls, links := resolveCorpus(t, "", resolverlang.NewJavaResolver(),
		func(reg *parser.Registry, mgr *treesitter.Manager) error {
			_, err := parserlang.RegisterJava(reg, mgr)
			return err
		},
		map[string]string{
			"src/main/java/ex/model/Order.java": `package ex.model;

public class Order {
    public static Builder builder() { return new Builder(); }
    public String id() { return "x"; }

    public static class Builder {
        public Builder id(String id) { return this; }
        public Order build() { return new Order(); }
    }
}
`,
			"src/main/java/ex/store/Store.java": `package ex.store;

import ex.model.Order;

public interface Store {
    void save(Order o);
    default void flush() {}
}
`,
			"src/main/java/ex/store/MemoryStore.java": `package ex.store;

import ex.model.Order;

public class MemoryStore implements Store {
    @Override
    public void save(Order o) {}
}
`,
			"src/main/java/ex/app/Service.java": `package ex.app;

import ex.model.Order;
import ex.store.Store;

public class Service {
    private final Store store;

    public Service(Store store) { this.store = store; }

    public void chain() {
        Order o = Order.builder().id("1").build();
        o.id();
        store.save(o);
        store.flush();
    }

    public void split() {
        Order.Builder b = Order.builder();
        b.id("2");
        b.build();
    }
}
`,
		})

	wantEdges(t, links, "ex.store::MemoryStore IMPLEMENTS ex.store::Store")
	// Known gap: in chain(), the hops after Order.builder() stay unresolved
	// because the return type is not carried to the next receiver. split()
	// shows that the same methods resolve once the builder is held in a local.
	wantEdges(t, calls,
		"ex.app::Service::chain -> ex.model::Order::builder",
		"ex.app::Service::chain -> ex.model::Order::id",
		"ex.app::Service::chain -> ex.store::Store::save",
		"ex.app::Service::chain -> ex.store::Store::flush",
		"ex.app::Service::split -> ex.model::Order::builder",
		"ex.app::Service::split -> ex.model::Order::Builder::id",
		"ex.app::Service::split -> ex.model::Order::Builder::build",
	)
	// Dispatch through the interface must not be pinned on one implementation.
	if calls["ex.app::Service::chain -> ex.store::MemoryStore::save"] {
		t.Error("interface call resolved to a concrete implementation")
	}
}
