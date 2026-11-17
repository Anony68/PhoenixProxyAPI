package management

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/auth/geminiweb"
	clientgeminiweb "github.com/Anony68/PhoenixProxyAPI/internal/client/geminiweb"
	coreauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/ojson"
)

// Server-side ports of the WebUI quota adapters (management-center/src/features/quota/providers).
// Labels are the English texts the UI timeline uses, so history rows line up across sources.

func init() {
	quotaFetchers["codex"] = fetchCodexQuota
	quotaFetchers["claude"] = fetchClaudeQuota
	// Kimi credentials report their provider as any of these spellings.
	for _, name := range []string{"kimi", "kimi-ai", "kimi.ai", "kimi.com"} {
		quotaFetchers[name] = fetchKimiQuota
	}
	quotaFetchers["xai"] = fetchXAIQuota
	quotaFetchers["antigravity"] = fetchAntigravityQuota
	quotaFetchers["cursor"] = fetchCursorQuota
	quotaFetchers["chatgpt-web"] = fetchChatGPTWebQuota
	quotaFetchers["gemini-web"] = fetchGeminiWebQuota
}

// fetchGeminiWebQuota validates the gemini.google.com session each poll. The consumer web app
// exposes no plan or usage endpoint (the /app page carries no per-account tier, and usage lives
// behind obfuscated per-build batchexecute RPCs), so there are no quota windows to report. A
// signed-out cookie returns an error, which the poller surfaces so the operator knows to re-import
// or re-login; a live session returns no windows.
func fetchGeminiWebQuota(ctx context.Context, h *Handler, auth *coreauth.Auth) ([]quotaWindow, error) {
	cookie := geminiweb.StripRotatingCookies(geminiweb.CookieFromAuth(auth))
	if cookie == "" {
		return nil, fmt.Errorf("gemini-web: missing cookie")
	}
	agent := geminiweb.UserAgentFromAuth(auth)
	if agent == "" {
		agent = clientgeminiweb.DefaultUserAgent
	}
	reqCtx, cancel := context.WithTimeout(ctx, defaultAPICallTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, clientgeminiweb.AppURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cookie", cookie)
	req.Header.Set("User-Agent", agent)
	client := &http.Client{Transport: h.apiCallTransport(auth, "")}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	page, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	return geminiWebQuotaResult(resp.StatusCode, page)
}

// geminiWebQuotaResult classifies one /app poll: a signed-in page reports no windows, a signed-out
// page or a non-2xx status is an error the poller surfaces.
func geminiWebQuotaResult(status int, page []byte) ([]quotaWindow, error) {
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("upstream status %d", status)
	}
	if _, err := clientgeminiweb.ParseSession(page); err != nil {
		return nil, fmt.Errorf("gemini-web cookies are not signed in")
	}
	return nil, nil
}

// quotaPlanTTL bounds how often a credential's subscription plan is looked up again.
const quotaPlanTTL = 6 * time.Hour

// quotaPlanFetchers return a display name for the credential's subscription plan, or "".
// Providers whose APIs expose no plan (kimi, xai, antigravity) have no entry.
var quotaPlanFetchers = map[string]func(ctx context.Context, h *Handler, auth *coreauth.Auth) string{
	"codex":       openAIPlanFromToken,
	"chatgpt-web": openAIPlanFromToken,
	"claude":      fetchClaudePlan,
	"cursor":      fetchCursorPlan,
}

// titlePlan turns plan ids such as "plus" or "pro" into display names.
func titlePlan(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || strings.EqualFold(id, "unknown") {
		return ""
	}
	return strings.ToUpper(id[:1]) + id[1:]
}

// openAIPlanFromToken reads chatgpt_plan_type from the OpenAI access or id token claims.
func openAIPlanFromToken(_ context.Context, _ *Handler, auth *coreauth.Auth) string {
	for _, key := range []string{"access_token", "id_token"} {
		token := authValue(auth, key)
		parts := strings.Split(token, ".")
		if len(parts) < 2 {
			continue
		}
		payload, err := base64.RawURLEncoding.DecodeString(parts[1])
		if err != nil {
			continue
		}
		plan := ojson.GetBytes(payload, `https://api\.openai\.com/auth.chatgpt_plan_type`).String()
		if plan == "" {
			plan = ojson.GetBytes(payload, "chatgpt_plan_type").String()
		}
		if p := titlePlan(plan); p != "" {
			return p
		}
	}
	return titlePlan(authValue(auth, "plan_type"))
}

