# Task 7: P3 Combo CRUD + strategies + resolve hook

**Plan:** `docs/superpowers/plans/2026-11-09-phoenixproxy-rebrand-combo-api-manager.md` (Task 7)
**Spec:** `docs/superpowers/specs/2026-11-09-phoenixproxy-rebrand-combo-api-manager-design.md` §5
**Work dir:** `/Users/anonyx/Workspace/Tools/AI Agent/phoenix-proxy`

## Done already (do not redo)
- P0/P1/P2 complete
- Dual OpenDefault fixed (builder only)
- SQLite schema already has `combos` table in `internal/store/sqlite/migrate.go`
- `apimanager.AllowModel(k, model, isCombo=true)` exists
- Management prefix is `/api-manager/...` (not `/api-keys`)

## Implement

### Files
- Create: `internal/combo/types.go`, `store.go`, `service.go` (or equivalent CRUD), `resolve.go`, `strategies.go`, `strategies_test.go`
- Create: `internal/api/handlers/management/combos.go`
- Modify: model resolution before executor (OpenAI chat/completions + responses handlers — search where request model is read)
- Modify: `/v1/models` listing to include enabled combos (respect ACL)
- Wire SQLite store from same DB as api-manager (`Service.DB()` / OpenDefault path)

### Interfaces
```go
type Member struct { Model string; Weight int; Credential string; Priority int }
type Options struct {
  StickyRoundRobinLimit int
  SkipCooldown bool
  CostBasis string
}
type Combo struct {
  ID, Name, Strategy string
  Enabled bool
  Members []Member
  Options Options
  CreatedAt, UpdatedAt time.Time
}
type Resolved struct { Model, Credential, ComboName string }
func (r *Resolver) Resolve(ctx context.Context, model string) (Resolved, bool, error)
```

### Strategies (table-driven tests first)
- priority, round-robin, weighted (exclude ≤0), failover/fill-first (canonical fill-first), least-used, cost-optimized

### Resolve order
1. enabled combo by exact name
2. combo/<name> prefix
3. fallthrough ok=false

Shadow warning: COMBO_NAME_SHADOWS_MODEL (never reject).

### Management routes
GET/POST /api-manager/combos; GET/PUT/DELETE /api-manager/combos/:id; POST .../dry-run

### ACL
AllowModel(..., isCombo=true) after combo resolve for api-manager keys.

### Tests
go test ./internal/combo -count=1; go build ./cmd/server

### Constraints
NEVER commit. No new deps. Smallest complete change. Reuse same sqlite DB. Injectable counter/price for least-used/cost-optimized. Skip YAML bootstrap if not trivial.

### Report
`.superpowers/sdd/2026-11-09-phoenixproxy-rebrand-combo-api-manager/task-7-report.md`
