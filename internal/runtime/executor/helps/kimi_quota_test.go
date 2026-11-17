package helps

import (
	"testing"
	"time"
)

func TestKimiExhaustedResetAt(t *testing.T) {
	body := []byte(`{"usages":{"limit_5h":{"used_ratio":1,"reset_time":"2026-11-16T10:03:50Z"},"limit_month_total":{"used_ratio":0.4,"reset_time":"2026-12-14T00:00:00Z"}}}`)
	if got := KimiExhaustedResetAt(body); !got.Equal(time.Date(2026, 11, 16, 10, 3, 50, 0, time.UTC)) {
		t.Fatalf("reset = %v", got)
	}
	if !IsKimiQuotaExhausted(429, []byte(`{"error":{"type":"exceeded_current_quota_error"}}`)) || IsKimiQuotaExhausted(429, []byte(`{"error":{"type":"rate_limit"}}`)) {
		t.Fatal("exhausted detection")
	}
}
