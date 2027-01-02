# GoGraphCtx MCP Tools Reference

GoGraphCtx implements the **Model Context Protocol (MCP)** over stdio (`initialize`, `ping`, `tools/list`, `tools/call`) with both **newline-delimited JSON** and **`Content-Length`** framing. Rather than exposing raw graph queries or bloating LLM context with 30–50 overlapping tools, GoGraphCtx exposes **14 focused, read-only tools** with token budgets (`default: 4000`) and confidence metadata.

---

## Envelope Format (Returned by All 14 Tools)

Every `tools/call` response wraps the tool result in a deterministic JSON envelope:

```json
{
  "tool": "get_impact",
  "summary": "2 impacted symbol(s) across 2 file(s) within depth 3",
  "truncated": false,
  "total": 2,
  "returned": 2,
  "confidence_summary": {
    "certain": 2,
    "likely": 0,
    "unresolved": 0,
    "overall_label": "certain",
    "min_confidence": 0.95,
    "max_confidence": 0.95
  },
  "metadata": {
    "tool": "get_impact",
    "index_version": 1,
    "repo_name": "my-service",
    "timestamp": "2026-11-28T00:00:00Z",
    "resolution_coverage": 1.0,
    "token_budget": 4000,
    "estimated_tokens": 382
  },
  "data": { ... }
}
```

- **Explicit Truncation:** When results exceed `token_budget` (estimated as `ceil(chars / 4)`), items are binary-searched down to fit strictly inside the budget and `"truncated": true`, `"total": N`, `"returned": M` are set explicitly.
- **Path Stripping:** Source paths in MCP graph results use normalized repository-relative POSIX paths.

---

## 1. `find_symbol`

Find functions, methods, classes, structs, interfaces, enums, variables, properties, or type aliases.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `name` | `string` | No | Name or glob pattern (`*`, `?`; plain text matches case-insensitive substring) |
| `kind` | `string` | No | `Function`, `Class`, `Struct`, `Interface`, `Enum`, `Variable`, `TypeAlias`, `Property` |
| `file` | `string` | No | Repo-relative file path or glob |
| `language` | `string` | No | `go`, `python`, `typescript`, `tsx`, `javascript`, `rust`, `java` |
| `exported_only` | `boolean` | No | Return only exported/public symbols (default `false`) |
| `limit` | `integer` | No | Max items `1..200` (default `50`) |

---

## 2. `get_callers`

Return direct callers of a target function or method, enriched with resolution tier, numeric confidence, label (`"certain"` or `"likely"`), and exact source call sites.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `symbol` | `string` | **Yes** | Short name, `qualified_name` (e.g. `pkg::Type::Method`), or 32-char UID hex |
| `file` | `string` | No | Optional repo-relative file path to disambiguate colliding short names |
| `include_likely` | `boolean` | No | Include Tier 7 `LIKELY_CALLS` candidates (default `true`) |
| `limit` | `integer` | No | Max edges `1..200` (default `50`) |

---

## 3. `get_callees`

Return direct functions and methods invoked by a source symbol. Accepts the exact same parameters (`symbol`, `file`, `include_likely`, `limit`) as `get_callers`.

---

## 4. `get_impact`

Compute transitive reverse-dependency blast radius via BFS up to `max_depth` hops, preserving both the hop path (`via`) and weakest-link certainty (`certain: true|false`, `effective_tier`).

| Parameter | Type | Required | Description |
|---|---|---|---|
| `symbol` | `string` | **Yes** | Target symbol name, `qualified_name`, or 32-char UID hex |
| `file` | `string` | No | Optional disambiguating file path |
| `max_depth` | `integer` | No | Max traversal hops `1..10` (default `3`) |
| `limit` | `integer` | No | Max impacted entries `1..200` (default `50`) |

---

## 5. `file_outline`

Return a structured outline (module, imports, classes/structs/interfaces/fields, functions/methods, variables, type aliases) for a single indexed file.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `file` | `string` | **Yes** | Repository-relative file path |
| `include_private` | `boolean` | No | Include unexported/private symbols (default `true`) |

---

## 6. `search_code`