// fetchClaudePlan reads the subscription tier from the OAuth profile, e.g. "Max 20x" or "Pro".
func fetchClaudePlan(ctx context.Context, h *Handler, auth *coreauth.Auth) string {
	body, err := quotaGET(ctx, h, auth, "https://api.anthropic.com/api/oauth/profile", map[string]string{
		"Authorization":  "Bearer $TOKEN$",
		"anthropic-beta": "oauth-2025-04-20",
	})
	if err != nil {
		return ""
	}
	return claudePlanName(body)
}

func claudePlanName(body []byte) string {
	tier := strings.ToLower(ojson.GetBytes(body, "organization.rate_limit_tier").String())
	switch {
	case strings.Contains(tier, "max_20x"):
		return "Max 20x"
	case strings.Contains(tier, "max_5x"):
		return "Max 5x"
	case ojson.GetBytes(body, "account.has_claude_max").Bool():
		return "Max"
	case ojson.GetBytes(body, "account.has_claude_pro").Bool():
		return "Pro"
	}
	return titlePlan(strings.TrimPrefix(ojson.GetBytes(body, "organization.organization_type").String(), "claude_"))
}

// fetchCursorPlan reads planName (e.g. "Ultra", "Pro") from the dashboard API.
func fetchCursorPlan(ctx context.Context, h *Handler, auth *coreauth.Auth) string {
	headers := map[string]string{"Authorization": "Bearer $TOKEN$", "Content-Type": "application/json", "Connect-Protocol-Version": "1"}
	status, body, err := h.quotaHTTP(ctx, auth, http.MethodPost, "https://api2.cursor.sh/aiserver.v1.DashboardService/GetPlanInfo", headers, "{}")
	if err != nil || status < 200 || status >= 300 {
		return ""
	}
	return titlePlan(ojson.GetBytes(body, "planInfo.planName").String())
}

func clampPercent(v float64) float64 { return math.Max(0, math.Min(100, v)) }

// parseResetMS mirrors utils/quota/resetInstants.ts: ISO strings, seconds below 1e11, else milliseconds.
func parseResetMS(r ojson.Result) int64 {
	if !r.Exists() {
		return 0
	}
	if r.Type == ojson.Number {
		v := r.Float()
		if v <= 0 {
			return 0
		}
		if v < 1e11 {
			return int64(v * 1000)
		}
		return int64(v)
	}
	s := strings.TrimSpace(r.String())
	if s == "" {
		return 0
	}
	if n, err := strconv.ParseFloat(s, 64); err == nil {
		return parseResetMS(ojson.Parse(strconv.FormatFloat(n, 'f', -1, 64)))
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UnixMilli()
	}
	return 0
}

// numberOK accepts JSON numbers and numeric strings (Kimi sends "limit": "100").
func numberOK(r ojson.Result) bool {
	if r.Type == ojson.Number {
		return true
	}
	if r.Type != ojson.String {
		return false
	}
	_, err := strconv.ParseFloat(strings.TrimSpace(r.String()), 64)
	return err == nil
}

// authValue returns the first non-empty value for keys across metadata then attributes.
func authValue(auth *coreauth.Auth, keys ...string) string {
	for _, k := range keys {
		if auth.Metadata != nil {
			if v, ok := auth.Metadata[k]; ok && v != nil {
				if s := strings.TrimSpace(fmt.Sprint(v)); s != "" {
					return s
				}
			}
		}
	}
	for _, k := range keys {
		if auth.Attributes != nil {
			if s := strings.TrimSpace(auth.Attributes[k]); s != "" {
				return s
			}
		}
	}
	return ""
}

