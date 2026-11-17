package usage

import (
	"context"
	"testing"
	"time"
)

func TestQuotaHistoryDedupesAndHeartbeats(t *testing.T) {
	ctx := context.Background()
	db := openUsageTestDB(t)
	rec, _ := New(db)
	q := rec.QuotaHistory()
	now := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	q.now = func() time.Time { return now }

	record := func(remaining float64) int {
		t.Helper()
		n, err := q.Record(ctx, []QuotaSnapshot{{AuthName: "a.json", Provider: "codex", Label: "weekly", Remaining: remaining}})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if record(80) != 1 {
		t.Fatal("first reading must be written")
	}
	now = now.Add(time.Minute)
	if record(80.2) != 0 {
		t.Fatal("jitter under epsilon must be skipped")
	}
	if record(70) != 1 {
		t.Fatal("a real change must be written")
	}
	now = now.Add(2 * time.Hour)
	if record(70) != 1 {
		t.Fatal("heartbeat after an hour must be written")
	}
	if n, _ := q.Record(ctx, []QuotaSnapshot{{AuthName: "", Label: "x"}, {AuthName: "a", Label: " "}}); n != 0 {
		t.Fatal("rows without name or label must be dropped")
	}

	rows, err := q.List(ctx, time.Time{}, []string{"a.json"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0].Remaining != 80 || rows[2].Remaining != 70 {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestQuotaHistoryLatestAndResetMove(t *testing.T) {
	ctx := context.Background()
	db := openUsageTestDB(t)
	rec, _ := New(db)
	q := rec.QuotaHistory()
	now := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	q.now = func() time.Time { return now }
	snap := func(label string, remaining float64, reset int64) QuotaSnapshot {
		return QuotaSnapshot{AuthName: "a.json", Provider: "codex", Label: label, Remaining: remaining, ResetAtMS: reset}
	}
	if _, err := q.Record(ctx, []QuotaSnapshot{snap("weekly", 50, 1000), snap("5h", 90, 2000)}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	// Same percent, new window: must be written so the latest reset is current.
	if n, _ := q.Record(ctx, []QuotaSnapshot{snap("weekly", 50, 1000+int64(time.Hour/time.Millisecond))}); n != 1 {
		t.Fatalf("reset move written = %d", n)
	}
	latest, err := q.Latest(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(latest) != 2 || latest[1].Label != "weekly" || latest[1].ResetAtMS != 1000+int64(time.Hour/time.Millisecond) {
		t.Fatalf("latest = %+v", latest)
	}
}