Multi-criteria search across symbols with cyclomatic complexity filtering and pagination.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `name_pattern` | `string` | No | Symbol name glob or substring |
| `qname_pattern` | `string` | No | Qualified name glob or substring |
| `kinds` | `string[]` | No | Node kind list |
| `languages` | `string[]` | No | Language list |
| `file_pattern` | `string` | No | File glob or substring |
| `exported_only` | `boolean` | No | Exported symbols only |
| `min_complexity` | `integer` | No | Minimum cyclomatic complexity (`>= 0`) |
| `max_complexity` | `integer` | No | Maximum cyclomatic complexity (`0` = unbounded) |
| `offset` | `integer` | No | Pagination offset |
| `limit` | `integer` | No | Max items `1..200` (default `50`) |

---

## 7. `repo_overview`

Aggregate repository statistics: indexed file count, symbol/edge counts, language distribution, resolution coverage, complexity buckets, and top complex functions.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `include_top_complex` | `boolean` | No | Include `top_complex_functions` list (default `true`) |
| `limit` | `integer` | No | Max complex functions `1..50` (default `10`) |

---

## 8. `get_hierarchy`

Inspect type inheritance, interface relationships, and method overrides or implementations.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `symbol` | `string` | **Yes** | Type or method name, qualified name, or 32-character UID hex |
| `file` | `string` | No | Repository-relative path to disambiguate the symbol |
| `direction` | `string` | No | `both`, `ancestors`, or `descendants` (default `both`) |
| `max_depth` | `integer` | No | Traversal depth `1..10` (default `5`) |
| `limit` | `integer` | No | Maximum entries `1..200` (default `50`) |

Example arguments:

```json
{
  "symbol": "pkg::Service",
  "direction": "ancestors"
}
```

---

## 9. `trace_path`

Trace directed paths between two symbols, ordered from shortest to longest (may include paths longer than the shortest path), with edge confidence and call sites. A missing symbol or unreachable target does not imply a path exists.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `from_symbol` | `string` | **Yes** | Source symbol name, qualified name, or UID hex |
| `to_symbol` | `string` | **Yes** | Target symbol name, qualified name, or UID hex |
| `from_file` | `string` | No | Repository-relative path to disambiguate the source |
| `to_file` | `string` | No | Repository-relative path to disambiguate the target |
| `max_depth` | `integer` | No | Maximum hops `1..12` (default `6`) |
| `max_paths` | `integer` | No | Maximum paths `1..20` (default `5`) |
| `include_likely` | `boolean` | No | Include likely call edges (default `true`) |
| `edge_scope` | `string` | No | `calls` or `all` dependency edges (default `calls`) |

Example arguments:

```json
{
  "from_symbol": "pkg::Handle",
  "to_symbol": "pkg::Save",
  "max_depth": 4
}
```

---

## 10. `find_references`

Find incoming calls, type uses, field uses, variable references and hierarchy relationships.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `symbol` | `string` | **Yes** | Symbol name, qualified name, or UID hex |
| `file` | `string` | No | Repository-relative path to disambiguate the symbol |
| `kind_filter` | `string` | No | `all`, `calls`, `references`, `types`, `fields`, or `hierarchy` (default `all`) |
| `include_likely` | `boolean` | No | Include likely and type-narrowed references (default `true`) |
| `limit` | `integer` | No | Maximum references `1..200` (default `50`) |

Example arguments:

```json
{
  "symbol": "pkg::Order",
  "kind_filter": "types"
}
```

---

## 11. `find_dead_code`

Find potentially unused indexed symbols with no incoming reference edges. Results are candidates for review, not proof that code can safely be deleted.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `file_pattern` | `string` | No | Repository-relative path, glob or substring |
| `kinds` | `string[]` | No | Node kinds to inspect, e.g. Function or Class |
| `exclude_exported` | `boolean` | No | Skip exported/public symbols (default `true`) |
| `include_entrypoints` | `boolean` | No | Include entrypoints, tests and decorated handlers (default `false`) |
| `include_likely` | `boolean` | No | Treat likely call edges as live references (default `true`) |
| `limit` | `integer` | No | Maximum symbols `1..200` (default `50`) |

Example arguments:

```json
{
  "kinds": [
    "Function"
  ],
  "limit": 20
}
```

---

## 12. `get_dependencies`

Inspect file/package import relationships, including optional internal import-cycle detection.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `target` | `string` | No | File path, directory/package prefix, or `*` for all files (default `*`) |
| `direction` | `string` | No | `both`, `imports`, or `importers` (default `both`) |
| `include_external` | `boolean` | No | Include external package imports (default `true`) |
| `detect_cycles` | `boolean` | No | Detect internal import cycles (defaults to false, enabled by default for target `*`) |
| `limit` | `integer` | No | Maximum dependency edges `1..200` (default `50`) |