func quotaGET(ctx context.Context, h *Handler, auth *coreauth.Auth, rawURL string, headers map[string]string) ([]byte, error) {
	status, body, err := h.quotaHTTP(ctx, auth, http.MethodGet, rawURL, headers, "")
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("upstream status %d", status)
	}
	return body, nil
}

// ---- Codex ----

// codexAccountFromIDToken reads chatgpt_account_id from an id_token payload, top level or under the OpenAI auth claim.
func codexAccountFromIDToken(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	if v := ojson.GetBytes(payload, "chatgpt_account_id").String(); v != "" {
		return v
	}
	return ojson.GetBytes(payload, `https://api\.openai\.com/auth.chatgpt_account_id`).String()
}

func fetchCodexQuota(ctx context.Context, h *Handler, auth *coreauth.Auth) ([]quotaWindow, error) {
	headers := map[string]string{
		"Authorization": "Bearer $TOKEN$",
		"Content-Type":  "application/json",
		"User-Agent":    "codex-tui/0.149.1 (Mac OS 26.5.2; arm64) iTerm.app/3.6.11 (codex-tui; 0.149.1)",
	}
	accountID := authValue(auth, "chatgpt_account_id", "chatgptAccountId")
	if accountID == "" {
		accountID = codexAccountFromIDToken(authValue(auth, "id_token"))
	}
	if accountID != "" {
		headers["Chatgpt-Account-Id"] = accountID
	}
	body, err := quotaGET(ctx, h, auth, "https://chatgpt.com/backend-api/wham/usage", headers)
	if err != nil {
		return nil, err
	}
	return parseCodexWindows(body, time.Now()), nil
}

func parseCodexWindows(body []byte, now time.Time) []quotaWindow {
	var out []quotaWindow
	add := func(limit ojson.Result, short, weekly, monthly string) {
		if !limit.Exists() {
			return
		}
		exhausted := limit.Get("limit_reached").Bool() || (limit.Get("allowed").Exists() && !limit.Get("allowed").Bool())
		var fiveHour, week ojson.Result
		var weekMonthly bool
		for i, key := range []string{"primary_window", "secondary_window"} {
			w := limit.Get(key)
			if !w.Exists() || w.Type == ojson.Null {
				continue
			}
			secs := w.Get("limit_window_seconds")
			switch {
			case numberOK(secs) && secs.Int() == 18000:
				fiveHour = w
			case numberOK(secs) && (secs.Int() == 604800 || (secs.Int() >= 28*86400 && secs.Int() <= 31*86400)):
				week, weekMonthly = w, secs.Int() >= 28*86400
			case !numberOK(secs) && i == 0:
				fiveHour = w
			case !numberOK(secs) && i == 1:
				week = w
			}
		}
		emit := func(w ojson.Result, label string) {
			if !w.Exists() {
				return
			}
			reset := parseResetMS(w.Get("reset_at"))
			if reset == 0 && numberOK(w.Get("reset_after_seconds")) {
				reset = now.UnixMilli() + w.Get("reset_after_seconds").Int()*1000
			}
			used := w.Get("used_percent")
			var usedPct float64
			switch {
			case numberOK(used):
				usedPct = used.Float()
			case exhausted && reset > 0:
				usedPct = 100
			default:
				return
			}
			if reset == 0 {
				return
			}
			out = append(out, quotaWindow{Label: label, Remaining: clampPercent(100 - usedPct), ResetAtMS: reset})
		}
		emit(fiveHour, short)
		if weekMonthly {
			emit(week, monthly)
		} else {
			emit(week, weekly)
		}
	}
	add(ojson.GetBytes(body, "rate_limit"), "5-hour limit", "Weekly limit", "Monthly limit")
	add(ojson.GetBytes(body, "code_review_rate_limit"), "Code review 5-hour limit", "Code review weekly limit", "Code review monthly limit")
	for i, extra := range ojson.GetBytes(body, "additional_rate_limits").Array() {
		name := strings.TrimSpace(extra.Get("limit_name").String())
		if name == "" {
			name = strings.TrimSpace(extra.Get("metered_feature").String())
		}
		if name == "" {
			name = fmt.Sprintf("additional-%d", i+1)
		}
		add(extra.Get("rate_limit"), name+" 5-hour limit", name+" weekly limit", name+" monthly limit")
	}
	return out
}

