# CLI, Configuration & IDE Integration Guide

## Installation

### Prebuilt Static Binary (No Go Required)
* **macOS / Linux:**
  ```bash
  curl -fsSL https://raw.githubusercontent.com/roshankumar0036singh/gographctx/main/scripts/install.sh | sh
  ```
* **Windows (PowerShell):**
  ```powershell
  irm https://raw.githubusercontent.com/roshankumar0036singh/gographctx/main/scripts/install.ps1 | iex
  ```
* **Direct Downloads:** Prebuilt archives and SHA256 `checksums.txt` are published on [GitHub Releases](https://github.com/roshankumar0036singh/gographctx/releases).
* **Via Go (`Go 1.25+`):**
  ```bash
  go install github.com/roshankumar0036singh/gographctx/cmd/gographctx@latest
  ```

---

## CLI Commands

```text
gographctx <command> [flags] [args]
```

| Command | Purpose |
|---|---|
| `gographctx index <path>` | Discover, parse, resolve, and persist `.ggctx/index.ggctx` + `manifest.json` |
| `gographctx serve [path] [--http addr]` | Load (or build) the index and start the MCP JSON-RPC server over stdio or Streamable HTTP/SSE (`--http 127.0.0.1:8765`) |
| `gographctx watch [path] [--http addr]` | Watch filesystem changes incrementally while serving MCP over stdio, HTTP/SSE, or `--no-mcp` headless |
| `gographctx query <tool> [arguments] --path <repo>` | Execute any of the 13 MCP tools from the CLI (`--format json` or `text`) |
| `gographctx stats <path>` | Read repository graph & resolution stats directly from `.ggctx/index.ggctx` |
| `gographctx export [path] --out <bundle.ggctx.tar.gz>` | Export the existing index store to a portable bundle |
| `gographctx import <bundle.ggctx.tar.gz> [path]` | Import a bundle into the target repository's index store |
| `gographctx version` | Print `gographctx` CLI version and binary format version |
| `gographctx completion <shell>` | Generate shell tab-completion scripts |

### Shell completion

Generate a script for your shell. Completion suggests commands, MCP tool names
after `query`, and supported shell names after `completion`.

- **Bash:** `source <(gographctx completion bash)`
- **Zsh:** run `autoload -Uz compinit && compinit`, then `source <(gographctx completion zsh)`
- **Fish:** `gographctx completion fish | source`
- **PowerShell:** `gographctx completion powershell | Out-String | Invoke-Expression`

Run the appropriate command in your shell profile to enable completion in new sessions.

### Query Flags
In addition to common flags below, `gographctx query` supports `--path <repo>` (default `.`), `--symbol <name|qname>`, `--file <relpath>`, `--target <path|package>` (`get_dependencies`), `--limit <n>` (mapped to `max_paths` for `trace_path` and `max_lines` for `get_symbol_source`), `--depth <n>` (`get_impact`, `get_hierarchy`, or `trace_path`), and `--args '<json>'`. `--from <symbol>` and `--to <symbol>` provide the `trace_path` endpoints. Positional shortcuts also accept `find_dead_code <file-pattern>`, `get_dependencies <target>`, and `trace_path <from-symbol> <to-symbol>`.

### Portable index bundles

Export an existing index and import it into another checkout of the corresponding source:

```bash
gographctx index ./your-repo
gographctx export ./your-repo --out ./your-repo.ggctx.tar.gz
gographctx import ./your-repo.ggctx.tar.gz ./other-checkout
gographctx stats ./other-checkout
```

- Both commands default the repository path to `.` and respect the configured index store directory.
- Export defaults to `<repo-directory-name>.ggctx.tar.gz` in the current directory when `--out` is omitted.
- Import requires the bundle path and refuses to replace an existing index unless `--force` is supplied. Use that flag only when replacement is intended.
- Both commands accept `--format json` (default `text`) for structured output.
- Bundles transfer index data, not the repository's source checkout. Keep the target source revision consistent with the exported index; re-index if the source differs.

### Common Flags

| Flag | Description |
|---|---|
| `--config <file>` | Custom `.ggctxrc` file path |
| `--force` | Ignore `manifest.json` smart cache and perform a full re-index |
| `--workers <n>` | Override worker concurrency |
| `--format <json\|text>` | Output format (`json` or `text`) |
| `--verbose` | Emit detailed stage timings and diagnostics to `stderr` |
| `--no-mcp` | (`watch` only) Run file watcher updates without attaching MCP stdio |

> Flags can appear either before or after positional arguments (e.g., `gographctx index ./repo --force`).

---

## Configuration (`.ggctxrc` & Environment Variables)

Configuration precedence: **Defaults → `<repo>/.ggctxrc` (or `--config`) → `GGCTX_*` environment variables → CLI flags**.

`.ggctxrc` supports JSON or `key = value` syntax:

```json
{
  "workers": 8,
  "token_budget": 4000,
  "debounce_ms": 100,
  "compress_snapshots": true,
  "sync_writes": false,
  "wal_compact_threshold_bytes": 4194304,
  "data_dir": ".ggctx",
  "ignore_file": ".ggctxignore",
  "use_gitignore": true,
  "follow_symlinks": false,
  "max_call_chain_depth": 10,
  "max_search_results": 100,
  "languages": ["go", "python", "typescript", "javascript", "rust", "java"]
}
```

Supported environment overrides:
`GGCTX_WORKERS`, `GGCTX_TOKEN_BUDGET`, `GGCTX_DEBOUNCE_MS`, `GGCTX_COMPRESS_SNAPSHOTS`, `GGCTX_SYNC_WRITES`, `GGCTX_WAL_COMPACT_BYTES`, `GGCTX_DATA_DIR`, `GGCTX_IGNORE_FILE`, `GGCTX_USE_GITIGNORE`, `GGCTX_FOLLOW_SYMLINKS`, `GGCTX_MAX_CALL_CHAIN_DEPTH`, `GGCTX_MAX_SEARCH_RESULTS`, `GGCTX_LANGUAGES`.

### `.ggctxignore`

Uses gitignore-compatible syntax (`#` comments, `!` negation, `/` anchoring, `**` recursive globs, directory trailing slashes) layered on top of nested `.gitignore` files and built-in ignores (`.git/`, `node_modules/`, `vendor/`, `.venv/`, `target/`, `.ggctx/`, etc.).

---

## IDE & Coding Agent MCP Setup

### Claude Code
```bash
claude mcp add gographctx -- gographctx serve /path/to/your/repo
```
*(Use `gographctx watch /path/to/your/repo` instead if you want live incremental re-indexing while editing.)*

### Cursor / Windsurf / Claude Desktop / Cline (`mcpServers`)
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

### VS Code Copilot MCP (`.vscode/mcp.json`)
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
