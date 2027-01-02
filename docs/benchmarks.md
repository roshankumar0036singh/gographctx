# Benchmarks & Real-Repository Validation

All accuracy, latency, and storage benchmarks below were measured directly on **`GoGraphCtx v0.4.0`** (`commit 0329a3fc`) against **`CodeGraphContext (cgc) 0.5.1`** (`kuzudb` backend) and independent compiler or runtime AST ground-truth oracles.

- **Pinned repository & oracle registry:** [`bench/real_repos.json`](../bench/real_repos.json)
- **Raw `v0.4.0` real-repo results JSON:** [`bench/results/v0.4.0-real-repos.json`](../bench/results/v0.4.0-real-repos.json)
- **Linux `v0.4.0` release CI report (`flask-synth`, `go-1k`, 7-tool latency):** [`v0.4.0/bench-report.json`](https://github.com/roshankumar0036singh/gographctx/releases/download/v0.4.0/bench-report.json)
- **Windows synthetic baseline (`86-windows.json`):** [`bench/results/86-windows.json`](../bench/results/86-windows.json)

---

## Summary Across All 8 Languages (`GoGraphCtx v0.4.0` vs `CodeGraphContext 0.5.1`)

| Language | Repository (Pinned Commit) | Oracle | GGCTX Precision | GGCTX Recall | GGCTX F1 | GGCTX Time | GGCTX Snapshot | CGC Precision | CGC Recall | CGC F1 | CGC Time | CGC DB |
|---|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| **Go** | `gin-gonic/gin` (`862fe25`) | `scip-go` + `go/ast` | **91.34%** | **96.97%** | **0.9407** | **1.59 s** | **292.5 KB** | 59.04% | 83.16% | 0.6906 | 3,055.0 s | 104.7 MB |
| **Python** | `psf/requests` (`c184a0a`) | `scip-python` + `ast` | **91.57%** | **89.41%** | **0.9048** | **0.71 s** | **129.5 KB** | 77.61% | 78.82% | 0.7821 | 860.0 s | 80.2 MB |
| **JavaScript** | `axios/axios` (`5fbffd9`) | `scip-typescript` + TS AST | **88.83%** | **62.81%** | **0.7358** | **5.75 s** | **430.1 KB** | - | - | - | >68m timeout | 96.8 MB* |
| **TypeScript** | `colinhacks/zod` (`5a99d21`) | `scip-typescript` + TS AST | **79.08%** | **84.58%** | **0.8174** | **18.24 s** | **1.28 MB** | - | - | - | >62m timeout | 71.5 MB* |
| **Rust** | `hyperium/http` (`c6381d5`) | `rust-analyzer scip` | **98.73%** | **70.81%** | **0.8247** | **2.50 s** | **158.1 KB** | 57.16% | 45.56% | 0.5070 | 222.0 s | 62.9 MB |
| **Java** | `google/gson` (`e44a74a`) | Structural (271 files) | **n/a** | **n/a** | **n/a** | **4.56 s** | **842.4 KB** | - | - | - | >62m timeout | 76.6 MB* |
| **C#** | `JoshClose/CsvHelper` (`85f60c5`) | Roslyn `net10.0` | **87.87%** | **96.62%** | **0.9204** | **4.47 s** | **154.2 KB** | 81.68% | 64.88% | 0.7232 | 407.9 s | 113.1 MB |
| **Ruby (1)** | `lostisland/faraday` (`3707676`) | Ruby 4.1 + Prism | **83.57%** | **98.96%** | **0.9062** | **0.31 s** | **68.1 KB** | 36.99% | 41.20% | 0.3898 | 262.8 s | 70.9 MB |
| **Ruby (2)** | `sinatra/sinatra` (`2e3f791`) | Ruby 4.1 + Prism | **89.82%** | **98.80%** | **0.9410** | **0.26 s** | **35.7 KB** | 53.19% | 60.00% | 0.5639 | 156.0 s | 68.6 MB |

\* Partial checkpointed KuzuDB + WAL size when `cgc 0.5.1` exceeded the 3,600s budget without completing.

---

## Per-Language Detailed Results

### Go (`gin-gonic/gin`)

- **Commit:** `862fe25f18811e8f9aa81cc02e16dcc28647a9a0`
- **Scope:** 102 Go files in `scip-go` scope (108 files total in repo), **2,512** verified in-repo call edges (`266` file pairs)
- **Oracle:** `scip-go v0.2.10` with `go/parser` + `go/ast` `CallExpr` verification

| Tool | Reported | Right | Wrong | Missed | Precision (Certain) | Recall | F1 | File-Pair (Matched, P / R) | Index Time | Index Size |
|---|---:|---:|---:|---:|---:|---:|---:|---|---:|---:|
| **`GoGraphCtx v0.4.0`** | 2,667 | **2,436** | 231 | **76** | **91.34%** (96.94%) | **96.97%** | **0.9407** | **255/266** (87.03% / 95.86%) | **1,589 ms** | **292.5 KB** |
| `CodeGraphContext 0.5.1` | 3,538 | 2,089 | 1,449 | 423 | 59.04% (88.53%) | 83.16% | 0.6906 | 228/266 (51.82% / 85.71%) | 3,055,000 ms (50m55s) | 104.7 MB |

- **Edge overlap (truth = 2,512):** Both found `2,073` | `GoGraphCtx` only `363` | `CGC` only `16` | Missed by both `60`

---

### Python (`psf/requests`)

- **Commit:** `c184a0aa7339f34552864ca8adcd1b9b5191e9ea`
- **Scope:** `src/requests` library (`19` of `37` repo files in `scip-python` scope), **255** verified in-repo call edges (`49` file pairs)
- **Oracle:** `scip-python 0.6.8` with Python `ast.Call` verification (including module top-level `<module>` calls)

| Tool | Reported | Right | Wrong | Missed | Precision (Certain) | Recall | F1 | File-Pair (Matched, P / R) | Index Time | Index Size |
|---|---:|---:|---:|---:|---:|---:|---:|---|---:|---:|
| **`GoGraphCtx v0.4.0`** | 249 | **228** | 21 | **27** | **91.57%** (91.50%) | **89.41%** | **0.9048** | **49/49** (98.00% / 100.00%) | **705 ms** | **129.5 KB** |
| `CodeGraphContext 0.5.1` | 259 | 201 | 58 | 54 | 77.61% (84.82%) | 78.82% | 0.7821 | 46/49 (85.19% / 93.88%) | 860,000 ms (14m20s) | 80.2 MB |

- **Edge overlap (truth = 255):** Both found `176` | `GoGraphCtx` only `52` | `CGC` only `25` | Missed by both `2`

---

### JavaScript (`axios/axios`)

- **Commit:** `5fbffd90be5d4bf87ca72e43652b7ad9582b78cd`
- **Scope:** `263` JS/MJS/CJS files (`299` total files indexed by GoGraphCtx), **1,304** verified in-repo call edges (`379` file pairs)
- **Oracle:** `scip-typescript 0.5.2` (temporary `allowJs`/`checkJs` `tsconfig.json`) + TypeScript 5.8 AST `CallExpression` verification

| Tool | Reported | Right | Wrong | Missed | Precision (Certain) | Recall | F1 | File-Pair (Matched, P / R) | Index Time | Index Size |
|---|---:|---:|---:|---:|---:|---:|---:|---|---:|---:|
| **`GoGraphCtx v0.4.0`** | 922 | **819** | 103 | **485** | **88.83%** (89.39%) | **62.81%** | **0.7358** | **328/379** (99.09% / 86.54%) | **5,746 ms** | **430.1 KB** |
| `CodeGraphContext 0.5.1` | - | - | - | - | - | - | - | - | Timed out (>68 min) | 96.8 MB (partial) |

---

### TypeScript (`colinhacks/zod`)

- **Commit:** `5a99d217c8632356dc8eebb9ba9cfc2259fcc936`
- **Scope:** `477` monorepo `.ts` files (`741` total files indexed by GoGraphCtx), **6,160** verified in-repo call edges (`771` file pairs)
- **Oracle:** `scip-typescript 0.5.2` + TypeScript 5.8 AST `CallExpression` verification (with intra-file `local N` helper resolution)

| Tool | Reported | Right | Wrong | Missed | Precision (Certain) | Recall | F1 | File-Pair (Matched, P / R) | Index Time | Index Size |
|---|---:|---:|---:|---:|---:|---:|---:|---|---:|---:|
| **`GoGraphCtx v0.4.0`** | 6,588 | **5,210** | 1,378 | **950** | **79.08%** (79.08%) | **84.58%** | **0.8174** | **742/771** (76.10% / 96.24%) | **18,236 ms** | **1,307.2 KB** |
| `CodeGraphContext 0.5.1` | - | - | - | - | - | - | - | - | Timed out (>62 min) | 71.5 MB (partial) |

---

### Rust (`hyperium/http`)

- **Commit:** `c6381d593b8aeb05bb939c2a1911c8d887084429`
- **Scope:** `25` Rust files in `rust-analyzer scip` scope (`36` files total), **990** verified in-repo call/macro edges (`66` file pairs)
- **Oracle:** `rust-analyzer scip` (`rustc 1.101.0`) with `EnclosingRange` and source-verified `(` / `!` / `::<` call syntax checks

| Tool | Reported | Right | Wrong | Missed | Precision (Certain) | Recall | F1 | File-Pair (Matched, P / R) | Index Time | Index Size |
|---|---:|---:|---:|---:|---:|---:|---:|---|---:|---:|
| **`GoGraphCtx v0.4.0`** | 710 | **701** | **9** | 289 | **98.73%** (98.73%) | **70.81%** | **0.8247** | **54/66** (100.00% / 81.82%) | **2,502 ms** | **158.1 KB** |
| `CodeGraphContext 0.5.1` | 789 | 451 | 338 | 539 | 57.16% (67.93%) | 45.56% | 0.5070 | 42/66 (45.65% / 63.64%) | 222,000 ms (3m42s) | 62.9 MB |

- **Edge overlap (truth = 990):** Both found `430` | `GoGraphCtx` only `271` | `CGC` only `21` | Missed by both `268`

---

### Java (`google/gson`)

- **Commit:** `e44a74aa314719656369f5f6773fe0d358f8a8cd`
- **Scope:** Full Maven multi-module Java repository (`271` files)
- **Method:** Direct `GoGraphCtx v0.4.0` vs `CodeGraphContext 0.5.1` structural throughput and resource run (no JDK SemanticDB run on the Windows host)

| Tool | Files | Nodes | Total CALLS Edges | Strong-Tier Share | Index Time | Index Size |
|---|---:|---:|---:|---:|---:|---:|
| **`GoGraphCtx v0.4.0`** | 271 | 5,805 | 5,768 | **100.0%** (`5,768 / 5,768`) | **4,562 ms** | **842.4 KB** |
| `CodeGraphContext 0.5.1` | - | - | - | - | Timed out (>62 min) | 76.6 MB (partial) |

---

### C# (`JoshClose/CsvHelper`)

- **Commit:** `85f60c5ea6c117c9473788aeb79217231921a717`
- **Scope:** `src/CsvHelper` library project (`57` `.cs` files, 0 Roslyn compiler errors), **1,065** unique truth edges (`124` file pairs)
- **Oracle:** Roslyn `MSBuildWorkspace` (`.NET 10.0 SDK`, `net10.0` target, with `get_Item`/`set_Item` matched to `this[]` indexers)

| Tool | Reported | Right | Wrong | Missed | Precision (Certain) | Recall | F1 | File-Pair (Matched, P / R) | Index Time | Index Size |
|---|---:|---:|---:|---:|---:|---:|---:|---|---:|---:|
| **`GoGraphCtx v0.4.0`** | 1,171 | **1,029** | 142 | **36** | **87.87%** (87.87%) | **96.62%** | **0.9204** | **123/124** (76.88% / 99.19%) | **4,472 ms** | **154.2 KB** |
| `CodeGraphContext 0.5.1` | 846 | 691 | 155 | 374 | 81.68% (81.68%) | 64.88% | 0.7232 | 82/124 (78.10% / 66.13%) | 407,902 ms (6m48s) | 113.1 MB |

- **Edge overlap (truth = 1,065):** Both found `681` | `GoGraphCtx` only `348` | `CGC` only `10` | Missed by both `26`

---

### Ruby (`lostisland/faraday` & `sinatra/sinatra`)

- **Oracle:** Live `Ruby 4.1.0` runtime MRO (`ObjectSpace` + `source_location`) paired with `Prism` AST call traversal

#### `lostisland/faraday` (`lib/`, 38 files, 483 truth edges, `37076766`)

| Tool | Reported | Right | Wrong | Missed | Precision (Certain) | Recall | F1 | File-Pair (Matched, P / R) | Index Time | Index Size |
|---|---:|---:|---:|---:|---:|---:|---:|---|---:|---:|
| **`GoGraphCtx v0.4.0`** | 572 | **478** | 94 | **5** | **83.57%** (83.71%) | **98.96%** | **0.9062** | **77/77** (76.24% / 100.00%) | **309 ms** | **68.1 KB** |
| `CodeGraphContext 0.5.1` | 538 | 199 | 339 | 284 | 36.99% (60.27%) | 41.20% | 0.3898 | 53/77 (31.18% / 68.83%) | 262,791 ms (4m23s) | 70.9 MB |

- **Edge overlap (truth = 483):** Both found `199` | `GoGraphCtx` only `279` | `CGC` only `0` | Missed by both `5`

#### `sinatra/sinatra` (`lib/`, 7 files, 250 truth edges, `2e3f7913`)

| Tool | Reported | Right | Wrong | Missed | Precision (Certain) | Recall | F1 | File-Pair (Matched, P / R) | Index Time | Index Size |
|---|---:|---:|---:|---:|---:|---:|---:|---|---:|---:|
| **`GoGraphCtx v0.4.0`** | 275 | **247** | 28 | **3** | **89.82%** (89.82%) | **98.80%** | **0.9410** | **8/8** (88.89% / 100.00%) | **256 ms** | **35.7 KB** |
| `CodeGraphContext 0.5.1` | 282 | 150 | 132 | 100 | 53.19% (53.99%) | 60.00% | 0.5639 | 6/8 (75.00% / 75.00%) | 156,000 ms (2m36s) | 68.6 MB |

- **Edge overlap (truth = 250):** Both found `148` | `GoGraphCtx` only `99` | `CGC` only `2` | Missed by both `1`

---

## Release Latency & Synthetic Microbenchmarks (`v0.4.0` Linux CI)

Measured via [`cmd/ggctx-bench`](../cmd/ggctx-bench/main.go) on `linux/amd64` (`go1.26.12`, 4 vCPUs, published in [`v0.4.0/bench-report.json`](https://github.com/roshankumar0036singh/gographctx/releases/download/v0.4.0/bench-report.json)):

| Metric | Measured (`v0.4.0` Linux CI) | Windows (`86-windows.json`) | SLA Target |
|---|---:|---:|---|
| Flask-83 Python full index | **43.78 ms** / **34.88 MB RSS** | 906.59 ms / 57.00 MB RSS | `< 1,000 ms` / `< 80 MB` |
| Go-1000 monorepo full index | **219.97 ms** / **76.91 MB RSS** | 1,474.51 ms / 138.00 MB RSS | `< 3,000 ms` / `< 150 MB` |
| Incremental file body edit (p50 / p95) | **11.65 ms** / **12.40 ms** | 16.66 ms / 17.79 ms | `< 50 ms` |
| Incremental export edit (p50 / p95) | **11.12 ms** / **11.57 ms** | 18.07 ms / 22.40 ms | `< 100 ms` |
| MCP stdio query latency (p50 / p95) | **0.12 ms** / **1.32 ms** | 0.00 ms / 2.53 ms | `< 10 ms` p95 |
| CLI cold startup (`version`) | **3.21 ms** | 17.38 ms | `< 50 ms` |
| Static binary size (`CGO_ENABLED=0`, 8 languages) | **21.92 MB** | 21.10 MB (`v0.4.0`: 23.0 MB) | `< 30 MB` |

Snapshot size (`.ggctx/index.ggctx`) is also gated: Flask-83 must stay under 48 KB and Go-1000 under 450 KB.

### Multi-Tool Comparison (`flask-synth` CI Corpus)

| Tool | Category | Index Time (Linux CI) | Peak RSS | Query p95 | Call Graph | Impact BFS | Confidence Tiers | External DB / Runtime |
|---|---|---:|---:|---:|:---:|:---:|:---:|---|
| **`GoGraphCtx v0.4.0`** | Code-Graph MCP | **43.78 ms** | **34.88 MB** | **1.32 ms** | Yes | Yes | **Yes (8 tiers)** | None (single binary + `.ggctx`) |
| `CodeGraphContext` (0.9.0 CI / 0.5.1 Win) | Code-Graph MCP | 3,338.3 ms | 180.70 MB | 1,261.3 ms | Yes | Yes | Partial | Python + KuzuDB / Neo4j |
| `Universal Ctags 6.2.1` | Tag Indexer | 10.06 ms | 40.61 MB | n/a | No | No | No | None (47.6% homonym ambiguity) |
| `ast-grep` | AST Search CLI | - | 42.36 MB | 8.79 ms | No | No | No | None (`32,533` tokens/run) |
| `ripgrep 15.1.0` | Lexical Search | - | 43.61 MB | 4.21 ms | No | No | No | None (`58,651` tokens, 19.9% noise) |
| `Serena 2.1.0` (Windows `86`) | LSP MCP | 7,180.6 ms (Win) | 7.00 MB | - | Yes | No | No | Python + live language servers |
| `SCIP 0.6.8` (Windows `86`) | Compiler Oracle | 5,417.0 ms (Win) | 9.94 MB | n/a | Yes | No | No | Node/Python + project env |

---

## Reproducing & Caveats

1. **SCIP call extraction verification:** Raw SCIP indices emit reference occurrences for non-call symbols (imports, type references, callbacks passed as arguments, and destructured bindings). Every SCIP baseline here was filtered against the language's compiler/AST parser (`go/ast`, Python `ast`, TypeScript 5.8 AST, and `rust-analyzer` call/macro syntax checks) so only actual calls and instantiations inside named/module scopes count as ground truth.
2. **`psf/requests` file scope:** `scip-python` indexed the `19` core library modules under `src/requests/`; accuracy scores cover cross-calls within those 19 files (`37` total `.py` files when including `tests/`).
3. **`axios/axios` `tsconfig` note:** `scip-typescript` skips untyped `.js` files by default, so indexing ran against a temporary `checkJs: true` `tsconfig.json` covering all `263` `.js`/`.mjs`/`.cjs` files (`node_modules` and `dist` excluded).
4. **C# `CsvHelper` indexer matching:** Roslyn `MSBuildWorkspace` (`net10.0`) reports C# indexers as `this[]` in syntax while CLR/GoGraphCtx symbols emit `get_Item`/`set_Item`; the scorer treats those names as equivalent for indexer callers/callees.
5. **Java `google/gson`:** No JDK/SemanticDB oracle was executed on the Windows host, so `google/gson` reports structural graph metrics and indexing throughput directly against `cgc 0.5.1` (`cgc` timed out past `62` minutes while checkpointing `76.6 MB`).

Run the local synthetic + comparator suite directly with:

```bash
# Run the local synthetic + comparator suite
go run ./cmd/ggctx-bench --out-json bench/results/local.json --out-md bench/results/local.md

# Or run ggctx-bench across all pinned repositories in bench/real_repos.json
./bench/compare_cgc_real_repos.sh /tmp/ggctx-real-bench
```

`internal/bench/scip.go` and `cmd/ggctx-bench` auto-detect the dominant language across Go (`scip-go`), Python (`scip-python`), JS/TS (`scip-typescript`), Rust (`rust-analyzer scip`), Java (`scip-java`), C# (`scip-dotnet`, stripping `(+N)` overload tags), and Ruby (`scip-ruby`, preserving `?`/`!` method names).

---

### Exploratory CLI Query Latency & Peak RSS Sampling (Flask, Gin, Axios)

To complement the full `v0.4.0` accuracy suite above, the companion runner [`bench/real_repos.py`](../bench/real_repos.py) ([raw results](../bench/results/real-repos.json)) samples cold CLI indexing time, `psutil` peak process RSS (`MiB`), and per-invocation CLI query latency (`gographctx query get_callees` vs `cgc query`) against an earlier pre-`v0.4.0` commit (`33106dc` on Windows `amd64`, compared with `codegraphcontext 0.6.15` + KuzuDB):

| Repository (Commit) | Tool | Index Time | Peak RSS (MiB) | CLI Query Median (ms) | Stored `CALLS` Edges |
|---|---|---:|---:|---:|---:|
| `pallets/flask` (`2c1b30d`) | `GoGraphCtx` (`33106dc`) | **1.86 s** | **116.7** | **84.14 ms** | 1,220 |
| `pallets/flask` (`2c1b30d`) | `CodeGraphContext 0.6.15` | 140.02 s | 1,163.7 | 4,308.35 ms | 1,407 |
| `gin-gonic/gin` (`75ccf94`) | `GoGraphCtx` (`33106dc`) | **2.80 s** | **360.6** | **97.40 ms** | 1,833 |
| `gin-gonic/gin` (`75ccf94`) | `CodeGraphContext 0.6.15` | 47.17 s | 861.2 | 4,087.40 ms | 1,395 |
| `axios/axios` (`b2cb45d`) | `GoGraphCtx` (`33106dc`) | **2.97 s** | **144.9** | **129.81 ms** | 355 |
| `axios/axios` (`b2cb45d`) | `CodeGraphContext 0.6.15` | 65.67 s | 894.5 | 4,000.98 ms | 238 |

*Note:* Query times above measure cold CLI subprocess invocations (including process startup, store open, and formatting) across 4 sampled callers per repository rather than warm MCP stdio latency. Refer to the 8-language `v0.4.0` oracle tables above for whole-repository accuracy.
