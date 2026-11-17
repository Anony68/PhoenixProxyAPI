package management

import (
	"testing"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/apimanager"
)

func TestAsTimePtr(t *testing.T) {
	t.Parallel()

	if _, ok := asTimePtr(map[string]any{}, "expires_at"); ok {
		t.Fatal("missing key should not be present")
	}

	v, ok := asTimePtr(map[string]any{"expires_at": nil}, "expires_at")
	if !ok || v != nil {
		t.Fatalf("nil clears: ok=%v v=%v", ok, v)
	}

	v, ok = asTimePtr(map[string]any{"expires_at": ""}, "expires_at")
	if !ok || v != nil {
		t.Fatalf("empty clears: ok=%v v=%v", ok, v)
	}

	v, ok = asTimePtr(map[string]any{"expires_at": "2026-06-15T12:30:00Z"}, "expires_at")
	if !ok || v == nil {
		t.Fatalf("parse rfc3339: ok=%v v=%v", ok, v)
	}
	if got := v.UTC().Format(time.RFC3339); got != "2026-06-15T12:30:00Z" {
		t.Fatalf("got %s", got)
	}

	if _, ok = asTimePtr(map[string]any{"expires_at": "not-a-date"}, "expires_at"); ok {
		t.Fatal("invalid date should fail")
	}
}

func TestAsAccessSchedule(t *testing.T) {
	t.Parallel()

	if _, ok := asAccessSchedule(nil); !ok {
		t.Fatal("nil schedule should clear to empty")
	}

	sched, ok := asAccessSchedule(map[string]any{
		"enabled": true,
		"from":    "09:00",
		"until":   "17:00",
		"days":    []any{float64(1), float64(2)},
		"tz":      "Asia/Ho_Chi_Minh",
	})
	if !ok {
		t.Fatal("expected ok")
	}
	want := apimanager.AccessSchedule{
		Enabled: true,
		From:    "09:00",
		Until:   "17:00",
		Days:    []int{1, 2},
		TZ:      "Asia/Ho_Chi_Minh",
	}
	if sched.Enabled != want.Enabled || sched.From != want.From || sched.Until != want.Until || sched.TZ != want.TZ {
		t.Fatalf("got %+v want %+v", sched, want)
	}
	if len(sched.Days) != 2 || sched.Days[0] != 1 || sched.Days[1] != 2 {
		t.Fatalf("days = %#v", sched.Days)
	}

	if _, ok = asAccessSchedule("bad"); ok {
		t.Fatal("non-object should fail")
	}
}
