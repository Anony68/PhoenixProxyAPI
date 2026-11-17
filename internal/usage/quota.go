package usage

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/apimanager"
	"github.com/Anony68/PhoenixProxyAPI/internal/store/postgres"
)

func (q *Quota) Allow(ctx context.Context, key apimanager.Key, now time.Time, clientIP string) error {
	if q == nil || q.db == nil {
		return fmt.Errorf("usage quota unavailable")
	}
	now = now.UTC()
	if key.ExpiresAt != nil && !key.ExpiresAt.IsZero() && !now.Before(key.ExpiresAt.UTC()) {
		return ErrExpired
	}
	if err := checkIPAllowlist(key.IPAllowlist, clientIP); err != nil {
		return err
	}
	if err := checkSchedule(key.AccessSchedule, now); err != nil {
		return err
	}
	if err := q.enforceDeviceLimit(ctx, key, now, clientIP); err != nil {
		return err
	}
	if key.MaxRequestsPerMinute != nil && *key.MaxRequestsPerMinute > 0 {
		n, err := q.requestCount(ctx, key.ID, BucketMinute, minuteStart(now))
		if err != nil {
			return err
		}
		if n >= int64(*key.MaxRequestsPerMinute) {
			return ErrRateLimited
		}
	}
	if key.MaxRequestsPerDay != nil && *key.MaxRequestsPerDay > 0 {
		n, err := q.requestCount(ctx, key.ID, BucketDay, dayStart(now))
		if err != nil {
			return err
		}
		if n >= int64(*key.MaxRequestsPerDay) {
			return ErrRateLimited
		}
	}
	if key.UsageLimitEnabled {
		if key.DailyUsageLimitUSD != nil && *key.DailyUsageLimitUSD > 0 {
			spent, err := q.costForWindow(ctx, key.ID, BucketDay, dayStart(now))
			if err != nil {
				return err
			}
			if spent >= *key.DailyUsageLimitUSD {
				return ErrQuotaExceeded
			}
		}
		if key.WeeklyUsageLimitUSD != nil && *key.WeeklyUsageLimitUSD > 0 {
			from := dayStart(now).AddDate(0, 0, -6)
			spent, err := q.costSince(ctx, key.ID, from)
			if err != nil {
				return err
			}
			if spent >= *key.WeeklyUsageLimitUSD {
				return ErrQuotaExceeded
			}
		}
	}
	return nil
}

// enforceDeviceLimit caps the number of distinct client IPs (devices) that may
// use a key. A known IP is always allowed and its last_seen is refreshed; a new
// IP is admitted only while the distinct-device count is below the limit.
func (q *Quota) enforceDeviceLimit(ctx context.Context, key apimanager.Key, now time.Time, clientIP string) error {
	if key.MaxDevices == nil || *key.MaxDevices <= 0 {
		return nil
	}
	ip := strings.TrimSpace(clientIP)
	if ip == "" {
		return nil
	}
	nowStr := now.Format(time.RFC3339Nano)

	var seen int
	err := q.db.QueryRowContext(ctx, postgres.Q(q.db, `
SELECT COUNT(1) FROM api_key_devices WHERE key_id = ? AND ip = ?
`), key.ID, ip).Scan(&seen)
	if err != nil {
		return fmt.Errorf("read device: %w", err)
	}
	if seen > 0 {
		if _, err := q.db.ExecContext(ctx, postgres.Q(q.db, `
UPDATE api_key_devices SET last_seen = ? WHERE key_id = ? AND ip = ?
`), nowStr, key.ID, ip); err != nil {
			return fmt.Errorf("touch device: %w", err)
		}
		return nil
	}

	var count int
	if err := q.db.QueryRowContext(ctx, postgres.Q(q.db, `
SELECT COUNT(1) FROM api_key_devices WHERE key_id = ?
`), key.ID).Scan(&count); err != nil {
		return fmt.Errorf("count devices: %w", err)
	}
	if count >= *key.MaxDevices {
		return ErrDeviceLimit
	}
	if _, err := q.db.ExecContext(ctx, postgres.Q(q.db, `
INSERT INTO api_key_devices (key_id, ip, first_seen, last_seen) VALUES (?, ?, ?, ?)
`), key.ID, ip, nowStr, nowStr); err != nil {
		return fmt.Errorf("record device: %w", err)
	}
	return nil
}

