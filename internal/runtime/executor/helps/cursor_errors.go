package helps

import (
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/ojson"
)

// Cursor error classification, ported from OmniRoute open-sse/executors/cursor/cursorErrors.ts
// and errorProjection.ts (v3.8.54).

const cursorErrorDetailsType = "aiserver.v1.ErrorDetails"

var (
	// cursorWeeklyEntitlement is a plan entitlement for one model ("Fable 5 is not included
	// in your weekly usage"): the model is unavailable, the account's quota is not exhausted.
	cursorWeeklyEntitlement = regexp.MustCompile(`(?i)\S{1,100} is not included in your weekly usage\b`)
	cursorQuotaRateCues     = []string{"too many requests", "quota", "rate limit", "rate-limit", "throttl", "out of usage", "increase limits", "actionrequired"}
	cursorTooLargeCues      = []string{"tool catalog too large", "tool registration too large", "too many tools", "message too large", "payload too large", "request too large", "maximum allowed size"}
	cursorTooLargeRe        = regexp.MustCompile(`request exceeds .*size|request (?:body|size) exceeds .*(?:size|limit)`)
)

// CursorErrorDetailText returns the public title and detail of a Connect error detail. Cursor
// sends either a debug JSON form or the protobuf value (ErrorDetails.details=2;
// CustomErrorDetails.title=1, detail=2).
func CursorErrorDetailText(detail ojson.Result) string {
	if detail.Get("type").String() != cursorErrorDetailsType {
		return ""
	}
	if value := detail.Get("value"); value.Exists() {
		raw, errDecode := base64.StdEncoding.DecodeString(value.String())
		if errDecode != nil {
			raw, errDecode = base64.RawStdEncoding.DecodeString(value.String())
		}
		if errDecode != nil || len(raw) > 8192 {
			return ""
		}
		custom := []byte(pbString(raw, 2))
		return joinNonEmpty(pbString(custom, 1), pbString(custom, 2))
	}
	return joinNonEmpty(detail.Get("debug.details.title").String(), detail.Get("debug.details.detail").String())
}

func joinNonEmpty(parts ...string) string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, " ")
}

// ClassifyCursorError maps a Cursor error to an HTTP status, or 0 when it does not classify it.
// A model entitlement or unknown model is 404, so the conductor cools only that model and keeps
// the account's other models. Usage limits are 429, which the executor marks account-wide.
func ClassifyCursorError(code, msg string) int {
	lower := strings.ToLower(code + " " + msg)
	switch {
	case cursorWeeklyEntitlement.MatchString(lower):
		return http.StatusNotFound
	case strings.Contains(lower, "resource_exhausted"), strings.Contains(lower, "resource exhausted"):
		if cursorRequestTooLarge(lower) {
			return http.StatusBadRequest
		}
		return http.StatusTooManyRequests
	case containsAny(lower, cursorQuotaRateCues):
		return http.StatusTooManyRequests
	case strings.Contains(lower, "model not found"):
		// Only the out-of-usage form carries a reset hint; without one the id is unknown.
		if strings.Contains(lower, "reset after") {
			return http.StatusTooManyRequests
		}
		return http.StatusNotFound
	case strings.Contains(lower, "not_found"):
		return http.StatusNotFound
	}
	return 0
}

// CursorResetHint reads the reset time of a Cursor usage limit, including the
// "Model not found (reset after 109h)" out-of-usage form.
func CursorResetHint(msg string) *time.Duration {
	if hint := QuotaResetHint(msg); hint != nil {
		return hint
	}
	lower := strings.ToLower(msg)
	if !strings.Contains(lower, "reset after") {
		return nil
	}
	return QuotaResetHint(strings.Replace(lower, "reset after", "resets in", 1))
}

func cursorRequestTooLarge(lower string) bool {
	if containsAny(lower, cursorQuotaRateCues) {
		return false
	}
	return containsAny(lower, cursorTooLargeCues) || cursorTooLargeRe.MatchString(lower)
}

func containsAny(s string, cues []string) bool {
	for _, c := range cues {
		if strings.Contains(s, c) {
			return true
		}
	}
	return false
}
