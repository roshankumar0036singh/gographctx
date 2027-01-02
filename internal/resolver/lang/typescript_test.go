package lang_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/graph"
	"github.com/roshankumar0036singh/gographctx/internal/parser"
	parserlang "github.com/roshankumar0036singh/gographctx/internal/parser/lang"
	"github.com/roshankumar0036singh/gographctx/internal/parser/treesitter"
	"github.com/roshankumar0036singh/gographctx/internal/resolver"
	resolverlang "github.com/roshankumar0036singh/gographctx/internal/resolver/lang"
)

func TestParseTSConfigAndPackageJSON(t *testing.T) {
	dir := t.TempDir()
	tsconfig := `{
  // Base TypeScript config with trailing commas
  "compilerOptions": {
    "baseUrl": "./src",
    "paths": {
      "@core/*": ["core/*"],
      "@ui": ["components/index.ts"],
    },
  },
}`
	if err := os.WriteFile(filepath.Join(dir, "tsconfig.json"), []byte(tsconfig), 0o600); err != nil {
		t.Fatalf("WriteFile tsconfig.json failed: %v", err)
	}
	cfg, err := resolverlang.ParseTSConfig(dir)
	if err != nil {
		t.Fatalf("ParseTSConfig failed: %v", err)
	}
	if cfg.BaseURL != "src" {
		t.Fatalf("expected BaseURL=src, got %q", cfg.BaseURL)
	}
	if len(cfg.Paths["@core/*"]) != 1 || cfg.Paths["@core/*"][0] != "core/*" {
		t.Fatalf("unexpected paths: %+v", cfg.Paths)
	}

	pkgJSON := `{
  "name": "acme-kit",
  "main": "./dist/index.cjs",
  "exports": {
    ".": {
      "import": "./dist/index.mjs",
      "default": "./dist/index.cjs"
    },
    "./format": "./dist/format.js"
  }
}`
	pkgPath := filepath.Join(dir, "package.json")
	if err := os.WriteFile(pkgPath, []byte(pkgJSON), 0o600); err != nil {
		t.Fatalf("WriteFile package.json failed: %v", err)
	}
	pkg, err := resolverlang.ParsePackageJSON(pkgPath)
	if err != nil {
		t.Fatalf("ParsePackageJSON failed: %v", err)
	}
	if pkg.Exports["."] != "./dist/index.mjs" || pkg.Exports["./format"] != "./dist/format.js" {
		t.Fatalf("unexpected package exports: %+v", pkg.Exports)
	}

	// Ensure unclosed /* comment at EOF does not fail or panic.
	unclosedDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(unclosedDir, "tsconfig.json"), []byte(`{"compilerOptions":{"baseUrl":"src"}} /* unclosed`), 0o600); err != nil {
		t.Fatalf("WriteFile unclosed tsconfig failed: %v", err)
	}
	uCfg, err := resolverlang.ParseTSConfig(unclosedDir)
	if err != nil || uCfg.BaseURL != "src" {
		t.Fatalf("ParseTSConfig unclosed comment = %+v, err=%v", uCfg, err)
	}
}

