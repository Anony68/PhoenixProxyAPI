package management

import (
	"context"
	"testing"
	"time"

	coreauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/ojson"
)

func TestParseResetMS(t *testing.T) {
	cases := map[string]int64{
		`1700000000`:                    1700000000000,
		`1700000000123`:                 1700000000123,
		`"2026-11-10T00:00:00Z"`:        time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC).UnixMilli(),
		`"2026-11-10T00:00:00.123456Z"`: time.Date(2026, 11, 10, 0, 0, 0, 123456000, time.UTC).UnixMilli(),
		`null`:                          0,
	}
	for raw, want := range cases {
		if got := parseResetMS(ojson.Parse(raw)); got != want {
			t.Errorf("%s: got %d want %d", raw, got, want)
		}
	}
}

func TestParseCodexWindows(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	body := []byte(`{
	  "rate_limit": {"limit_reached": false,
	    "primary_window": {"used_percent": 25, "limit_window_seconds": 18000, "reset_after_seconds": 60},
	    "secondary_window": {"used_percent": 10, "limit_window_seconds": 604800, "reset_at": 1700100000}},
	  "code_review_rate_limit": {"limit_reached": true, "primary_window": {"reset_at": 1700000100}},
	  "additional_rate_limits": [{"limit_name": "Spark", "rate_limit": {"secondary_window": {"used_percent": 50, "limit_window_seconds": 2592000, "reset_at": 1702000000}}}]
	}`)
	got := parseCodexWindows(body, now)
	want := []quotaWindow{
		{Label: "5-hour limit", Remaining: 75, ResetAtMS: now.UnixMilli() + 60_000},
		{Label: "Weekly limit", Remaining: 90, ResetAtMS: 1700100000000},
		{Label: "Code review 5-hour limit", Remaining: 0, ResetAtMS: 1700000100000},
		{Label: "Spark monthly limit", Remaining: 50, ResetAtMS: 1702000000000},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("[%d] got %+v want %+v", i, got[i], want[i])
		}
	}
}

func TestParseClaudeWindows(t *testing.T) {
	body := []byte(`{
	  "five_hour": {"utilization": 40, "resets_at": "2026-11-10T05:00:00Z"},
	  "seven_day": {"utilization": 12.5, "resets_at": "2026-11-14T00:00:00Z"},
	  "seven_day_opus": null,
	  "iguana_necktie": {"utilization": 99, "resets_at": "2026-11-14T00:00:00Z"},
	  "limits": [{"kind": "weekly_scoped", "scope": {"model": {"display_name": "Fable 5"}}, "percent": 30, "is_active": true, "resets_at": "2026-11-15T00:00:00Z"}]
	}`)
	got := parseClaudeWindows(body)
	if len(got) != 3 || got[0].Label != "5-hour limit" || got[0].Remaining != 60 ||
		got[1].Remaining != 87.5 || got[2].Label != "Weekly Fable 5 limit" || got[2].Remaining != 70 {
		t.Fatalf("got %+v", got)
	}
}

func TestParseKimiWindows(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	body := []byte(`{
	  "limits": [{"detail": {"limit": 200, "remaining": 50, "reset_in": 3600}}],
	  "usage": {"limit": 100, "used": 20, "reset_at": "2026-11-14T00:00:00Z"},
	  "usages": {"limit_month_total": {"used_ratio": 0.333, "reset_time": 1702000000}}
	}`)
	got := parseKimiWindows(body, now)
	if len(got) != 3 || got[0].Label != "Limit #1" || got[0].Remaining != 25 || got[0].ResetAtMS != now.UnixMilli()+3_600_000 ||
		got[1].Label != "Weekly limit" || got[1].Remaining != 80 || got[2].Remaining != 67 {
		t.Fatalf("got %+v", got)
	}
}

func TestParseKimiWindowsStringNumbers(t *testing.T) {
	body := []byte(`{"limits":[{"window":{"duration":300,"timeUnit":"TIME_UNIT_MINUTE"},"detail":{"limit":"100","used":"100","resetTime":"2026-11-16T10:03:50.683689Z"}}],
	  "usages":{"limit_month_total":{"used_ratio":0.4092,"reset_time":"2026-12-14T00:00:00Z"}}}`)
	got := parseKimiWindows(body, time.Unix(1_700_000_000, 0))
	if len(got) != 2 || got[0].Label != "5h limit" || got[0].Remaining != 0 || got[0].ResetAtMS == 0 || got[1].Label != "Monthly limit" || got[1].Remaining != 59 {
		t.Fatalf("got %+v", got)
	}
}

func TestParseXAIAndAntigravity(t *testing.T) {
	w, ok := parseXAIWindow([]byte(`{"config": {"creditUsagePercent": 42, "currentPeriod": {"type": "weekly", "end": "2026-11-14T00:00:00Z"}}}`))
	if !ok || w.Remaining != 58 || w.ResetAtMS == 0 {
		t.Fatalf("xai = %+v %v", w, ok)
	}
	if _, ok := parseXAIWindow([]byte(`{"config": {"creditUsagePercent": 42, "currentPeriod": {"type": "monthly"}}}`)); ok {
		t.Fatal("monthly xai period must not produce a window")
	}
	ag := parseAntigravityWindows([]byte(`{"groups": [{"buckets": [
	  {"displayName": "Gemini Pro", "remainingFraction": 0.756, "resetTime": "2026-11-10T05:00:00Z"},
	  {"bucketId": "b2", "remainingFraction": "40%", "resetTime": "2026-11-10T05:00:00Z"},
	  {"displayName": "no reset", "remainingFraction": 1}
	]}]}`))
	if len(ag) != 2 || ag[0].Label != "Gemini Pro" || ag[0].Remaining != 76 || ag[1].Label != "b2" || ag[1].Remaining != 40 {
		t.Fatalf("antigravity = %+v", ag)
	}
}

