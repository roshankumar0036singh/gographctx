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

### Nix flakes

With Nix installed and the `nix-command` and `flakes` features enabled, build
or run the CLI from a checkout containing `flake.nix`:

```bash
nix build .#gographctx
./result/bin/gographctx version
nix run . -- --help
```

To install it without a checkout, use a release tag that includes the flake:
`nix profile add github:roshankumar0036singh/gographctx/<tag>` (replace
`<tag>` with the actual release tag). Pinning a tag or commit together with
the committed `flake.lock` pins the source and Nixpkgs revision. The fixed
`vendorHash` checks the downloaded Go dependency tree; the Nix package builds
from source rather than downloading a prebuilt release archive. For prebuilt
archives, use the release's `checksums.txt` instead.

The package uses the same pure-Go CLI path and version metadata as the release.
When Go dependencies change, recalculate the vendor hash with a Nix build and
commit the updated hash; when updating Nixpkgs, commit the new lock file.
Do not edit a lock hash by hand.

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
| `gographctx stats <path> [--audit]` | Read graph stats directly from `.ggctx/index.ggctx`; optionally show resolution diagnostics |
| `gographctx export [path] --out <bundle.ggctx.tar.gz>` | Export the existing index store to a portable bundle |
| `gographctx import <bundle.ggctx.tar.gz> [path]` | Import a bundle into the target repository's index store |
| `gographctx version` | Print `gographctx` CLI version and binary format version |
| `gographctx completion <shell>` | Generate shell tab-completion scripts |

When using `serve --http` or `watch --http`, set `--auth-token <token>` or
`GGCTX_HTTP_TOKEN` to require an `Authorization: Bearer <token>` header. HTTP
binds to loopback by default; non-loopback addresses are refused unless a token
is configured or `--allow-insecure-remote` is explicitly supplied.

### Draw one hop of callers

Which `GetCallers` method reaches `getCallersLocked`? Try this from the
GoGraphCtx checkout with `gographctx` on your PATH. The two callers have
the same short name. The [optional SVG example](examples/callers.mjs)
keeps their UIDs separate and shows the receiver and first call site.

The example uses Node.js 20+ and a local renderer. Install it with
`go install github.com/NexusFox88/iso-topology/cmd/isotopo@v0.36.0`
and make sure `isotopo` is on PATH. The commands below install the
JavaScript SDK in a temporary directory and render the query locally.

```sh
out=$(mktemp -d)
gographctx query get_callers --path . --format json --quiet \
  --args '{"symbol":"getCallersLocked","limit":3}' > "$out/callers.json"
cp docs/examples/callers.mjs "$out/"
cd "$out"
npm install --prefix . --ignore-scripts --save-exact @nexusfox88/iso-topology-sdk@0.1.0
node callers.mjs callers.json > callers.svg
node callers.mjs callers.json iso > callers-iso.svg
```

Solid arrows show `CALLS`. Dashed arrows show `LIKELY_CALLS`. To exclude
inferences, add `"include_likely":false` to the query arguments. The example
draws one to three callers, marks truncated results and rejects self-calls
and parallel edges. Keep the JSON for the full list of returned call sites.

The HTTP endpoint only accepts `Origin` headers from loopback origins
(`localhost`, `127.0.0.1`, `::1`) by default. Use `--cors-origin <origin>`
(comma-separated) to allow additional origins, e.g.
`--cors-origin https://example.com`. Requests from a non-allowlisted origin
receive `403 Forbidden`, and POST bodies larger than 4 MiB receive
`413 Payload Too Large` with a JSON-RPC error body.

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

### Resolution audit

