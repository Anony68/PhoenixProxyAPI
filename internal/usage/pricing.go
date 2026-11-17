package usage

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/combo"
	"github.com/Anony68/PhoenixProxyAPI/internal/store/postgres"
	log "github.com/sirupsen/logrus"
)

// ModelPrice is a list price in USD per 1M tokens.
type ModelPrice struct {
	Input       float64
	CachedInput float64
	Output      float64
}

// modelPrices maps a model id prefix to its public API list price (checked 2026-11).
// The longest matching prefix wins, so a specific model can override its family.
// shortcut: built-in table only, add a config override when prices need editing without a rebuild.
var modelPrices = map[string]ModelPrice{
	"kimi-k3.1-pro": {Input: 2, CachedInput: 0.2, Output: 10},
	"kimi-k3":       {Input: 3, CachedInput: 0.3, Output: 15},
	"kimi-k2":       {Input: 0.6, CachedInput: 0.15, Output: 2.5},
	"grok-4.7":      {Input: 2, CachedInput: 0.5, Output: 6},
	"auto":          {Input: 1.25, CachedInput: 0.25, Output: 6}, // Cursor Auto flat rate
	"claude-opus":   {Input: 5, CachedInput: 0.5, Output: 25},
	"claude-sonnet": {Input: 3, CachedInput: 0.3, Output: 15},
	"claude-haiku":  {Input: 1, CachedInput: 0.1, Output: 5},
	"gpt-5":         {Input: 1.25, CachedInput: 0.125, Output: 10},
}

var modelPricePrefixes = func() []string {
	keys := make([]string, 0, len(modelPrices))
	for k := range modelPrices {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	return keys
}()

// PriceForModel resolves a model id such as "cursor/grok-4.7(high)" to its list price.
func PriceForModel(model string) (ModelPrice, bool) {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	if i := strings.Index(m, "("); i >= 0 {
		m = m[:i]
	}
	for _, prefix := range modelPricePrefixes {
		if strings.HasPrefix(m, prefix) {
			return modelPrices[prefix], true
		}
	}
	return ModelPrice{}, false
}

// EstimateCostUSD prices uncached input, cache reads and output; unknown models cost 0.
// Cache writes are billed at the input price.
func EstimateCostUSD(model string, uncachedIn, cachedIn, out int64) float64 {
	p, ok := PriceForModel(model)
	if !ok {
		return 0
	}
	return (float64(max(uncachedIn, 0))*p.Input + float64(max(cachedIn, 0))*p.CachedInput + float64(max(out, 0))*p.Output) / 1e6
}

// BackfillEstimatedCosts prices stored events that have tokens but no cost, and adds the same
// amount to the API key and combo totals. Priced rows are skipped on later runs.
func (r *Recorder) BackfillEstimatedCosts(ctx context.Context) (int, error) {
	if r == nil || r.db == nil {
		return 0, fmt.Errorf("usage recorder unavailable")
	}
	rows, err := r.db.QueryContext(ctx, `SELECT id, ts_ms, api_key_id, model, alias, tokens_in, tokens_out, tokens_cached
FROM usage_events WHERE cost_usd = 0 AND (tokens_in > 0 OR tokens_out > 0)`)
	if err != nil {
		return 0, fmt.Errorf("query unpriced usage events: %w", err)
	}
	type pending struct {
		id, ts       int64
		keyID, alias string
		cost         float64
	}
	var todo []pending
	for rows.Next() {
		var p pending
		var model string
		var in, out, cached int64
		if err := rows.Scan(&p.id, &p.ts, &p.keyID, &model, &p.alias, &in, &out, &cached); err != nil {
			_ = rows.Close()
			return 0, fmt.Errorf("scan usage event: %w", err)
		}
		// Stored tokens_in includes cache reads (subset accounting).
		if p.cost = EstimateCostUSD(model, in-cached, cached, out); p.cost > 0 {
			todo = append(todo, p)
		}
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	comboIDs := map[string]string{}
	for _, p := range todo {
		if _, err := r.db.ExecContext(ctx, postgres.Q(r.db, `UPDATE usage_events SET cost_usd = ? WHERE id = ? AND cost_usd = 0`), p.cost, p.id); err != nil {
			return 0, fmt.Errorf("price usage event: %w", err)
		}
		at := time.UnixMilli(p.ts).UTC()
		if p.keyID != "" {
			for _, w := range []struct {
				bucket string
				start  time.Time
			}{{BucketMinute, minuteStart(at)}, {BucketDay, dayStart(at)}, {BucketWeek, weekStart(at)}} {
				if err := upsertBucket(ctx, r.db, p.keyID, w.bucket, w.start, 0, 0, 0, 0, p.cost); err != nil {
					return 0, err
				}
			}
		}
		if p.alias == "" {
			continue
		}
		id, seen := comboIDs[p.alias]
		if !seen {
			id = comboIDForAlias(p.alias)
			comboIDs[p.alias] = id
		}
		if id != "" {
			if _, err := r.db.ExecContext(ctx, postgres.Q(r.db, `UPDATE combo_usage_totals SET cost_usd = cost_usd + ? WHERE combo_id = ?`), p.cost, id); err != nil {
				return 0, fmt.Errorf("price combo usage: %w", err)
			}
		}
	}
	return len(todo), nil
}

// comboIDForAlias maps a requested alias ("phoenix/Coding") to its combo id, or "" when it is not a combo.
func comboIDForAlias(alias string) string {
	name := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(alias), "combo/"), "phoenix/"))
	svc := combo.Current()
	if name == "" || svc == nil {
		return ""
	}
	item, err := svc.GetByName(context.Background(), name)
	if err != nil {
		return ""
	}
	return item.ID
}

// StartCostBackfill runs BackfillEstimatedCosts once in the background.
func (r *Recorder) StartCostBackfill() {
	go func() {
		n, err := r.BackfillEstimatedCosts(context.Background())
		if err != nil {
			log.WithError(err).Warn("usage: estimate stored request costs")
			return
		}
		if n > 0 {
			log.Infof("usage: estimated cost for %d stored request(s)", n)
		}
	}()
}
