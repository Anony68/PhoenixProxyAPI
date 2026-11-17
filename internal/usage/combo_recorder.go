package usage

import (
	"context"
	"fmt"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/store/postgres"
)

type ComboUsageStats struct {
	RequestsOK     int64                `json:"requests_ok"`
	RequestsErr    int64                `json:"requests_err"`
	TokensIn       int64                `json:"tokens_in"`
	TokensOut      int64                `json:"tokens_out"`
	CostUSD        float64              `json:"cost_usd"`
	RecentRequests []ComboRecentRequest `json:"recent_requests,omitempty"`
}

type ComboRecentRequest struct {
	Time    string `json:"time"`
	Success int64  `json:"success"`
	Failed  int64  `json:"failed"`
}

func (r *Recorder) AddCombo(ctx context.Context, comboID string, sample UsageSample) error {
	return r.AddComboAt(ctx, comboID, sample, time.Now().UTC())
}

func (r *Recorder) AddComboAt(ctx context.Context, comboID string, sample UsageSample, at time.Time) error {
	if r == nil || r.db == nil {
		return fmt.Errorf("usage recorder unavailable")
	}
	if comboID == "" {
		return fmt.Errorf("combo id required")
	}
	okInc := int64(0)
	errInc := int64(0)
	if sample.OK {
		okInc = 1
	} else {
		errInc = 1
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin combo usage: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx, postgres.Q(r.db, `
INSERT INTO combo_usage_totals (
  combo_id, requests_ok, requests_err, tokens_in, tokens_out, cost_usd
) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (combo_id) DO UPDATE SET
  requests_ok = requests_ok + excluded.requests_ok,
  requests_err = requests_err + excluded.requests_err,
  tokens_in = tokens_in + excluded.tokens_in,
  tokens_out = tokens_out + excluded.tokens_out,
  cost_usd = cost_usd + excluded.cost_usd
`), comboID, okInc, errInc, sample.TokensIn, sample.TokensOut, sample.CostUSD)
	if err != nil {
		return fmt.Errorf("upsert combo usage: %w", err)
	}

	windowStart := at.UTC().Truncate(10 * time.Minute).Format(time.RFC3339)
	_, err = tx.ExecContext(ctx, postgres.Q(r.db, `
INSERT INTO combo_usage_buckets (combo_id, window_start, requests_ok, requests_err)
VALUES (?, ?, ?, ?)
ON CONFLICT (combo_id, window_start) DO UPDATE SET
  requests_ok = requests_ok + excluded.requests_ok,
  requests_err = requests_err + excluded.requests_err
`), comboID, windowStart, okInc, errInc)
	if err != nil {
		return fmt.Errorf("upsert combo usage bucket: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit combo usage: %w", err)
	}
	return nil
}

func (r *Recorder) ComboTotals(ctx context.Context) (map[string]ComboUsageStats, error) {
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("usage recorder unavailable")
	}
	rows, err := r.db.QueryContext(ctx, postgres.Q(r.db, `
SELECT combo_id, requests_ok, requests_err, tokens_in, tokens_out, cost_usd
FROM combo_usage_totals
`))
	if err != nil {
		return nil, fmt.Errorf("query combo usage: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]ComboUsageStats)
	for rows.Next() {
		var comboID string
		var stats ComboUsageStats
		if err := rows.Scan(&comboID, &stats.RequestsOK, &stats.RequestsErr, &stats.TokensIn, &stats.TokensOut, &stats.CostUSD); err != nil {
			return nil, err
		}
		out[comboID] = stats
	}
	return out, rows.Err()
}

func (r *Recorder) ComboRecentRequests(ctx context.Context, since time.Time) (map[string][]ComboRecentRequest, error) {
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("usage recorder unavailable")
	}
	rows, err := r.db.QueryContext(ctx, postgres.Q(r.db, `
SELECT combo_id, window_start, requests_ok, requests_err
FROM combo_usage_buckets
WHERE window_start >= ?
ORDER BY combo_id, window_start ASC
`), since.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, fmt.Errorf("query combo recent requests: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string][]ComboRecentRequest)
	for rows.Next() {
		var item ComboRecentRequest
		var comboID string
		if err := rows.Scan(&comboID, &item.Time, &item.Success, &item.Failed); err != nil {
			return nil, err
		}
		out[comboID] = append(out[comboID], item)
	}
	return out, rows.Err()
}
