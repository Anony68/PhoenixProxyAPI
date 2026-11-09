# Task 8 Report — P4 Postgres optional + bootstrap polish

**Status:** DONE_WITH_CONCERNS

## What shipped

- `internal/store/postgres`: `Open`, `Migrate` (api_keys / api_key_usage_buckets / combos), `Q`/`Rebind`, `IsPostgres`, `IsUniqueViolation`
- API Manager / combo SQL stores rebind `?` → `$n` when driver is pgx; `NewPostgresStore` / `NewStore` exported
- Combo unique violations (SQLite + PG `23505`) map to `combo.ErrNameConflict`
- Usage upsert/select/quota queries dialect-aware via `postgres.Q`
- Config: `api-manager.driver` / `api-manager.dsn` + env `PHOENIX_PROXY_API_MANAGER_DRIVER` / `PHOENIX_PROXY_API_MANAGER_DSN`
- `apimanager.Open` / `OpenDefault` branch sqlite|postgres; builder passes config; `combo.NewStore` in server options
- Docs: `config.example.yaml`, short notes in `README.md` / `README_CN.md`
- Tests: sqlite dual-smoke always; postgres dual-smoke skips without `PHOENIX_PROXY_PG_TEST_DSN`

## Tests / commands

```text
go test ./internal/store/... ./internal/apimanager ./internal/combo ./internal/usage -count=1
# ok store, store/postgres (PG skipped), store/sqlite, apimanager, combo, usage

go build -o /tmp/cli-proxy-api-task8 ./cmd/server
# BUILD_EXIT:0 (binary produced)
```

RED observed before fix: `TestDualSmokeSQLite` failed on unmapped UNIQUE → then mapped to `ErrNameConflict`.

## Files touched

- create: `internal/store/postgres/{db,migrate,unique,dual_smoke_test}.go`
- create: `internal/apimanager/postgres_store.go`, `dual_smoke_test.go`
- modify: `internal/apimanager/{boot,sqlite_store}.go`
- modify: `internal/combo/store.go`
- modify: `internal/usage/{recorder,quota}.go`
- modify: `internal/config/{config,config_types}.go`
- modify: `sdk/cliproxy/builder.go`, `internal/api/server_options.go`
- modify: `config.example.yaml`, `README.md`, `README_CN.md`

## Concerns / leftover

1. **No live Postgres run here** — smoke only skipped; needs `PHOENIX_PROXY_PG_TEST_DSN` for real PG proof.
2. **`NewPostgresStore` is alias of SQLite store** — same type + runtime rebind, not a separate SQL copy. Behavior matches; naming is legacy.
3. **Parent should run `gofmt -w` on touched Go files** if format drift remains (ran locally on these paths).
4. Did not run full `go test ./...`.
