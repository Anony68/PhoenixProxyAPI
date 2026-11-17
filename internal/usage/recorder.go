package usage

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/store/postgres"
)

type UsageSample struct {
	OK        bool
	TokensIn  int64
	TokensOut int64
	CostUSD   float64
}

type Recorder struct {
	db     *sql.DB
	events *Events
	quota  *QuotaHistory
}

type Quota struct {
	db *sql.DB
}

func New(db *sql.DB) (*Recorder, *Quota) {
	return &Recorder{db: db, events: NewEvents(db), quota: NewQuotaHistory(db)}, &Quota{db: db}
}

// QuotaHistory returns the quota snapshot store sharing this recorder's DB.
func (r *Recorder) QuotaHistory() *QuotaHistory {
	if r == nil {
		return nil
	}
	return r.quota
}

// Events returns the per-request event store sharing this recorder's DB.
func (r *Recorder) Events() *Events {
	if r == nil {
		return nil
	}
	return r.events
}

func (r *Recorder) Add(ctx context.Context, keyID string, sample UsageSample) error {
	return r.AddAt(ctx, keyID, sample, time.Now().UTC())
}

func (r *Recorder) AddAt(ctx context.Context, keyID string, sample UsageSample, at time.Time) error {
	if r == nil || r.db == nil {
		return fmt.Errorf("usage recorder unavailable")
	}
	if keyID == "" {
		return fmt.Errorf("key id required")
	}
	at = at.UTC()
	okInc := int64(0)
	errInc := int64(0)
	if sample.OK {
		okInc = 1
	} else {
		errInc = 1
	}
	windows := []struct {
		bucket string
		start  time.Time
	}{
		{BucketMinute, minuteStart(at)},
		{BucketDay, dayStart(at)},
		{BucketWeek, weekStart(at)},
	}
	for _, w := range windows {
		if err := upsertBucket(ctx, r.db, keyID, w.bucket, w.start, okInc, errInc, sample.TokensIn, sample.TokensOut, sample.CostUSD); err != nil {
			return err
		}
	}
	return nil
}

func upsertBucket(ctx context.Context, db *sql.DB, keyID, bucket string, start time.Time, okInc, errInc, tokensIn, tokensOut int64, cost float64) error {
	_, err := db.ExecContext(ctx, postgres.Q(db, `
INSERT INTO api_key_usage_buckets (
  key_id, bucket, window_start, requests_ok, requests_err, tokens_in, tokens_out, cost_usd
) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (key_id, bucket, window_start) DO UPDATE SET
  requests_ok = requests_ok + excluded.requests_ok,
  requests_err = requests_err + excluded.requests_err,
  tokens_in = tokens_in + excluded.tokens_in,
  tokens_out = tokens_out + excluded.tokens_out,
  cost_usd = cost_usd + excluded.cost_usd
`), keyID, bucket, start.Format(time.RFC3339), okInc, errInc, tokensIn, tokensOut, cost)
	if err != nil {
		return fmt.Errorf("upsert usage bucket %s: %w", bucket, err)
	}
	return nil
}

const (
	BucketMinute = "minute"
	BucketDay    = "day"
	BucketWeek   = "week"
)

func minuteStart(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, time.UTC)
}

func dayStart(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func weekStart(t time.Time) time.Time {
	d := dayStart(t)
	wd := int(d.Weekday())
	if wd == 0 {
		wd = 7
	}
	return d.AddDate(0, 0, -(wd - 1))
}

type BucketStats struct {
	RequestsOK  int64   `json:"requests_ok"`
	RequestsErr int64   `json:"requests_err"`
	TokensIn    int64   `json:"tokens_in"`
	TokensOut   int64   `json:"tokens_out"`
	CostUSD     float64 `json:"cost_usd"`
	WindowStart string  `json:"window_start"`
	Bucket      string  `json:"bucket"`
}

// DeviceCount returns the number of distinct devices (client IPs) recorded for a key.
func (r *Recorder) DeviceCount(ctx context.Context, keyID string) (int, error) {
	if r == nil || r.db == nil {
		return 0, fmt.Errorf("usage recorder unavailable")
	}
	var count int
	if err := r.db.QueryRowContext(ctx, postgres.Q(r.db, `
SELECT COUNT(1) FROM api_key_devices WHERE key_id = ?
`), keyID).Scan(&count); err != nil {
		return 0, fmt.Errorf("count devices: %w", err)
	}
	return count, nil
}

func (r *Recorder) Query(ctx context.Context, keyID, bucket string, from, to time.Time) ([]BucketStats, error) {
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("usage recorder unavailable")
	}
	if bucket == "" {
		bucket = BucketDay
	}
	rows, err := r.db.QueryContext(ctx, postgres.Q(r.db, `
SELECT bucket, window_start, requests_ok, requests_err, tokens_in, tokens_out, cost_usd
FROM api_key_usage_buckets
WHERE key_id = ? AND bucket = ? AND window_start >= ? AND window_start <= ?
ORDER BY window_start ASC
`), keyID, bucket, from.UTC().Format(time.RFC3339), to.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, fmt.Errorf("query usage: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []BucketStats
	for rows.Next() {
		var s BucketStats
		if err := rows.Scan(&s.Bucket, &s.WindowStart, &s.RequestsOK, &s.RequestsErr, &s.TokensIn, &s.TokensOut, &s.CostUSD); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
