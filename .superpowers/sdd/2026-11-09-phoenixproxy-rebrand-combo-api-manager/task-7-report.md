# Task 7 Report — P3 Combo CRUD + strategies + resolve hook

**Status:** DONE_WITH_CONCERNS
**Date:** 2026-11-09
**Work dir:** `/Users/anonyx/Workspace/Tools/AI Agent/phoenix-proxy`

## Summary

Implemented model combo package with strategies, SQLite/memory store, CRUD service, management API under `/api-manager/combos`, resolve hook on chat/completions + responses execution paths, ACL via `AllowModel(..., true)`, and enabled-combo exposure on `/v1/models`.

No commit (per brief). YAML bootstrap skipped (not trivial / brief allows).

## Acceptance checklist

| Requirement | Result |
|---|---|
| TDD strategy tests (priority, RR, weighted ≤0 exclude, fill-first/failover, least-used, cost-optimized) | Pass |
| Resolve order: bare name, `combo/<name>`, fallthrough | Pass |
| `internal/combo` types/store/service/strategies/resolver | Done |
| Management GET/POST/PUT/DELETE + dry-run under `/api-manager/combos` | Done |
| Wire Resolve into chat/completions + responses (via execute + stream paths) | Done |
| Enabled combos in `/v1/models` (+ responses models list) | Done |
| ACL `AllowModel(..., isCombo=true)` for api-manager keys | Done |
| Shadow warning `COMBO_NAME_SHADOWS_MODEL` (never reject) | Done |
| Injectable counter/pricer for least-used/cost-optimized | Done |
| Same sqlite DB as api-manager (`Service.DB()`) | Done |
| `go test ./internal/combo -count=1` | Pass |
| `go build ./cmd/server` | BUILD_OK |

## Files

### Created

- `internal/combo/types.go`
- `internal/combo/strategies.go`
- `internal/combo/strategies_test.go`
- `internal/combo/store.go` (Memory + SQLite)
- `internal/combo/resolve.go`
- `internal/combo/service.go`
- `internal/combo/service_test.go`
- `internal/combo/runtime.go` (`Register`/`Current`)
- `internal/api/handlers/management/combos.go`
- `sdk/api/handlers/combo_resolve.go`

### Modified

- `internal/api/handlers/management/handler.go` — `combos *combo.Service`
- `internal/api/server_management.go` — combo routes
- `internal/api/server_options.go` — build combo svc from api-manager DB; `WithComboService`
- `internal/api/server.go` — `SetComboService`
- `internal/api/api_manager_integration_test.go` — combo cleanup + `TestComboCRUDAndDryRun`
- `sdk/api/handlers/handlers_execution.go` — resolve before route
- `sdk/api/handlers/handlers_stream.go` — resolve before stream route
- `sdk/api/handlers/openai/openai_handlers.go` — append combos to models
- `sdk/api/handlers/openai/openai_responses_handlers.go` — append combos to models

## Behavior notes

- Canonical strategy store value: `failover` → `fill-first`.
- Resolve: enabled exact name, else `combo/<name>`, else `ok=false`.
- Credential hint → `PinnedAuthMetadataKey` when non-empty.
- Dry-run uses a state copy (does not advance RR/sticky).
- Models list ACL: when access provider is `api-manager`, filter by `AllowedCombos`.

## Concerns

1. **YAML combo bootstrap skipped** (brief: skip if not trivial).
2. **Strategy pick does not filter “ready”/cooldown** at pick time — MVP selects among configured members; failure failover left to existing executor retry.
3. **SQLite unique name conflicts** may return 500 rather than mapped `ErrNameConflict`.
4. **Full `go test ./internal/api` suite** not run end-to-end; targeted `TestCombo*` / `TestAPIManager*` + combo/handlers/openai packages passed.

## Verification commands

```text
gofmt -w <touched go files>
go test ./internal/combo -count=1
# ok
go test ./internal/combo ./internal/apimanager ./sdk/api/handlers ./sdk/api/handlers/openai -count=1
# ok
go test ./internal/api -count=1 -run 'TestCombo|TestAPIManager'
# ok
go build -o /tmp/cli-proxy-api-test ./cmd/server
# EXIT:0
```
