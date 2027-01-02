# Supported Languages & Resolution Capabilities

All 10 registered languages are parsed via compiled-in **pure-Go `gotreesitter` grammars** (`CGO_ENABLED=0` with zero runtime C or Python dependencies).

| Language | Extensions | Imports & Modules | Receiver Type & Call Resolution | Hierarchy & Relationships (`INHERITS` / `IMPLEMENTS` / `DECORATED_BY`) |
|---|---|---|---|---|
| **Go** | `.go` | `go.mod` module prefix + local `replace` directives, aliases, dot imports, build-tag filtering | Short/long `var` declarations, constructors (`NewXxx`), struct literals, chained calls, embedded struct field promotion | Embedded structs & interfaces (`INHERITS`), automatic structural interface satisfaction (`IMPLEMENTS`) |
| **Python** | `.py`, `.pyi` | Relative dots (`.`, `..`), package `__init__.py`, `from x import y as z`, `src.`/`lib.` roots, re-exports | Parameter/local annotations, unannotated assignments, class instantiation, `self`/`cls`/`super()`, `@property`, `@pytest.fixture`, `__call__` | Class bases (`INHERITS`), `Protocol` / `ABC` (`IMPLEMENTS`), `@decorator` targets (`DECORATED_BY`) |
| **TypeScript / TSX** | `.ts`, `.tsx`, `.mts`, `.cts` | `tsconfig.json` `paths` + `baseUrl`, `package.json` `workspaces`/`exports`, barrel `index.ts` re-exports | Type annotations, `new Class()`, `as` / generic instantiation, `Promise<T>` unwrapping, fluent `return this`, destructured & callback param types | `extends` (`INHERITS`), `implements` (`IMPLEMENTS`), `@decorator` (`DECORATED_BY`) |
| **JavaScript / JSX** | `.js`, `.jsx`, `.mjs`, `.cjs` | Relative ESM/CommonJS `require` + `package.json` `workspaces`/`exports`/`main`, barrel re-exports | Class & function constructors, `new`, JSDoc types, prototype extensions, middleware/callback inference (weak chains -> `TierTypeNarrowed`) | `extends` (`INHERITS`), `@decorator` (`DECORATED_BY`) |
| **Rust** | `.rs` | `Cargo.toml` crate name + `[workspace].members`, `crate::`, `super::`, `self::`, `mod.rs`, `pub use` re-exports | `let` type annotations, `::new()`/`Self::`, `Result`/`Option`/`Box`/`Arc`/`Rc`/`RefCell`/`Mutex`/`ManuallyDrop` unwrapping, `?`/`await`, generic bounds | `impl Trait for Struct` (`IMPLEMENTS`), trait super-bounds (`INHERITS`), `#[...]` attributes (`DECORATED_BY`) |
| **Java** | `.java` | Package declarations & directory fallback, single/wildcard/static/inner-class imports | Declared local/field types, `new`/`::new`, enclosing & `this`/`super` hierarchy, `stream()`/`map()`/`filter()` lambda chains, arity overload filtering | `extends` (`INHERITS`), `implements` (`IMPLEMENTS`), `@Annotation` (`DECORATED_BY`) |
| **C#** | `.cs` | Block & file-scoped `namespace`, `using` directives/aliases, partial types, `#if`/`#elif`/`#else` branch merging | Declared variables/fields, extension methods (`this T`), target-typed `new()`, LINQ/span chains, `Action`/`Func` lambdas, generic + argument-type narrowing | Base types (`INHERITS`), implemented interfaces (`IMPLEMENTS`) |
| **Ruby** | `.rb` | `require` and `require_relative` path resolution, reopened classes/modules | `self`/`self.class`/`super`, `attr_*` & `alias` synthetic methods, RBS `#:`/`#|` & YARD annotations, `@ivar` promotion, `Foo.new` | Superclass `< Base` and `include`/`prepend` mixins (`INHERITS`); `extend` tracked in MRO |
| **Elixir** | `.ex`, `.exs` | `alias` (including `{...}` groups and `as:`), `import` (including `only:`), nested module aliases, arity matching with `\\` defaults; functions injected by `use` are not expanded | None (module calls are explicit; variable receivers stay unresolved) | `use` of a repository module (`INHERITS`), `defimpl` (`IMPLEMENTS`) |
| **Scala** | `.scala`, `.sc` | `package` declarations (including chained/nested packages), single, wildcard (`_` / `*`), grouped (`import a.{B, C}`), and renamed (`=>` / `as`) imports, package objects | Companion `object.apply(...)` desugaring for `Foo(...)`, case class / constructor dispatch, trait linearization (`extends ... with ...`) for `this` / `super` / receiver dispatch, local `val`/`var`, parameter, field, and return-type inference | Class/trait bases (`INHERITS`), mixed-in traits (`IMPLEMENTS`), annotations (`DECORATED_BY`) |

