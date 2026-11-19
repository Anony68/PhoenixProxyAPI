package helps

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strconv"
	"time"

	kimiauth "github.com/Anony68/PhoenixProxyAPI/internal/auth/kimi"
	cliproxyauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	"github.com/MoeForge/moego/ojson"
)

// kimiQuotaFallbackWait delays the next probe when Kimi omits the reset time.
const kimiQuotaFallbackWait = 30 * time.Minute

// IsKimiQuotaExhausted reports Kimi's plan-limit 429 ("exceeded_current_quota_error"),
// which only clears when the usage window resets.
func IsKimiQuotaExhausted(status int, body []byte) bool {
	return status == http.StatusTooManyRequests && bytes.Contains(body, []byte("exceeded_current_quota_error"))
}

// KimiQuotaResetWait asks the usages endpoint when the exhausted window resets and
// returns the wait until then, or a fallback when the reset time is unknown.
func KimiQuotaResetWait(ctx context.Context, client *http.Client, auth *cliproxyauth.Auth, token string, now time.Time) time.Duration {
	base := kimiauth.KimiAPIBaseURL
	if kimiauth.IsKimiAIAuth(auth) {
		base = kimiauth.KimiAIAPIBaseURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/usages", nil)
	if err != nil || client == nil || token == "" {
		return kimiQuotaFallbackWait
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return kimiQuotaFallbackWait
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || resp.StatusCode != http.StatusOK {
		return kimiQuotaFallbackWait
	}
	if reset := KimiExhaustedResetAt(body); reset.After(now) {
		return reset.Sub(now)
	}
	return kimiQuotaFallbackWait
}

// KimiExhaustedResetAt returns the latest reset time among fully used windows in a usages response.
func KimiExhaustedResetAt(body []byte) time.Time {
	var latest time.Time
	observeReset := func(window ojson.Result) {
		for _, field := range []string{"reset_time", "resetTime", "reset_at", "resetAt"} {
			if reset, err := time.Parse(time.RFC3339, window.Get(field).String()); err == nil {
				if reset.After(latest) {
					latest = reset
				}
				return
			}
		}
	}
	root := ojson.ParseBytes(body)
	for _, window := range root.Get("usages").Map() {
		if window.Get("used_ratio").Float() >= 1 {
			observeReset(window)
		}
	}
	observeLimit := func(window ojson.Result) {
		if detail := window.Get("detail"); detail.IsObject() {
			window = detail
		}
		limit, errLimit := strconv.ParseFloat(window.Get("limit").String(), 64)
		if errLimit != nil || !(limit > 0) {
			return
		}
		used, errUsed := strconv.ParseFloat(window.Get("used").String(), 64)
		remaining, errRemaining := strconv.ParseFloat(window.Get("remaining").String(), 64)
		if (errUsed == nil && used >= limit) || (errUsed != nil && errRemaining == nil && remaining <= 0) {
			observeReset(window)
		}
	}
	for _, window := range root.Get("limits").Array() {
		observeLimit(window)
	}
	observeLimit(root.Get("usage"))
	return latest
}
