package usage

import (
	"context"
	"reflect"
	"testing"
	"time"
)

func TestEventsGroupAndRetention(t *testing.T) {
	ctx := context.Background()
	db := openUsageTestDB(t)
	rec, _ := New(db)
	ev := rec.Events()
	base := time.Date(2026, 11, 10, 20, 0, 0, 0, time.UTC) // 03:00 next day at UTC+7
	ev.now = func() time.Time { return base }

	add := func(e Event) {
		t.Helper()
		if err := ev.Add(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	add(Event{At: base, TraceID: "t1", APIKeyID: "k1", Provider: "codex", Model: "gpt-5", OK: false, TokensIn: 1})
	add(Event{At: base, TraceID: "t1", APIKeyID: "k1", Provider: "claude", Model: "sonnet", OK: true, TokensIn: 10, TokensOut: 5, CostUSD: 0.5, LatencyMS: 100})
	add(Event{At: base.Add(-time.Hour * 30), TraceID: "t2", APIKeyID: "k2", Provider: "claude", Model: "sonnet", OK: true, TokensIn: 4, LatencyMS: 300})
	// Older than EventRetention: removed by the next prune.
	add(Event{At: base.Add(-EventRetention - time.Hour), Provider: "old", Model: "old"})

	ev.lastPrune.Store(0)
	add(Event{At: base, TraceID: "t3", APIKeyID: "k2", Provider: "codex", Model: "gpt-5", OK: true})

	all, err := ev.Group(ctx, AnalyticsFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].Requests != 4 || all[0].Success != 3 || all[0].TokensIn != 15 || all[0].CostUSD != 0.5 {
		t.Fatalf("totals = %+v", all)
	}

	byProvider, err := ev.Group(ctx, AnalyticsFilter{APIKeyIDs: []string{"k1"}}, "provider")
	if err != nil {
		t.Fatal(err)
	}
	if len(byProvider) != 2 {
		t.Fatalf("k1 providers = %+v", byProvider)
	}

	daily, err := ev.Group(ctx, AnalyticsFilter{TZOffsetMinutes: 420}, "day")
	if err != nil {
		t.Fatal(err)
	}
	if len(daily) != 2 {
		t.Fatalf("daily rows = %+v", daily)
	}

	hourly, err := ev.Group(ctx, AnalyticsFilter{TZOffsetMinutes: 420}, "api_key_id", "hour")
	if err != nil {
		t.Fatal(err)
	}
	gotHourly := map[string]int64{}
	for _, g := range hourly {
		gotHourly[g.Key[0]+"@"+g.Key[1]] = g.Requests
	}
	// base is 03:00 local; base-30h is 21:00 local the day before.
	if want := map[string]int64{"k1@3": 2, "k2@3": 1, "k2@21": 1}; !reflect.DeepEqual(gotHourly, want) {
		t.Fatalf("hourly = %v, want %v", gotHourly, want)
	}

	traces, retried, err := ev.TraceStats(ctx, AnalyticsFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if traces != 3 || retried != 1 {
		t.Fatalf("traces=%d retried=%d", traces, retried)
	}

	if _, err := ev.Group(ctx, AnalyticsFilter{}, "ts_ms; DROP TABLE usage_events"); err == nil {
		t.Fatal("unknown dimension must be rejected")
	}
}

func TestEventsListPaging(t *testing.T) {
	ctx := context.Background()
	db := openUsageTestDB(t)
	rec, _ := New(db)
	ev := rec.Events()
	base := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		e := Event{At: base.Add(time.Duration(i) * time.Minute), TraceID: "t", Model: "m", Provider: "p", OK: i%2 == 0}
		if err := ev.Add(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	page, err := ev.List(ctx, ListFilter{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 2 || page[0].ID <= page[1].ID {
		t.Fatalf("first page = %+v", page)
	}
	next, err := ev.List(ctx, ListFilter{Limit: 10, BeforeID: page[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(next) != 3 {
		t.Fatalf("next page len = %d", len(next))
	}
	errs, err := ev.List(ctx, ListFilter{Status: "error"})
	if err != nil {
		t.Fatal(err)
	}
	if len(errs) != 2 || errs[0].OK {
		t.Fatalf("error filter = %+v", errs)
	}
	if err := ev.Clear(ctx); err != nil {
		t.Fatal(err)
	}
	if all, _ := ev.List(ctx, ListFilter{}); len(all) != 0 {
		t.Fatalf("after clear len = %d", len(all))
	}
}
