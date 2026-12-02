package usage

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/store/postgres"
)

// EventRetention bounds how long per-request usage rows are kept.
const EventRetention = 30 * 24 * time.Hour

const pruneInterval = time.Hour

// Event is one upstream request attempt persisted for analytics.
type Event struct {
	At              time.Time
	RequestID       string
	TraceID         string
	APIKeyID        string
	Provider        string
	Model           string
	Alias           string
	AuthID          string
	ServiceTier     string
	OK              bool
	StatusCode      int
	Stream          bool
	TokensIn        int64
	TokensOut       int64
	TokensReasoning int64
	TokensCached    int64
	CostUSD         float64
	LatencyMS       int64
	TTFTMS          int64
}

// Events stores and aggregates per-request usage rows.
type Events struct {
	db        *sql.DB
	lastPrune atomic.Int64
	now       func() time.Time
}

func NewEvents(db *sql.DB) *Events {
	return &Events{db: db, now: time.Now}
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// Add inserts one event and prunes rows past EventRetention at most once per hour.
func (e *Events) Add(ctx context.Context, ev Event) error {
	if e == nil || e.db == nil {
		return fmt.Errorf("usage events unavailable")
	}
	at := ev.At
	if at.IsZero() {
		at = e.now()
	}
	_, err := e.db.ExecContext(ctx, postgres.Q(e.db, `
INSERT INTO usage_events (
  ts_ms, request_id, trace_id, api_key_id, provider, model, alias, auth_id, service_tier,
  ok, status_code, stream, tokens_in, tokens_out, tokens_reasoning, tokens_cached,
  cost_usd, latency_ms, ttft_ms
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`), at.UnixMilli(), ev.RequestID, ev.TraceID, ev.APIKeyID, ev.Provider, ev.Model, ev.Alias, ev.AuthID, ev.ServiceTier,
		boolInt(ev.OK), ev.StatusCode, boolInt(ev.Stream), ev.TokensIn, ev.TokensOut, ev.TokensReasoning, ev.TokensCached,
		ev.CostUSD, ev.LatencyMS, ev.TTFTMS)
	if err != nil {
		return fmt.Errorf("insert usage event: %w", err)
	}
	e.maybePrune(ctx)
	return nil
}

func (e *Events) maybePrune(ctx context.Context) {
	now := e.now()
	last := e.lastPrune.Load()
	if now.UnixMilli()-last < pruneInterval.Milliseconds() || !e.lastPrune.CompareAndSwap(last, now.UnixMilli()) {
		return
	}
	cutoff := now.Add(-EventRetention).UnixMilli()
	_, _ = e.db.ExecContext(ctx, postgres.Q(e.db, `DELETE FROM usage_events WHERE ts_ms < ?`), cutoff)
}

// AnalyticsFilter selects the rows an analytics query aggregates.
type AnalyticsFilter struct {
	From      time.Time
	To        time.Time
	APIKeyIDs []string
	// TZOffsetMinutes shifts day boundaries to the viewer's local time (e.g. 420 for UTC+7).
	TZOffsetMinutes int
}

// GroupStats is one aggregated row; Key holds the grouping column values in order.
type GroupStats struct {
	Key             []string `json:"-"`
	Requests        int64    `json:"requests"`
	Success         int64    `json:"success"`
	TokensIn        int64    `json:"tokens_in"`
	TokensOut       int64    `json:"tokens_out"`
	TokensReasoning int64    `json:"tokens_reasoning"`
	TokensCached    int64    `json:"tokens_cached"`
	CostUSD         float64  `json:"cost_usd"`
	AvgLatencyMS    float64  `json:"avg_latency_ms"`
	LastMS          int64    `json:"last_ms"`
}

// groupColumns maps public dimension names to SQL expressions; values never come from user input.
func groupColumns(dim string, offsetMS int64) (string, error) {
	switch dim {
	case "day":
		// Integer division gives the local day number on both SQLite and Postgres.
		return fmt.Sprintf("((ts_ms + %d) / 86400000)", offsetMS), nil
	case "hour":
		// Local hour of day, 0-23.
		return fmt.Sprintf("(((ts_ms + %d) %% 86400000) / 3600000)", offsetMS), nil
	case "model", "provider", "auth_id", "api_key_id", "service_tier":
		return dim, nil
	case "":
		return "", nil
	default:
		return "", fmt.Errorf("unknown dimension %q", dim)
	}
}

// Group aggregates matching events by up to two dimensions (day, hour, model, provider, auth_id, api_key_id, service_tier).
func (e *Events) Group(ctx context.Context, f AnalyticsFilter, dims ...string) ([]GroupStats, error) {
	if e == nil || e.db == nil {
		return nil, fmt.Errorf("usage events unavailable")
	}
	offsetMS := int64(f.TZOffsetMinutes) * 60_000
	cols := make([]string, 0, len(dims))
	for _, d := range dims {
		col, err := groupColumns(d, offsetMS)
		if err != nil {
			return nil, err
		}
		if col != "" {
			cols = append(cols, col)
		}
	}
	selectCols := ""
	groupBy := ""
	if len(cols) > 0 {
		casted := make([]string, len(cols))
		for i, c := range cols {
			casted[i] = "CAST(" + c + " AS TEXT)"
		}
		selectCols = strings.Join(casted, ", ") + ", "
		groupBy = " GROUP BY " + strings.Join(cols, ", ")
	}
	where, args := f.where()
	query := "SELECT " + selectCols + `
  COUNT(1),
  CAST(COALESCE(SUM(ok), 0) AS BIGINT),
  CAST(COALESCE(SUM(tokens_in), 0) AS BIGINT),
  CAST(COALESCE(SUM(tokens_out), 0) AS BIGINT),
  CAST(COALESCE(SUM(tokens_reasoning), 0) AS BIGINT),
  CAST(COALESCE(SUM(tokens_cached), 0) AS BIGINT),
  CAST(COALESCE(SUM(cost_usd), 0) AS DOUBLE PRECISION),
  CAST(COALESCE(AVG(latency_ms), 0) AS DOUBLE PRECISION),
  CAST(COALESCE(MAX(ts_ms), 0) AS BIGINT)
FROM usage_events` + where + groupBy
	rows, err := e.db.QueryContext(ctx, postgres.Q(e.db, query), args...)
	if err != nil {
		return nil, fmt.Errorf("group usage events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []GroupStats{}
	for rows.Next() {
		var g GroupStats
		g.Key = make([]string, len(cols))
		dest := make([]any, 0, len(cols)+9)
		for i := range g.Key {
			dest = append(dest, &g.Key[i])
		}
		dest = append(dest, &g.Requests, &g.Success, &g.TokensIn, &g.TokensOut, &g.TokensReasoning,
			&g.TokensCached, &g.CostUSD, &g.AvgLatencyMS, &g.LastMS)
		if err := rows.Scan(dest...); err != nil {
			return nil, fmt.Errorf("scan usage group: %w", err)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// TraceStats returns distinct client requests (by trace id) and how many needed more than one attempt.
func (e *Events) TraceStats(ctx context.Context, f AnalyticsFilter) (traces, retried int64, err error) {
	if e == nil || e.db == nil {
		return 0, 0, fmt.Errorf("usage events unavailable")
	}
	where, args := f.where()
	cond := " AND trace_id <> ''"
	if where == "" {
		cond = " WHERE trace_id <> ''"
	}
	query := `SELECT COUNT(1), CAST(COALESCE(SUM(CASE WHEN n > 1 THEN 1 ELSE 0 END), 0) AS BIGINT)
FROM (SELECT trace_id, COUNT(1) AS n FROM usage_events` + where + cond + ` GROUP BY trace_id) t`
	if err := e.db.QueryRowContext(ctx, postgres.Q(e.db, query), args...).Scan(&traces, &retried); err != nil {
		return 0, 0, fmt.Errorf("trace stats: %w", err)
	}
	return traces, retried, nil
}

func (f AnalyticsFilter) where() (string, []any) {
	var conds []string
	var args []any
	if !f.From.IsZero() {
		conds = append(conds, "ts_ms >= ?")
		args = append(args, f.From.UnixMilli())
	}
	if !f.To.IsZero() {
		conds = append(conds, "ts_ms <= ?")
		args = append(args, f.To.UnixMilli())
	}
	if len(f.APIKeyIDs) > 0 {
		marks := make([]string, len(f.APIKeyIDs))
		for i, id := range f.APIKeyIDs {
			marks[i] = "?"
			args = append(args, id)
		}
		conds = append(conds, "api_key_id IN ("+strings.Join(marks, ", ")+")")
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// EventRow is one persisted event as returned to the logs view.
type EventRow struct {
	ID              int64   `json:"id"`
	TSMS            int64   `json:"ts_ms"`
	RequestID       string  `json:"request_id"`
	TraceID         string  `json:"trace_id"`
	APIKeyID        string  `json:"api_key_id"`
	Provider        string  `json:"provider"`
	Model           string  `json:"model"`
	Alias           string  `json:"alias"`
	AuthID          string  `json:"auth_id"`
	ServiceTier     string  `json:"service_tier"`
	OK              bool    `json:"ok"`
	StatusCode      int     `json:"status_code"`
	Stream          bool    `json:"stream"`
	TokensIn        int64   `json:"tokens_in"`
	TokensOut       int64   `json:"tokens_out"`
	TokensReasoning int64   `json:"tokens_reasoning"`
	TokensCached    int64   `json:"tokens_cached"`
	CostUSD         float64 `json:"cost_usd"`
	LatencyMS       int64   `json:"latency_ms"`
	TTFTMS          int64   `json:"ttft_ms"`
}

// ListFilter narrows List; empty fields match everything.
type ListFilter struct {
	AnalyticsFilter
	Model    string
	Provider string
	AuthID   string
	TraceID  string
	// Status is "ok", "error" or empty.
	Status   string
	BeforeID int64
	Limit    int
}

// MaxListLimit caps one page of List.
const MaxListLimit = 500

// List returns events newest first, paging with BeforeID (exclusive).
func (e *Events) List(ctx context.Context, f ListFilter) ([]EventRow, error) {
	if e == nil || e.db == nil {
		return nil, fmt.Errorf("usage events unavailable")
	}
	where, args := f.where()
	var conds []string
	add := func(cond string, arg any) {
		conds = append(conds, cond)
		args = append(args, arg)
	}
	if f.Model != "" {
		add("model = ?", f.Model)
	}
	if f.Provider != "" {
		add("provider = ?", f.Provider)
	}
	if f.AuthID != "" {
		add("auth_id = ?", f.AuthID)
	}
	if f.TraceID != "" {
		add("trace_id = ?", f.TraceID)
	}
	switch f.Status {
	case "ok":
		add("ok = ?", 1)
	case "error":
		add("ok = ?", 0)
	}
	if f.BeforeID > 0 {
		add("id < ?", f.BeforeID)
	}
	if len(conds) > 0 {
		if where == "" {
			where = " WHERE " + strings.Join(conds, " AND ")
		} else {
			where += " AND " + strings.Join(conds, " AND ")
		}
	}
	limit := f.Limit
	if limit <= 0 || limit > MaxListLimit {
		limit = 100
	}
	query := `SELECT id, ts_ms, request_id, trace_id, api_key_id, provider, model, alias, auth_id, service_tier,
  ok, status_code, stream, tokens_in, tokens_out, tokens_reasoning, tokens_cached, cost_usd, latency_ms, ttft_ms
FROM usage_events` + where + fmt.Sprintf(" ORDER BY id DESC LIMIT %d", limit)
	rows, err := e.db.QueryContext(ctx, postgres.Q(e.db, query), args...)
	if err != nil {
		return nil, fmt.Errorf("list usage events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []EventRow{}
	for rows.Next() {
		var r EventRow
		var ok, stream int
		if err := rows.Scan(&r.ID, &r.TSMS, &r.RequestID, &r.TraceID, &r.APIKeyID, &r.Provider, &r.Model, &r.Alias,
			&r.AuthID, &r.ServiceTier, &ok, &r.StatusCode, &stream, &r.TokensIn, &r.TokensOut, &r.TokensReasoning,
			&r.TokensCached, &r.CostUSD, &r.LatencyMS, &r.TTFTMS); err != nil {
			return nil, fmt.Errorf("scan usage event: %w", err)
		}
		r.OK, r.Stream = ok == 1, stream == 1
		out = append(out, r)
	}
	return out, rows.Err()
}

// Clear deletes every persisted event.
func (e *Events) Clear(ctx context.Context) error {
	if e == nil || e.db == nil {
		return fmt.Errorf("usage events unavailable")
	}
	if _, err := e.db.ExecContext(ctx, `DELETE FROM usage_events`); err != nil {
		return fmt.Errorf("clear usage events: %w", err)
	}
	return nil
}
