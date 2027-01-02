package lang_test

import (
	"context"
	"testing"

	parserlang "github.com/roshankumar0036singh/gographctx/internal/parser/lang"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
)

func TestPythonDataclassInitSynthesis(t *testing.T) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("treesitter.NewManager: %v", err)
	}
	defer mgr.Close()
	p, err := parserlang.NewPythonParser(mgr)
	if err != nil {
		t.Fatalf("NewPythonParser: %v", err)
	}
	pf, err := p.Parse(context.Background(), "m.py", []byte(`import dataclasses as dc
from typing import ClassVar

@dc.dataclass
class Base:
    ident: int

@dc.dataclass
class Job(Base):
    kind: ClassVar[str] = "job"
    seen: int = dc.field(init=False)
    tags: list = dc.field(repr=False)
    name: str = "x"
`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	want := "__init__(self, ident, tags, name)"
	for _, fn := range pf.Functions {
		if fn.QName != "m::Job::__init__" {
			continue
		}
		got := "__init__("
		for i, param := range fn.Params {
			if i > 0 {
				got += ", "
			}
			got += param.Name
		}
		got += ")"
		if got != want || fn.Params[2].Optional || !fn.Params[3].Optional {
			t.Fatalf("got %s %+v, want %s", got, fn.Params, want)
		}
		return
	}
	t.Fatalf("no synthesized __init__: %+v", pf.Functions)
}
