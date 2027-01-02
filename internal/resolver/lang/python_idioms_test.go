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

// resolvePythonMainByLine resolves main.py and returns target QNames by line.
func resolvePythonMainByLine(t *testing.T, models, main string) map[uint32][]string {
	t.Helper()
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("treesitter.NewManager: %v", err)
	}
	t.Cleanup(func() { mgr.Close() })

	reg := parser.NewRegistry()
	if _, err := parserlang.RegisterPython(reg, mgr); err != nil {
		t.Fatalf("RegisterPython: %v", err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatalf("NewCoordinator: %v", err)
	}
	batch, err := coord.ParseFiles(context.Background(), []parser.FileInput{
		{Path: "models.py", Source: []byte(models)},
		{Path: "main.py", Source: []byte(main)},
	})
	if err != nil || len(batch.Errors) > 0 {
		t.Fatalf("ParseFiles: err=%v errs=%v", err, batch.Errors)
	}
	g := graph.New()
	for _, pf := range batch.Files {
		if err := resolverlang.AddParsedFileToGraph(g, pf); err != nil {
			t.Fatalf("AddParsedFileToGraph(%q): %v", pf.Path, err)
		}
	}
	rr := resolver.NewRegistry()
	rr.MustRegister(resolverlang.NewPythonResolver())

	got := map[uint32][]string{}
	g.View(func(v *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: v, NameIndex: batch.NameIndex}
		rc.IndexFiles(batch.Files)
		for _, pf := range batch.Files {
			if pf.Path != "main.py" {
				continue
			}
			fr, err := rr.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatalf("ResolveFile: %v", err)
			}
			for _, c := range fr.Resolved {
				got[c.Line] = append(got[c.Line], c.TargetQName)
			}
		}
	})
	return got
}

const pythonIdiomModels = `from dataclasses import dataclass

class Repo:
    def load(self): pass

def fetch(url, retries): pass

@dataclass
class Job:
    repo: Repo

@dataclass
class Custom:
    a: int
    def __init__(self): pass

@dataclass(init=False)
class NoInit:
    a: int

class Plain:
    a: int

class Svc:
    @property
    def repo(self) -> Repo:
        return Repo()

    def method_repo(self) -> Repo:
        return Repo()
`

func TestPythonDataclassPartialPropertyResolution(t *testing.T) {
	got := resolvePythonMainByLine(t, pythonIdiomModels, `import functools
from functools import partial
from models import Job, Custom, NoInit, Plain, Svc, fetch

def run(svc: Svc):
    Job(None)
    Custom()
    NoInit()
    Plain()
    f = partial(fetch, "u")
    f(3)
    g = functools.partial(svc.method_repo)
    g()
    partial(fetch, "u")(3)
    x = svc.repo
    x.load()
    y = svc.method_repo
    y.load()

class Holder:
    def __init__(self):
        self.cb = partial(fetch, "u")
        self.own = partial(self.target)

    def target(self): pass

    def go(self):
        self.cb(1)
        self.own()

def shadowed(fetch):
    h = partial(fetch, "u")
    h(1)
`)
	want := map[uint32]string{
		6:  "models::Job::__init__",
		7:  "models::Custom::__init__",
		8:  "models::NoInit",
		9:  "models::Plain",
		11: "models::fetch",
		13: "models::Svc::method_repo",
		14: "models::fetch",
		16: "models::Repo::load",
		28: "models::fetch",
		29: "main::Holder::target",
	}
	for line, target := range want {
		if len(got[line]) != 1 || got[line][0] != target {
			t.Errorf("line %d: got %v, want %s", line, got[line], target)
		}
	}
	// A bound method read is not a property, and a parameter shadows the import.
	for _, line := range []uint32{18, 33} {
		if len(got[line]) != 0 {
			t.Errorf("line %d: look-alike unexpectedly resolved to %v", line, got[line])
		}
	}
}

func TestPythonLookalikePartialIsNotUnwrapped(t *testing.T) {
	got := resolvePythonMainByLine(t, "def fetch(): pass\n", `from models import fetch

def partial(fn):
    return fn

def run():
    f = partial(fetch)
    f()
`)
	for _, target := range got[8] {
		if target == "models::fetch" {
			t.Errorf("user-defined partial must not be unwrapped: %v", got[8])
		}
	}
}
