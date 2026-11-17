package usage

import (
	"context"
	"math"
	"testing"
	"time"
)

func TestEstimateCostUSD(t *testing.T) {
	// 1M uncached + 1M cached + 1M output on kimi-k3.1-pro = 2 + 0.2 + 10.
	if got := EstimateCostUSD("kimi/kimi-k3.1-pro(high)", 1e6, 1e6, 1e6); math.Abs(got-12.2) > 1e-9 {
		t.Fatalf("kimi-k3.1-pro cost = %v", got)
	}
	if p, _ := PriceForModel("cursor/grok-4.7"); p.Output != 6 {
		t.Fatalf("cursor prefix not stripped: %+v", p)
	}
	if p, _ := PriceForModel("kimi-k2.8-code"); p.Input != 0.6 {
		t.Fatalf("family prefix not matched: %+v", p)
	}
	if got := EstimateCostUSD("unknown-model", 1e6, 0, 1e6); got != 0 {
		t.Fatalf("unknown model cost = %v", got)
	}
}

func TestBackfillEstimatedCosts(t *testing.T) {
	ctx := context.Background()
	rec, _ := New(openUsageTestDB(t))
	at := time.Date(2026, 11, 10, 8, 0, 0, 0, time.UTC)
	if err := rec.AddAt(ctx, "k1", UsageSample{OK: true, TokensIn: 2e6, TokensOut: 1e6}, at); err != nil {
		t.Fatal(err)
	}
	if err := rec.Events().Add(ctx, Event{At: at, APIKeyID: "k1", Model: "grok-4.7", OK: true, TokensIn: 2e6, TokensCached: 1e6, TokensOut: 1e6}); err != nil {
		t.Fatal(err)
	}
	for run := 0; run < 2; run++ { // the second run must not price the row again
		if _, err := rec.BackfillEstimatedCosts(ctx); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := rec.Query(ctx, "k1", BucketDay, at.Add(-24*time.Hour), at.Add(time.Hour))
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows=%v err=%v", rows, err)
	}
	// 1M uncached * 2 + 1M cached * 0.5 + 1M out * 6 = 8.5
	if math.Abs(rows[0].CostUSD-8.5) > 1e-9 {
		t.Fatalf("bucket cost = %v", rows[0].CostUSD)
	}
}
