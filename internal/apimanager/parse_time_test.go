package apimanager

import "testing"

func TestParseTimeAcceptsSQLiteDateTime(t *testing.T) {
	for _, raw := range []string{"2026-11-19T08:12:26.123Z", "2026-11-19T08:12:26Z", "2026-11-19 08:12:26"} {
		tm, err := parseTime(raw)
		if err != nil {
			t.Fatalf("parseTime(%q): %v", raw, err)
		}
		if tm.Hour() != 8 || tm.Minute() != 12 || tm.Location().String() != "UTC" {
			t.Fatalf("parseTime(%q) = %v", raw, tm)
		}
	}
	if _, err := parseTime("garbage"); err == nil {
		t.Fatal("expected error for garbage")
	}
}
