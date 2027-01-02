package lang_test

import (
	"slices"
	"testing"

	"github.com/roshankumar0036singh/gographctx/internal/resolver"
)

func TestTSXReactWrappersLazyAndAliases(t *testing.T) {
	_, results := runTSFilesTestHelper(t, t.TempDir(), map[string]string{
		"row.tsx": `import React, { memo, forwardRef as fr } from 'react';
export function Row() { return <li/>; }
export function helper() {}
export const MemoRow = memo(Row);
export const Card = React.memo(() => <Row/>);
export const Input = fr((props, ref) => { helper(); return <input ref={ref}/>; });
export const Both = memo(fr((props, ref) => <Row/>));
export default memo(Row);
`,
		"page.tsx": `export default function Page() { return <div/>; }
export function Named() { return <div/>; }
`,
		"more.tsx": `import { lazy, memo } from 'react';
import { helper } from './row';
export const Helper = memo(helper);
export const Later = lazy(() => import('./page'));
function Local() { return <div/>; }
const LocalMemo = memo(Local);
export default LocalMemo;
`,
		"menu.tsx": `export function Menu() { return <ul/>; }
function Item() { return <li/>; }
function Row() { return <li/>; }
function Other() { return <li/>; }
Menu.Item = Item;
Menu.Twice = Item;
Menu.Twice = Other;
export const List = { Item: Row };
`,
		"handlers.ts": `function go() {}
export const handlers = { run() {} };
export const actions = { go };
`,
		"app.tsx": `import { lazy } from 'react';
import { MemoRow, Card, Input, Both } from './row';
import DefRow from './row';
import Local, { Helper, Later } from './more';
import { Menu, List } from './menu';
import { handlers, actions } from './handlers';
const LazyNamed = lazy(() => import('./page').then(m => ({ default: m.Named })));
const local = { save() {} };
export function App() {
  return <div>
    <MemoRow/>
    <Card/>
    <Input/>
    <Both/>
    <DefRow/>
    <Local/>
    <Helper/>
    <Later/>
    <LazyNamed/>
    <Menu.Item/>
    <List.Item/>
    <Menu.Twice/>
    <button onClick={local.save}/>
    <button onClick={handlers.run}/>
    <button onClick={actions.go}/>
  </div>;
}
export function Shadowed(handlers) { return <button onClick={handlers.run}/>; }
`,
		"own.ts": `function memo(f) { return f; }
function load() {}
export const cached = memo(load);
export function use() { cached(); }
`,
	})

	app := results["app.tsx"]
	for i, target := range []string{
		"row::Row", "row::Card", "row::Input", "row::Both", "row::Row", "more::Local",
		"row::helper", "page::Page", "page::Named", "menu::Item", "menu::Row",
	} {
		assertResolvedAtLine(t, app, target, uint32(11+i), target)
	}
	for _, r := range app.Resolved {
		if r.Line == 22 {
			t.Errorf("Menu.Twice has two assignments, got %s", r.TargetQName)
		}
	}
	for file, targets := range map[string][]string{
		"row.tsx": {"row::Row", "row::helper"},
	} {
		for _, target := range targets {
			assertResolvedTarget(t, results[file], "inside a wrapper", target)
		}
	}

	var refs []string
	for _, ref := range app.References {
		refs = append(refs, ref.SourceQName+" "+ref.TargetQName)
	}
	for _, want := range []string{"app::App app::local::save", "app::App handlers::handlers::run", "app::App handlers::go"} {
		if !slices.Contains(refs, want) {
			t.Errorf("missing reference %q in %v", want, refs)
		}
	}
	if slices.Contains(refs, "app::Shadowed handlers::handlers::run") {
		t.Error("a parameter named handlers must not resolve to the import")
	}

	// memo that is not React's is an ordinary call.
	if slices.ContainsFunc(results["own.ts"].Resolved, func(r resolver.ResolvedCall) bool { return r.TargetQName == "own::load" }) {
		t.Errorf("user-defined memo treated as React.memo: %+v", results["own.ts"].Resolved)
	}
}
