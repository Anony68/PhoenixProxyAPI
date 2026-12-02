package management

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/usage"
	"github.com/gin-gonic/gin"
)

type analyticsRow struct {
	Date string `json:"date,omitempty"`
	// Hour is the viewer-local hour of day (0-23); a pointer so hour 0 is not omitted.
	Hour     *int   `json:"hour,omitempty"`
	Model    string `json:"model,omitempty"`
	Provider string `json:"provider,omitempty"`
	AuthID   string `json:"auth_id,omitempty"`
	APIKeyID string `json:"api_key_id,omitempty"`
	Tier     string `json:"service_tier,omitempty"`
	// Embedded so JSON flattens the aggregate fields into each row.
	usage.GroupStats
}

type analyticsSummary struct {
	usage.GroupStats
	UniqueModels    int   `json:"unique_models"`
	UniqueProviders int   `json:"unique_providers"`
	UniqueAccounts  int   `json:"unique_accounts"`
	UniqueAPIKeys   int   `json:"unique_api_keys"`
	ClientRequests  int64 `json:"client_requests"`
	RetriedRequests int64 `json:"retried_requests"`
}

// GetUsageAnalytics aggregates persisted per-request usage for the analytics page.
// Query: from, to (RFC3339; default last 30 days), api_key_ids (comma list), tz_offset (minutes east of UTC).
func (h *Handler) GetUsageAnalytics(c *gin.Context) {
	rec := h.apiManagerUsage()
	events := rec.Events()
	if events == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "usage analytics unavailable"})
		return
	}
	f, ok := parseAnalyticsFilter(c)
	if !ok {
		return
	}

	ctx := c.Request.Context()
	resp, err := buildUsageAnalytics(ctx, events, f)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, resp)
}

// parseAnalyticsFilter reads from, to, tz_offset and api_key_ids; it writes a 400 and returns false on bad input.
func parseAnalyticsFilter(c *gin.Context) (usage.AnalyticsFilter, bool) {
	now := time.Now().UTC()
	f := usage.AnalyticsFilter{From: now.AddDate(0, 0, -30), To: now}
	if v := strings.TrimSpace(c.Query("from")); v != "" {
		parsed, err := time.Parse(time.RFC3339, v)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid from"})
			return f, false
		}
		f.From = parsed
	}
	if v := strings.TrimSpace(c.Query("to")); v != "" {
		parsed, err := time.Parse(time.RFC3339, v)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid to"})
			return f, false
		}
		f.To = parsed
	}
	if v := strings.TrimSpace(c.Query("tz_offset")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < -14*60 || n > 14*60 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid tz_offset"})
			return f, false
		}
		f.TZOffsetMinutes = n
	}
	for _, id := range strings.Split(c.Query("api_key_ids"), ",") {
		if id = strings.TrimSpace(id); id != "" {
			f.APIKeyIDs = append(f.APIKeyIDs, id)
		}
	}
	return f, true
}

// ListUsageEvents pages persisted request events newest first for the logs view.
// Query adds model, provider, auth_id, trace_id, status (ok|error), before_id, limit (max 500), facets=1.
func (h *Handler) ListUsageEvents(c *gin.Context) {
	events := h.apiManagerUsage().Events()
	if events == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "usage events unavailable"})
		return
	}
	base, ok := parseAnalyticsFilter(c)
	if !ok {
		return
	}
	f := usage.ListFilter{
		AnalyticsFilter: base,
		Model:           strings.TrimSpace(c.Query("model")),
		Provider:        strings.TrimSpace(c.Query("provider")),
		AuthID:          strings.TrimSpace(c.Query("auth_id")),
		TraceID:         strings.TrimSpace(c.Query("trace_id")),
		Status:          strings.TrimSpace(c.Query("status")),
	}
	if v := strings.TrimSpace(c.Query("before_id")); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid before_id"})
			return
		}
		f.BeforeID = n
	}
	if v := strings.TrimSpace(c.Query("limit")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 || n > usage.MaxListLimit {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid limit"})
			return
		}
		f.Limit = n
	}
	ctx := c.Request.Context()
	rows, err := events.List(ctx, f)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	resp := gin.H{"events": rows}
	if c.Query("facets") == "1" {
		// Facets cover the time range and key filter only, so dropdowns keep every choice.
		for name, dim := range map[string]string{"models": "model", "providers": "provider", "accounts": "auth_id"} {
			groups, errGroup := events.Group(ctx, base, dim)
			if errGroup != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": errGroup.Error()})
				return
			}
			values := make([]string, 0, len(groups))
			for _, g := range groups {
				if g.Key[0] != "" {
					values = append(values, g.Key[0])
				}
			}
			resp[name] = values
		}
	}
	c.JSON(http.StatusOK, resp)
}

