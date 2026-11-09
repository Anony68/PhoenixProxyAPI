# SDD ledger — plan: docs/superpowers/plans/2026-11-09-phoenixproxy-rebrand-combo-api-manager.md

## Status
- Task 1–2 (P0): complete (prior session)
- Task 3–5 (P1): complete (prior session)
- Dual OpenDefault: complete — removed from cmd/server/main.go; only sdk/cliproxy/builder.go opens DB. main keeps RegisterAccessProviders(nil) for early plugin bootstrap.
- Task 6 (P2): complete (review ✅; weekStart=Monday UTC; CostUSD=0 sink deferred)
- Task 7 (P3): complete (review ✅ with deferred concerns)
- Task 8 (P4): complete after IsPostgres fix (reflect Elem PkgPath; unit tests without live DSN)

## Rulings
- Ruling: Task 6 CostUSD=0 in sink is follow-up — price table not in Task 6 scope; weekly USD enforcement already works when Add has cost.
- Ruling: weekStart is calendar week Monday UTC so week buckets accumulate.
- Ruling: Task 7 YAML combo bootstrap skipped (brief allowed); ready/cooldown filter deferred to executor retry; name-clash→500 deferred non-blocking.
- Ruling: Task 8 uses pgx/stdlib database/sql; postgres tests skip unless PHOENIX_PROXY_PG_TEST_DSN set.
- Ruling: IsPostgres must use reflect Elem().PkgPath() (contains "pgx"); %T of *stdlib.Driver is wrong — fixed + unit-tested.

## Final
- Dual open: builder-only via `apimanager.Open` (OpenDefault wrapper kept for tests).
- P0–P4 implemented; no commit (user did not ask).
- Deferred: usage CostUSD=0 sink, YAML combo bootstrap, live PG smoke, combo ready/cooldown filter.

## Pre-flight rulings
- Ruling: skip git worktree — workspace is not a git repo (`Is directory a git repo: no`). Work in place.
- Ruling: do not commit unless user says commit (Global Constraints).
- Ruling: Task 6/7/8 sequential — share sqlite schema + auth middleware + management routes.
- Ruling: P2 quota checks live in new `internal/usage`; wire into auth middleware / access path after api-manager auth. Reuse `api_key_usage_buckets` table already in migration v1.
- Conflict scan: Task 6 produces usage recorder/quota; Task 7 consumes ACL AllowModel(isCombo); Task 8 adds postgres Store impl of same interfaces. No contradicting mandates found.
