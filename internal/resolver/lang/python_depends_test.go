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

func TestPythonFastAPIDepends(t *testing.T) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	reg := parser.NewRegistry()
	if _, err := parserlang.RegisterPython(reg, mgr); err != nil {
		t.Fatal(err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatal(err)
	}
	batch, err := coord.ParseFiles(context.Background(), []parser.FileInput{
		{Path: "app/deps.py", Source: []byte("def get_db():\n    return 1\n\ndef get_user():\n    return 2\n\ndef check_key():\n    return 3\n")},
		{Path: "app/routes.py", Source: []byte(`from fastapi import APIRouter, Depends
from typing import Annotated
import app.deps as deps
from app.deps import get_db, check_key

router = APIRouter()

@router.get("/items", dependencies=[Depends(check_key)])
def items(db=Depends(get_db), user: Annotated[int, Depends(deps.get_user)] = None):
    return db
`)},
		{Path: "app/other.py", Source: []byte("from mylib import Depends\nfrom app.deps import get_db\n\ndef job(db=Depends(get_db)):\n    return db\n")},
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
	resReg.MustRegister(resolverlang.NewPythonResolver())

	got := map[string]graph.EdgeKind{}
	g.View(func(view *graph.ReadView) {
		rc := &resolver.ResolutionContext{View: view, NameIndex: batch.NameIndex}
		rc.IndexFiles(batch.Files)
		for _, pf := range batch.Files {
			fr, err := resReg.ResolveFile(context.Background(), pf, rc)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range fr.Resolved {
				got[c.CallerQName+" -> "+c.TargetQName] = c.EdgeKind
			}
		}
	})

	for _, want := range []string{
		"app.routes::items -> app.deps::get_db",
		"app.routes::items -> app.deps::get_user",
		"app.routes::items -> app.deps::check_key",
	} {
		if got[want] != resolver.EdgeKindForTier(resolver.TierTypeNarrowed) {
			t.Errorf("%s: got edge %v; all: %v", want, got[want], got)
		}
	}
	if _, ok := got["app.other::job -> app.deps::get_db"]; ok {
		t.Error("a Depends that is not from fastapi must not create an edge")
	}
}