`gographctx stats <path> --audit [--format json]` reports distinct certain/likely call edges, separate unresolved/ambiguous/external call-site counts, and the ten most frequent unresolved/ambiguous reasons and expressions (excluding external sites, ordered by descending count then pattern). Missing reasons are marked `(no recorded reason)`; expressions fall back to the recorded lookup key if absent. JSON output adds an `audit` object; without `--audit`, stats output is unchanged. The existing index is read without re-indexing.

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
  "languages": ["go", "python", "typescript", "javascript", "rust", "java", "csharp"]
}
```

Supported environment overrides:
`GGCTX_WORKERS`, `GGCTX_TOKEN_BUDGET`, `GGCTX_DEBOUNCE_MS`, `GGCTX_COMPRESS_SNAPSHOTS`, `GGCTX_SYNC_WRITES`, `GGCTX_WAL_COMPACT_BYTES`, `GGCTX_DATA_DIR`, `GGCTX_IGNORE_FILE`, `GGCTX_USE_GITIGNORE`, `GGCTX_FOLLOW_SYMLINKS`, `GGCTX_MAX_CALL_CHAIN_DEPTH`, `GGCTX_MAX_SEARCH_RESULTS`, `GGCTX_LANGUAGES`.

### `.ggctxignore`

Uses gitignore-compatible syntax (`#` comments, `!` negation, `/` anchoring, `**` recursive globs, directory trailing slashes) layered on top of nested `.gitignore` files and built-in ignores (`.git/`, `node_modules/`, `vendor/`, `.venv/`, `target/`, `.ggctx/`, etc.).

---

## IDE & Coding Agent MCP Setup

Every config below starts `gographctx` as a stdio MCP server:

- `gographctx serve <repo>` loads or builds the index and serves MCP from it.
- `gographctx watch <repo>` serves MCP the same way and re-indexes changed files while you edit.

Before you paste a path:

- **The binary must be on `PATH`.** Run `gographctx version` in a terminal. If that fails, put the absolute path to the binary in `"command"` instead (`C:\\Users\\you\\bin\\gographctx.exe` on Windows).
- **Cursor and Claude Desktop need an absolute path to the repository.** `${workspaceFolder}` is a VS Code variable.
- **Windows paths in JSON:** escape each backslash (`C:\\src\\my-repo`) or write forward slashes (`C:/src/my-repo`).
- **WSL:** in a VS Code WSL Remote window the MCP server starts inside WSL. Use the Linux repository path (`/home/you/my-repo`), not the Windows path.

### Claude Code
```bash
claude mcp add gographctx -- gographctx serve /path/to/your/repo
```
*(Use `gographctx watch /path/to/your/repo` instead if you want live incremental re-indexing while editing.)*

### VS Code Copilot MCP (`.vscode/mcp.json`)

Save this file in the repository root. It starts the server from the workspace folder when Copilot Chat (Agent mode) first uses it.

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

`${workspaceFolder}` expands to the repository root in a single-folder workspace. In a multi-root workspace, or when the repository is a subfolder, replace it with an absolute path. If `gographctx` is not on `PATH`, replace `"command"` with the absolute path to the binary.

### Cursor (`.cursor/mcp.json` or `~/.cursor/mcp.json`)

Use `.cursor/mcp.json` in the repository for a project-scoped server, or `~/.cursor/mcp.json` for all projects.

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

Use `"serve"` instead of `"watch"` if you do not want the server to re-index files as you edit. On Windows, escape the backslashes in the path, or use forward slashes:

```json
{
  "mcpServers": {
    "gographctx": {
      "command": "C:\\Users\\you\\bin\\gographctx.exe",
      "args": ["watch", "C:\\src\\my-repo"]
    }
  }
}
```

### Claude Desktop (`claude_desktop_config.json`)

Add the server to:

| Platform | Config file |
|---|---|
| macOS | `~/Library/Application Support/Claude/claude_desktop_config.json` |
| Windows | `%APPDATA%\Claude\claude_desktop_config.json` |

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

Save the file and restart Claude Desktop. Put the absolute path to the repository in `"args"` (and to the binary in `"command"` if it is not on `PATH`). If you edit files outside GoGraphCtx, `"watch"` keeps the index current; `"serve"` uses the index as it is.

### Windsurf and Cline

Use the same `mcpServers` block as the Cursor example in that editor's MCP settings file.