See [Benchmarks & Real-Repository Validation](benchmarks.md) for pinned real-repo precision, recall, F1, latency, and snapshot size for each benchmarked language.

---

## Resolution Tiers & Confidence Model

Every call site and structural relationship is assigned a canonical `ResolutionTier` in [`internal/graph/edge.go`](../internal/graph/edge.go) and [`internal/resolver/tiers.go`](../internal/resolver/tiers.go). Tiers `1`–`6` emit deterministic `CALLS` edges; Tier `7` emits `LIKELY_CALLS` (or `CallStatusAmbiguous`); Tier `8` never emits a graph edge and is preserved only as a `CallSite` record.

| Tier | Constant | Confidence | Label | Graph Output | Meaning |
|---:|---|---:|---|---|---|
| 0 | `TierStructural` | `1.00` | `certain` | `CONTAINS` / `IMPORTS` / `INHERITS` / `IMPLEMENTS` / `DECORATED_BY` | Direct syntactic containment, import, or hierarchy link |
| 1 | `TierSelf` | `1.00` | `certain` | `CALLS` | Explicit `self` / `this` / `super` / `Self` receiver method call |
| 2 | `TierLocal` | `0.98` | `certain` | `CALLS` | Local symbol or callable alias defined in the same file |
| 3 | `TierQualifiedImport` | `0.95` | `certain` | `CALLS` | Fully-qualified or imported symbol with a unique matching target |
| 4 | `TierReceiverType` | `0.90` | `certain` | `CALLS` | Receiver type inferred and method uniquely resolved |
| 5 | `TierModuleUnique` | `0.88` | `certain` | `CALLS` | Cross-file module resolution with a unique target |
| 6 | `TierSamePackage` | `0.85` | `certain` | `CALLS` | Same-package symbol with a unique matching target |
| 7 | `TierTypeNarrowed` | `0.60` | `likely` | `LIKELY_CALLS` / `CallStatusAmbiguous` | Multiple candidate targets narrowed by partial type or interface info |
| 8 | `TierUnresolved` | `0.00` | `unresolved` | `CallSite` only (`CallStatusExternal` / `CallStatusUnresolved`) | Dynamic (`IsDynamic`), external stdlib/package, or unresolvable call |

---

## Core Language Matrix (Go, Python, TypeScript/JS)

### Go