// ---- Claude ----

var claudeWindowLabels = []struct{ key, label string }{
	{"five_hour", "5-hour limit"},
	{"seven_day", "Weekly limit"},
	{"seven_day_oauth_apps", "Weekly OAuth apps limit"},
	{"seven_day_opus", "Weekly Opus limit"},
	{"seven_day_sonnet", "Weekly Sonnet limit"},
	{"seven_day_cowork", "Weekly Cowork limit"},
	{"iguana_necktie", "Weekly Fable 5 limit"},
}

func fetchClaudeQuota(ctx context.Context, h *Handler, auth *coreauth.Auth) ([]quotaWindow, error) {
	body, err := quotaGET(ctx, h, auth, "https://api.anthropic.com/api/oauth/usage", map[string]string{
		"User-Agent":     "claude-cli/2.1.280 (external, cli)",
		"Authorization":  "Bearer $TOKEN$",
		"Content-Type":   "application/json",
		"anthropic-beta": "oauth-2025-04-20",
		"Accept":         "application/json",
	})
	if err != nil {
		return nil, err
	}
	return parseClaudeWindows(body), nil
}

func parseClaudeWindows(body []byte) []quotaWindow {
	// A Fable entry in limits[] replaces the iguana_necktie key (claude/data.ts:50-63).
	var fable ojson.Result
	for _, l := range ojson.GetBytes(body, "limits").Array() {
		name := strings.ToLower(strings.TrimSpace(l.Get("scope.model.display_name").String()))
		if l.Get("kind").String() != "weekly_scoped" || (name != "fable" && name != "fable 5") || !numberOK(l.Get("percent")) {
			continue
		}
		if !fable.Exists() || l.Get("is_active").Bool() {
			fable = l
		}
	}
	var out []quotaWindow
	for _, w := range claudeWindowLabels {
		if w.key == "iguana_necktie" && fable.Exists() {
			if reset := parseResetMS(fable.Get("resets_at")); reset > 0 {
				out = append(out, quotaWindow{Label: w.label, Remaining: clampPercent(100 - fable.Get("percent").Float()), ResetAtMS: reset})
			}
			continue
		}
		obj := ojson.GetBytes(body, w.key)
		if !numberOK(obj.Get("utilization")) {
			continue
		}
		// A dollar snapshot makes this a credit row, which the timeline drops.
		if w.key == "iguana_necktie" && (obj.Get("limit_dollars").Exists() || obj.Get("used_dollars").Exists() || obj.Get("remaining_dollars").Exists()) {
			continue
		}
		reset := parseResetMS(obj.Get("resets_at"))
		if reset == 0 {
			continue
		}
		out = append(out, quotaWindow{Label: w.label, Remaining: clampPercent(100 - obj.Get("utilization").Float()), ResetAtMS: reset})
	}
	return out
}

// ---- Kimi ----

func kimiUsageURL(auth *coreauth.Auth) string {
	domain := strings.ToLower(authValue(auth, "domain"))
	if domain == "" {
		if base := authValue(auth, "base_url"); base != "" {
			if u, err := url.Parse(base); err == nil && strings.HasSuffix(u.Hostname(), "kimi.ai") {
				domain = "ai"
			}
		}
	}
	if domain == "" && (strings.Contains(strings.ToLower(authValue(auth, "type")), "kimi-ai") ||
		strings.EqualFold(strings.TrimSpace(auth.Provider), "kimi-ai") ||
		strings.Contains(strings.ToLower(auth.FileName), "kimi-ai")) {
		domain = "ai"
	}
	if domain == "ai" || domain == "kimi.ai" || domain == "kimi-ai" {
		return "https://api.kimi.ai/coding/v1/usages"
	}
	return "https://api.kimi.com/coding/v1/usages"
}

func fetchKimiQuota(ctx context.Context, h *Handler, auth *coreauth.Auth) ([]quotaWindow, error) {
	body, err := quotaGET(ctx, h, auth, kimiUsageURL(auth), map[string]string{"Authorization": "Bearer $TOKEN$"})
	if err != nil {
		return nil, err
	}
	return parseKimiWindows(body, time.Now()), nil
}

