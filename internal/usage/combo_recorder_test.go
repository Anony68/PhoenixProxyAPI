package usage

import (
	"context"
	"testing"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/combo"
	coreusage "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/usage"
)

func TestComboUsageTotals(t *testing.T) {
	ctx := context.Background()
	db := openUsageTestDB(t)
	rec, _ := New(db)

	if err := rec.AddCombo(ctx, "combo-1", UsageSample{OK: true, TokensIn: 10, TokensOut: 5, CostUSD: 0.01}); err != nil {
		t.Fatal(err)
	}
	if err := rec.AddCombo(ctx, "combo-1", UsageSample{OK: false, TokensIn: 3, TokensOut: 2, CostUSD: 0.02}); err != nil {
		t.Fatal(err)
	}
	if err := rec.AddCombo(ctx, "combo-2", UsageSample{OK: true, TokensIn: 7}); err != nil {
		t.Fatal(err)
	}

	totals, err := rec.ComboTotals(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := totals["combo-1"]
	if got.RequestsOK != 1 || got.RequestsErr != 1 || got.TokensIn != 13 || got.TokensOut != 7 || got.CostUSD != 0.03 {
		t.Fatalf("combo-1 totals = %+v", got)
	}
	if got := totals["combo-2"]; got.RequestsOK != 1 || got.TokensIn != 7 {
		t.Fatalf("combo-2 totals = %+v", got)
	}
}

func TestComboRecentRequests(t *testing.T) {
	ctx := context.Background()
	db := openUsageTestDB(t)
	rec, _ := New(db)
	now := time.Date(2026, 11, 13, 12, 5, 0, 0, time.UTC)

	if err := rec.AddComboAt(ctx, "combo-1", UsageSample{OK: true}, now); err != nil {
		t.Fatal(err)
	}
	if err := rec.AddComboAt(ctx, "combo-1", UsageSample{OK: true}, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := rec.AddComboAt(ctx, "combo-1", UsageSample{OK: false}, now.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}

	recent, err := rec.ComboRecentRequests(ctx, now.Add(-5*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	got := recent["combo-1"]
	if len(got) != 2 {
		t.Fatalf("recent len = %d want 2: %+v", len(got), got)
	}
	if got[0].Time != "2026-11-13T12:00:00Z" || got[0].Success != 2 || got[0].Failed != 0 {
		t.Fatalf("first bucket = %+v", got[0])
	}
	if got[1].Time != "2026-11-13T12:10:00Z" || got[1].Success != 0 || got[1].Failed != 1 {
		t.Fatalf("second bucket = %+v", got[1])
	}
}

func TestSinkRecordsComboUsageForAnyAccessProvider(t *testing.T) {
	ctx := context.Background()
	db := openUsageTestDB(t)
	rec, _ := New(db)
	sink := NewSink(rec)

	svc := combo.NewService(combo.NewMemoryStore(), nil)
	created, _, err := svc.Create(ctx, combo.CreateInput{
		Name:     "coding-pool",
		Strategy: combo.StrategyPriority,
		Members:  []combo.Member{{Model: "gpt-test"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	previous := combo.Current()
	combo.Register(svc)
	t.Cleanup(func() { combo.Register(previous) })

	cost := 0.03
	sink.HandleUsage(ctx, coreusage.Record{
		Alias:          "phoenix/coding-pool",
		AccessProvider: "config-inline",
		Detail: coreusage.Detail{
			InputTokens:  8,
			OutputTokens: 4,
			CostDetails:  &coreusage.CostDetails{Cost: &cost},
		},
	})
	sink.HandleUsage(ctx, coreusage.Record{
		Alias:          "coding-pool",
		AccessProvider: "config-inline",
		Failed:         true,
		Detail:         coreusage.Detail{InputTokens: 2, OutputTokens: 1},
	})

	totals, err := rec.ComboTotals(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := totals[created.ID]
	if got.RequestsOK != 1 || got.RequestsErr != 1 || got.TokensIn != 10 || got.TokensOut != 5 || got.CostUSD != cost {
		t.Fatalf("combo totals = %+v", got)
	}
}
