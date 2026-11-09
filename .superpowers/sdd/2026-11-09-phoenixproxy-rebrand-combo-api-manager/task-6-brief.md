# Task 6: P2 Usage + RPM/RPD + expire/IP/schedule + USD

**Plan:** `docs/superpowers/plans/2026-11-09-phoenixproxy-rebrand-combo-api-manager.md` (Task 6)
**Spec:** `docs/superpowers/specs/2026-11-09-phoenixproxy-rebrand-combo-api-manager-design.md` §6.3–6.4
**Work dir:** `/Users/anonyx/Workspace/Tools/AI Agent/phoenix-proxy`

## Done already (do not redo)
- P0 rebrand, P1 SQLite + apimanager CRUD/auth/ACL/bootstrap
- Dual OpenDefault fixed: only `sdk/cliproxy/builder.go` opens DB
- Schema already has `api_key_usage_buckets` in `internal/store/sqlite/migrate.go`
- Key fields already exist: MaxRequestsPerMinute/Day, Daily/WeeklyUsageLimitUSD, UsageLimitEnabled, IPAllowlist, AccessSchedule, ExpiresAt
- Management routes under `/api-manager/keys` (not `/api-keys`) — keep that prefix

## Implement

### Files
- Create: `internal/usage/recorder.go`, `quota.go`, `quota_test.go` (and small store helpers as needed)
- Modify: auth path after api-manager authenticate to run Quota.Allow (expire/IP/schedule/RPM/RPD/USD) → 429 with stable codes
- Modify: request completion path to record tokens/cost via Recorder.Add
- Add: `GET /api-manager/keys/:id/usage` handler

### Interfaces
```go
type UsageSample struct {
  OK bool
  TokensIn, TokensOut int64
  CostUSD float64
}
func (r *Recorder) Add(ctx context.Context, keyID string, sample UsageSample) error
func (q *Quota) Allow(ctx context.Context, key apimanager.Key, now time.Time, clientIP string) error
// typed: ErrRateLimited, ErrQuotaExceeded, ErrExpired, ErrIPDenied, ErrScheduleDenied
```

### Tests (TDD — write first, watch fail, then implement)
```go
func TestRPMExceeded(t *testing.T)
func TestDailyUSDExceeded(t *testing.T)
func TestExpireAndIPAndSchedule(t *testing.T)
```
Run: `go test ./internal/usage ./internal/apimanager -count=1`
Also: `go build -o /tmp/pp ./cmd/server && rm /tmp/pp`

### Constraints
- NEVER commit (user did not say commit)
- No new dependencies; use stdlib + existing modernc sqlite via shared db
- Smallest complete change (ponytail full)
- No comments unless why is non-obvious; English only
- Reuse `api_key_usage_buckets`; minute/day/week windows
- Stable 429 error codes as string constants (e.g. `rate_limited`, `quota_exceeded`, `key_expired`, `ip_denied`, `schedule_denied`)
- Do not invent combo package (that is Task 7)
- Existing `internal/api/handlers/management/api_key_usage.go` is for coreauth credential usage — do NOT confuse; add separate API Manager usage handler

### Report
Write full report to `.superpowers/sdd/2026-11-09-phoenixproxy-rebrand-combo-api-manager/task-6-report.md`
Reply short: Status / tests / files / concerns / report path
