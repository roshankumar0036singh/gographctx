package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/config"
	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/mcp"
	"github.com/roshankumar0036singh/gographctx/internal/pipeline"
)

func TestNewMCPToolsDeadCodeDepsAndSymbolSource(t *testing.T) {
	repoDir := t.TempDir()
	srcPath := filepath.Join(repoDir, "pkg", "core.go")
	if err := os.MkdirAll(filepath.Dir(srcPath), 0o755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	fileContent := strings.Join([]string{
		"package pkg",
		"",
		"import \"fmt\"",
		"",
		"// Save persists an item.",
		"func Save(id string) {",
		"\tfmt.Println(id)",
		"}",
		"",
		"func deadHelper() {}",
		"",
	}, "\n")
	if err := os.WriteFile(srcPath, []byte(fileContent), 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	g := graph.New()
	fCore := graph.Node{Kind: graph.KindFile, Name: "core.go", File: "pkg/core.go", StartLine: 1}
	fCaller := graph.Node{Kind: graph.KindFile, Name: "caller.go", File: "pkg/caller.go", StartLine: 1}
	fnSave := graph.Node{Kind: graph.KindFunction, Name: "Save", QName: "pkg::Save", File: "pkg/core.go", StartLine: 6, EndLine: 8, Exported: true}
	fnDead := graph.Node{Kind: graph.KindFunction, Name: "deadHelper", QName: "pkg::deadHelper", File: "pkg/core.go", StartLine: 10, EndLine: 10}
	for _, n := range []graph.Node{fCore, fCaller, fnSave, fnDead} {
		if _, err := g.AddNode(n); err != nil {
			t.Fatalf("AddNode failed: %v", err)
		}
	}
	_ = g.AddEdge(graph.Edge{
		Source: graph.ComputeNodeUID(fCaller),
		Target: graph.ComputeNodeUID(fCore),
		Kind:   graph.EdgeImports,
		Tier:   graph.TierStructural,
		Label:  "pkg/core",
	})

	h := mcp.NewHandler(g, mcp.FormatterConfig{
		RepoRoot:       repoDir,
		RepoName:       "sample",
		FixedTimestamp: "2026-12-06T00:00:00Z",
	})

	callTool := func(name, rawArgs string) mcp.FormattedResponse {
		t.Helper()
		b, err := h.HandleCall(context.Background(), name, json.RawMessage(rawArgs))
		if err != nil {
			t.Fatalf("%s failed: %v", name, err)
		}
		var out mcp.FormattedResponse
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("Unmarshal(%s) failed: %v", name, err)
		}
		return out
	}

	// 1. find_dead_code
	dc := callTool("find_dead_code", `{}`)
	if dc.Returned != 1 || !strings.Contains(dc.Summary, "1") {
		t.Fatalf("find_dead_code unexpected: %+v", dc)
	}

	// 2. get_dependencies
	deps := callTool("get_dependencies", `{"target":"pkg/core.go","direction":"importers"}`)
	if deps.Returned != 1 {
		t.Fatalf("get_dependencies unexpected: %+v", deps)
	}

	// 3. get_symbol_source with context_lines=1
	srcResp := callTool("get_symbol_source", `{"symbol":"pkg::Save","context_lines":1}`)
	if srcResp.Returned != 5 { // lines 5..9 inclusive
		t.Fatalf("get_symbol_source expected 5 lines with context_lines=1, got %+v", srcResp)
	}
	dataMap, _ := srcResp.Data.(map[string]any)
	srcText, _ := dataMap["source"].(string)
	if !strings.Contains(srcText, "func Save(id string)") || !strings.Contains(srcText, "// Save persists an item.") {
		t.Fatalf("unexpected source slice: %q", srcText)
	}
}

func TestFindImplementationsAcrossLanguagesAndEdgeCases(t *testing.T) {
	writeAndIndex := func(t *testing.T, files map[string]string) (*mcp.Handler, string) {
		t.Helper()
		root := t.TempDir()
		for rel, content := range files {
			full := filepath.Join(root, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatalf("MkdirAll(%q) failed: %v", full, err)
			}
			if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
				t.Fatalf("WriteFile(%q) failed: %v", full, err)
			}
		}
		cfg := config.DefaultConfig()
		cfg.Workers = 2
		res, err := pipeline.IndexRepository(context.Background(), root, cfg, pipeline.IndexOptions{Force: true})
		if err != nil {
			t.Fatalf("IndexRepository failed: %v", err)
		}
		return mcp.NewHandler(res.Graph, mcp.FormatterConfig{
			RepoRoot:       root,
			RepoName:       "polyglot-impls",
			FixedTimestamp: "2027-01-02T00:00:00Z",
		}), root
	}

	type implPayload struct {
		Found           bool `json:"found"`
		Ambiguous       bool `json:"ambiguous"`
		IsMethod        bool `json:"is_method"`
		Transitive      bool `json:"transitive"`
		MaxDepth        int  `json:"max_depth"`
		CertainCount    int  `json:"certain_count"`
		LikelyCount     int  `json:"likely_count"`
		Implementations []struct {
			Symbol struct {
				Name  string `json:"name"`
				QName string `json:"qualified_name"`
			} `json:"symbol"`
			OwnerType *struct {
				QName string `json:"qualified_name"`
			} `json:"owner_type"`
			Depth           int     `json:"depth"`
			Direct          bool    `json:"direct"`
			Relation        string  `json:"relation"`
			Tier            string  `json:"tier"`
			EffectiveTier   string  `json:"effective_tier"`
			Confidence      float32 `json:"confidence"`
			ConfidenceLabel string  `json:"confidence_label"`
			Certain         bool    `json:"certain"`
		} `json:"implementations"`
	}

	callImpl := func(t *testing.T, h *mcp.Handler, argsJSON string) (mcp.FormattedResponse, implPayload) {
		t.Helper()
		raw, err := h.HandleCall(context.Background(), "find_implementations", json.RawMessage(argsJSON))
		if err != nil {
			t.Fatalf("find_implementations(%s) failed: %v", argsJSON, err)
		}
		var env mcp.FormattedResponse
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatalf("unmarshal response failed: %v\n%s", err, raw)
		}
		dataBytes, _ := json.Marshal(env.Data)
		var data implPayload
		if err := json.Unmarshal(dataBytes, &data); err != nil {
			t.Fatalf("unmarshal data failed: %v\n%s", err, dataBytes)
		}
		return env, data
	}

	collectNames := func(p implPayload) []string {
		out := make([]string, len(p.Implementations))
		for i, im := range p.Implementations {
			out[i] = im.Symbol.QName
		}
		return out
	}

	// 1. Go interfaces (direct struct + transitive embedded struct + method-level lookup + negative unrelated type)
	hGo, _ := writeAndIndex(t, map[string]string{
		"go.mod": "module example.com/impls\n\ngo 1.25\n",
		"store/store.go": `package store

type StorageBackend interface {
	Read(key string) string
}

type FileBackend struct{}

func (f *FileBackend) Read(key string) string { return key }

type CachedBackend struct {
	FileBackend
}

type UnrelatedWorker struct{}

func (u *UnrelatedWorker) Work() {}
`,
	})
	_, goTrans := callImpl(t, hGo, `{"symbol":"store::StorageBackend","transitive":true,"max_depth":3}`)
	goQNames := collectNames(goTrans)
	if !goTrans.Found || !slices.Contains(goQNames, "store::FileBackend") || !slices.Contains(goQNames, "store::CachedBackend") {
		t.Fatalf("Go find_implementations missing expected types: %+v", goQNames)
	}
	if slices.Contains(goQNames, "store::UnrelatedWorker") {
		t.Fatalf("Go find_implementations unexpectedly matched UnrelatedWorker: %+v", goQNames)
	}
	// Embedded Go structs also promote methods directly, so CachedBackend directly satisfies StorageBackend (depth 1).
	_, goDirect := callImpl(t, hGo, `{"symbol":"store::StorageBackend","transitive":false}`)
	goDirectQNames := collectNames(goDirect)
	if goDirect.Transitive || len(goDirectQNames) != 2 || !slices.Contains(goDirectQNames, "store::FileBackend") || !slices.Contains(goDirectQNames, "store::CachedBackend") {
		t.Fatalf("Go transitive=false expected [store::FileBackend store::CachedBackend], got %+v (data=%+v)", goDirectQNames, goDirect)
	}
	_, goMethod := callImpl(t, hGo, `{"symbol":"store::StorageBackend::Read"}`)
	if !goMethod.IsMethod || !slices.Contains(collectNames(goMethod), "store::FileBackend::Read") {
		t.Fatalf("Go method find_implementations unexpected: %+v", goMethod)
	}

	// 2. C# interfaces (direct IMPLEMENTS vs transitive INHERITS + negative standalone class)
	hCS, _ := writeAndIndex(t, map[string]string{
		"src/Storage.cs": `namespace App.Storage;
public interface IRepository { void Save(); }
public class BaseRepo : IRepository { public void Save() {} }
public class SqlRepo : BaseRepo {}
public class StandaloneService {}
`,
	})
	_, csDirect := callImpl(t, hCS, `{"symbol":"App.Storage::IRepository","transitive":false}`)
	if csDirect.Transitive || len(csDirect.Implementations) != 1 || csDirect.Implementations[0].Symbol.QName != "App.Storage::BaseRepo" {
		t.Fatalf("C# direct find_implementations unexpected: %+v", csDirect)
	}
	_, csRes := callImpl(t, hCS, `{"symbol":"App.Storage::IRepository","transitive":true}`)
	csQNames := collectNames(csRes)
	if !csRes.Found || !slices.Contains(csQNames, "App.Storage::BaseRepo") || !slices.Contains(csQNames, "App.Storage::SqlRepo") {
		t.Fatalf("C# find_implementations unexpected: %+v", csQNames)
	}
	if slices.Contains(csQNames, "App.Storage::StandaloneService") {
		t.Fatalf("C# find_implementations matched StandaloneService: %+v", csQNames)
	}

	// 3. Java interfaces (direct implements + transitive extends + negative unrelated class)
	hJava, _ := writeAndIndex(t, map[string]string{
		"com/acme/mw/Middleware.java": `package com.acme.mw;
public interface Middleware { void handle(); }
`,
		"com/acme/mw/BaseMiddleware.java": `package com.acme.mw;
public class BaseMiddleware implements Middleware { public void handle() {} }
`,
		"com/acme/mw/AuthMiddleware.java": `package com.acme.mw;
public class AuthMiddleware extends BaseMiddleware {}
`,
		"com/acme/mw/HealthCheck.java": `package com.acme.mw;
public class HealthCheck {}
`,
	})
	_, javaRes := callImpl(t, hJava, `{"symbol":"com.acme.mw::Middleware"}`)
	javaQNames := collectNames(javaRes)
	if !javaRes.Found || !slices.Contains(javaQNames, "com.acme.mw::BaseMiddleware") || !slices.Contains(javaQNames, "com.acme.mw::AuthMiddleware") {
		t.Fatalf("Java find_implementations unexpected: %+v", javaQNames)
	}
	if slices.Contains(javaQNames, "com.acme.mw::HealthCheck") {
		t.Fatalf("Java find_implementations matched HealthCheck: %+v", javaQNames)
	}

	// 4. Rust traits (cross-module trait super-bound + impl Trait for Struct + negative unconnected struct)
	hRust, _ := writeAndIndex(t, map[string]string{
		"src/lib.rs": "pub mod traits;\npub mod worker;\n",
		"src/traits.rs": `pub trait BaseTrait {}
pub trait Middleware: BaseTrait {
    fn call(&self);
}
`,
		"src/worker.rs": `use crate::traits::Middleware;

pub struct LoggingMiddleware;
impl Middleware for LoggingMiddleware {
    fn call(&self) {}
}

pub struct IdleStruct;
`,
	})
	_, rsDirect := callImpl(t, hRust, `{"symbol":"src::traits::Middleware","transitive":false}`)
	if !rsDirect.Found || !slices.Contains(collectNames(rsDirect), "src::worker::LoggingMiddleware") {
		t.Fatalf("Rust trait find_implementations unexpected: %+v", collectNames(rsDirect))
	}
	_, rsTrans := callImpl(t, hRust, `{"symbol":"src::traits::BaseTrait","transitive":true}`)
	rsTransNames := collectNames(rsTrans)
	if !slices.Contains(rsTransNames, "src::traits::Middleware") || !slices.Contains(rsTransNames, "src::worker::LoggingMiddleware") {
		t.Fatalf("Rust transitive BaseTrait implementers unexpected: %+v", rsTransNames)
	}
	if slices.Contains(rsTransNames, "src::worker::IdleStruct") {
		t.Fatalf("Rust find_implementations matched IdleStruct: %+v", rsTransNames)
	}

	// 5. Ruby module mixins (KindModule resolved cleanly + subclass inheritance + negative plain class)
	hRuby, _ := writeAndIndex(t, map[string]string{
		"app/models/auditable.rb": `module Billing
  module Auditable
    def record_audit
    end
  end

  class BaseRecord
    include Auditable
  end

  class Invoice < BaseRecord
  end

  class Standalone
  end
end
`,
	})
	_, rbDirect := callImpl(t, hRuby, `{"symbol":"app/models::Billing::Auditable","transitive":false}`)
	if !rbDirect.Found || !slices.Contains(collectNames(rbDirect), "app/models::Billing::BaseRecord") {
		t.Fatalf("Ruby direct mixin find_implementations unexpected: %+v", rbDirect)
	}
	_, rbTrans := callImpl(t, hRuby, `{"symbol":"Auditable","transitive":true}`)
	rbTransNames := collectNames(rbTrans)
	if !slices.Contains(rbTransNames, "app/models::Billing::BaseRecord") || !slices.Contains(rbTransNames, "app/models::Billing::Invoice") {
		t.Fatalf("Ruby transitive mixin find_implementations unexpected: %+v", rbTransNames)
	}
	if slices.Contains(rbTransNames, "app/models::Billing::Standalone") {
		t.Fatalf("Ruby find_implementations matched Standalone: %+v", rbTransNames)
	}

	// 6. Negative & confidence-filtering checks
	// 6a. Non-existent symbol
	missingEnv, missingData := callImpl(t, hGo, `{"symbol":"DoesNotExist"}`)
	if missingEnv.Returned != 0 || missingData.Found {
		t.Fatalf("expected found=false for missing symbol, got env=%+v data=%+v", missingEnv, missingData)
	}
	// 6b. Existing symbol with zero implementers
	emptyEnv, emptyData := callImpl(t, hGo, `{"symbol":"store::UnrelatedWorker"}`)
	if !emptyData.Found || emptyEnv.Returned != 0 || len(emptyData.Implementations) != 0 {
		t.Fatalf("expected found=true with 0 implementers for UnrelatedWorker, got env=%+v data=%+v", emptyEnv, emptyData)
	}
	// 6c. Empty symbol / unknown argument errors
	if _, err := hGo.HandleCall(context.Background(), "find_implementations", json.RawMessage(`{"symbol":""}`)); !errors.Is(err, mcp.ErrInvalidArgs) {
		t.Fatalf("expected ErrInvalidArgs for empty symbol, got %v", err)
	}
	if _, err := hGo.HandleCall(context.Background(), "find_implementations", json.RawMessage(`{"symbol":"StorageBackend","bogus":1}`)); !errors.Is(err, mcp.ErrInvalidArgs) {
		t.Fatalf("expected ErrInvalidArgs for unknown param, got %v", err)
	}

	// 6d. Confidence tiers and ambiguity handling on synthetic graph
	gSyn := graph.New()
	nIfaceA := graph.Node{Kind: graph.KindInterface, Name: "Runner", QName: "a::Runner", File: "a.go", StartLine: 1, Language: "go"}
	nIfaceB := graph.Node{Kind: graph.KindInterface, Name: "Runner", QName: "b::Runner", File: "b.go", StartLine: 1, Language: "go"}
	nImplStruct := graph.Node{Kind: graph.KindStruct, Name: "FastRunner", QName: "a::FastRunner", File: "a.go", StartLine: 5, Language: "go"}
	nImplPkg := graph.Node{Kind: graph.KindStruct, Name: "LocalRunner", QName: "a::LocalRunner", File: "a.go", StartLine: 10, Language: "go"}
	for _, n := range []graph.Node{nIfaceA, nIfaceB, nImplStruct, nImplPkg} {
		if _, err := gSyn.AddNode(n); err != nil {
			t.Fatalf("AddNode failed: %v", err)
		}
	}
	_ = gSyn.AddEdge(graph.Edge{Source: graph.ComputeNodeUID(nImplStruct), Target: graph.ComputeNodeUID(nIfaceA), Kind: graph.EdgeImplements, Tier: graph.TierStructural})
	_ = gSyn.AddEdge(graph.Edge{Source: graph.ComputeNodeUID(nImplPkg), Target: graph.ComputeNodeUID(nIfaceA), Kind: graph.EdgeImplements, Tier: graph.TierSamePackage})

	hSyn := mcp.NewHandler(gSyn, mcp.FormatterConfig{RepoName: "syn", FixedTimestamp: "2027-01-02T00:00:00Z"})
	ambigEnv, ambigData := callImpl(t, hSyn, `{"symbol":"Runner"}`)
	if ambigData.Found || !ambigData.Ambiguous || ambigEnv.Returned != 2 {
		t.Fatalf("expected ambiguous=true with 2 candidates, got env=%+v data=%+v", ambigEnv, ambigData)
	}
	disambigEnv, disambigData := callImpl(t, hSyn, `{"symbol":"Runner","file":"a.go","limit":1}`)
	if !disambigData.Found || !disambigEnv.Truncated || disambigEnv.Total != 2 || disambigEnv.Returned != 1 || disambigData.Implementations[0].Symbol.QName != "a::FastRunner" || disambigData.Implementations[0].Confidence != 1.0 {
		t.Fatalf("expected truncated disambiguated top implementer a::FastRunner, got env=%+v data=%+v", disambigEnv, disambigData)
	}
}