// ClearUsageEvents deletes all persisted request events.
func (h *Handler) ClearUsageEvents(c *gin.Context) {
	events := h.apiManagerUsage().Events()
	if events == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "usage events unavailable"})
		return
	}
	if err := events.Clear(c.Request.Context()); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func buildUsageAnalytics(ctx context.Context, events *usage.Events, f usage.AnalyticsFilter) (gin.H, error) {
	group := func(dims ...string) ([]analyticsRow, error) {
		stats, err := events.Group(ctx, f, dims...)
		if err != nil {
			return nil, err
		}
		rows := make([]analyticsRow, 0, len(stats))
		for _, s := range stats {
			row := analyticsRow{GroupStats: s}
			for i, dim := range dims {
				val := s.Key[i]
				switch dim {
				case "day":
					row.Date = dayNumberToDate(val)
				case "hour":
					if h, errHour := strconv.Atoi(strings.TrimSpace(val)); errHour == nil {
						row.Hour = &h
					}
				case "model":
					row.Model = val
				case "provider":
					row.Provider = val
				case "auth_id":
					row.AuthID = val
				case "api_key_id":
					row.APIKeyID = val
				case "service_tier":
					row.Tier = val
				}
			}
			rows = append(rows, row)
		}
		return rows, nil
	}

	totals, err := events.Group(ctx, f)
	if err != nil {
		return nil, err
	}
	summary := analyticsSummary{}
	if len(totals) > 0 {
		summary.GroupStats = totals[0]
	}
	traces, retried, err := events.TraceStats(ctx, f)
	if err != nil {
		return nil, err
	}
	summary.ClientRequests, summary.RetriedRequests = traces, retried

	out := gin.H{
		"from":      f.From.UTC().Format(time.RFC3339),
		"to":        f.To.UTC().Format(time.RFC3339),
		"retention": int64(usage.EventRetention / time.Hour / 24),
	}
	sections := []struct {
		name string
		dims []string
	}{
		{"daily", []string{"day"}},
		{"by_model", []string{"model", "provider"}},
		{"by_provider", []string{"provider"}},
		{"by_account", []string{"auth_id", "provider"}},
		{"by_api_key", []string{"api_key_id"}},
		{"by_service_tier", []string{"service_tier"}},
		{"daily_by_model", []string{"day", "model"}},
		{"daily_by_provider", []string{"day", "provider"}},
		{"hourly_by_api_key", []string{"api_key_id", "day", "hour"}},
	}
	for _, s := range sections {
		rows, errGroup := group(s.dims...)
		if errGroup != nil {
			return nil, errGroup
		}
		out[s.name] = rows
		switch s.name {
		case "by_provider":
			summary.UniqueProviders = len(rows)
		case "by_account":
			summary.UniqueAccounts = countDistinct(rows, func(r analyticsRow) string { return r.AuthID })
		case "by_api_key":
			summary.UniqueAPIKeys = countDistinct(rows, func(r analyticsRow) string { return r.APIKeyID })
		case "by_model":
			summary.UniqueModels = countDistinct(rows, func(r analyticsRow) string { return r.Model })
		}
	}
	out["summary"] = summary
	return out, nil
}

func countDistinct(rows []analyticsRow, key func(analyticsRow) string) int {
	seen := map[string]struct{}{}
	for _, r := range rows {
		if k := key(r); k != "" {
			seen[k] = struct{}{}
		}
	}
	return len(seen)
}

// dayNumberToDate converts a local day number (days since epoch after tz shift) to YYYY-MM-DD.
func dayNumberToDate(v string) string {
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil {
		return v
	}
	return time.UnixMilli(n * 86_400_000).UTC().Format("2006-01-02")
}
