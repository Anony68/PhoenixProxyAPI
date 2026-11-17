package usage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/store/postgres"
)

const (
	// quotaHeartbeat records an unchanged reading at most this often so charts keep a point per period.
	quotaHeartbeat = time.Hour
	// quotaChangeEpsilon ignores sub-percent jitter between two readings.
	quotaChangeEpsilon = 0.5
)

// QuotaSnapshot is one remaining-percent reading for one limit of one credential.
type QuotaSnapshot struct {
	TSMS      int64   `json:"ts_ms"`
	AuthName  string  `json:"auth_name"`
	Provider  string  `json:"provider"`
	Label     string  `json:"label"`
	Remaining float64 `json:"remaining"`
	ResetAtMS int64   `json:"reset_at_ms,omitempty"`
}

// QuotaHistory persists quota readings reported by the management UI.
type QuotaHistory struct {
	db  *sql.DB
	now func() time.Time
}

func NewQuotaHistory(db *sql.DB) *QuotaHistory {
	return &QuotaHistory{db: db, now: time.Now}
}

// Record stores readings that changed or whose last row is older than quotaHeartbeat,
// and returns how many rows were written.
func (q *QuotaHistory) Record(ctx context.Context, snaps []QuotaSnapshot) (int, error) {
	if q == nil || q.db == nil {
		return 0, fmt.Errorf("quota history unavailable")
	}
	now := q.now()
	written := 0
	for _, s := range snaps {
		s.AuthName, s.Label = strings.TrimSpace(s.AuthName), strings.TrimSpace(s.Label)
		if s.AuthName == "" || s.Label == "" || math.IsNaN(s.Remaining) {
			continue
		}
		s.Remaining = math.Max(0, math.Min(100, s.Remaining))
		var lastTS, lastReset int64
		var lastRemaining float64
		err := q.db.QueryRowContext(ctx, postgres.Q(q.db, `
SELECT ts_ms, remaining, reset_at_ms FROM quota_snapshots WHERE auth_name = ? AND label = ? ORDER BY ts_ms DESC LIMIT 1
`), s.AuthName, s.Label).Scan(&lastTS, &lastRemaining, &lastReset)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return written, fmt.Errorf("read last quota snapshot: %w", err)
		}
		// A new reset instant means a new window even when the percentage matches.
		resetMoved := s.ResetAtMS > 0 && math.Abs(float64(s.ResetAtMS-lastReset)) > float64(time.Minute.Milliseconds())
		if err == nil && !resetMoved && math.Abs(lastRemaining-s.Remaining) < quotaChangeEpsilon &&
			now.UnixMilli()-lastTS < quotaHeartbeat.Milliseconds() {
			continue
		}
		if _, err := q.db.ExecContext(ctx, postgres.Q(q.db, `
INSERT INTO quota_snapshots (ts_ms, auth_name, provider, label, remaining, reset_at_ms) VALUES (?, ?, ?, ?, ?, ?)
`), now.UnixMilli(), s.AuthName, strings.TrimSpace(s.Provider), s.Label, s.Remaining, s.ResetAtMS); err != nil {
			return written, fmt.Errorf("insert quota snapshot: %w", err)
		}
		written++
	}
	if written > 0 {
		cutoff := now.Add(-EventRetention).UnixMilli()
		_, _ = q.db.ExecContext(ctx, postgres.Q(q.db, `DELETE FROM quota_snapshots WHERE ts_ms < ?`), cutoff)
	}
	return written, nil
}

// List returns readings since `from`, oldest first, optionally limited to the given credentials.
func (q *QuotaHistory) List(ctx context.Context, from time.Time, authNames []string) ([]QuotaSnapshot, error) {
	if q == nil || q.db == nil {
		return nil, fmt.Errorf("quota history unavailable")
	}
	query := `SELECT ts_ms, auth_name, provider, label, remaining, reset_at_ms FROM quota_snapshots WHERE ts_ms >= ?`
	args := []any{from.UnixMilli()}
	if len(authNames) > 0 {
		marks := make([]string, len(authNames))
		for i, name := range authNames {
			marks[i] = "?"
			args = append(args, name)
		}
		query += " AND auth_name IN (" + strings.Join(marks, ", ") + ")"
	}
	query += " ORDER BY ts_ms ASC"
	rows, err := q.db.QueryContext(ctx, postgres.Q(q.db, query), args...)
	if err != nil {
		return nil, fmt.Errorf("list quota snapshots: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []QuotaSnapshot{}
	for rows.Next() {
		var s QuotaSnapshot
		if err := rows.Scan(&s.TSMS, &s.AuthName, &s.Provider, &s.Label, &s.Remaining, &s.ResetAtMS); err != nil {
			return nil, fmt.Errorf("scan quota snapshot: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Latest returns the newest reading per credential and label within EventRetention.
func (q *QuotaHistory) Latest(ctx context.Context) ([]QuotaSnapshot, error) {
	if q == nil || q.db == nil {
		return nil, fmt.Errorf("quota history unavailable")
	}
	rows, err := q.db.QueryContext(ctx, postgres.Q(q.db, `
SELECT s.ts_ms, s.auth_name, s.provider, s.label, s.remaining, s.reset_at_ms
FROM quota_snapshots s
JOIN (SELECT auth_name, label, MAX(ts_ms) AS ts_ms FROM quota_snapshots WHERE ts_ms >= ? GROUP BY auth_name, label) l
  ON s.auth_name = l.auth_name AND s.label = l.label AND s.ts_ms = l.ts_ms
ORDER BY s.auth_name, s.label
`), q.now().Add(-EventRetention).UnixMilli())
	if err != nil {
		return nil, fmt.Errorf("latest quota snapshots: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []QuotaSnapshot{}
	for rows.Next() {
		var s QuotaSnapshot
		if err := rows.Scan(&s.TSMS, &s.AuthName, &s.Provider, &s.Label, &s.Remaining, &s.ResetAtMS); err != nil {
			return nil, fmt.Errorf("scan quota snapshot: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