func kimiRow(item ojson.Result, label string, now time.Time) (quotaWindow, bool) {
	d := item
	if item.Get("detail").IsObject() {
		d = item.Get("detail")
	}
	limit := d.Get("limit").Float()
	if limit <= 0 {
		return quotaWindow{}, false
	}
	used := d.Get("used")
	usedV := used.Float()
	if !numberOK(used) {
		if !numberOK(d.Get("remaining")) {
			return quotaWindow{}, false
		}
		usedV = limit - d.Get("remaining").Float()
	}
	var reset int64
	for _, k := range []string{"reset_at", "resetAt", "reset_time", "resetTime"} {
		if reset = parseResetMS(d.Get(k)); reset > 0 {
			break
		}
	}
	if reset == 0 {
		for _, k := range []string{"reset_in", "resetIn", "ttl"} {
			if numberOK(d.Get(k)) {
				reset = now.UnixMilli() + d.Get(k).Int()*1000
				break
			}
		}
	}
	if reset == 0 {
		return quotaWindow{}, false
	}
	return quotaWindow{Label: label, Remaining: clampPercent(math.Round((limit - usedV) / limit * 100)), ResetAtMS: reset}, true
}

// kimiWindowLabel names a limit by its window length, e.g. {"duration":300,"timeUnit":"TIME_UNIT_MINUTE"} -> "5h limit".
func kimiWindowLabel(window ojson.Result) string {
	d := window.Get("duration").Int()
	if d <= 0 {
		return ""
	}
	unit := strings.ToLower(window.Get("timeUnit").String())
	switch {
	case strings.Contains(unit, "second"):
		d /= 60
	case strings.Contains(unit, "hour"):
		d *= 60
	case strings.Contains(unit, "day"):
		d *= 24 * 60
	case strings.Contains(unit, "week"):
		d *= 7 * 24 * 60
	}
	switch {
	case d > 0 && d%(7*24*60) == 0:
		return fmt.Sprintf("%dw limit", d/(7*24*60))
	case d > 0 && d%(24*60) == 0:
		return fmt.Sprintf("%dd limit", d/(24*60))
	case d > 0 && d%60 == 0:
		return fmt.Sprintf("%dh limit", d/60)
	case d > 0:
		return fmt.Sprintf("%dm limit", d)
	}
	return ""
}

func parseKimiWindows(body []byte, now time.Time) []quotaWindow {
	var out []quotaWindow
	for i, item := range ojson.GetBytes(body, "limits").Array() {
		label := ""
		for _, k := range []string{"name", "title", "scope"} {
			if label = strings.TrimSpace(item.Get(k).String()); label != "" {
				break
			}
		}
		if label == "" {
			label = kimiWindowLabel(item.Get("window"))
		}
		if label == "" {
			label = fmt.Sprintf("Limit #%d", i+1)
		}
		if w, ok := kimiRow(item, label, now); ok {
			out = append(out, w)
		}
	}
	if usage := ojson.GetBytes(body, "usage"); usage.IsObject() {
		if w, ok := kimiRow(usage, "Weekly limit", now); ok {
			out = append(out, w)
		}
	}
	if month := ojson.GetBytes(body, "usages.limit_month_total"); numberOK(month.Get("used_ratio")) {
		if reset := parseResetMS(month.Get("reset_time")); reset > 0 {
			out = append(out, quotaWindow{Label: "Monthly limit", Remaining: clampPercent(100 - math.Round(month.Get("used_ratio").Float()*100)), ResetAtMS: reset})
		}
	}
	return out
}

// ---- xAI ----

