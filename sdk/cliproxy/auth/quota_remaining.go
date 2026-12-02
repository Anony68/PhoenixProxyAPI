package auth

import (
	"strings"
	"sync"

	cliproxyexecutor "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/executor"
)

// quotaRemaining holds each credential's lowest remaining quota percent (0-100) from the
// management quota poller, keyed by auth ID. The most-quota combo strategy reads it.
var quotaRemaining sync.Map

// RecordQuotaRemaining stores a credential's remaining quota percent from a quota poll.
func RecordQuotaRemaining(authID string, remaining float64) {
	if authID = strings.TrimSpace(authID); authID != "" {
		quotaRemaining.Store(authID, remaining)
	}
}

// QuotaRemaining returns the last polled remaining quota percent of a credential.
func QuotaRemaining(authID string) (float64, bool) {
	v, ok := quotaRemaining.Load(authID)
	if !ok {
		return 0, false
	}
	return v.(float64), true
}

// comboCredentialStrategy maps a combo's credential_strategy request metadata to a scheduler
// strategy; ok is false when the request keeps routing.strategy.
func comboCredentialStrategy(meta map[string]any) (schedulerStrategy, bool) {
	raw, _ := meta[cliproxyexecutor.ComboCredentialStrategyMetadataKey].(string)
	switch strings.TrimSpace(raw) {
	case "round-robin":
		return schedulerStrategyRoundRobin, true
	case "fill-first":
		return schedulerStrategyFillFirst, true
	case "weighted":
		return schedulerStrategyWeightedRoundRobin, true
	case "most-quota":
		return schedulerStrategyMostQuota, true
	}
	return schedulerStrategyCurrent, false
}
