# Changelog

Only major features, fixes, and contributor pull requests are listed here.

## [v0.3.0] - 2026-12-19

### Highlights
- **JavaScript resolution coverage jump (`48.70%` -> `92.03%` on `sample/js-express`, `85.28%` pure internal before callback classification):**
  - `feat(js)`: extract dynamic `methods.forEach` handlers (`[method]`) and resolve standard HTTP verb calls to the real handler node
  - `feat(js)`: infer HTTP middleware `(req, res)` params, chained `app.route().VERB()` callbacks, and external Node prototype methods
  - `feat(js)`: resolve file-local `app.response.*` / `app.request.*` prototype extensions
  - `feat(js)`: classify unshadowed Mocha/Jest `done` and Express middleware `next` callbacks as external
  - `fix(js)`: resolve external CommonJS re-exports, chained assignments, `Object.create` / `Object.setPrototypeOf` / `mixin`, lazy `Object.defineProperty` getters, constructor functions, `return this` fluent chains, and `external:` return propagation
  - Zero regression on `sample/ts-zod` (`90.24%`) and `precision=1.000` / `recall=1.000` across all 12 recall suites
- **CLI & Release Automation:**
  - `fix(cli)`: guard zero-byte WAL handling in `doctor`
  - `ci`: add automated GitHub OIDC workflow (`.github/workflows/mcp-registry.yml`) to publish `server.json` to the official MCP Registry

### Contributor Changes
- `feat(cli)`: add `clean` and `doctor` subcommands (#48) — RyZe
- `feat(cli)`: generate shell completion scripts (#52) — Samuel Araújo
- `fix(cli)`: map shorthand arguments for new MCP tools (#49) — Samuel Araújo
- `fix(js)`: respect explicit CommonJS default factory assignments (#56) — Samuel Araújo
- `fix(go)`: resolve embedded methods in their declaring package (#53) — Samuel Araújo
- `fix(go)`: infer qualified factory returns from declarations (#54) — Samuel Araújo
- `fix(installer)`: match checksum archive names literally (#55) — Samuel Araújo
- `docs`: document all MCP tools and portable index bundles (#50) — Samuel Araújo
- `docs`: sync Brazilian Portuguese README with v0.2 (#51) — Samuel Araújo

## [v0.2.0]
- See [GitHub Release v0.2.0](https://github.com/roshankumar0036singh/gographctx/releases/tag/v0.2.0).
