<div align="center">

<p>
  <strong>English</strong> ·
  <a href="README.zh-CN.md">简体中文</a> ·
  <a href="README.ja.md">日本語</a> ·
  <a href="README.ko.md">한국어</a> ·
  <a href="README.es.md">Español</a> ·
  <a href="README.pt-BR.md">Português (BR)</a> ·
  <a href="README.de.md">Deutsch</a> ·
  <a href="README.fr.md">Français</a>
</p>

<img src="docs/assets/banner-light-animated.gif" alt="GoGraphCtx: Single-Binary Code Graph Indexer and Confidence-Aware MCP Server" width="100%"/>

<h1>GoGraphCtx</h1>

<p>
  <strong>Single-Binary, Zero-Dependency Code Graph Indexer &amp; Confidence-Aware MCP Server for AI Coding Agents</strong>
</p>

<p>
  <a href="https://mcprush.com/to/gographctx-mcp?ref=badge"><img height="20" src="https://mcprush.com/badge/gographctx-mcp/score.svg" alt="GoGraphCtx MCP on mcprush" /></a>
  <a href="https://m8ven.ai/mcp/roshankumar0036singh-gographctx-8guk9w?s=readme"><img src="https://m8ven.ai/badge/mcp/roshankumar0036singh-gographctx-8guk9w?v=dd88a7ba9bd13a16b4f7c9a81a71be13" alt="M8ven Score" height="20"></a>
  <a href="https://github.com/roshankumar0036singh/gographctx/actions/workflows/unit-tests.yml"><img src="https://github.com/roshankumar0036singh/gographctx/actions/workflows/unit-tests.yml/badge.svg" alt="Unit Tests"></a>
  <a href="https://github.com/roshankumar0036singh/gographctx/actions/workflows/lint-security.yml"><img src="https://github.com/roshankumar0036singh/gographctx/actions/workflows/lint-security.yml/badge.svg" alt="Lint & Security"></a>
  <img src="https://img.shields.io/badge/Go-1.25+-00ADD8?logo=go&logoColor=white" alt="Go 1.25+">
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-green.svg" alt="MIT License"></a>
  <img src="https://img.shields.io/badge/Binary-21.9%20MB%20Static-22c55e" alt="21.9 MB Static Binary">
  <img src="https://img.shields.io/badge/Database-Zero%20External%20DB-0ea5e9" alt="Zero External DB">
  <img src="https://img.shields.io/badge/Languages-8%20Built--In-f59e0b" alt="8 Languages Built-In">
  <img src="https://img.shields.io/badge/MCP-13%20Focused%20Tools-8b5cf6" alt="13 MCP Tools">
  <a href="CONTRIBUTING.md"><img src="https://img.shields.io/badge/PRs-Welcome-brightgreen.svg" alt="PRs Welcome"></a>
</p>

<p>
  <em>Give Claude Code, Cursor, Windsurf, VS Code Copilot, and Cline an accurate, token-budgeted call graph, blast-radius analysis, and repository structure across <strong>8 languages</strong>: <strong>43.8 ms</strong> on Flask-scale Python repos and <strong>91-99% call precision</strong> on real codebases, with <strong>zero Neo4j, Docker, or Python dependencies</strong>.</em>
</p>

</div>

---

## Short Interactive Demo

<p align="center">
  <img src="docs/assets/gographctx-demo.gif" alt="GoGraphCtx Terminal Demo: sub-second indexing, get_impact MCP response, and millisecond live file watch" width="100%"/>
</p>

<details>
<summary><strong>View Architecture &amp; Comparison Visual</strong></summary>
<p align="center">
  <img src="docs/assets/comparison-light.png" alt="Why GoGraphCtx vs Grep and Legacy Graph DBs Infographic" width="100%"/>
</p>
</details>

---

## Why Use GoGraphCtx?

AI coding agents struggle on real codebases for three reasons:

1. **The "Context Tax" of `grep` and `glob`:** Agents waste thousands of tokens and dozens of round-trips scanning comments, imports, and homonyms (`Service.run` vs `Job.run`) instead of traversing actual cross-file call chains.
2. **Silent Guesses in Heuristic Graph Tools:** Legacy code-graph tools often emit fallback guesses (substring path matches or alphabetical-first matches) as verified call edges, causing agents to miss callers or refactor the wrong function.
3. **Heavy Infrastructure:** Python/Cypher graph servers require Neo4j/FalkorDB/Docker containers, ~90 pip dependencies, or brittle per-language LSP setups, taking seconds per query and hundreds of megabytes of RAM.

