package lang

import (
	"context"
	"strings"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	parserlang "github.com/roshankumar0036singh/gographctx/internal/parser/lang"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
	"github.com/roshankumar0036singh/gographctx/internal/resolver"
)

func TestGoGenericConstraintResolution(t *testing.T) {
	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close() }()

	gp, err := parserlang.NewGoParser(mgr)
	if err != nil {
		t.Fatalf("NewGoParser: %v", err)
	}

	src := []byte(`package service

type Validator interface {
	Validate() error
}

type Order struct{}

func (o *Order) Validate() error { return nil }

func RunChecked[T Validator](item T) error {
	return item.Validate()
}

func RunAny[T any](item T) {
	item.Validate()
}
`)

	pf, err := gp.Parse(context.Background(), "service/generics.go", src)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	g := graph.New()
	var nodes []graph.Node
	for _, cls := range pf.Classes {
		cn := graph.Node{Kind: cls.EffectiveKind(), Name: cls.Name, QName: cls.QName, File: pf.Path, StartLine: cls.StartLine, EndLine: cls.EndLine, Language: "go"}
		cn.UID = graph.ComputeNodeUID(cn)
		nodes = append(nodes, cn)
		for _, f := range cls.Fields {
			fn := graph.Node{Kind: graph.KindProperty, Name: f.Name, QName: f.QName, File: pf.Path, StartLine: f.StartLine, EndLine: f.EndLine, Language: "go", Receiver: cls.Name}
			fn.UID = graph.ComputeNodeUID(fn)
			nodes = append(nodes, fn)
		}
	}
	for _, fn := range pf.Functions {
		fnNode := graph.Node{Kind: fn.EffectiveKind(), Name: fn.Name, QName: fn.QName, File: pf.Path, StartLine: fn.StartLine, EndLine: fn.EndLine, Language: "go", Receiver: fn.Receiver}
		fnNode.UID = graph.ComputeNodeUID(fnNode)
		nodes = append(nodes, fnNode)
	}
	if _, err := g.ReplaceFile(pf.Path, nodes, nil, nil); err != nil {
		t.Fatalf("ReplaceFile: %v", err)
	}

	gr := NewGoResolver()
	reg := resolver.NewRegistry()
	if err := reg.Register(gr); err != nil {
		t.Fatalf("Register: %v", err)
	}

	var fr *resolver.FileResolution
	var resErr error
	g.View(func(v *graph.ReadView) {
		rc := &resolver.ResolutionContext{
			View:      v,
			NameIndex: parser.BuildNameIndex([]*parser.ParsedFile{pf}),
		}
		rc.IndexFiles([]*parser.ParsedFile{pf})
		fr, resErr = reg.ResolveFile(context.Background(), pf, rc)
	})
	if resErr != nil {
		t.Fatalf("ResolveFile: %v", resErr)
	}

	var foundChecked, foundAny bool
	for _, c := range fr.Resolved {
		if c.CallerQName == "service::RunChecked" && strings.HasSuffix(c.TargetQName, "::Validate") {
			foundChecked = true
		}
		if c.CallerQName == "service::RunAny" && strings.HasSuffix(c.TargetQName, "::Validate") {
			foundAny = true
		}
	}
	if !foundChecked {
		t.Fatalf("expected RunChecked[T Validator] to resolve item.Validate(), got resolved=%+v, unresolved=%+v", fr.Resolved, fr.Unresolved)
	}
	if foundAny {
		t.Fatalf("expected RunAny[T any] NOT to resolve item.Validate(), got resolved=%+v", fr.Resolved)
	}
}
