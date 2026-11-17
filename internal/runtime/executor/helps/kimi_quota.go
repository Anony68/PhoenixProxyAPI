package helps

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"time"

	kimiauth "github.com/Anony68/PhoenixProxyAPI/internal/auth/kimi"
	cliproxyauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	"github.com/MoeForge/moego/ojson"
)

// kimiQuotaFallbackWait covers a missing reset time: the shortest Kimi window is 5 hours.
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
	for _, w := range ojson.GetBytes(body, "usages").Map() {
		if w.Get("used_ratio").Float() < 1 {
			continue
		}
		if t, err := time.Parse(time.RFC3339, w.Get("reset_time").String()); err == nil && t.After(latest) {
			latest = t
		}
	}
	return latest
}
