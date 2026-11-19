# AGENTS.md

Go 1.26+ proxy server providing OpenAI/Gemini/Claude/Codex compatible APIs with OAuth and round-robin load balancing.

## Repository
- GitHub: https://github.com/router-for-me/CLIProxyAPI
- This fork is PhoenixProxy: Go module `github.com/Anony68/PhoenixProxyAPI`, binary/docker service `phoenix-proxy`, default auth dir `~/.phoenix-proxy`. It adds an API Manager and Model Combo on top of the CLIProxyAPI base.

## Project docs
Read `docs/` before rediscovering the codebase. Start with `docs/README.md`; requirements in `docs/SPEC.md` (`REQ-xxx`), features in `docs/FEATURES.md` (`F-xxx`), decisions in `docs/DECISIONS.md` (`DEC-xxx`), layout in `docs/STRUCTURE.md`, architecture in `docs/ARCHITECTURE.md`, product scope in `docs/PRD.md`. Feature-specific docs also exist: `docs/management-api-v8.md`, `docs/sdk-*.md`, `docs/lan-discovery.md`, `docs/codex-refresh-recovery.md`, `docs/claude-code-launcher.md`. Keep a doc current in the same change that makes it wrong.

## Management Center (WebUI)
- Source: `management-center/` (git submodule → `Anony68/PhoenixProxy-Management-Center`, a fork of `router-for-me/Cli-Proxy-API-Management-Center`). Bun + Vite + React 19 + TypeScript.
- Dev: `cd management-center && bun install && bun run dev`
- Build single-file panel: `cd management-center && bun run build`, then copy `dist/index.html` → `static/management.html`
- The proxy serves the panel at `GET /management.html` from `static/management.html`; `static/*` is gitignored, so the file is a runtime artifact (fetched/updated via `internal/managementasset`), not committed.
- Panel auto-update pulls the `management.html` asset from the fork's GitHub Releases (`panel-github-repository` / `internal/config/config_defaults.go` `DefaultPanelGitHubRepository`). Never let the fallback point at upstream `cpamc.router-for.me`.

## PhoenixProxy additions (gotchas)
- API Manager (`internal/apimanager/`) and Model Combo (`internal/combo/`) share one SQL DB: SQLite under the auth dir by default, Postgres via config `api-manager.driver: postgres` + `dsn` (`internal/config/config_types.go` `APIManagerConfig`).
- Only `sdk/cliproxy/builder.go` opens that DB; everything else receives the opened `*apimanager.Service` (`WithAPIManagerService`). Do not open a second connection.
- Admin CRUD is mounted under the deprecated `/v0/management` base: `/v0/management/api-manager/keys*` and `/v0/management/api-manager/combos*` (`internal/api/server_management.go`). `api-manager` must stay in the v8 config allowed roots (`internal/config/config_v8.go`).
- API Manager keys act as a proxy access provider + quota source (`internal/access/apimanager_access/`). An empty store must fall back to NoCredentials, not fail auth.

## Commands
```bash
gofmt -w . # Format (required after Go changes)
go build -o cli-proxy-api ./cmd/server # Build
go run ./cmd/server # Run dev server
go test ./... # Run all tests
go test -v -run TestName ./path/to/pkg # Run single test
go build -o test-output ./cmd/server && rm test-output # Verify compile (REQUIRED after changes)
```
- Subcommands: `code` (launch Claude Code against the proxy; same as the small `cmd/phoenix` launcher in `internal/launcher/`, see `claude-code-router` in `config.example.yaml`), `discover`, `webprobe` (measure chatgpt-web/gemini-web size and recall limits with real requests)
- Launcher binaries for `GET /install.sh` and `GET /install.ps1`: `scripts/build-launcher.sh <dir>`, deploy to `<static>/launcher/`
- Common flags: `--config <path>`, `--tui`, `--standalone`, `--local-model`, `--no-browser`, `--oauth-callback-port <port>`

## Config
- Default config: `config.yaml` (template: `config.example.yaml`)
- `.env` is auto-loaded from the working directory
- Auth material defaults under `auths/`
- Storage backends: file-based default; optional Postgres/git/object store (`PGSTORE_*`, `GITSTORE_*`, `OBJECTSTORE_*`)

## Architecture
- `cmd/server/` — Server entrypoint
- `internal/api/` — Gin HTTP API (routes, middleware, modules)
- `internal/api/modules/amp/` — Amp integration (Amp-style routes + reverse proxy)
- `internal/thinking/` — Main thinking/reasoning pipeline. `ApplyThinking()` (apply.go) parses suffixes (`suffix.go`, suffix overrides body), normalizes config to canonical `ThinkingConfig` (`types.go`), normalizes and validates centrally (`validate.go`/`convert.go`), then applies provider-specific output via `ProviderApplier`. Do not break this "canonical representation → per-provider translation" architecture.
- `internal/runtime/executor/` — Per-provider runtime executors (incl. Codex WebSocket)
- `internal/translator/` — Provider protocol translators (and shared `common`)
- `internal/registry/` — Model registry + remote updater (`StartModelsUpdater`); `--local-model` disables remote updates
- `internal/store/` — Storage implementations and secret resolution
- `internal/managementasset/` — Config snapshots and management assets
- `internal/cache/` — Request signature caching
- `internal/watcher/` — Config hot-reload and watchers
- `internal/wsrelay/` — WebSocket relay sessions
- `internal/usage/` — Usage and token accounting
- `internal/home/` — CLIProxyAPIHome control plane integration (bootstrap, RESP communication, dispatch coordination)
- `internal/tui/` — Bubbletea terminal UI (`--tui`, `--standalone`)
- `sdk/cliproxy/` — Embeddable SDK entry (service/builder/watchers/pipeline)
- `test/` — Cross-module integration tests