func fetchXAIQuota(ctx context.Context, h *Handler, auth *coreauth.Auth) ([]quotaWindow, error) {
	headers := map[string]string{
		"Authorization":         "Bearer $TOKEN$",
		"x-xai-token-auth":      "xai-grok-cli",
		"x-grok-client-version": "1.0.70",
		"accept":                "*/*",
		"user-agent":            "grok-pager/1.0.70 grok-shell/1.0.70 (macos; aarch64)",
	}
	if uid := authValue(auth, "sub", "subject", "user_id", "userId"); uid != "" {
		headers["x-userid"] = uid
	}
	var lastErr error
	// The credits view carries the weekly period; the plain view is the fallback.
	for _, u := range []string{"https://cli-chat-proxy.grok.com/v1/billing?format=credits", "https://cli-chat-proxy.grok.com/v1/billing"} {
		body, err := quotaGET(ctx, h, auth, u, headers)
		if err != nil {
			lastErr = err
			continue
		}
		if w, ok := parseXAIWindow(body); ok {
			return []quotaWindow{w}, nil
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, nil
}

func parseXAIWindow(body []byte) (quotaWindow, bool) {
	cfg := ojson.GetBytes(body, "config")
	if !cfg.Exists() {
		cfg = ojson.ParseBytes(body)
	}
	pct := cfg.Get("creditUsagePercent")
	// The API spells the period as "weekly" or as the enum "USAGE_PERIOD_TYPE_WEEKLY".
	if !numberOK(pct) || !strings.Contains(strings.ToLower(cfg.Get("currentPeriod.type").String()), "weekly") {
		return quotaWindow{}, false
	}
	reset := parseResetMS(cfg.Get("currentPeriod.end"))
	if reset == 0 {
		reset = parseResetMS(cfg.Get("billingPeriodEnd"))
	}
	return quotaWindow{Label: "Weekly credits", Remaining: clampPercent(100 - pct.Float()), ResetAtMS: reset}, true
}

// ---- Antigravity ----

var antigravityQuotaURLs = []string{
	"https://daily-cloudcode-pa.googleapis.com/v1internal:retrieveUserQuotaSummary",
	"https://daily-cloudcode-pa.sandbox.googleapis.com/v1internal:retrieveUserQuotaSummary",
	"https://cloudcode-pa.googleapis.com/v1internal:retrieveUserQuotaSummary",
}

func fetchAntigravityQuota(ctx context.Context, h *Handler, auth *coreauth.Auth) ([]quotaWindow, error) {
	project := authValue(auth, "project_id", "projectId", "gemini_virtual_project")
	if project == "" {
		return nil, fmt.Errorf("antigravity project id missing")
	}
	payload := `{"project":` + strconv.Quote(project) + `}`
	headers := map[string]string{
		"Authorization": "Bearer $TOKEN$",
		"Content-Type":  "application/json",
		"User-Agent":    "antigravity/hub/2.23.0 darwin/arm64",
	}
	var lastErr error
	for _, u := range antigravityQuotaURLs {
		status, body, err := h.quotaHTTP(ctx, auth, http.MethodPost, u, headers, payload)
		if err != nil {
			lastErr = err
			continue
		}
		if status < 200 || status >= 300 {
			lastErr = fmt.Errorf("upstream status %d", status)
			continue
		}
		if groups := ojson.GetBytes(body, "groups"); groups.IsArray() && len(groups.Array()) > 0 {
			return parseAntigravityWindows(body), nil
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no quota groups returned")
	}
	return nil, lastErr
}

func parseAntigravityWindows(body []byte) []quotaWindow {
	var out []quotaWindow
	for _, g := range ojson.GetBytes(body, "groups").Array() {
		for _, b := range g.Get("buckets").Array() {
			frac := b.Get("remainingFraction")
			var f float64
			switch {
			case numberOK(frac):
				f = frac.Float()
			case strings.HasSuffix(strings.TrimSpace(frac.String()), "%"):
				n, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(frac.String()), "%"), 64)
				if err != nil {
					continue
				}
				f = n / 100
			default:
				continue
			}
			reset := parseResetMS(b.Get("resetTime"))
			if reset == 0 {
				continue
			}
			label := ""
			for _, k := range []string{"displayName", "description", "window", "bucketId"} {
				if label = strings.TrimSpace(b.Get(k).String()); label != "" {
					break
				}
			}
			out = append(out, quotaWindow{Label: label, Remaining: clampPercent(math.Round(f * 100)), ResetAtMS: reset})
		}
	}
	return out
}

// ---- Cursor ----

// fetchCursorQuota reads Cursor's included-usage percentages for the current billing period
// (weekly on current plans) from the dashboard Connect API.
func fetchCursorQuota(ctx context.Context, h *Handler, auth *coreauth.Auth) ([]quotaWindow, error) {
	headers := map[string]string{
		"Authorization":            "Bearer $TOKEN$",
		"Content-Type":             "application/json",
		"Connect-Protocol-Version": "1",
	}
	status, body, err := h.quotaHTTP(ctx, auth, http.MethodPost, "https://api2.cursor.sh/aiserver.v1.DashboardService/GetCurrentPeriodUsage", headers, "{}")
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("upstream status %d", status)
	}
	return parseCursorWindows(body), nil
}