func TestTypeScriptAndJSXResolverEndToEnd(t *testing.T) {
	repoDir := t.TempDir()
	tsconfig := `{
  "compilerOptions": {
    "baseUrl": ".",
    "paths": {
      "@core/*": ["src/core/*"],
      "@components": ["src/components/index.ts"]
    }
  }
}`
	if err := os.WriteFile(filepath.Join(repoDir, "tsconfig.json"), []byte(tsconfig), 0o600); err != nil {
		t.Fatalf("WriteFile tsconfig.json failed: %v", err)
	}
	nmDir := filepath.Join(repoDir, "node_modules", "acme-logger")
	if err := os.MkdirAll(nmDir, 0o755); err != nil {
		t.Fatalf("MkdirAll node_modules failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(nmDir, "package.json"), []byte(`{"name":"acme-logger","main":"./index.js"}`), 0o600); err != nil {
		t.Fatalf("WriteFile node_modules package.json failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(nmDir, "index.js"), []byte(`export function info(msg) { return msg; }`), 0o600); err != nil {
		t.Fatalf("WriteFile node_modules index.js failed: %v", err)
	}

	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	defer mgr.Close()

	reg := parser.NewRegistry()
	if _, err := parserlang.RegisterTypeScript(reg, mgr); err != nil {
		t.Fatalf("RegisterTypeScript failed: %v", err)
	}
	if _, err := parserlang.RegisterTSX(reg, mgr); err != nil {
		t.Fatalf("RegisterTSX failed: %v", err)
	}
	if _, err := parserlang.RegisterJavaScript(reg, mgr); err != nil {
		t.Fatalf("RegisterJavaScript failed: %v", err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatalf("NewCoordinator failed: %v", err)
	}

	batch, err := coord.ParseFiles(context.Background(), []parser.FileInput{
		{
			Path: "src/core/base.ts",
			Source: []byte(`export class BaseRepo {
  connect(): string {
    return "connected";
  }
}
`),
		},
		{
			Path: "src/core/store.ts",
			Source: []byte(`import { BaseRepo } from "./base";

export class OrderStore extends BaseRepo {
  save(id: string): string {
    return this.connect();
  }
}
`),
		},
		{
			Path: "src/core/index.ts",
			Source: []byte(`export { OrderStore as RepoStore } from "./store";
`),
		},
		{
			Path: "src/utils/format.js",
			Source: []byte(`function cleanId(raw) {
  return raw.trim();
}
module.exports = { cleanId };
`),
		},
		{
			Path: "src/components/Banner.tsx",
			Source: []byte(`export function Banner() {
  return null;
}
`),
		},
		{
			Path: "src/components/index.ts",
			Source: []byte(`export * from "./Banner";
`),
		},
		{
			Path: "src/app.tsx",
			Source: []byte(`import { info } from "acme-logger";
import { RepoStore } from "@core/index";
import * as UI from "@components";
import { Banner } from "@components";
const fmt = require("./utils/format");

function localAudit(id: string): void {
  info(id);
}

export class OrderPage {
  private readonly store: RepoStore;

  constructor(store: RepoStore) {
    this.store = store;
  }

  renderOrder(id: string): string {
    const clean = fmt.cleanId(id);
    localAudit(clean);
    <Banner />;
    <UI.Banner />;
    const adHoc = new RepoStore();
    return adHoc.save(clean) + this.store.save(clean);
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
	resReg.MustRegister(resolverlang.NewTypeScriptResolver())
	resReg.MustRegister(resolverlang.NewTSXResolver())
	resReg.MustRegister(resolverlang.NewJavaScriptResolver())

	resByFile := make(map[string]*resolver.FileResolution, len(batch.Files))
	g.View(func(view *graph.ReadView) {
		rc := &resolver.ResolutionContext{
			View:      view,
			NameIndex: batch.NameIndex,
			RepoRoot:  repoDir,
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

	appRes := resByFile["src/app.tsx"]
	if appRes == nil {
		t.Fatalf("missing resolution for src/app.tsx")
	}

	// Verify node_modules resolution in Imports (TargetFile set & IsExternal=true).
	var sawNodeMod bool
	for _, imp := range appRes.Imports {
		if imp.ImportPath == "acme-logger" {
			if !imp.IsExternal || imp.TargetFile != "node_modules/acme-logger/index.js" {
				t.Fatalf("expected node_modules/acme-logger/index.js external import, got %+v", imp)
			}
			sawNodeMod = true
		}
	}
	if !sawNodeMod {
		t.Fatalf("missing acme-logger import in app.tsx: %+v", appRes.Imports)
	}

	hasResolved := func(fr *resolver.FileResolution, targetQName string, tier graph.ResolutionTier) bool {
		for _, rcCall := range fr.Resolved {
			if rcCall.TargetQName == targetQName && rcCall.Tier == tier {
				return true
			}
		}
		return false
	}

	checks := []struct {
		target string
		tier   graph.ResolutionTier
		desc   string
	}{
		{"src/utils/format::cleanId", resolver.TierQualifiedImport, "CommonJS require fmt.cleanId()"},
		{"src/app::localAudit", resolver.TierLocal, "same-file localAudit()"},
		{"src/components/Banner::Banner", resolver.TierQualifiedImport, "JSX <Banner /> via barrel export *"},
		{"src/core/store::OrderStore", resolver.TierQualifiedImport, "new RepoStore() via @core/index barrel re-export"},
		{"src/core/store::OrderStore::save", resolver.TierReceiverType, "adHoc.save() / this.store.save()"},
	}
	for _, chk := range checks {
		if !hasResolved(appRes, chk.target, chk.tier) {
			t.Errorf("app.tsx missing %s (%s @ tier %s); resolved=%+v unresolved=%+v",
				chk.desc, chk.target, chk.tier, appRes.Resolved, appRes.Unresolved)
		}
	}

	// Verify inherited `this.connect()` in src/core/store.ts -> BaseRepo::connect.
	storeRes := resByFile["src/core/store.ts"]
	if !hasResolved(storeRes, "src/core/base::BaseRepo::connect", resolver.TierSelf) {
		t.Fatalf("store.ts expected TierSelf inherited BaseRepo::connect, got resolved=%+v", storeRes.Resolved)
	}

	// Verify node_modules `info(id)` classified as CallStatusExternal.
	var sawExtInfo bool
	for _, uc := range appRes.Unresolved {
		if uc.CalleeExpr == "info" && uc.Status == graph.CallStatusExternal {
			sawExtInfo = true
		}
	}
	if !sawExtInfo {
		t.Fatalf("expected external call classification for info(id); unresolved=%+v", appRes.Unresolved)
	}
}

func TestJSIdiomaticCommonJSResolutionAbove85(t *testing.T) {
	files := map[string]string{
		"index.js": `
module.exports = require('./lib/app');
`,
		"lib/app.js": `
const proto = require('./proto');
const mixin = require('merge-descriptors');

exports = module.exports = createApp;

function createApp() {
	const app = function() {};
	mixin(app, proto, false);
	app.init();
	return app;
}
`,
		"lib/proto.js": `
const path = require('node:path');
const join = path.join;
const res = exports = module.exports = {};

res.init = function init() {
	const self = this;
	self.configure('views');
	return join('a', 'b');
};

res.set = res.header = function header(k, v) {
	return k;
};

res.configure = function configure(key) {
	this.set(key, true);
};
`,
		"test/app.test.js": `
const express = require('..');
const assert = require('node:assert');

describe('app', function() {
	function helper() {
		const app = express();
		app.configure('env');
		app.set('x', 'y');
	}
	it('works', function() {
		helper();
		assert.ok(true);
	});
});
`,
	}

	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	defer mgr.Close()

	reg := parser.NewRegistry()
	if _, err := parserlang.RegisterJavaScript(reg, mgr); err != nil {
		t.Fatalf("RegisterJavaScript failed: %v", err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatalf("NewCoordinator failed: %v", err)
	}
	var inputs []parser.FileInput
	for p, src := range files {
		inputs = append(inputs, parser.FileInput{Path: p, Source: []byte(src)})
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
	resReg.MustRegister(resolverlang.NewJavaScriptResolver())

	var totalResolved, totalUnresolved int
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
			totalResolved += len(fr.Resolved)
			for _, u := range fr.Unresolved {
				if u.Status != graph.CallStatusExternal {
					totalUnresolved++
				}
			}
		}
	})
	cov := float64(totalResolved) / float64(totalResolved+totalUnresolved)
	if cov < 0.85 {
		t.Fatalf("expected JS resolution coverage >= 0.85, got %.4f (resolved=%d, unresolved=%d)", cov, totalResolved, totalUnresolved)
	}
}

func TestJSJSDocCrossFileResolution(t *testing.T) {
	files := map[string]string{
		"lib/store.js": `
export class OrderStore {
	save(id) {
		return id;
	}
}
`,
		"lib/handler.js": `
import { OrderStore } from './store.js';

/**
 * @param {OrderStore} store
 * @param {String} rawId
 */
export function handleOrder(store, rawId) {
	const trimmed = rawId.trim();
	/** @type {OrderStore} */
	const backup = getBackupStore();
	backup.save(trimmed);
	return store.save(trimmed);
}
`,
	}

	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	defer mgr.Close()

	reg := parser.NewRegistry()
	if _, err := parserlang.RegisterJavaScript(reg, mgr); err != nil {
		t.Fatalf("RegisterJavaScript failed: %v", err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatalf("NewCoordinator failed: %v", err)
	}
	var inputs []parser.FileInput
	for p, src := range files {
		inputs = append(inputs, parser.FileInput{Path: p, Source: []byte(src)})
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
	resReg.MustRegister(resolverlang.NewJavaScriptResolver())

	var saveCalls int
	var unresNonExt int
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
				if rcCall.TargetQName == "lib/store::OrderStore::save" {
					saveCalls++
				}
			}
			for _, uc := range fr.Unresolved {
				if uc.Status != graph.CallStatusExternal {
					unresNonExt++
				}
			}
		}
	})
	if saveCalls != 2 {
		t.Fatalf("expected 2 resolved save() calls via JSDoc @param + @type, got %d", saveCalls)
	}
	// Only getBackupStore() is unresolved (external/unknown helper); rawId.trim() must be external.
	if unresNonExt != 1 {
		t.Fatalf("expected 1 non-external unresolved call (getBackupStore), got %d", unresNonExt)
	}
}

func runTSFilesTestHelper(t *testing.T, repoDir string, files map[string]string) (*graph.Graph, map[string]*resolver.FileResolution) {
	t.Helper()

	var inputs []parser.FileInput
	for rel, src := range files {
		full := filepath.Join(repoDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("MkdirAll(%q) failed: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(src), 0o600); err != nil {
			t.Fatalf("WriteFile(%q) failed: %v", rel, err)
		}
		inputs = append(inputs, parser.FileInput{
			Path:   rel,
			Source: []byte(src),
		})
	}

	mgr, err := treesitter.NewManager()
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	defer mgr.Close()

	reg := parser.NewRegistry()
	if _, err := parserlang.RegisterTypeScript(reg, mgr); err != nil {
		t.Fatalf("RegisterTypeScript failed: %v", err)
	}
	if _, err := parserlang.RegisterTSX(reg, mgr); err != nil {
		t.Fatalf("RegisterTSX failed: %v", err)
	}
	if _, err := parserlang.RegisterJavaScript(reg, mgr); err != nil {
		t.Fatalf("RegisterJavaScript failed: %v", err)
	}
	coord, err := parser.NewCoordinator(reg, parser.CoordinatorConfig{DeterministicSort: true})
	if err != nil {
		t.Fatalf("NewCoordinator failed: %v", err)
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
	resReg.MustRegister(resolverlang.NewTypeScriptResolver())
	resReg.MustRegister(resolverlang.NewTSXResolver())
	resReg.MustRegister(resolverlang.NewJavaScriptResolver())

	resByFile := make(map[string]*resolver.FileResolution, len(batch.Files))
	g.View(func(view *graph.ReadView) {
		rc := &resolver.ResolutionContext{
			View:      view,
			NameIndex: batch.NameIndex,
			RepoRoot:  repoDir,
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

	return g, resByFile
}

func assertResolvedTarget(t *testing.T, fr *resolver.FileResolution, desc, targetQName string) {
	t.Helper()
	for _, rc := range fr.Resolved {
		if rc.TargetQName == targetQName {
			return
		}
	}
	t.Fatalf("missing resolved call %q -> %q in %s (resolved=%+v, unresolved=%+v)", desc, targetQName, fr.Path, fr.Resolved, fr.Unresolved)
}

func assertExternalCall(t *testing.T, fr *resolver.FileResolution, calleeExpr string) {
	t.Helper()
	for _, uc := range fr.Unresolved {
		if uc.CalleeExpr == calleeExpr {
			if uc.Status != graph.CallStatusExternal {
				t.Fatalf("expected call %q in %s to be external, got status=%s reason=%s", calleeExpr, fr.Path, uc.Status, uc.Reason)
			}
			return
		}
	}
	t.Fatalf("expected external unresolved call %q in %s, not found (unresolved=%+v, resolved=%+v)", calleeExpr, fr.Path, fr.Unresolved, fr.Resolved)
}

func TestTSMonorepoWorkspacesExportsAndCustomConditions(t *testing.T) {
	repoDir := t.TempDir()

	writeFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(repoDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("MkdirAll(%q) failed: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("WriteFile(%q) failed: %v", rel, err)
		}
	}

	writeFile("package.json", `{
  "name": "monorepo",
  "workspaces": ["packages/*"]
}`)
	writeFile("tsconfig.json", `{
  "compilerOptions": {
    "customConditions": ["@acme/source"]
  }
}`)
	writeFile("packages/core/package.json", `{
  "name": "@acme/core",
  "exports": {
    ".": {
      "@acme/source": "./src/index.ts",
      "default": "./dist/index.js"
    },
    "./mini": {
      "@acme/source": "./src/mini/index.ts",
      "default": "./dist/mini/index.js"
    },
    "./locales/*": {
      "@acme/source": "./src/locales/*.ts",
      "default": "./dist/locales/*.js"
    }
  }
}`)

	_, resByFile := runTSFilesTestHelper(t, repoDir, map[string]string{
		"packages/core/src/util.ts": `export function assertEqual<A, B>(a: A, b: B): boolean {
  return a === (b as unknown as A);
}
`,
		"packages/core/src/schemas.ts": `export function createString(): string {
  return "s";
}
`,
		"packages/core/src/external.ts": `export * as util from "./util";
export { createString as string } from "./schemas";
`,
		"packages/core/src/index.ts": `import * as z from "./external";
export { z };
export default z;
`,
		"packages/core/src/mini/index.ts": `export function miniNumber(): number {
  return 42;
}
`,
		"packages/core/src/locales/en.ts": `export function getLocale(): string {
  return "en";
}
`,
		"packages/app/src/main.ts": `import zDefault, { z } from "@acme/core";
import * as mini from "@acme/core/mini";
import { getLocale } from "@acme/core/locales/en";

export function run(): void {
  z.string();
  zDefault.util.assertEqual(1, 1);
  mini.miniNumber();
  getLocale();
}
`,
	})

	mainRes := resByFile["packages/app/src/main.ts"]
	if mainRes == nil {
		t.Fatalf("missing resolution for packages/app/src/main.ts")
	}

	expectedTargets := map[string]string{
		"@acme/core":            "packages/core/src/index.ts",
		"@acme/core/mini":       "packages/core/src/mini/index.ts",
		"@acme/core/locales/en": "packages/core/src/locales/en.ts",
	}
	seen := map[string]bool{}
	for _, imp := range mainRes.Imports {
		want, ok := expectedTargets[imp.ImportPath]
		if !ok {
			continue
		}
		if imp.IsExternal {
			t.Fatalf("expected workspace import %q to be internal (IsExternal=false), got %+v", imp.ImportPath, imp)
		}
		if imp.TargetFile != want {
			t.Fatalf("expected import %q -> %q, got %q", imp.ImportPath, want, imp.TargetFile)
		}
		seen[imp.ImportPath] = true
	}
	if len(seen) != len(expectedTargets) {
		t.Fatalf("missing expected workspace imports: seen=%+v all=%+v", seen, mainRes.Imports)
	}

	assertResolvedTarget(t, mainRes, "z.string", "packages/core/src/schemas::createString")
	assertResolvedTarget(t, mainRes, "zDefault.util.assertEqual", "packages/core/src/util::assertEqual")
	assertResolvedTarget(t, mainRes, "mini.miniNumber", "packages/core/src/mini/index::miniNumber")
	assertResolvedTarget(t, mainRes, "getLocale", "packages/core/src/locales/en::getLocale")
}

func TestTSZodPatternsNamespaceClassFieldsFluentAndCallbacks(t *testing.T) {
	repoDir := t.TempDir()

	_, resByFile := runTSFilesTestHelper(t, repoDir, map[string]string{
		"src/errorUtil.ts": `export namespace errorUtil {
  export function toString(msg?: unknown): string {
    return String(msg ?? "");
  }
}
`,
		"src/doc.ts": `export class Doc {
  write(text: string): void {}
  indented(cb: (d: Doc) => void): void {
    cb(this);
  }
}
`,
		"src/core.ts": `export interface $constructor<T> {
  new (...args: unknown[]): T;
  init(inst: T, def: Record<string, unknown>): void;
}

export function $constructor<T>(name: string, initializer: (inst: T, def: Record<string, unknown>) => void): $constructor<T> {
  function init(inst: T, def: Record<string, unknown>): void {
    initializer(inst, def);
  }
  return { init } as unknown as $constructor<T>;
}
`,
		"src/schemas.ts": `import { $constructor } from "./core";

export interface Issue {
  maximum: number;
}

export interface Context {
  addIssue(msg: string): void;
}

export class ZodType {
  min(n: number): this {
    return this;
  }
  default(val: string): this;
  default(val: () => string): this;
  default(val: string | (() => string)): this {
    return this;
  }
  parse(input: unknown): string {
    return String(input);
  }
}

export class ZodString extends ZodType {
  static create = (): ZodString => {
    return new ZodString();
  };
}

export const stringType = ZodString.create;

export interface ZodDate {
  check(fn: () => void): void;
}

export const ZodDate: $constructor<ZodDate> = $constructor<ZodDate>("ZodDate", (inst, def) => {
  inst.check(() => {});
});

export function preprocess(fn: (val: unknown, ctx: Context) => unknown): void {}

export function setErrorMap(cb: (issue: Issue) => string): void {}

export function string(): ZodString {
  return stringType();
}
`,
		"src/consumer.ts": `import { errorUtil } from "./errorUtil";
import { Doc } from "./doc";
import { string, preprocess, setErrorMap } from "./schemas";

export function testAll(): void {
  errorUtil.toString("oops");

  const doc = new Doc();
  doc.indented((d) => {
    d.write("line");
  });

  string().min(3).default("abc").parse(123);

  preprocess((val, ctx) => {
    ctx.addIssue("invalid");
    return val;
  });

  setErrorMap((issue) => {
    return issue.maximum.toString();
  });
}
`,
	})

	schemasRes := resByFile["src/schemas.ts"]
	if schemasRes == nil {
		t.Fatalf("missing resolution for src/schemas.ts")
	}
	assertResolvedTarget(t, schemasRes, "stringType", "src/schemas::ZodString::create")
	assertResolvedTarget(t, schemasRes, "inst.check", "src/schemas::ZodDate::check")

	consumerRes := resByFile["src/consumer.ts"]
	if consumerRes == nil {
		t.Fatalf("missing resolution for src/consumer.ts")
	}
	assertResolvedTarget(t, consumerRes, "errorUtil.toString", "src/errorUtil::errorUtil::toString")
	assertResolvedTarget(t, consumerRes, "d.write", "src/doc::Doc::write")
	assertResolvedTarget(t, consumerRes, "string().min", "src/schemas::ZodType::min")
	assertResolvedTarget(t, consumerRes, `string().min(3).default`, "src/schemas::ZodType::default")
	assertResolvedTarget(t, consumerRes, `string().min(3).default("abc").parse`, "src/schemas::ZodType::parse")
	assertResolvedTarget(t, consumerRes, "ctx.addIssue", "src/schemas::Context::addIssue")
	assertExternalCall(t, consumerRes, "issue.maximum.toString")
}

func TestTSExternalsRegexVitestWebBuiltinsAndArrays(t *testing.T) {
	repoDir := t.TempDir()

	_, resByFile := runTSFilesTestHelper(t, repoDir, map[string]string{
		"src/spec.ts": `import { expectTypeOf } from "vitest";

class Item {
  validate(): boolean {
    return true;
  }
}

export function checkAll(): void {
  /^[A-Z]/.test("Hello");
  expectTypeOf<string>().toEqualTypeOf("Hello");

  const f = new File([], "note.txt");
  f.text();

  const items: Item[] = [new Item()];
  const hit: Item | undefined = items.find((item) => item !== null);
  hit?.validate();
}
`,
	})

	specRes := resByFile["src/spec.ts"]
	if specRes == nil {
		t.Fatalf("missing resolution for src/spec.ts")
	}

	assertExternalCall(t, specRes, `/^[A-Z]/.test`)
	assertExternalCall(t, specRes, `expectTypeOf<string>().toEqualTypeOf`)
	assertExternalCall(t, specRes, `f.text`)
	assertExternalCall(t, specRes, `items.find`)
	assertResolvedTarget(t, specRes, "hit?.validate", "src/spec::Item::validate")
}

func TestJSExplicitCommonJSDefaultFactory(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"factory.js": "exports.other = function other() {};\nfunction createApp() { return 1; }\nmodule.exports = createApp;\n",
		"index.js":   "module.exports = require('./factory');\n",
		"app.js":     "const create = require('./index');\nfunction run() { create(); }\n",
	})
	assertResolvedTarget(t, results["app.js"], "create", "factory::createApp")
	for _, call := range results["app.js"].Resolved {
		if call.TargetQName == "factory::other" {
			t.Errorf("default import incorrectly resolves to named export %s", call.TargetQName)
		}
	}
}

func assertUnresolvedAtLine(t *testing.T, fr *resolver.FileResolution, desc string, line uint32, wantStatus graph.CallStatus) {
	t.Helper()
	if fr == nil {
		t.Fatalf("missing FileResolution for %s", desc)
	}
	wantCallee := desc
	if dot := strings.LastIndexByte(desc, '.'); dot >= 0 && dot < len(desc)-1 {
		wantCallee = desc[dot+1:]
	}
	for _, r := range fr.Resolved {
		if r.Line == line && strings.HasSuffix(r.LookupKey, "::"+wantCallee) {
			t.Fatalf("expected %s at line %d to be unresolved/status=%d, got resolved to %s", desc, line, wantStatus, r.TargetQName)
		}
	}
	for _, u := range fr.Unresolved {
		if u.Line == line && u.Status == wantStatus && u.CalleeExpr == desc {
			return
		}
	}
	t.Fatalf("expected %s at line %d with status=%d not found (unresolved=%+v)", desc, line, wantStatus, fr.Unresolved)
}

func assertResolvedAtLine(t *testing.T, fr *resolver.FileResolution, desc string, line uint32, targetQName string) {
	t.Helper()
	if fr == nil {
		t.Fatalf("missing FileResolution for %s", desc)
	}
	for _, r := range fr.Resolved {
		if r.Line == line && r.TargetQName == targetQName {
			return
		}
	}
	t.Fatalf("expected %s at line %d to resolve to %s (resolved=%+v)", desc, line, targetQName, fr.Resolved)
}

func TestJSCommonJSDefaultAssignmentAmbiguity(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"multiple.js": "function first() {}\nfunction second() {}\nmodule.exports = first;\nmodule.exports = second;\n",
		"replaced.js": "function first() {}\nmodule.exports = first;\nmodule.exports = {};\n",
		"unknown.js":  "exports.other = function other() {};\nmodule.exports = unknown;\n",
		"app.js":      "const a = require('./multiple');\nconst b = require('./replaced');\nconst c = require('./unknown');\nfunction run() {\n  a();\n  b();\n  c();\n}\n",
	})
	assertUnresolvedAtLine(t, results["app.js"], "a", 5, graph.CallStatusUnresolved)
	assertUnresolvedAtLine(t, results["app.js"], "b", 6, graph.CallStatusUnresolved)
	assertUnresolvedAtLine(t, results["app.js"], "c", 7, graph.CallStatusUnresolved)
}

func TestJSExternalReexportAliasAndCall(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"lib/express.js": "var Router = require('router');\nfunction createApp() {}\nexports = module.exports = createApp;\nexports.Router = Router;\n",
		"index.js":       "module.exports = require('./lib/express');\n",
		"test/router.js": "var express = require('../');\nvar Router = express.Router;\nfunction run() { var r = new Router(); r.use(); }\n",
	})
	assertExternalCall(t, results["test/router.js"], "Router")
	assertExternalCall(t, results["test/router.js"], "r.use")
}

func TestJSChainedVarModuleExportsFactoryInit(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"lib/proto.js":   "exports.use = function use(fn) {};\n",
		"lib/factory.js": "var proto = require('./proto');\nfunction createApp() { var app = function() {}; mixin(app, proto, false); return app; }\nexports = module.exports = createApp;\n",
		"app.js":         "var factory = require('./lib/factory');\nvar app = module.exports = factory();\napp.use();\n",
	})
	assertResolvedTarget(t, results["app.js"], "factory", "lib/factory::createApp")
	assertResolvedTarget(t, results["app.js"], "app.use", "lib/proto::use")
}

func TestJSMixinObjectLiteralAndObjectCreate(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"lib/proto.js":   "exports.use = function use(fn) {};\nexports.send = function send(body) {};\n",
		"lib/factory.js": "var proto = require('./proto');\nfunction createObj() { var app = {}; mixin(app, proto, false); return app; }\nfunction createChild() { return Object.create(proto); }\nfunction createProto() { var target = {}; Object.setPrototypeOf(target, proto); return target; }\nexports.createObj = createObj;\nexports.createChild = createChild;\nexports.createProto = createProto;\n",
		"app.js":         "var f = require('./lib/factory');\nvar a = f.createObj();\nvar b = f.createChild();\nvar c = f.createProto();\na.use();\nb.send();\nc.use();\n",
	})
	assertResolvedAtLine(t, results["app.js"], "a.use", 5, "lib/proto::use")
	assertResolvedAtLine(t, results["app.js"], "b.send", 6, "lib/proto::send")
	assertResolvedAtLine(t, results["app.js"], "c.use", 7, "lib/proto::use")
}

func TestJSLazyDefinePropertyGetterExternal(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"lib/app.js": "var Router = require('router');\nvar app = exports = module.exports = {};\napp.init = function init() {\n  var router = null;\n  Object.defineProperty(this, 'router', {\n    get: function getrouter() {\n      if (router === null) {\n        router = new Router();\n      }\n      return router;\n    }\n  });\n};\napp.use = function use(fn) { this.init(); var router = this.router; router.use(fn); };\napp.handle = function handle() { this.router.handle(); };\n",
	})
	assertExternalCall(t, results["lib/app.js"], "router.use")
	assertExternalCall(t, results["lib/app.js"], "this.router.handle")
}

func TestJSConstructorFuncAndReturnThisFluentChain(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"user.js":    "function User(name) { this.name = name; }\nvar u = new User('Tobi');\n",
		"lib/res.js": "exports.status = function status(code) { this.code = code; return this; };\nexports.send = function send(body) { return this; };\n",
		"app.js":     "var res = require('./lib/res');\nfunction run() { res.status(200).send('ok'); }\n",
	})
	assertResolvedTarget(t, results["user.js"], "User", "user::User")
	assertResolvedTarget(t, results["app.js"], "res.status", "lib/res::status")
	assertResolvedTarget(t, results["app.js"], "res.status(200).send", "lib/res::send")
}

func TestJSExternalMemberReexportAlias(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"lib/express.js": "var Router = require('router');\nexports.Route = Router.Route;\n",
		"index.js":       "module.exports = require('./lib/express');\n",
		"test/route.js":  "var express = require('../');\nvar Route = express.Route;\nfunction run() { var route = new Route('/foo'); route.all(); route.dispatch(); }\n",
	})
	assertExternalCall(t, results["test/route.js"], "Route")
	assertExternalCall(t, results["test/route.js"], "route.all")
	assertExternalCall(t, results["test/route.js"], "route.dispatch")
}

func TestJSHttpMiddlewareCallbackReqResAndNodeProto(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"lib/application.js": "exports.use = function use(fn) {};\n",
		"lib/request.js":     "var http = require('node:http');\nvar req = module.exports = Object.create(http.IncomingMessage.prototype);\nreq.is = function is(types) {};\n",
		"lib/response.js":    "var http = require('node:http');\nvar res = module.exports = Object.create(http.ServerResponse.prototype);\nres.send = function send(body) { return this; };\n",
		"lib/express.js":     "var mixin = require('merge-descriptors');\nvar proto = require('./application');\nfunction createApp() { var app = function() {}; mixin(app, proto, false); return app; }\nexports = module.exports = createApp;\n",
		"app.js":             "var express = require('./lib/express');\nvar app = express();\napp.use(function (req, res) { req.is('json'); res.send('ok'); res.end(); });\n",
	})
	assertResolvedTarget(t, results["app.js"], "req.is", "lib/request::is")
	assertResolvedTarget(t, results["app.js"], "res.send", "lib/response::send")
	assertExternalCall(t, results["app.js"], "res.end")
}

func TestJSExternalReturnPropagationFromThisAndLocal(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"lib/application.js": "var http = require('node:http');\nvar Router = require('router');\nvar app = exports = module.exports = {};\napp.init = function init() {\n  var router = null;\n  Object.defineProperty(this, 'router', {\n    get: function getrouter() {\n      if (router === null) {\n        router = new Router();\n      }\n      return router;\n    }\n  });\n};\napp.route = function route(path) { return this.router.route(path); };\napp.listen = function listen() { var server = http.createServer(this); return server.listen.apply(server, arguments); };\n",
		"lib/express.js":     "var mixin = require('merge-descriptors');\nvar proto = require('./application');\nfunction createApp() { var app = function() {}; mixin(app, proto, false); return app; }\nexports = module.exports = createApp;\n",
		"test/app.js":        "var express = require('../lib/express');\nfunction run() { var app = express(); var route = app.route('/foo'); route.all(); var srv = app.listen(0); srv.close(); }\n",
	})
	assertResolvedTarget(t, results["test/app.js"], "app.route", "lib/application::route")
	assertResolvedTarget(t, results["test/app.js"], "app.listen", "lib/application::listen")
	assertExternalCall(t, results["test/app.js"], "route.all")
	assertExternalCall(t, results["test/app.js"], "srv.close")
}

func TestJSDynamicHTTPMethodForEachAndThisApp(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"lib/utils.js":       "var { METHODS } = require('node:http');\nexports.methods = METHODS.map((m) => m.toLowerCase());\n",
		"lib/application.js": "var methods = require('./utils').methods;\nvar app = exports = module.exports = {};\napp.set = function set(k, v) {};\nmethods.forEach(function (method) {\n  app[method] = function (path) {\n    if (method === 'get' && arguments.length === 1) return this.set(path);\n    return this;\n  };\n});\napp.check = function check() { return this.get('env'); };\n",
		"lib/request.js":     "exports.host = function host() { return this.app.get('trust proxy'); };\n",
		"lib/response.js":    "exports.render = function render() { var app = this.app; return app.get('views'); };\n",
		"lib/express.js":     "var mixin = require('merge-descriptors');\nvar proto = require('./application');\nfunction createApp() { var app = function() {}; mixin(app, proto, false); return app; }\nexports = module.exports = createApp;\n",
		"test/app.js":        "var express = require('../lib/express');\nfunction run() {\n  var app = express();\n  app.get('/a');\n  app.post('/b');\n  app.nonExistent();\n}\n",
		"lib/limited.js":     "var obj = exports = module.exports = {};\n['get'].forEach(function (verb) {\n  obj[verb] = function () {};\n});\n",
		"test/limited.js":    "var lim = require('../lib/limited');\nfunction run() {\n  lim.get();\n  lim.post();\n}\n",
	})
	assertResolvedAtLine(t, results["test/app.js"], "app.get", 4, "lib/application::[method]")
	assertResolvedAtLine(t, results["test/app.js"], "app.post", 5, "lib/application::[method]")
	assertUnresolvedAtLine(t, results["test/app.js"], "app.nonExistent", 6, graph.CallStatusUnresolved)
	assertResolvedTarget(t, results["lib/application.js"], "this.get", "lib/application::[method]")
	assertResolvedTarget(t, results["lib/request.js"], "this.app.get", "lib/application::[method]")
	assertResolvedTarget(t, results["lib/response.js"], "app.get", "lib/application::[method]")
	assertResolvedAtLine(t, results["test/limited.js"], "lim.get", 3, "lib/limited::[method]")
	assertUnresolvedAtLine(t, results["test/limited.js"], "lim.post", 4, graph.CallStatusUnresolved)
}

func TestJSRouteChainedMiddlewareReqRes(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"lib/application.js": "var Router = require('router');\nvar app = exports = module.exports = {};\napp.route = function route(path) { return this.router.route(path); };\n",
		"lib/request.js":     "exports.is = function is(types) {};\n",
		"lib/response.js":    "exports.send = function send(body) { return this; };\nexports.render = function render(view) {};\n",
		"lib/express.js":     "var mixin = require('merge-descriptors');\nvar proto = require('./application');\nfunction createApp() { var app = function() {}; mixin(app, proto, false); return app; }\nexports = module.exports = createApp;\n",
		"test/route.js":      "var express = require('../lib/express');\nfunction run() { var app = express(); app.route('/foo').all(function(req, res, next) { req.is('json'); }).get(function(req, res) { res.send('ok'); }); var r = app.route('/bar'); r.post(function(req, res) { res.render('x'); }); }\n",
	})
	assertResolvedTarget(t, results["test/route.js"], "req.is", "lib/request::is")
	assertResolvedTarget(t, results["test/route.js"], "res.send", "lib/response::send")
	assertResolvedTarget(t, results["test/route.js"], "res.render", "lib/response::render")
}

func TestJSProtoExtResponseAndRequestScoped(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"lib/application.js": "exports.use = function use(fn) {};\n",
		"lib/request.js":     "exports.get = function get(k) {};\n",
		"lib/response.js":    "exports.send = function send(body) {};\n",
		"lib/express.js":     "var mixin = require('merge-descriptors');\nvar proto = require('./application');\nfunction createApp() { var app = function() {}; mixin(app, proto, false); return app; }\nexports = module.exports = createApp;\n",
		"test/ext.js":        "var express = require('../lib/express');\nfunction run() {\n  var app = express();\n  var app2 = express();\n  app.response.shout = function(str) { this.send(str); };\n  app.use(function(req, res) {\n    res.shout('hi');\n  });\n  app2.use(function(req, res) {\n    res.shout('nope');\n  });\n}\n",
		"test/other.js":      "var express = require('../lib/express');\nfunction run() { var app = express(); app.use(function(req, res) { res.shout('hi'); }); }\n",
	})
	assertResolvedAtLine(t, results["test/ext.js"], "this.send", 5, "lib/response::send")
	assertResolvedAtLine(t, results["test/ext.js"], "res.shout", 7, "test/ext::response::shout")
	assertUnresolvedAtLine(t, results["test/ext.js"], "res.shout", 10, graph.CallStatusUnresolved)
	for _, r := range results["test/other.js"].Resolved {
		if r.TargetQName == "test/ext::response::shout" {
			t.Fatalf("file-local proto-ext leaked into test/other.js: %+v", r)
		}
	}
}

func TestJSMochaDoneCallbackAndShadowingGuard(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"test/spec.js":     "describe('suite', function() {\n  it('works', function(done) {\n    done();\n  });\n  before(function(done) {\n    done();\n  });\n});\n",
		"test/outer.js":    "function run(done) {\n  it('works', function(done) {\n    done();\n  });\n  done();\n}\n",
		"test/shadowed.js": "function it(name, fn) {}\nit('local', function(done) {\n  done();\n});\n",
	})
	assertUnresolvedAtLine(t, results["test/spec.js"], "done", 3, graph.CallStatusExternal)
	assertUnresolvedAtLine(t, results["test/spec.js"], "done", 6, graph.CallStatusExternal)
	assertUnresolvedAtLine(t, results["test/outer.js"], "done", 3, graph.CallStatusExternal)
	assertUnresolvedAtLine(t, results["test/outer.js"], "done", 5, graph.CallStatusUnresolved)
	assertUnresolvedAtLine(t, results["test/shadowed.js"], "done", 3, graph.CallStatusUnresolved)
}

func TestJSHttpMiddlewareNextAndGuard(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"lib/application.js": "exports.use = function use(fn) {};\n",
		"lib/request.js":     "exports.get = function get(k) {};\n",
		"lib/response.js":    "exports.send = function send(body) {};\n",
		"lib/express.js":     "var mixin = require('merge-descriptors');\nvar proto = require('./application');\nfunction createApp() { var app = function() {}; mixin(app, proto, false); return app; }\nexports = module.exports = createApp;\n",
		"test/mw.js":         "var express = require('../lib/express');\nfunction run() {\n  var app = express();\n  app.use(function(req, res, next) {\n    next();\n  });\n  app.use(function(err, req, res, next) {\n    req.get('host');\n    res.send('err');\n    next(err);\n  });\n}\nfunction helper(a, b, next) {\n  next();\n}\n",
	})
	assertUnresolvedAtLine(t, results["test/mw.js"], "next", 5, graph.CallStatusExternal)
	assertResolvedAtLine(t, results["test/mw.js"], "req.get", 8, "lib/request::get")
	assertResolvedAtLine(t, results["test/mw.js"], "res.send", 9, "lib/response::send")
	assertUnresolvedAtLine(t, results["test/mw.js"], "next", 10, graph.CallStatusExternal)
	assertUnresolvedAtLine(t, results["test/mw.js"], "next", 14, graph.CallStatusUnresolved)
}

func TestHTTPMiddlewareReceiverConfidence(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"lib/application.js": "exports.use = function use(fn) {};\n",
		"lib/request.js":     "exports.get = function get(name) {};\n",
		"lib/response.js":    "exports.status = function status(code) { return this; };\nexports.send = function send(body) {};\n",
		"lib/express.js":     "var mixin = require('merge-descriptors');\nvar proto = require('./application');\nfunction createApp() { var app = function() {}; mixin(app, proto, false); return app; }\nmodule.exports = createApp;\n",
		"test/untyped.js": `const express = require('../lib/express');
function install() {
  const app = express();
  app.use((req, res) => {
    req.get('host');
    res.status(201).send('direct');
  });
}
function unrelated(req, res) {
  req.get('host');
  res.status(201).send('unknown');
}
`,
		"test/typed.ts": `class RouteReply {
  status(code: number): this { return this; }
  send(body: string): void {}
}
export function handler(res: RouteReply): void {
  res.status(201).send('typed');
}
`,
	})
	assertCallTier := func(file string, line uint32, target string, tier graph.ResolutionTier, kind graph.EdgeKind) {
		t.Helper()
		result := results[file]
		for _, call := range result.Resolved {
			if call.Line == line && call.TargetQName == target {
				if call.Tier != tier || call.EdgeKind != kind {
					t.Fatalf("%s:%d %s: got %s / %v, want %s / %v", file, line, target, call.EdgeKind, call.Tier, kind, tier)
				}
				return
			}
		}
		t.Fatalf("%s:%d: missing %s; resolved=%+v unresolved=%+v", file, line, target, result.Resolved, result.Unresolved)
	}
	assertCallTier("test/untyped.js", 5, "lib/request::get", resolver.TierTypeNarrowed, graph.EdgeLikelyCalls)
	assertCallTier("test/untyped.js", 6, "lib/response::send", resolver.TierTypeNarrowed, graph.EdgeLikelyCalls)
	assertCallTier("test/typed.ts", 6, "test/typed::RouteReply::send", resolver.TierReceiverType, graph.EdgeCalls)
	assertUnresolvedAtLine(t, results["test/untyped.js"], "req.get", 10, graph.CallStatusUnresolved)
	assertUnresolvedAtLine(t, results["test/untyped.js"], "res.status(201).send", 11, graph.CallStatusUnresolved)
}

func TestJSCodeRabbitRegressions(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"lib/alias.js":   "function impl() {}\nexports.impl = impl;\nconst alias = impl;\nmodule.exports = alias;\n",
		"test/alias.js":  "const fn = require('../lib/alias');\nfunction run() {\n  fn();\n}\n",
		"lib/barrel.ts":  "export { run } from './missing';\n",
		"test/barrel.ts": "import { run } from '../lib/barrel';\nexport function go() {\n  run();\n}\n",
		"lib/mixed.js":   "exports.choose = function choose(flag) {\n  if (flag) return this;\n  return new Other();\n};\nexports.send = function send() {};\n",
		"test/mixed.js":  "const res = require('../lib/mixed');\nfunction run() {\n  res.choose(false).send();\n}\n",
		"test/ctor.js":   "function Widget() {}\nfunction run(Widget) {\n  new Widget();\n}\n",
	})
	assertResolvedAtLine(t, results["test/alias.js"], "fn", 3, "lib/alias::impl")
	assertUnresolvedAtLine(t, results["test/barrel.ts"], "run", 3, graph.CallStatusUnresolved)
	assertUnresolvedAtLine(t, results["test/mixed.js"], "res.choose(false).send", 3, graph.CallStatusUnresolved)
	assertUnresolvedAtLine(t, results["test/ctor.js"], "Widget", 3, graph.CallStatusUnresolved)
}

func TestJSNestedArrowNestedClassAndObjectLiteralMethods(t *testing.T) {
	g, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"lib/validators.js":   "export const validators = {\n  spelling(name) { return name; },\n  [Symbol.iterator]() { return this; }\n};\n",
		"lib/use_obj.js":      "import { validators } from './validators';\nexport function run(x) {\n  validators.spelling('foo');\n  x.spelling();\n}\n",
		"test/nested.spec.js": "function outer() {\n  const own = () => {};\n  own();\n}\ndescribe('suite', () => {\n  class HookAgent {\n    connect() {}\n  }\n  const a = new HookAgent();\n  a.connect();\n});\n",
		"test/other.spec.js":  "function run(agent) {\n  agent.connect();\n}\n",
	})
	g.View(func(v *graph.ReadView) {
		if len(v.GetByQName("test/nested.spec::outer::own")) == 0 {
			t.Fatalf("expected nested arrow function test/nested.spec::outer::own to be indexed")
		}
		if len(v.GetByQName("lib/validators::validators::[Symbol.iterator]")) == 0 {
			t.Fatalf("expected [Symbol.iterator] method on object literal to be indexed")
		}
	})
	assertResolvedAtLine(t, results["lib/use_obj.js"], "validators.spelling", 3, "lib/validators::validators::spelling")
	assertUnresolvedAtLine(t, results["lib/use_obj.js"], "x.spelling", 4, graph.CallStatusUnresolved)
	assertResolvedAtLine(t, results["test/nested.spec.js"], "own", 3, "test/nested.spec::outer::own")
	assertResolvedAtLine(t, results["test/nested.spec.js"], "a.connect", 10, "test/nested.spec::<module>::HookAgent::connect")
	assertUnresolvedAtLine(t, results["test/other.spec.js"], "agent.connect", 2, graph.CallStatusUnresolved)
}

func TestJSJSDocParamAndReturnsNarrowing(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"lib/headers.js": "export class AxiosHeaders {\n  normalize() { return this; }\n}\n",
		"lib/use.js":     "import { AxiosHeaders } from './headers';\n/**\n * @param {AxiosHeaders} headers\n */\nexport function applyHeaders(headers) {\n  headers.normalize();\n}\nexport function untyped(x) {\n  x.get();\n  x.post();\n  x.normalize();\n}\n",
	})
	assertResolvedAtLine(t, results["lib/use.js"], "headers.normalize", 6, "lib/headers::AxiosHeaders::normalize")
	assertUnresolvedAtLine(t, results["lib/use.js"], "x.get", 9, graph.CallStatusUnresolved)
	assertUnresolvedAtLine(t, results["lib/use.js"], "x.post", 10, graph.CallStatusUnresolved)
	assertUnresolvedAtLine(t, results["lib/use.js"], "x.normalize", 11, graph.CallStatusUnresolved)
}

func TestJSAxiosHeadersFromAndReasonString(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"lib/AxiosHeaders.js": "export default class AxiosHeaders {\n  normalize() { return this; }\n  static from(thing) { return new this(thing); }\n}\n",
		"lib/fetch.js":        "import AxiosHeaders from './AxiosHeaders.js';\nexport function prepare(raw) {\n  const h = AxiosHeaders.from(raw);\n  h.normalize();\n  return AxiosHeaders.from(raw).normalize();\n}\nexport function untyped(other) {\n  return other.normalize();\n}\n",
	})
	res := results["lib/fetch.js"]
	var gotVar, gotChain bool
	for _, c := range res.Resolved {
		if c.TargetQName == "lib/AxiosHeaders::AxiosHeaders::normalize" {
			if strings.HasPrefix(c.Method, "object-literal method:") {
				t.Fatalf("class method should not use object-literal method reason: %+v", c)
			}
			if c.Line == 4 {
				gotVar = true
			} else if c.Line == 5 {
				gotChain = true
			}
		}
	}
	if !gotVar || !gotChain {
		t.Fatalf("expected cross-file AxiosHeaders.from() normalize calls at lines 4 and 5 (gotVar=%v gotChain=%v); resolved=%+v unresolved=%+v", gotVar, gotChain, res.Resolved, res.Unresolved)
	}
	assertUnresolvedAtLine(t, res, "other.normalize", 8, graph.CallStatusUnresolved)
}

func TestJSAxiosHeadersTernaryInstanceofAndParamReassign(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"lib/AxiosHeaders.js": "export default class AxiosHeaders {\n  normalize() { return this; }\n  static from(thing) { return thing instanceof this ? thing : new this(thing); }\n}\n",
		"lib/transform.js":    "import AxiosHeaders from './AxiosHeaders.js';\nexport function prepare(headers, other) {\n  headers = AxiosHeaders.from(headers);\n  headers.normalize();\n  AxiosHeaders.from(other).normalize();\n  return other.normalize();\n}\n",
	})
	res := results["lib/transform.js"]
	var gotReassign, gotChain bool
	for _, c := range res.Resolved {
		if c.TargetQName == "lib/AxiosHeaders::AxiosHeaders::normalize" {
			if c.EdgeKind != graph.EdgeLikelyCalls || c.Tier != resolver.TierTypeNarrowed {
				t.Fatalf("expected inferred JS call to have EdgeLikelyCalls/TierTypeNarrowed, got %s/%d: %+v", c.EdgeKind, c.Tier, c)
			}
			if strings.HasPrefix(c.Method, "object-literal method:") {
				t.Fatalf("class method should not use object-literal method reason: %+v", c)
			}
			if c.Line == 4 {
				gotReassign = true
			} else if c.Line == 5 {
				gotChain = true
			}
		}
	}
	if !gotReassign || !gotChain {
		t.Fatalf("expected ternary instanceof AxiosHeaders.from() normalize calls at lines 4 and 5 (gotReassign=%v gotChain=%v); resolved=%+v unresolved=%+v", gotReassign, gotChain, res.Resolved, res.Unresolved)
	}
	assertUnresolvedAtLine(t, res, "other.normalize", 6, graph.CallStatusUnresolved)
}

func TestJSDefaultExportVsNamedExportDisambiguation(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"lib/helpers/buildURL.js": "export function encode(val) { return val; }\nexport default function buildURL(url) { return url; }\n",
		"lib/helpers/multi.js":    "export function alpha() {}\nexport function beta() {}\n",
		"lib/core/Axios.js":       "import build from '../helpers/buildURL.js';\nimport missingDefault from '../helpers/multi.js';\nexport function request() {\n  build('x');\n  missingDefault();\n}\n",
		"lib/core/Other.js":       "import { encode } from '../helpers/buildURL.js';\nexport function run() {\n  return encode('x');\n}\n",
	})
	assertResolvedAtLine(t, results["lib/core/Axios.js"], "build", 4, "lib/helpers/buildURL::buildURL")
	for _, c := range results["lib/core/Axios.js"].Resolved {
		if c.TargetQName == "lib/helpers/buildURL::encode" {
			t.Fatalf("default import build() must not link to named export encode: %+v", c)
		}
		if c.Line == 5 {
			t.Fatalf("missing default export in multi.js must not link to first named export: %+v", c)
		}
	}
	assertResolvedAtLine(t, results["lib/core/Other.js"], "encode", 3, "lib/helpers/buildURL::encode")
}

func TestJSUnionJSDocPrefersSpecificClassOverObjectOrRecord(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"lib/headers.js": "export default class AxiosHeaders {\n  normalize() { return this; }\n}\n",
		"lib/use.js":     "import AxiosHeaders from './headers.js';\n/**\n * @param {Record<string, any>|AxiosHeaders|null} headers\n */\nexport function send(headers, plain) {\n  headers.normalize();\n  plain.normalize();\n}\n",
	})
	res := results["lib/use.js"]
	var got bool
	for _, c := range res.Resolved {
		if c.Line == 7 {
			t.Fatalf("negative: plain.normalize() must not resolve: %+v", c)
		}
		if c.Line == 6 && c.TargetQName == "lib/headers::AxiosHeaders::normalize" {
			got = true
		}
	}
	if !got {
		t.Fatalf("expected union JSDoc headers.normalize() to resolve; resolved=%+v unresolved=%+v", res.Resolved, res.Unresolved)
	}
	assertUnresolvedAtLine(t, res, "plain.normalize", 7, graph.CallStatusUnresolved)
}

func TestJSCommonJSExportMaps(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"lib/utils.js": `function request() {}
function getImpl() {}
function hidden() {}
function get() { hidden(); }
module.exports = { request, get: getImpl, 'quoted': hidden, inline() {}, arrow: () => 5 };
`,
		"lib/named.js": `function impl() {}
function run() {}
exports.run = impl;
module.exports.other = impl;
`,
		"app.js": `const { request, get, quoted, inline, arrow } = require('./lib/utils');
const utils = require('./lib/utils');
const { run: start, other } = require('./lib/named');
const named = require('./lib/named');
function main() {
  request();
  get();
  quoted();
  inline();
  arrow();
  utils.get();
  utils.inline();
  start();
  other();
  named.run();
}
`,
	})
	app := results["app.js"]
	assertResolvedAtLine(t, app, "request", 6, "lib/utils::request")
	assertResolvedAtLine(t, app, "get", 7, "lib/utils::getImpl")
	assertResolvedAtLine(t, app, "quoted", 8, "lib/utils::hidden")
	assertResolvedAtLine(t, app, "inline", 9, "lib/utils::inline")
	assertResolvedAtLine(t, app, "arrow", 10, "lib/utils::arrow")
	assertResolvedAtLine(t, app, "utils.get", 11, "lib/utils::getImpl")
	assertResolvedAtLine(t, app, "utils.inline", 12, "lib/utils::inline")
	assertResolvedAtLine(t, app, "start", 13, "lib/named::impl")
	assertResolvedAtLine(t, app, "other", 14, "lib/named::impl")
	assertResolvedAtLine(t, app, "named.run", 15, "lib/named::impl")
}

func TestJSCommonJSBarrels(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"lib/utils.js":  "function getImpl() {}\nmodule.exports = { get: getImpl };\n",
		"lib/named.js":  "function impl() {}\nexports.run = impl;\n",
		"lib/create.js": "function create() {}\nmodule.exports = create;\n",
		"lib/more.js":   "exports.extra = function () {};\n",
		"lib/index.js": `const create = require('./create');
const more = require('./more');
const { run: runImpl } = require('./named');
module.exports = {
  ...require('./utils'),
  ...more,
  create,
  named: require('./named'),
  run: require('./named').run,
  again: runImpl,
  viaMember: more.extra,
};
`,
		"index.js": "module.exports = require('./lib');\n",
		"app.js": `const { get, extra, create, run, again, viaMember } = require('./index');
const lib = require('./index');
function main() {
  get();
  extra();
  create();
  run();
  again();
  viaMember();
  lib.get();
  lib.create();
  lib.named.run();
}
`,
	})
	app := results["app.js"]
	assertResolvedAtLine(t, app, "get", 4, "lib/utils::getImpl")
	assertResolvedAtLine(t, app, "extra", 5, "lib/more::extra")
	assertResolvedAtLine(t, app, "create", 6, "lib/create::create")
	assertResolvedAtLine(t, app, "run", 7, "lib/named::impl")
	assertResolvedAtLine(t, app, "again", 8, "lib/named::impl")
	assertResolvedAtLine(t, app, "viaMember", 9, "lib/more::extra")
	assertResolvedAtLine(t, app, "lib.get", 10, "lib/utils::getImpl")
	assertResolvedAtLine(t, app, "lib.create", 11, "lib/create::create")
	assertResolvedAtLine(t, app, "lib.named.run", 12, "lib/named::impl")
}

func TestJSCommonJSExportsStayUnresolvedWhenUnclear(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"twice.js":   "function a() {}\nfunction b() {}\nexports.pick = a;\nexports.pick = b;\n",
		"factory.js": "module.exports = function (cfg) { return function () {}; };\n",
		"made.js":    "exports.made = require('./factory')({});\n",
		"loop_a.js":  "module.exports = { ...require('./loop_b') };\n",
		"loop_b.js":  "module.exports = { ...require('./loop_a') };\n",
		"app.js": `const { pick } = require('./twice');
const { made } = require('./made');
const { lost } = require('./loop_a');
function main() {
  pick();
  made();
  lost();
}
`,
	})
	assertUnresolvedAtLine(t, results["app.js"], "pick", 5, graph.CallStatusUnresolved)
	assertUnresolvedAtLine(t, results["app.js"], "made", 6, graph.CallStatusUnresolved)
	assertUnresolvedAtLine(t, results["app.js"], "lost", 7, graph.CallStatusUnresolved)
}

func TestTSMultiHopBarrels(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"src/a/impl.ts":  "export function save() {}\nexport function load() {}\nexport default function main() {}\n",
		"src/a/index.ts": "export * from './impl';\nexport { save as store } from './impl';\n",
		"src/b.ts":       "export function load() {}\n",
		"src/index.ts":   "export * from './a';\nexport { store as persist } from './a';\nexport { load } from './b';\nexport * from './cycle';\n",
		"src/cycle.ts":   "export * from './index';\n",
		"src/local.js":   "function inner() {}\nfunction shown() {}\nexport { inner as shown };\n",
		"src/app.ts":     "import { save, persist, load, missing } from './index';\nimport { shown } from './local';\nimport dflt from './index';\nexport function run() {\n  save();\n  persist();\n  load();\n  missing();\n  shown();\n  dflt();\n}\n",
	})
	app := results["src/app.ts"]
	assertResolvedAtLine(t, app, "save", 5, "src/a/impl::save")
	assertResolvedAtLine(t, app, "persist", 6, "src/a/impl::save")
	// An explicit re-export wins over `export *`, wherever it is in the file.
	assertResolvedAtLine(t, app, "load", 7, "src/b::load")
	assertUnresolvedAtLine(t, app, "missing", 8, graph.CallStatusUnresolved)
	assertResolvedAtLine(t, app, "shown", 9, "src/local::inner")
	// `export *` never passes on a default export.
	assertUnresolvedAtLine(t, app, "dflt", 10, graph.CallStatusUnresolved)
}
