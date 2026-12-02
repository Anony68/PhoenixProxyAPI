package helps

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	quotaResetPhrase = regexp.MustCompile(`(?i)(?:resets?|try again|available again|retry)\s+in\s+((?:\d+\s*(?:weeks?|w|days?|d|hours?|hrs?|h|minutes?|mins?|m|seconds?|secs?|s)\b[\s,and]*)+)`)
	quotaResetPart   = regexp.MustCompile(`(?i)(\d+)\s*(weeks?|w|days?|d|hours?|hrs?|h|minutes?|mins?|m|seconds?|secs?|s)\b`)
)

// QuotaResetHint reads an upstream usage-limit message such as "Weekly usage limit reached. It
// resets in 3 days." and returns the wait, so the credential cools down until the reset instead
// of the 1s..30m quota backoff. It returns nil when the message names no reset time.
func QuotaResetHint(msg string) *time.Duration {
	m := quotaResetPhrase.FindStringSubmatch(msg)
	if m == nil {
		return nil
	}
	var total time.Duration
	for _, part := range quotaResetPart.FindAllStringSubmatch(m[1], -1) {
		n, err := strconv.Atoi(part[1])
		if err != nil {
			continue
		}
		unit := strings.ToLower(part[2])
		switch {
		case strings.HasPrefix(unit, "w"):
			total += time.Duration(n) * 7 * 24 * time.Hour
		case strings.HasPrefix(unit, "d"):
			total += time.Duration(n) * 24 * time.Hour
		case strings.HasPrefix(unit, "h"):
			total += time.Duration(n) * time.Hour
		case strings.HasPrefix(unit, "m"):
			total += time.Duration(n) * time.Minute
		default:
			total += time.Duration(n) * time.Second
		}
	}
	if total <= 0 {
		return nil
	}
	return &total
}
