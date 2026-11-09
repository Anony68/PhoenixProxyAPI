# Task 8: P4 Postgres optional + bootstrap polish

**Plan:** `docs/superpowers/plans/2026-11-09-phoenixproxy-rebrand-combo-api-manager.md` (Task 8)
**Spec:** storage = SQLite default; Postgres optional
**Work dir:** `/Users/anonyx/Workspace/Tools/AI Agent/phoenix-proxy`

## Done already (do not redo)
- P0–P3 complete
- Dual OpenDefault fixed (builder only)
- SQLite migrate v1 has api_keys + api_key_usage_buckets + combos
- `apimanager.Store` + `combo.Store` interfaces exist; usage uses `*sql.DB` with SQLite `?` + ON CONFLICT upserts

## Implement (smallest complete)

### Goal
Optional Postgres driver for API Manager + combo + usage, selectable by config. Default remains SQLite under auth-dir.

### Files
- Create: `internal/store/postgres/` — Open(DSN), Migrate (same tables, PG dialect), helper if needed
- Create: postgres implementations of `apimanager.Store` and `combo.Store` (or one package exporting both) using `$1` placeholders + PG upsert syntax
- Adapt `internal/usage` upsert to support both drivers OR provide PG-specific upsert path when DB is postgres (detect via driver name / small Dialector)
- Config: add under config something like:
  ```yaml
  api-manager:
    driver: sqlite   # or postgres
    dsn: ""          # required when driver=postgres
  ```
  Prefer nesting that fits existing `Config` style (check `internal/config/config.go`). Env override OK: `PHOENIX_PROXY_API_MANAGER_DRIVER`, `PHOENIX_PROXY_API_MANAGER_DSN`.
- Modify: `apimanager.OpenDefault` (or new `Open`) to branch on driver; builder must pass config through
- Wire combo store + usage from same `*sql.DB` when postgres
- Docs: short README / config.example.yaml snippet only (first-party)

### Tests
- Interface smoke against sqlite (create key + create combo + usage Add) — always run
- Postgres smoke behind `PHOENIX_PROXY_PG_TEST_DSN` — `t.Skip` if unset
- `go test ./internal/store/... ./internal/apimanager ./internal/combo ./internal/usage -count=1`
- `go build ./cmd/server`

### Constraints
- NEVER commit
- No new deps beyond already-in-go.mod `pgx` (use `pgx/v5/stdlib` for `database/sql`)
- Smallest complete change — do NOT rewrite sqlite path
- Do NOT break existing OpenDefault authDir/sqlite default behavior
- Map unique violations to `combo.ErrNameConflict` / equivalent on PG
- BootstrapFromYAML still runs on empty keys table for both drivers

### Report
`.superpowers/sdd/2026-11-09-phoenixproxy-rebrand-combo-api-manager/task-8-report.md`
Reply short: Status / tests / files / concerns / report path
