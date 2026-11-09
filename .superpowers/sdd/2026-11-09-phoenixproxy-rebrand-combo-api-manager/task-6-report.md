# Task 6 Report — P2 Usage + RPM/RPD + expire/IP/schedule + USD

**Status:** DONE_WITH_CONCERNS  
**Date:** 2026-11-09  
**Work dir:** `/Users/anonyx/Workspace/Tools/AI Agent/phoenix-proxy`

## Summary

Implemented per-key usage recording and quota enforcement for API Manager keys:

- SQLite bucket counters via `internal/usage` (`Recorder` + `Quota`)
- Auth-path enforcement after successful `FindBySecret` (expire / IP / schedule / RPM / RPD / USD)
- Request-completion sink for `AccessProvider == "api-manager"`
- Management read API `GET /api-manager/keys/:id/usage`
- Fixed test pollution from sticky `apimanageraccess.Register` global state

No commit (per brief).

## Acceptance checklist

| Requirement | Result |
|---|---|
| TDD tests `TestRPMExceeded`, `TestDailyUSDExceeded`, `TestExpireAndIPAndSchedule` | Pass |
| `Recorder.Add` / `Quota.Allow` | Done |
| Wire `Quota.Allow` after api-manager auth | Done (`apimanager_access/provider.go`) |
| Wire `Recorder.Add` on request completion | Done (`usage.Plugin` sink + `coreusage.RegisterNamedPlugin`) |
| Stable 429 codes | `rate_limited`, `quota_exceeded`, `key_expired`, `ip_denied`, `schedule_denied` |
| `GET .../usage` with `from`/`to`/`bucket` | Done under `/api-manager/keys/:id/usage` (brief prefix, not plan’s `/api-keys`) |
| `go test ./internal/usage ./internal/apimanager` | Pass |
| `go build ./cmd/server` | BUILD_OK |
| Full `go test ./internal/api` | Pass after pollution fix |

## Files

### Created

- `internal/usage/errors.go` — typed errors + `CodeOf`
- `internal/usage/recorder.go` — `UsageSample`, `Add`/`AddAt`, bucket upserts, `Query`
- `internal/usage/quota.go` — `Quota.Allow` (expire, IP/CIDR, schedule, RPM, RPD, daily/weekly USD)
- `internal/usage/quota_test.go` — three required tests
- `internal/usage/sink.go` — usage plugin for api-manager principals
- `internal/api/handlers/management/api_manager_usage.go` — `SetAPIManagerUsage`, `GetAPIManagerKeyUsage`

### Modified (Task 6)

- `internal/access/apimanager_access/provider.go` — `SetQuota`, call `Quota.Allow`, deny with `NewDeniedError(code, 429)`, client IP from XFF / X-Real-IP / RemoteAddr
- `internal/apimanager/sqlite_store.go` — `DB() *sql.DB`
- `internal/apimanager/service.go` — `DB()` via store
- `internal/api/server_options.go` — `WithAPIManagerService` builds Recorder+Quota, registers sink
- `internal/api/server.go` — `SetAPIManagerUsage`
- `internal/api/handlers/management/handler.go` — `apiKeyUsage *usage.Recorder`
- `internal/api/server_management.go` — route `GET /api-manager/keys/:id/usage`
- `internal/api/api_manager_integration_test.go` — `t.Cleanup(Register(nil)/SetQuota(nil))` + regression `TestAPIManagerRegisterCleanupRestoresConfigAPIKeyAuth`

## Behavior notes

- **Windows:** minute = calendar minute UTC; day = UTC midnight; week writes use week-start buckets; weekly USD sums day buckets since `now-6d`.
- **IP allowlist empty:** allow all. Invalid TZ: fail-open. Overnight schedules supported.
- **RPM:** Allow reads existing count; first request with empty bucket passes; after `Add`, further Allows fail at limit. Count = `requests_ok + requests_err`.
- **Denied HTTP status:** all quota denials → **429**, message = stable code string.
- **Management path ruling:** keep `/api-manager/keys/:id/usage` (brief overrides plan `/api-keys/...`).

## Pollution root cause + fix

**Symptom:** Full `go test ./internal/api` many `401 Invalid API key` after API Manager tests; isolated runs green.

**Cause:**

1. `apimanageraccess.Register(svc)` leaves package-global `Current()` and registers into `sdkaccess`.
2. Every `NewServer` calls `applyAccessConfig` → `ApplyAccessProviders` → `RegisterAccessProviders(..., apimanageraccess.Current())`.
3. When `Current()` points at a DB with `Count() > 0` (including revoked rows), YAML `config-api-key` is suppressed.
4. Later tests using YAML `test-key` then only hit api-manager → `InvalidCredential` → 401.

**Evidence:** After `TestAPIManagerCreateAuthRevoke`, probe showed `RegisteredProviders=[api-manager]` and `newTestServer` manager providers=`[api-manager]` only.

**Fix:** Integration tests now `t.Cleanup` `Register(nil)` + `SetQuota(nil)`. Regression test asserts sticky Current suppresses YAML, then Register(nil) restores config-key auth.

## Verification commands

```text
go test ./internal/usage ./internal/apimanager -count=1
# ok usage; ok apimanager

go test ./internal/api -count=1 -run 'TestAPIManagerCreateAuthRevoke|TestAPIManagerRegisterCleanupRestoresConfigAPIKeyAuth|TestCodexAlphaSearchPassesGinContextToAuthSelection'
# ok

go test ./internal/api -count=1
# ok

go build -o /tmp/pp ./cmd/server && rm -f /tmp/pp
# BUILD_OK

gofmt -w internal/api/api_manager_integration_test.go
```

## Self-review

- Interfaces match brief (`UsageSample`, `Add`, `Allow`, typed errors).
- Enforcement sits after secret auth inside api-manager provider (smallest change; no new middleware).
- Recording reuses existing `coreusage` plugin hook.
- No gjson/sjson/std base64 introduced.
- Did not invent combo package (Task 7).
- Did not touch coreauth `api_key_usage` handler.

## Concerns / follow-ups

1. **CostUSD not estimated in sink:** `sink.go` always records `CostUSD: 0`. Tokens still accumulate; **daily/weekly USD limits only bite if something calls `Add`/`AddAt` with `CostUSD > 0`** (unit tests do). Needs a price table / cost estimator later.
2. **Global registry still sticky by design:** production relies on `Current()` for reconcile/hot-reload. Tests must cleanup; a future hardening could scope provider registration per server instead of package globals.
3. **`Count()` includes revoked keys:** so any leftover registered DB with revoked rows still suppresses YAML until `Register(nil)`. Cleanup addresses tests; production bootstrap still treats “any row exists” as api-manager mode.
4. One earlier full-suite run failed `TestServerResponsesWebsocketReauthorizesEachTurn` while parallel package tests ran; isolated + subsequent full suite alone passed (likely flake / contention, not Task 6 logic).

## Rulings

- Management usage path: `/api-manager/keys/:id/usage`
- Denied quota → HTTP 429 with stable code string
- Share DB via `Service.DB()` rather than a second Open path