// DeviceCount returns the number of distinct devices (client IPs) recorded for a key.
func (q *Quota) DeviceCount(ctx context.Context, keyID string) (int, error) {
	if q == nil || q.db == nil {
		return 0, fmt.Errorf("usage quota unavailable")
	}
	var count int
	if err := q.db.QueryRowContext(ctx, postgres.Q(q.db, `
SELECT COUNT(1) FROM api_key_devices WHERE key_id = ?
`), keyID).Scan(&count); err != nil {
		return 0, fmt.Errorf("count devices: %w", err)
	}
	return count, nil
}

func (q *Quota) requestCount(ctx context.Context, keyID, bucket string, windowStart time.Time) (int64, error) {
	var okCount, errCount int64
	err := q.db.QueryRowContext(ctx, postgres.Q(q.db, `
SELECT requests_ok, requests_err FROM api_key_usage_buckets
WHERE key_id = ? AND bucket = ? AND window_start = ?
`), keyID, bucket, windowStart.Format(time.RFC3339)).Scan(&okCount, &errCount)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read request count: %w", err)
	}
	return okCount + errCount, nil
}

func (q *Quota) costForWindow(ctx context.Context, keyID, bucket string, windowStart time.Time) (float64, error) {
	var cost float64
	err := q.db.QueryRowContext(ctx, postgres.Q(q.db, `
SELECT cost_usd FROM api_key_usage_buckets
WHERE key_id = ? AND bucket = ? AND window_start = ?
`), keyID, bucket, windowStart.Format(time.RFC3339)).Scan(&cost)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read cost: %w", err)
	}
	return cost, nil
}

func (q *Quota) costSince(ctx context.Context, keyID string, from time.Time) (float64, error) {
	var cost float64
	err := q.db.QueryRowContext(ctx, postgres.Q(q.db, `
SELECT COALESCE(SUM(cost_usd), 0) FROM api_key_usage_buckets
WHERE key_id = ? AND bucket = ? AND window_start >= ?
`), keyID, BucketDay, from.Format(time.RFC3339)).Scan(&cost)
	if err != nil {
		return 0, fmt.Errorf("sum weekly cost: %w", err)
	}
	return cost, nil
}

func checkIPAllowlist(allowlist []string, clientIP string) error {
	if len(allowlist) == 0 {
		return nil
	}
	ip := net.ParseIP(strings.TrimSpace(clientIP))
	if ip == nil {
		return ErrIPDenied
	}
	for _, entry := range allowlist {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "/") {
			_, network, err := net.ParseCIDR(entry)
			if err != nil {
				continue
			}
			if network.Contains(ip) {
				return nil
			}
			continue
		}
		if parsed := net.ParseIP(entry); parsed != nil && parsed.Equal(ip) {
			return nil
		}
	}
	return ErrIPDenied
}

func checkSchedule(sched apimanager.AccessSchedule, now time.Time) error {
	if !sched.Enabled {
		return nil
	}
	loc := time.UTC
	if tz := strings.TrimSpace(sched.TZ); tz != "" && !strings.EqualFold(tz, "UTC") {
		loaded, err := time.LoadLocation(tz)
		if err != nil {
			return nil
		}
		loc = loaded
	}
	local := now.In(loc)
	if len(sched.Days) > 0 {
		allowed := false
		day := int(local.Weekday())
		for _, d := range sched.Days {
			if d == day {
				allowed = true
				break
			}
		}
		if !allowed {
			return ErrScheduleDenied
		}
	}
	fromMin, okFrom := parseHHMM(sched.From)
	untilMin, okUntil := parseHHMM(sched.Until)
	if !okFrom || !okUntil {
		return nil
	}
	cur := local.Hour()*60 + local.Minute()
	if untilMin < fromMin {
		if cur >= fromMin || cur < untilMin {
			return nil
		}
		return ErrScheduleDenied
	}
	if cur >= fromMin && cur < untilMin {
		return nil
	}
	return ErrScheduleDenied
}

func parseHHMM(value string) (int, bool) {
	parts := strings.Split(strings.TrimSpace(value), ":")
	if len(parts) != 2 {
		return 0, false
	}
	h, errH := strconv.Atoi(parts[0])
	m, errM := strconv.Atoi(parts[1])
	if errH != nil || errM != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}