func TestUniqueWindowLabels(t *testing.T) {
	got := uniqueWindowLabels([]quotaWindow{{Label: "Weekly"}, {Label: "Daily"}, {Label: "Weekly"}, {Label: "Weekly"}})
	if got[0].Label != "Weekly" || got[2].Label != "Weekly #2" || got[3].Label != "Weekly #3" || got[1].Label != "Daily" {
		t.Fatalf("got %+v", got)
	}
}

func TestParseCursorWindows(t *testing.T) {
	body := []byte(`{"billingCycleEnd":"1794989840987","planUsage":{"autoPercentUsed":100,"totalPercentUsed":37.5,"apiPercentUsed":"12"}}`)
	got := parseCursorWindows(body)
	if len(got) != 3 || got[0].Label != "Total usage" || got[0].Remaining != 62.5 || got[1].Remaining != 0 || got[2].Remaining != 88 {
		t.Fatalf("windows = %+v", got)
	}
	if got[0].ResetAtMS != 1794989840987 {
		t.Fatalf("reset = %d", got[0].ResetAtMS)
	}
}

func TestParseXAIWindowEnumPeriodType(t *testing.T) {
	body := []byte(`{"config":{"currentPeriod":{"type":"USAGE_PERIOD_TYPE_WEEKLY","end":"2026-11-18T08:17:20.987+00:00"},"creditUsagePercent":100.0}}`)
	w, ok := parseXAIWindow(body)
	if !ok || w.Remaining != 0 || w.ResetAtMS == 0 {
		t.Fatalf("window = %+v ok=%v", w, ok)
	}
}

func TestParseChatGPTWebWindows(t *testing.T) {
	body := []byte(`{"limits_progress":[{"feature_name":"deep_research","remaining":25,"reset_after":"2026-12-17T04:10:52.203166+00:00"},{"feature_name":"paste_text_to_file","remaining":80},{"feature_name":"image_gen","remaining":0,"reset_after":"2026-11-18T04:10:52+00:00"}]}`)
	got := parseChatGPTWebWindows(body)
	if len(got) != 2 || got[0].Label != "Deep research" || *got[0].RemainingCount != 25 || got[0].Remaining != 100 || got[0].ResetAtMS == 0 {
		t.Fatalf("windows = %+v", got)
	}
	if got[1].Label != "Image generation" || *got[1].RemainingCount != 0 || got[1].Remaining != 0 {
		t.Fatalf("exhausted window = %+v", got[1])
	}
}

func TestQuotaPlans(t *testing.T) {
	if got := claudePlanName([]byte(`{"account":{"has_claude_max":true},"organization":{"rate_limit_tier":"default_claude_max_20x"}}`)); got != "Max 20x" {
		t.Fatalf("claude plan = %q", got)
	}
	if got := claudePlanName([]byte(`{"account":{"has_claude_pro":true},"organization":{"organization_type":"claude_pro"}}`)); got != "Pro" {
		t.Fatalf("claude pro plan = %q", got)
	}
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"https://api.openai.com/auth":{"chatgpt_plan_type":"plus"}}`))
	auth := &coreauth.Auth{Metadata: map[string]any{"access_token": "h." + claims + ".s"}}
	if got := openAIPlanFromToken(context.Background(), nil, auth); got != "Plus" {
		t.Fatalf("openai plan = %q", got)
	}
	if titlePlan("unknown") != "" {
		t.Fatal("unknown plan must stay empty")
	}
}

func TestParseChatGPTWebModelLimits(t *testing.T) {
	got := parseChatGPTWebWindows([]byte(`{"limits_progress":[],"model_limits":[{"model_slug":"gpt-6-thinking","resets_after":"2026-11-18T04:00:00+00:00"}]}`))
	if len(got) != 1 || got[0].Label != "Chat limit: gpt-6-thinking" || got[0].Remaining != 0 || *got[0].RemainingCount != 0 || got[0].ResetAtMS == 0 {
		t.Fatalf("windows = %+v", got)
	}
}

func TestGeminiWebQuotaResult(t *testing.T) {
	signedIn := []byte(`<script>{"thykhd":"at-token","cfb2h":"bl"}</script>`)
	if w, err := geminiWebQuotaResult(200, signedIn); err != nil || w != nil {
		t.Fatalf("signed in: windows=%v err=%v", w, err)
	}
	if _, err := geminiWebQuotaResult(200, []byte("<html>Sign in</html>")); err == nil {
		t.Fatal("signed out must error")
	}
	if _, err := geminiWebQuotaResult(403, signedIn); err == nil {
		t.Fatal("non-2xx must error")
	}
}
