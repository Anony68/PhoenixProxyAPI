package helps

import (
	"testing"
	"time"
)

func TestQuotaResetHint(t *testing.T) {
	cases := map[string]time.Duration{
		"Weekly usage limit reached. It resets in 3 days.": 72 * time.Hour,
		"Rate limited, try again in 2 hours 30 minutes":    150 * time.Minute,
		"quota exceeded; resets in 45s":                    45 * time.Second,
		"limit hit, resets in 1 week":                      168 * time.Hour,
	}
	for msg, want := range cases {
		got := QuotaResetHint(msg)
		if got == nil || *got != want {
			t.Errorf("%q => %v, want %v", msg, got, want)
		}
	}
	for _, msg := range []string{"Weekly usage limit reached.", "too many requests", "resets in a few days"} {
		if got := QuotaResetHint(msg); got != nil {
			t.Errorf("%q => %v, want nil", msg, *got)
		}
	}
}