func parseCursorWindows(body []byte) []quotaWindow {
	doc := ojson.ParseBytes(body)
	reset := parseResetMS(doc.Get("billingCycleEnd"))
	var out []quotaWindow
	for _, w := range []struct{ field, label string }{
		{"planUsage.totalPercentUsed", "Total usage"},
		{"planUsage.autoPercentUsed", "Auto usage"},
		{"planUsage.apiPercentUsed", "API usage"},
	} {
		used := doc.Get(w.field)
		if !numberOK(used) {
			continue
		}
		pct, _ := strconv.ParseFloat(strings.TrimSpace(used.String()), 64)
		out = append(out, quotaWindow{Label: w.label, Remaining: clampPercent(100 - pct), ResetAtMS: reset})
	}
	return out
}

// ---- ChatGPT Web ----

// chatgptWebQuotaLabels names the limits_progress features shown on the credential card.
var chatgptWebQuotaLabels = map[string]string{
	"image_gen":     "Image generation",
	"deep_research": "Deep research",
	"file_upload":   "File uploads",
}

// fetchChatGPTWebQuota reads the per-feature limits ChatGPT's web app gets from
// /backend-api/conversation/init (uses left and reset time; totals are not reported).
func fetchChatGPTWebQuota(ctx context.Context, h *Handler, auth *coreauth.Auth) ([]quotaWindow, error) {
	headers := map[string]string{
		"Authorization": "Bearer $TOKEN$",
		"Content-Type":  "application/json",
		"Accept":        "*/*",
		"Origin":        "https://chatgpt.com",
		"User-Agent":    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/142.0.0.0 Safari/537.36",
	}
	body := `{"gizmo_id":null,"requested_default_model":null,"conversation_id":null,"timezone_offset_min":0}`
	status, payload, err := h.quotaHTTP(ctx, auth, http.MethodPost, "https://chatgpt.com/backend-api/conversation/init", headers, body)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("upstream status %d", status)
	}
	return parseChatGPTWebWindows(payload), nil
}

func parseChatGPTWebWindows(body []byte) []quotaWindow {
	var out []quotaWindow
	for _, item := range ojson.GetBytes(body, "limits_progress").Array() {
		label, ok := chatgptWebQuotaLabels[item.Get("feature_name").String()]
		left := item.Get("remaining")
		if !ok || !numberOK(left) {
			continue
		}
		count := left.Int()
		remaining := 0.0
		if count > 0 {
			remaining = 100
		}
		out = append(out, quotaWindow{Label: label, Remaining: remaining, ResetAtMS: parseResetMS(item.Get("reset_after")), RemainingCount: &count})
	}
	// model_limits lists chat caps only once a model hit its cap (the account fell back to
	// another model); each becomes an exhausted "Chat limit" row until it resets.
	for _, item := range ojson.GetBytes(body, "model_limits").Array() {
		slug := item.Get("model_slug").String()
		if slug == "" {
			slug = item.Get("slug").String()
		}
		if slug == "" {
			continue
		}
		reset := parseResetMS(item.Get("resets_after"))
		if reset == 0 {
			reset = parseResetMS(item.Get("reset_after"))
		}
		zero := int64(0)
		out = append(out, quotaWindow{Label: "Chat limit: " + slug, Remaining: 0, ResetAtMS: reset, RemainingCount: &zero})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out
}