**GoGraphCtx solves all three in one 21.9 MB static binary (`v0.4.0`):**
- **Pure-Go AST & Resolution Engine (8 Languages):** Compiled-in `gotreesitter` parsers (`CGO_ENABLED=0`) for **Go, Python, TypeScript/TSX, JavaScript/JSX, Rust, Java, C#, and Ruby**.
- **8-Tier Confidence Model:** Every edge carries explicit confidence (`certain` vs `LIKELY_CALLS` vs `CallSite` evidence). Speculative guesses are never misrepresented as verified facts.
- **Zero External Graph Database:** Builds an indexed in-memory graph and persists an atomic, zstd-compressed binary snapshot + CRC32C Write-Ahead Log (`.ggctx/index.ggctx`, ~35 KB to 1.3 MB even on multi-hundred-file repos).
- **13 Token-Budgeted MCP Tools:** Designed around strict LLM context budgets (`default: 4000` tokens) with binary-search shrinking, repo-relative paths, and confidence summaries instead of 30 to 50 noisy overlapping tools.
- **Real-Time Incremental Watcher (`11.6 ms` p50):** `fsnotify` re-indexes changed files and affected reverse-dependents in milliseconds alongside live MCP serving.

---

## 30-Second Quickstart

### 1. Install (No Go Required)

**macOS / Linux:**
```bash
curl -fsSL https://raw.githubusercontent.com/roshankumar0036singh/gographctx/main/scripts/install.sh | sh
```

**Homebrew (macOS / Linux):**
```bash
brew install --formula https://github.com/roshankumar0036singh/gographctx/releases/latest/download/gographctx.rb
```

**Windows (PowerShell):**
```powershell
irm https://raw.githubusercontent.com/roshankumar0036singh/gographctx/main/scripts/install.ps1 | iex
```