Example arguments:

```json
{
  "target": "internal/service",
  "direction": "both",
  "detect_cycles": true
}
```

---

## 13. `get_symbol_source`

Read the indexed symbol's source lines from disk, with optional surrounding context. A missing symbol or source file is reported as not found.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `symbol` | `string` | **Yes** | Symbol name, qualified name, or UID hex |
| `file` | `string` | No | Repository-relative path to disambiguate the symbol |
| `context_lines` | `integer` | No | Extra lines around the symbol `0..50` (default `0`) |
| `max_lines` | `integer` | No | Maximum lines `1..500` (default `200`) |

Example arguments:

```json
{
  "symbol": "pkg::Service::Handle",
  "context_lines": 3,
  "max_lines": 80
}
```

---

## 14. `find_implementations`

Find concrete types, subtypes, and methods implementing an interface, trait, mixin, base class, or method by traversing incoming `INHERITS` and `IMPLEMENTS` edges with hop depth and confidence tiers. A missing symbol returns `found: false`.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `symbol` | `string` | **Yes** | Interface, trait, mixin, class, or method name, qualified name, or UID hex |
| `file` | `string` | No | Repository-relative path to disambiguate the symbol |
| `transitive` | `boolean` | No | Include indirect subtypes/implementations up to `max_depth` (default `true`; set `false` for depth-1 direct only) |
| `max_depth` | `integer` | No | Maximum traversal depth `1..10` when `transitive=true` (default `5`) |
| `include_likely` | `boolean` | No | Include Tier 7 type-narrowed/likely edges (default `true`) |
| `limit` | `integer` | No | Maximum entries `1..200` (default `50`) |

Example arguments:

```json
{
  "symbol": "pkg::StorageBackend",
  "transitive": true,
  "max_depth": 3
}
```

---

## Installation in Containers and Devcontainers

GoGraphCtx is a single static binary. In a container or devcontainer you can install it in three ways.

### npm (recommended for Node-based devcontainers)

```bash
npm install -g gographctx
# or run without installing:
npx gographctx version
```

The npm package downloads the matching release archive on first run and caches it under `$XDG_CACHE_HOME/gographctx` (Linux/macOS) or `%LOCALAPPDATA%\gographctx` (Windows). In a devcontainer, run the install from `postCreateCommand`:

```json
{
  "postCreateCommand": "npm install -g gographctx"
}
```

### go install

```bash
go install github.com/roshankumar0036singh/gographctx/cmd/gographctx@latest
```

Requires Go 1.25+. Make sure `$(go env GOPATH)/bin` (or `GOBIN`) is on `PATH`.

### Release tarball

Download the archive for your platform from [GitHub Releases](https://github.com/roshankumar0036singh/gographctx/releases), extract it, and place `gographctx` on `PATH`:

```bash
curl -fsSL https://github.com/roshankumar0036singh/gographctx/releases/latest/download/gographctx_<version>_linux_amd64.tar.gz | tar -xz
sudo mv gographctx /usr/local/bin/
```

For Windows containers use the `.zip` archive and `gographctx.exe`.

### Devcontainer tips

- Index the repository using its in-container path (for example `/workspaces/<repo>`), not the host path.
- Keep the `.ggctx/` directory on a persisted workspace volume so the index survives container rebuilds.
- When the MCP client runs on the host but the server runs in the container, start the server with `gographctx serve --http 127.0.0.1:8765` and set `GGCTX_HTTP_TOKEN` (or `--auth-token`) so the client can connect securely.
- If the client and server must share a filesystem, mount the repository into the container at a stable path and use that path in the MCP config.

## Windows and WSL Path Troubleshooting

- GoGraphCtx stores and returns repository-relative POSIX paths. On Windows, prefer forward slashes in config files or let the CLI normalize backslashes.
- In JSON config files, escape backslashes (`C:\\path\\to\\repo`) or use forward slashes (`C:/path/to/repo`).
- When running inside WSL, use the Linux path (`/home/user/repo` or `/mnt/c/...`) with the Linux binary. Do not point a Windows client at a `\\wsl$\...` path directly.
- In a VS Code Remote (WSL) window, `${workspaceFolder}` resolves to the Linux path inside WSL and is the safest value to use.
- If `gographctx` is not found, confirm that the directory containing the binary is on `PATH` for the same user and shell that launches the MCP client, then restart the client.
- For multi-root workspaces, pass an explicit repository path instead of `${workspaceFolder}`.
