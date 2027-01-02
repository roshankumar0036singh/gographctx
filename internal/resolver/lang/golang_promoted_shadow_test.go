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

// TestGoPromotedShadowingAndAmbiguity covers #139 Track B: outer declarations
// shadow promoted methods, a shallower promotion wins over a deeper one, and
// distinct methods promoted at the same depth are ambiguous rather than guessed.
func TestGoPromotedShadowingAndAmbiguity(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.test/m\n\ngo 1.22\n"), 0o600); err != nil {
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
		{Path: "base/base.go", Source: []byte(`package base
type Logger struct{}
func (Logger) Log() {}
func (Logger) Sync() {}
type BaseService struct{ Logger }
func (BaseService) Sync() {}
`)},
		{Path: "app/app.go", Source: []byte(`package app
import "example.test/m/base"

type Server struct{ *base.BaseService }

func (s *Server) Run() {
	s.Log()
	s.Sync()
}

type L1 struct{ base.Logger }

func (L1) Log() {}

func (L1) Ping() {}

type Outer struct{ L1 }

func (o Outer) Do() { o.Log() }

type A struct{}

func (A) Ping() {}

type B struct{}

func (B) Ping() {}

type Both struct {
	A
	B
}

func (b Both) Go() { b.Ping() }

type BothShadow struct {
	A
	B
}

func (BothShadow) Ping() {}

func (b BothShadow) Go() { b.Ping() }

type Deep struct{ Both }

type Shallow struct {
	Deep
	L1
}

func (s Shallow) Go() { s.Ping() }

type Diamond struct {
	Left
	Right
}

type Left struct{ base.Logger }
type Right struct{ base.Logger }

func (d Diamond) Go() { d.Log() }

type Cycle1 struct{ Cycle2 }
type Cycle2 struct{ Cycle1 }

func (c Cycle1) Go() { c.Missing() }

func Use(b Both, s Server) {
	b.Ping()
	s.Log()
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

	type want struct {
		target string
		status graph.CallStatus
	}
	// Keyed by the source line text is brittle, so key by line number.
	wants := map[uint32]want{
		7:  {target: "base::Logger::Log"},       // multi-hop: Server -> *BaseService -> Logger
		8:  {target: "base::BaseService::Sync"}, // shallower promotion beats deeper Logger.Sync
		19: {target: "app::L1::Log"},            // outer embedded L1 shadows deeper Logger
		34: {status: graph.CallStatusAmbiguous}, // A.Ping and B.Ping at equal depth
		43: {target: "app::BothShadow::Ping"},   // own method shadows both promoted siblings
		52: {target: "app::L1::Ping"},           // shallower L1.Ping beats ambiguous deeper pair
		62: {target: "base::Logger::Log"},       // diamond: same Logger.Log via Left and Right
	}

	g.View(func(v *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: v, NameIndex: batch.NameIndex, RepoRoot: repo}
		rc.IndexFiles(batch.Files)
		for _, pf := range batch.Files {
			if pf.Path != "app/app.go" {
				continue
			}
			fr, err := rr.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatal(err)
			}
			lines := map[uint32]string{}
			for _, c := range pf.Calls {
				lines[c.Line] = c.ReceiverName + "." + c.CalleeName
			}
			for line, w := range wants {
				found := false
				for _, c := range fr.Resolved {
					if c.Line != line {
						continue
					}
					found = true
					if w.status != graph.CallStatus(0) {
						t.Errorf("line %d (%s): want status %s, got resolved %+v", line, lines[line], w.status, c)
					} else if c.TargetQName != w.target || c.EdgeKind != graph.EdgeCalls {
						t.Errorf("line %d (%s): want %s, got %+v", line, lines[line], w.target, c)
					}
				}
				for _, c := range fr.Unresolved {
					if c.Line != line {
						continue
					}
					found = true
					if w.status == graph.CallStatus(0) {
						t.Errorf("line %d (%s): want %s, got unresolved %+v", line, lines[line], w.target, c)
					} else if c.Status != w.status {
						t.Errorf("line %d (%s): want status %s, got %+v", line, lines[line], w.status, c)
					}
				}
				if !found {
					t.Errorf("line %d (%s): no result; resolved=%+v unresolved=%+v", line, lines[line], fr.Resolved, fr.Unresolved)
				}
			}
			for _, c := range fr.Resolved {
				if lines[c.Line] == "s.Ping" {
					t.Logf("Shallow.Ping line %d -> %s", c.Line, c.TargetQName)
				}
				if lines[c.Line] == "c.Missing" {
					t.Errorf("cycle call unexpectedly resolved: %+v", c)
				}
			}
			for _, c := range fr.Unresolved {
				if c.CalleeExpr == "s.Ping" {
					t.Logf("Shallow.Ping line %d unresolved status=%s", c.Line, c.Status)
				}
			}
			// The typed parameter calls in Use must agree with the method bodies.
			for _, c := range fr.Resolved {
				if c.CallerQName == "app::Use" && c.TargetQName != "base::Logger::Log" {
					t.Errorf("Use: unexpected resolution %+v", c)
				}
			}
			ambiguousUse := false
			for _, c := range fr.Unresolved {
				if c.CallerQName == "app::Use" && c.CalleeExpr == "b.Ping" && c.Status == graph.CallStatusAmbiguous {
					ambiguousUse = true
				}
			}
			if !ambiguousUse {
				t.Errorf("Use: b.Ping() on Both parameter should be ambiguous; unresolved=%+v", fr.Unresolved)
			}
		}
	})
}