- **Parser & Resolver:** [`internal/parser/lang/golang.go`](../internal/parser/lang/golang.go), [`internal/resolver/lang/golang.go`](../internal/resolver/lang/golang.go), [`internal/resolver/lang/golang_root_scope.go`](../internal/resolver/lang/golang_root_scope.go)
- **Registered Extensions:** `.go`
- **Measured Baseline:** [Go (`gin-gonic/gin`)](benchmarks.md#go-gin-gonicgin) — **91.34%** precision (**96.94%** certain), **96.97%** recall, **0.9407** F1

| Category | Idioms & Behavior |
|---|---|
| **`TierSelf`** | Calls on the enclosing method's receiver (`r.helper()`), resolved directly or via BFS over embedded struct/interface `Bases` (including cross-package embeds). |
| **`TierLocal`** | Same-file functions (`FindSameFileFuncUID`) and local callable aliases (`fn := helper; fn()`). |
| **`TierQualifiedImport`** | Imported package selector calls (`pkg.Func()`) when not shadowed by a local variable/param/field, plus dot-imported package calls (`import . "pkg"`). Uses `go.mod` `module` and local `replace` directives, plus `goRootPackage` for root-module imports. |
| **`TierReceiverType`** | Method calls on inferred receivers (`client.Save()`, `s.repo.Save()`, `arr[i].Method()`): explicit var/param types, composite literals (`T{}`, `&T{}`), `new(T)`, `make(...)`, type assertions (`x.(T)`), `range` clauses, single-case type switches (`switch c := x.(type)`), `NewXxx()` constructors, cross-package factories, chained method returns, generic type-parameter constraints, and embedded struct field/method promotion. |
| **`TierSamePackage`** | Unqualified calls to functions in sibling files of the same package, filtered by `//go:build` / `// +build` tags against `go/build.Default`. |
| **`TierTypeNarrowed`** | Interface method dispatch to concrete implementers (`EdgeLikelyCalls`, capped at 25 edges; or unique `EdgeImplements` implementer), and multi-candidate ambiguous matches (`CallStatusAmbiguous`). |
| **Structural Links** | `INHERITS`: embedded struct fields and embedded interfaces. `IMPLEMENTS`: automatic structural interface satisfaction (including embedded interfaces/structs, `byte`/`uint8`, `rune`/`int32`, `any`/`interface{}`, and type aliases). `DECORATED_BY` is not emitted (Go tags such as `go:init` and `go:test` are stored on node metadata). |
| **Unlinked (`IsDynamic` / External)** | Anonymous closure calls (`func(){}()`, `IsDynamic: true`, `CalleeName: "<anonymous>"`), non-identifier/non-selector callees (`fns[0]()`, `IsDynamic: true`), predeclared builtins (`append`, `len`, `make`, `new`, `panic`, `recover`, etc.), `error` interface methods, and external package imports/receivers (`CallStatusExternal`, `TierUnresolved`). |

---

### Python

- **Parser & Resolver:** [`internal/parser/lang/python.go`](../internal/parser/lang/python.go), [`internal/parser/lang/python_depends.go`](../internal/parser/lang/python_depends.go), [`internal/resolver/lang/python.go`](../internal/resolver/lang/python.go)
- **Registered Extensions:** `.py`, `.pyi`
- **Measured Baseline:** [Python (`psf/requests`)](benchmarks.md#python-psfrequests) — **91.57%** precision, **89.41%** recall, **0.9048** F1

| Category | Idioms & Behavior |
|---|---|
| **`TierSelf`** | `self.method()`, `cls.method()` (left-to-right DFS over `Bases`/mixins), `super().method()` / `super(Cls, self).method()`, and implicit `cls(...)` inside `@classmethod` or `__new__`. |
| **`TierLocal`** | Nested functions, same-file functions, same-file class instantiation (`MyClass()` -> `__init__` or class node), local callable aliases (`fn = helper; fn()`), and same-module class-level calls (`Cls.method()`). |
| **`TierQualifiedImport`** | `from mod import fn` (including relative `.` / `..` imports, `__init__.py` package roots, `src.`/`lib.` probing, `*` wildcards, and re-export chains up to depth 5), module-alias dotted calls (`mod.fn()`, `a.b.fn()`) when unshadowed, and cross-module class calls (`ImportedCls.method()`). |
| **`TierReceiverType`** | Instance `__call__` (`obj()`), attribute/method calls (`self.repo.load()`, `svc.fetch()`), `for item in items:` loop-var unwrapping, `with ... as x:` bindings, `@property` getters, `@pytest.fixture` parameter inference, imported module-level variable types, tuple unpacking (`ResultIndex`), conditional expressions (`A() if cond else A()`), and unannotated factory return inference. Prefers runtime implementations over `@typing.overload` stubs. |
| **`TierTypeNarrowed`** | FastAPI `Depends(fn)` parameter/route dependencies (when `fastapi.Depends` is imported), speculative chained calls (`Confidence < 0.85`), unique class-name method fallback, and ambiguous conditional/wildcard/multi-candidate calls (`CallStatusAmbiguous`). |
| **Structural Links** | `INHERITS`: class `superclasses` (excluding `object`, `ABC`, `Protocol`, `metaclass=...`). `IMPLEMENTS`: `Protocol` / `ABC` bases. `DECORATED_BY`: `@decorator` expressions on classes and functions. |
| **Unlinked (`IsDynamic` / External)** | Non-identifier/non-attribute calls such as `funcs[0]()` or `(lambda x: x)()` (`IsDynamic: true`, `TierUnresolved`), Python builtins (`eval`, `exec`, `getattr`, `setattr`, `hasattr`, `__import__`, `len`, `print`, `super`, etc.), and external modules/builtin types (`CallStatusExternal`, `TierUnresolved`). |

---

### TypeScript / TSX & JavaScript / JSX

- **Parser & Resolver:** [`internal/parser/lang/typescript.go`](../internal/parser/lang/typescript.go), [`internal/parser/lang/javascript.go`](../internal/parser/lang/javascript.go), [`internal/parser/lang/jsts_common.go`](../internal/parser/lang/jsts_common.go), [`internal/resolver/lang/typescript.go`](../internal/resolver/lang/typescript.go)
- **Registered Extensions:** `.ts`, `.mts`, `.cts` (TypeScript); `.tsx` (TSX); `.js`, `.mjs`, `.cjs`, `.jsx` (JavaScript / JSX)
- **Measured Baselines:** [TypeScript (`colinhacks/zod`)](benchmarks.md#typescript-colinhackszod) — **79.08%** precision, **84.58%** recall, **0.8174** F1; [JavaScript (`axios/axios`)](benchmarks.md#javascript-axiosaxios) — **88.83%** precision, **62.81%** recall, **0.7358** F1

| Category | Idioms & Behavior |
|---|---|
| **`TierSelf`** | `this.method()`, `super.method()`, `const self = this; self.method()`, and (in JS) prototype-extension `this` and dynamic HTTP method handlers on `this`. |
| **`TierLocal`** | Same-file functions, JSX component calls (`<Component />`), local/module callable aliases (`const fn = helper; fn()`), and same-file `new Class()` or JS constructor functions (`function User() {}`). |
| **`TierQualifiedImport`** | ES imports (default, named, namespace `* as ns`), CommonJS `require(...)`, `tsconfig.json` `paths` (JSONC + `extends` + `customConditions`) and `baseUrl`, `package.json` `workspaces`/`exports`/`main`, barrel `index.*` re-export chains (up to depth 5), and namespace/static chains (`z.string()`, `ZodType.init()`). |
| **`TierReceiverType`** | Inferred receiver chains (`this.repo.save()`, `z.string().min()`, `schema.parse()`), `Promise<T>` unwrapping, fluent `return this` chaining, destructured object/class member types, callback argument parameter inference, `instanceof` narrowing, object-literal methods, and JSDoc type annotations. *(In JavaScript, weak or inferred-chain receiver calls with `Confidence < 0.85` are downgraded to `TierTypeNarrowed`.)* |
| **`TierTypeNarrowed`** | Ambiguous import targets or multiple candidate methods on a type (`CallStatusAmbiguous`), plus JavaScript weak/inferred-chain receiver calls (`EdgeLikelyCalls`). |
| **Structural Links** | `INHERITS`: `class X extends Y` and TS `interface A extends B`. `IMPLEMENTS`: TS `class X implements I` (not emitted in JS). `DECORATED_BY`: `@decorator` annotations on classes/methods/functions. |
| **Unlinked (`IsDynamic` / External)** | Computed property calls (`obj[expr]()`), dynamic `import("./mod")`, IIFEs/chained non-identifier calls (`fn()()`, `(() => {})()`), and non-ident `new` expressions (`IsDynamic: true`, `TierUnresolved`); lowercase intrinsic JSX tags (`<div>`, skipped); JS/TS builtins & test globals (`fetch`, `Promise`, `eval`, `describe`, `it`, `expect`, `console`, `Math`, `JSON`, etc.), standard prototype methods when unmatched in repo, and `node_modules` external packages (`CallStatusExternal`, `TierUnresolved`). |

---

## Expanded Language Matrix (Rust, Java, C#, Ruby)

### Rust

- **Parser & Resolver:** [`internal/parser/lang/rust.go`](../internal/parser/lang/rust.go), [`internal/resolver/lang/rust.go`](../internal/resolver/lang/rust.go)
- **Registered Extensions:** `.rs`
- **Measured Baseline:** [Rust (`hyperium/http`)](benchmarks.md#rust-hyperiumhttp) — **98.73%** precision, **70.81%** recall, **0.8247** F1

| Category | Idioms & Behavior |
|---|---|
| **`TierSelf`** | `self.method()` and `Self::assoc()` inside an enclosing `impl` block. |
| **`TierLocal`** | Same-file/nested free functions, local callable bindings (`let fn_ref = helper; fn_ref()`), and `Type::assoc()` when `Type` is defined in the current module scope. |
| **`TierQualifiedImport`** | `use` paths (`crate::`, `self::`, `super::`, `<crate_ident>::`, workspace member crates from `Cargo.toml`, `mod.rs` and inline `mod bar { ... }`), `pub use` re-exports (up to depth 5), and scoped associated calls (`store::Client::new`, `<Type as Trait>::method`). |
| **`TierReceiverType`** | Value method calls (`svc.fetch()`, `self.repo.load()`, `(&mut x).take()`, `(*shared).is_unique()`), `Result`/`Option`/`Box`/`Arc`/`Rc`/`RefCell`/`Mutex`/`ManuallyDrop` unwrapping, `?` (`try_expression`) and `.await` unwrapping, `.unwrap()`/`.expect()`/`.unwrap_or()` inference, generic param bounds (`T: Trait`), byte-slice/array literal receivers, and graph-wide unique arity-compatible fallback. |
| **`TierTypeNarrowed`** | Multiple candidate trait or inherent methods matching `typeName` (`CallStatusAmbiguous`). |
| **Structural Links** | `INHERITS`: trait super-bounds (`trait Sub: Super`, `where Self: Super`). `IMPLEMENTS`: `impl Trait for Struct` (both same-module and cross-file remote structs). `DECORATED_BY`: attribute items (`#[...]`). |
| **Unlinked (`IsDynamic` / External)** | Non-identifier/field/scoped calls such as closure or function-pointer expression calls (`IsDynamic: true`, `TierUnresolved`); macro invocations (`foo!`), prelude functions (`drop`, `Ok`, `Err`, `Some`, `None`), raw pointer methods, literal/range receivers, and `std`/`core`/`alloc`/external crate paths (`CallStatusExternal`, `TierUnresolved`). |

---

### Java

- **Parser & Resolver:** [`internal/parser/lang/java.go`](../internal/parser/lang/java.go), [`internal/parser/lang/java_stream.go`](../internal/parser/lang/java_stream.go), [`internal/resolver/lang/java.go`](../internal/resolver/lang/java.go), [`internal/resolver/lang/java_stream.go`](../internal/resolver/lang/java_stream.go)
- **Registered Extensions:** `.java`
- **Measured Baseline:** [Java (`google/gson`)](benchmarks.md#java-googlegson) — **100.0%** strong-tier share (`5,768 / 5,768` `CALLS` edges across 271 files in 4.56 s)

| Category | Idioms & Behavior |
|---|---|
| **`TierSelf`** | Unqualified method calls (`helper()`) resolved on the enclosing class hierarchy (including outer classes for inner classes), plus `this.method()` and `super.method()`. |
| **`TierLocal` / `TierSamePackage` / `TierQualifiedImport`** | Constructor calls (`new Foo(...)`, `new Outer.Inner(...)`, `Foo::new`), static/inner-class calls (`Ids.nextId()`, `Order.Builder.create()`), and `import static pkg.Class.meth` / `.*` (assigned `TierLocal`, `TierSamePackage`, or `TierQualifiedImport` by target location, respecting local/field shadowing). |
| **`TierReceiverType`** | Instance method calls (`repo.load()`, `this.repo.save()`) from declared local/field/parameter types, plus stream and collection lambda chains (`stream()`, `parallelStream()`, `filter()`, `map()`, `forEach()`, `Type::method`, `Type::new`, `x -> x.method()`) via `javaStreamQualifier` and `resolveJavaStreamCall`. |
| **`TierTypeNarrowed`** | Overload resolution filters by exact `ArgumentCount`; when multiple overloads share the same arity, emits `CallStatusAmbiguous` at `TierTypeNarrowed` (no argument-type scoring). |
| **Structural Links** | `INHERITS`: `extends`. `IMPLEMENTS`: `implements`. `DECORATED_BY`: `@Annotation` modifiers on types and methods. |
| **Unlinked / External** | `java.*` / `javax.*` / standard library types (`String`, `StringBuilder`, `Object`, `System`, `Math`, `List`, `Map`, `Set`, `Optional`, etc.) and external static imports (`CallStatusExternal`, `TierUnresolved`); untyped stream elements stay `CallStatusUnresolved`. |

---

### C#

- **Parser & Resolver:** [`internal/parser/lang/csharp.go`](../internal/parser/lang/csharp.go), [`internal/resolver/lang/csharp.go`](../internal/resolver/lang/csharp.go)
- **Registered Extensions:** `.cs`
- **Measured Baseline:** [C# (`JoshClose/CsvHelper`)](benchmarks.md#c-joshclosecsvhelper) — **87.87%** precision, **96.62%** recall, **0.9204** F1

| Category | Idioms & Behavior |
|---|---|
| **Preprocessor & Syntax Recovery** | `#if` / `#elif` / `#else` / `#endif` branch recovery (`normalizeCSharpBranches` / `buildCSharpAlternatePass`) parses up to 2 line-number-preserving variants tagged with `CondTag` and merges symbols; wraps C# 10 file-scoped `namespace X;` and recovers nested class/namespace parses. |
| **`TierSelf`** | Unqualified and `this.` calls resolved on the enclosing class or inherited base types. |
| **`TierLocal`** | Unqualified local function calls (`CallerQName::CalleeName`). |
| **`TierQualifiedImport`** | Constructor calls (`new Type()`, target-typed `new()`, primary constructors on `class`/`struct`/`record`) and static/type-qualified calls (`Type.Method()`), resolving `using` directives/aliases, current namespace, and nested type scopes. |
| **`TierReceiverType`** | Instance calls on declared variables/fields/casts/`default(T)`/`this`/`base`, extension methods (`this T` first param across current namespace and `using` imports), LINQ element-preserving chains (`Where`, `OrderBy`, `First`, `FirstOrDefault`, `Single`, `AsSpan`, `Unsafe.As<T, U>`), and `Action<>`/`Func<>` lambda parameter inference. |
| **Overload & `CondTag` Narrowing** | `filterTypeParamConstraints`, `filterCondCompatible` (`#if`/`#else` `CondTag` matching), and `narrowCandidates` (preferring same-file declarations, generic arity, argument-type scoring `csArgScore`, and exact arity, deduplicating `#if`/`#else` clones). Multiple remaining candidates emit `CallStatusAmbiguous` (`TierUnresolved`). |
| **Structural Links** | `INHERITS`: base classes and interface-to-interface inheritance (`TierQualifiedImport`). `IMPLEMENTS`: class/struct/record interface implementation (`TierQualifiedImport`). `DECORATED_BY` is not emitted. |
| **Unlinked / External** | `nameof(...)` expressions (skipped by parser), external aliased imports, arrays/external receiver types, and `externalCSTypes` (`System`, `Math`, `Span`, `ReadOnlySpan`, `MemoryMarshal`, `Unsafe`, `List`, `Task`, `String`, primitives, etc.) when unshadowed (`CallStatusExternal`, `TierUnresolved`). |

---

### Ruby

- **Parser & Resolver:** [`internal/parser/lang/ruby.go`](../internal/parser/lang/ruby.go), [`internal/resolver/lang/ruby.go`](../internal/resolver/lang/ruby.go)
- **Registered Extensions:** `.rb`
- **Measured Baselines:** [Ruby (`lostisland/faraday` & `sinatra/sinatra`)](benchmarks.md#ruby-lostislandfaraday--sinatrasinatra) — **83.57%** / **89.82%** precision, **98.96%** / **98.80%** recall, **0.9062** / **0.9410** F1

| Category | Idioms & Behavior |
|---|---|
| **`TierSelf`** | `self.method`, `self.class.method`, `super` / `super()` (walking `Bases` and reopened classes), and unqualified method calls inside an enclosing class. |
| **`TierLocal` / `TierQualifiedImport`** | Top-level/local calls (`resolveRubyDirectCall`), `require` / `require_relative` path resolution, constant-path constructors (`Foo.new` -> `initialize` or class node), and constant-path class/module methods (`Foo.bar`, `Foo::Bar.baz`, preferring `ruby:singleton` methods). |
| **Reopened Classes & Synthetic Methods** | `rubyReopenedClasses` aggregates all reopened class/module fragments across files; `attr_reader`, `attr_writer` (`name=`), `attr_accessor` (both), `alias`, and `alias_method` synthesize callable method nodes. |
| **`TierReceiverType` / `TierTypeNarrowed`** | `Foo.new.bar` chains, RBS (`#:` / `#|`) and YARD (`@param` / `@return`) type annotations, inline `#: Type` assignment annotations, `@ivar` promotion to class scope, and factory return types (`OriginReturnType` or assignment `Confidence < 0.85` -> `TierTypeNarrowed`). |
| **Structural Links** | `INHERITS`: superclass (`< Base`) and `include` / `prepend` mixins (`TierLocal`, `TierQualifiedImport`, or `TierModuleUnique`). `extend` is stored on class metadata (`ruby:extend:...`) for MRO lookup rather than emitted as a separate edge. `IMPLEMENTS` and `DECORATED_BY` are not emitted. |
| **Unlinked (`IsDynamic` / External)** | Dynamic dispatch (`send`, `__send__`, `public_send`, `method_missing`, `eval`, `class_eval`, `class_exec`, `instance_eval`, `instance_exec`, `define_method`, `define_singleton_method` -> `IsDynamic: true`, `TierUnresolved`), unresolved bare identifiers (dropped), and external Kernel/stdlib/gem symbols (`puts`, `raise`, `require`, `attr_reader`, `File`, `JSON`, `Net`, `ActiveRecord`, `RSpec`, etc. -> `CallStatusExternal`, `TierUnresolved`). |

---

### Elixir

- **Parser & Resolver:** [`internal/parser/lang/elixir.go`](../internal/parser/lang/elixir.go), [`internal/resolver/lang/elixir.go`](../internal/resolver/lang/elixir.go)
- **Registered Extensions:** `.ex`, `.exs`
- **Coverage:** Explicit module/alias calls (`alias`, `import` with `only:`, nested module aliases, arity matching with `\\` defaults) resolve deterministically; functions injected by `use` macros are not expanded, and dynamic/variable receivers remain `TierUnresolved`. Structural links emit `INHERITS` for `use` of a repository module and `IMPLEMENTS` for `defimpl`.

### Scala

- **Parser & Resolver:** [`internal/parser/lang/scala.go`](../internal/parser/lang/scala.go), [`internal/resolver/lang/scala.go`](../internal/resolver/lang/scala.go)
- **Registered Extensions:** `.scala`, `.sc`
- **Coverage:** Packages, grouped/renamed/wildcard imports, `class` / `case class` / `trait` / `object` (including companions) and enums are extracted. Calls resolve through companion `apply()` desugaring, case class and constructor dispatch, Scala trait linearization with rightmost-mixin priority, and inferred receiver types. Structural links emit `INHERITS`, `IMPLEMENTS`, and `DECORATED_BY`; stdlib, Spark, Akka/Pekko, and ZIO symbols are classified as external. End-to-end pipeline coverage lives in [`internal/pipeline/scala_test.go`](../internal/pipeline/scala_test.go).
