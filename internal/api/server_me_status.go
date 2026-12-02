package api

import (
	"context"
	"math"
	"net/http"
	"time"

	apimanageraccess "github.com/Anony68/PhoenixProxyAPI/internal/access/apimanager_access"
	"github.com/Anony68/PhoenixProxyAPI/internal/apimanager"
	"github.com/Anony68/PhoenixProxyAPI/internal/usage"
	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
)

// meStatusHandler serves GET /v1/me/status: the calling API Manager key's own usage windows and
// limits (OmniRoute /v1/me/status shape). It reads only the authenticated key, never another key
// or any secret.
func meStatusHandler(c *gin.Context) {
	svc := apimanageraccess.Current()
	keyID, _ := c.Get("userApiKey")
	provider, _ := c.Get("accessProvider")
	id, _ := keyID.(string)
	if svc == nil || provider != apimanageraccess.ProviderType || id == "" {
		c.JSON(http.StatusForbidden, gin.H{"error": "status is available only for API Manager keys"})
		return
	}
	key, errGet := svc.Get(c.Request.Context(), id)
	if errGet != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "api key not found"})
		return
	}
	// usage.New wraps the API Manager's existing *sql.DB; it opens no connection.
	rec, _ := usage.New(svc.DB())
	status, errStatus := buildMeStatus(c.Request.Context(), rec, key, time.Now().UTC())
	if errStatus != nil {
		log.WithError(errStatus).Warn("me status: build failed")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to build api key status"})
		return
	}
	c.JSON(http.StatusOK, status)
}

type meWindow struct {
	PeriodStartAt string   `json:"periodStartAt"`
	ResetAt       *string  `json:"resetAt"`
	CostUSD       float64  `json:"costUsd"`
	Requests      int64    `json:"requests"`
	Tokens        meTokens `json:"tokens"`
}

type meTokens struct {
	Input  int64 `json:"input"`
	Output int64 `json:"output"`
	Total  int64 `json:"total"`
}

type meLimit struct {
	ID            string  `json:"id"`
	Metric        string  `json:"metric"`
	Window        string  `json:"window"`
	Limit         float64 `json:"limit"`
	Used          float64 `json:"used"`
	Remaining     float64 `json:"remaining"`
	Utilization   float64 `json:"utilization"`
	Exceeded      bool    `json:"exceeded"`
	PeriodStartAt *string `json:"periodStartAt"`
	ResetAt       *string `json:"resetAt"`
}

func buildMeStatus(ctx context.Context, rec *usage.Recorder, key apimanager.Key, now time.Time) (gin.H, error) {
	minute := now.Truncate(time.Minute)
	day := now.Truncate(24 * time.Hour)
	week := day.AddDate(0, 0, -((int(day.Weekday()) + 6) % 7))
	rolling := day.AddDate(0, 0, -6)

	window := func(bucket string, from, to time.Time, reset *time.Time) (meWindow, error) {
		rows, err := rec.Query(ctx, key.ID, bucket, from, to)
		if err != nil {
			return meWindow{}, err
		}
		w := meWindow{PeriodStartAt: from.Format(time.RFC3339), ResetAt: isoPtr(reset)}
		for _, r := range rows {
			w.CostUSD += r.CostUSD
			w.Requests += r.RequestsOK + r.RequestsErr
			w.Tokens.Input += r.TokensIn
			w.Tokens.Output += r.TokensOut
		}
		w.Tokens.Total = w.Tokens.Input + w.Tokens.Output
		w.CostUSD = math.Round(w.CostUSD*1e6) / 1e6
		return w, nil
	}
	nextMinute, nextDay, nextWeek := minute.Add(time.Minute), day.AddDate(0, 0, 1), week.AddDate(0, 0, 7)
	perMinute, err := window(usage.BucketMinute, minute, minute, &nextMinute)
	if err != nil {
		return nil, err
	}
	daily, err := window(usage.BucketDay, day, day, &nextDay)
	if err != nil {
		return nil, err
	}
	weekly, err := window(usage.BucketWeek, week, week, &nextWeek)
	if err != nil {
		return nil, err
	}

	limits := []meLimit{}
	if key.MaxRequestsPerMinute != nil && *key.MaxRequestsPerMinute > 0 {
		limits = append(limits, newMeLimit("requests:minute", "requests", "minute", float64(*key.MaxRequestsPerMinute), float64(perMinute.Requests), &minute, &nextMinute))
	}
	if key.MaxRequestsPerDay != nil && *key.MaxRequestsPerDay > 0 {
		limits = append(limits, newMeLimit("requests:daily", "requests", "daily", float64(*key.MaxRequestsPerDay), float64(daily.Requests), &day, &nextDay))
	}
	if key.UsageLimitEnabled && key.DailyUsageLimitUSD != nil && *key.DailyUsageLimitUSD > 0 {
		limits = append(limits, newMeLimit("usage_limit:daily", "usd", "daily", *key.DailyUsageLimitUSD, daily.CostUSD, &day, &nextDay))
	}
	if key.UsageLimitEnabled && key.WeeklyUsageLimitUSD != nil && *key.WeeklyUsageLimitUSD > 0 {
		// The quota enforcer sums the last 7 UTC days, so this window rolls and has no fixed reset.
		last7, errRolling := window(usage.BucketDay, rolling, day, nil)
		if errRolling != nil {
			return nil, errRolling
		}
		limits = append(limits, newMeLimit("usage_limit:weekly", "usd", "weekly", *key.WeeklyUsageLimitUSD, last7.CostUSD, &rolling, nil))
	}
	if key.MaxDevices != nil && *key.MaxDevices > 0 {
		devices, errDevices := rec.DeviceCount(ctx, key.ID)
		if errDevices != nil {
			return nil, errDevices
		}
		limits = append(limits, newMeLimit("devices", "devices", "lifetime", float64(*key.MaxDevices), float64(devices), nil, nil))
	}

	return gin.H{
		"apiKey": gin.H{
			"id":         key.ID,
			"name":       key.Name,
			"keyPrefix":  key.KeyPrefix,
			"isActive":   key.IsActive && !key.IsBanned && key.RevokedAt == nil,
			"expiresAt":  isoPtr(key.ExpiresAt),
			"modelScope": key.ModelAccessMode,
		},
		"generatedAt": now.Format(time.RFC3339),
		"usage": gin.H{
			"minute": perMinute,
			"daily":  daily,
			"weekly": weekly,
		},
		"limits": limits,
	}, nil
}

func newMeLimit(id, metric, window string, limit, used float64, start, reset *time.Time) meLimit {
	l := meLimit{ID: id, Metric: metric, Window: window, Limit: limit, Used: used, PeriodStartAt: isoPtr(start), ResetAt: isoPtr(reset)}
	l.Remaining = math.Max(limit-used, 0)
	l.Utilization = math.Min(math.Max(used/limit, 0), 1)
	l.Exceeded = used >= limit
	return l
}

func isoPtr(t *time.Time) *string {
	if t == nil || t.IsZero() {
		return nil
	}
	s := t.UTC().Format(time.RFC3339)
	return &s
}