## Code Conventions
- Keep changes small and simple (KISS)
- Comments in English only
- If editing code that already contains non-English comments, translate them to English (don’t add new non-English comments)
- For user-visible strings, keep the existing language used in that file/area
- New Markdown docs should be in English unless the file is explicitly language-specific (e.g. `README_CN.md`)
- As a rule, do not make standalone changes to `internal/translator/`. You may modify it only as part of broader changes elsewhere.
- If a task requires changing only `internal/translator/`, run `gh repo view --json viewerPermission -q .viewerPermission` to confirm you have `WRITE`, `MAINTAIN`, or `ADMIN`. If you do, you may proceed; otherwise, file a GitHub issue including the goal, rationale, and the intended implementation code, then stop further work.
- `internal/runtime/executor/` should contain executors and their unit tests only. Place any helper/supporting files under `internal/runtime/executor/helps/`.
- Do not use `github.com/tidwall/gjson`, `github.com/tidwall/sjson`, or Go's standard `encoding/base64`. Always use `github.com/MoeForge/moego/ojson` and `github.com/MoeForge/moego/base64` for all JSON and Base64 operations. All JSON write operations (`Set`, `SetRaw`, `Delete`, etc.) MUST be performed on `*ojson.Doc` (`ojson.NewDoc` / `ojson.NewDocString`), passing `*ojson.Doc` across mutation stages and serializing only once at the final exit (`doc.Bytes()` / `doc.String()`), rather than mutating raw `[]byte` or `string` payloads directly.
- Payload configuration MUST be the final semantic barrier before sending requests in every executor, including streaming, WebSocket, continuation, retry/fallback, image, and token-count paths where applicable. Complete all built-in payload translation, normalization, injection, and cleanup first, then evaluate and apply user payload rules exactly once to the final business payload. No subsequent logic may overwrite configured values or restore filtered fields. Only necessary transport framing, serialization, signature calculation, and read-only validation may follow without changing business payload semantics. Add regression tests when introducing or changing request-building paths to enforce this ordering.
- Follow `gofmt`; keep imports goimports-style; wrap errors with context where helpful
- Do not use `log.Fatal`/`log.Fatalf` (terminates the process); prefer returning errors and logging via logrus
- Shadowed variables: use method suffix (`errStart := server.Start()`)
- Wrap defer errors: `defer func() { if err := f.Close(); err != nil { log.Errorf(...) } }()`
- Use logrus structured logging; avoid leaking secrets/tokens in logs
- Avoid panics in HTTP handlers; prefer logged errors and meaningful HTTP status codes
- Timeouts are allowed only during credential acquisition; after an upstream connection is established, do not set timeouts for any subsequent network behavior. Intentional exceptions that must remain allowed are the Codex websocket liveness deadlines in `internal/runtime/executor/codex_websockets_executor.go`, the wsrelay session deadlines in `internal/wsrelay/session.go`, the management APICall timeout in `internal/api/handlers/management/api_tools.go`, the Cursor pre-request timeouts (installer version scrape in `internal/runtime/executor/helps/cursor_version.go`, client image URL fetch in `internal/runtime/executor/helps/cursor_images.go`, machine-id commands in `internal/auth/cursor/machine_id.go`, live model catalog fetch in `sdk/cliproxy/cursor_models.go`, and the OmniRoute-parity `CURSOR_STREAM_TIMEOUT_MS` per-turn cap in `internal/runtime/executor/cursor_executor.go`), and the `cmd/fetch_antigravity_models` utility timeouts
- Avoid wall-clock `time.Sleep` in TTL, expiration, ordering, or cache-eviction unit tests due to platform timer granularity (e.g. Windows default timer resolution of ~15.6ms) and CI jitter under load; prefer controllable clocks (`nowFunc` / mock clock), explicit timestamp manipulation, or deterministic synchronization primitives.
- Note: if modifying features that involve CLIProxyAPIHome, check if corresponding updates are needed in the CLIProxyAPIHome repository.
- Endpoints under the `/v0/management` base URL are deprecated and no longer maintained. For any feature changes, do not modify endpoints under `/v0/management` unless necessary to fix compilation errors.

<!-- crush:beads:start -->
## Task tracking

This project tracks work with beads (`bd`). Run `bd prime` at the start of a session.
Pick work with `bd ready`, claim it with `bd update <id> --claim`, finish it with `bd close <id> -r "<result>"`.
Record new work you discover with `bd create "<title>" --deps discovered-from:<id>`.
Do not keep TODO lists in Markdown files.
<!-- crush:beads:end -->