**Go toolchain (`Go 1.25+`) or [GitHub Releases](https://github.com/roshankumar0036singh/gographctx/releases):**
```bash
go install github.com/roshankumar0036singh/gographctx/cmd/gographctx@latest
```
*(Or build locally from source: `git clone https://github.com/roshankumar0036singh/gographctx.git && cd gographctx && make build`.)*

### 2. Index & Query Any Repository
```bash
# Index a repository in ~0.5s (creates .ggctx/index.ggctx)
gographctx index ./your-repo

# Check index statistics & resolution coverage
gographctx stats ./your-repo

# Run an impact analysis query directly from CLI
gographctx query get_impact pkg::Service::Handle --path ./your-repo
```

### 3. Connect Your AI Coding Agent (MCP)

<details open>
<summary><strong>Claude Code</strong></summary>

```bash
claude mcp add gographctx -- gographctx watch /absolute/path/to/your/repo
```
</details>

<details>
<summary><strong>Cursor / Windsurf / Claude Desktop / Cline</strong></summary>

Add to `~/.cursor/mcp.json` or `claude_desktop_config.json`:
```json
{
  "mcpServers": {
    "gographctx": {
      "command": "gographctx",
      "args": ["watch", "/absolute/path/to/your/repo"]
    }
  }
}
```
</details>

<details>
<summary><strong>VS Code Copilot MCP (<code>.vscode/mcp.json</code>)</strong></summary>

```json
{
  "servers": {
    "gographctx": {
      "type": "stdio",
      "command": "gographctx",
      "args": ["serve", "${workspaceFolder}"]
    }
  }
}
```
</details>

---

## Measured Benchmarks & Real-Repository Validation (`v0.4.0`)

Measured directly on **`GoGraphCtx v0.4.0`** against **`CodeGraphContext (cgc) 0.5.1`** (`kuzudb`) and compiler/runtime ground-truth oracles across 9 real repositories (`bench/results/v0.4.0-real-repos.json`):

| Language | Repository | Oracle | GGCTX Precision / Recall (F1) | GGCTX Time / Size | CGC Precision / Recall (F1) | CGC Time / DB |
|---|---|---|---|---|---|---|
| **Go** | `gin-gonic/gin` | `scip-go` + `go/ast` | **91.3% / 97.0%** (0.941) | **1.59 s** / **293 KB** | 59.0% / 83.2% (0.691) | 3,055 s / 104.7 MB |
| **Python** | `psf/requests` | `scip-python` + `ast` | **91.6% / 89.4%** (0.905) | **0.71 s** / **130 KB** | 77.6% / 78.8% (0.782) | 860 s / 80.2 MB |
| **JavaScript** | `axios/axios` | `scip-typescript` + TS AST | **88.8% / 62.8%** (0.736) | **5.75 s** / **430 KB** | timed out (>68m) | 96.8 MB partial |
| **TypeScript** | `colinhacks/zod` | `scip-typescript` + TS AST | **79.1% / 84.6%** (0.817) | **18.24 s** / **1.28 MB** | timed out (>62m) | 71.5 MB partial |
| **Rust** | `hyperium/http` | `rust-analyzer scip` | **98.7% / 70.8%** (0.825) | **2.50 s** / **158 KB** | 57.2% / 45.6% (0.507) | 222 s / 62.9 MB |
| **Java** | `google/gson` | Structural (271 files) | 5,805 nodes / 5,768 edges | **4.56 s** / **842 KB** | timed out (>62m) | 76.6 MB partial |
| **C#** | `JoshClose/CsvHelper` | Roslyn `net10.0` | **87.9% / 96.6%** (0.920) | **4.47 s** / **154 KB** | 81.7% / 64.9% (0.723) | 408 s / 113.1 MB |
| **Ruby** | `lostisland/faraday` | Ruby 4.1 + Prism | **83.6% / 99.0%** (0.906) | **0.31 s** / **68 KB** | 37.0% / 41.2% (0.390) | 263 s / 70.9 MB |
| **Ruby** | `sinatra/sinatra` | Ruby 4.1 + Prism | **89.8% / 98.8%** (0.941) | **0.26 s** / **36 KB** | 53.2% / 60.0% (0.564) | 156 s / 68.6 MB |

**Linux Release CI (`v0.4.0` `linux/amd64`):** `43.78 ms` Flask-83 index (`34.88 MB` RSS), `219.97 ms` Go-1000 monorepo index (`76.91 MB` RSS), `11.65 ms` incremental body edit p50, `1.32 ms` MCP query p95, `3.21 ms` CLI startup, `21.92 MB` static binary.

### How GoGraphCtx Compares Against Other Code Intelligence Tools

| Tool | Category | Runtime / Setup | Call Graph | Impact BFS | Confidence Tiers | Key Trade-off vs GoGraphCtx |
|---|---|---|---|---|---|---|
| **GoGraphCtx (`v0.4.0`)** | Code-Graph MCP | **21.9 MB static Go binary**, zero external DB | Yes | Yes (`get_impact`) | **Yes** (8 tiers + `LIKELY_CALLS` + `unresolved_hints`) | **89-99% real-repo precision** (`97-99%` Go/C#/Ruby recall), sub-second to few-second index, zero DB setup |
| **CodeGraphContext (CGC)** | Code-Graph MCP | Python + ~90 pip deps + KuzuDB / Neo4j / FalkorDB | Yes | Yes | Partial (emits Tier 7-8 guesses as edges) | Lower precision (`37-82%` across real repos), minutes-long indexing, 63-113 MB DB per repo |
| **SCIP** (`scip-python`, `scip-go`, `rust-analyzer`) | Compiler Oracle | Language toolchain + build dependencies | Yes | External script | Exact compiler oracle | Requires buildable env and full project dependencies installed |
| **Universal Ctags** | Tag Indexer | Native CLI binary | No | No | No | No cross-file call graph or receiver type resolution (47.6% ambiguity) |
| **ast-grep (`sg`)** | AST Search CLI | Rust binary | No | No | Exact syntax match | Great ad-hoc syntax search, no persistent call/impact graph |
| **Serena** | LSP MCP Server | Python + live language servers (`pyright`, `gopls`) | Yes | Limited | Type-checker-backed | Heavier LSP warmup (`7.2s` Win) and 50+ tool context footprint |
| **ripgrep (`rg`)** | Lexical Search | Rust binary | No | No | Text only | Fast regex, ~20% lexical noise and `58k+` token volume vs `13k` for GoGraphCtx |

See [docs/benchmarks.md](docs/benchmarks.md) for full per-language tables, file-pair accuracy, edge overlap, reproduction steps, and caveats.

---

## 14 Focused MCP Tools

| Tool | Purpose | Key Parameters |
|---|---|---|
| `find_symbol` | Pattern/kind/file/language symbol lookup | `name`, `kind`, `file`, `language`, `exported_only`, `limit` |
| `get_callers` | Direct callers with confidence tier & call sites | `symbol`, `file`, `include_likely`, `limit` |
| `get_callees` | Direct callees with confidence tier & call sites | `symbol`, `file`, `include_likely`, `limit` |
| `get_impact` | Transitive reverse-dependency blast radius | `symbol`, `file`, `max_depth`, `limit` |
| `file_outline` | Structured imports, classes, functions, fields, vars | `file`, `include_private` |
| `search_code` | Multi-filter query with cyclomatic complexity | `name_pattern`, `qname_pattern`, `kinds`, `min_complexity`, `max_complexity` |
| `repo_overview` | Repo metrics, language mix & coverage summary | `include_top_complex`, `limit` |
| `get_hierarchy` | Type inheritance/interface & method override hierarchy | `symbol`, `file`, `direction`, `max_depth`, `limit` |
| `trace_path` | Shortest directed call/dependency paths between symbols | `from_symbol`, `to_symbol`, `max_depth`, `max_paths`, `edge_scope` |
| `find_references` | All calls, types, field uses & hierarchy references | `symbol`, `file`, `kind_filter`, `include_likely`, `limit` |
| `find_dead_code` | Potentially unused symbols with zero incoming edges | `file_pattern`, `kinds`, `exclude_exported`, `include_entrypoints`, `limit` |
| `get_dependencies` | File/package import graph & circular import detection | `target`, `direction`, `include_external`, `detect_cycles`, `limit` |
| `get_symbol_source` | Token-efficient `[start_line, end_line]` source reader | `symbol`, `file`, `context_lines`, `max_lines` |
| `find_implementations` | Concrete implementers/subtypes across interfaces, traits & mixins | `symbol`, `file`, `transitive`, `max_depth`, `include_likely`, `limit` |

Full JSON schemas and envelope examples are documented in [docs/mcp-tools.md](docs/mcp-tools.md).

---

## Comprehensive Documentation

- **[MCP Tools Reference](docs/mcp-tools.md)** - Complete schemas, confidence summaries, and token-budget truncation behavior
- **[CLI, Configuration & IDE Setup](docs/cli-and-config.md)** - `index`, `serve`, `watch`, `query`, `stats`, `.ggctxrc`, `.ggctxignore`, `GGCTX_*` env vars, and editor configs
- **[Architecture & Storage](docs/architecture.md)** - In-memory `Graph`/`ReadView`, compact `.ggctx` binary snapshots, CRC32C WAL, 8-tier resolver, and `fsnotify` watcher
- **[Language Support Matrix](docs/languages.md)** - Go, Python, TypeScript/TSX, JavaScript/JSX, Rust, Java, C#, Ruby, and Elixir AST + resolution capabilities
- **[Benchmarks & SCIP Validation](docs/benchmarks.md)** - Reproducible `v0.4.0` real-repo benchmarks across 8 languages and multi-tool comparison suite
- **[Contributing Guide](CONTRIBUTING.md)** · **[Security Policy](SECURITY.md)** · **[Code of Conduct](CODE_OF_CONDUCT.md)** · **[MIT License](LICENSE)**

---

## Roadmap (`v0.4` & Next)

- **Shipped in `v0.4.0`:** Full C# and Ruby parser/resolver support, npm (`@gograph/gographctx`), PyPI (`gographctx`), Homebrew tap, Scoop manifest, and real-repo validation across 8 language ecosystems
- **Next:** Expanding JavaScript/TypeScript object-literal export tracing, Rust local-variable trait method resolution, and multi-repository workspace linking

---

## Contributing & Community

Contributions of all sizes are welcome! Check [CONTRIBUTING.md](CONTRIBUTING.md) to set up your local environment, add new language resolvers, or run `make bench-suite`.

If GoGraphCtx saves tokens and time for your AI coding workflow, please consider giving the repository a **Star**!

<!-- mcp-name: io.github.roshankumar0036singh/gographctx -->
