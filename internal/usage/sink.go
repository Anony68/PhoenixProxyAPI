package usage

import (
	"context"
	"strings"

	coreusage "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/usage"
)

const AccessProviderName = "api-manager"

type Sink struct {
	rec *Recorder
}

func NewSink(rec *Recorder) *Sink {
	return &Sink{rec: rec}
}

func (s *Sink) HandleUsage(_ context.Context, record coreusage.Record) {
	if s == nil || s.rec == nil {
		return
	}
	sample := usageSampleFromRecord(record)
	s.recordComboUsage(record, sample)
	if events := s.rec.Events(); events != nil {
		_ = events.Add(context.Background(), eventFromRecord(record))
	}

	if strings.TrimSpace(record.AccessProvider) != AccessProviderName {
		return
	}
	keyID := strings.TrimSpace(record.APIKey)
	if keyID == "" {
		return
	}
	_ = s.rec.Add(context.Background(), keyID, sample)
}

func (s *Sink) recordComboUsage(record coreusage.Record, sample UsageSample) {
	if id := comboIDForAlias(record.Alias); id != "" {
		_ = s.rec.AddCombo(context.Background(), id, sample)
	}
}

// recordCostUSD prefers the upstream-reported cost and otherwise estimates it from list prices.
func recordCostUSD(record coreusage.Record) float64 {
	d := record.Detail
	if d.CostDetails != nil && d.CostDetails.Cost != nil && *d.CostDetails.Cost > 0 {
		return *d.CostDetails.Cost
	}
	if b := d.TokenBreakdown; b.Valid() {
		return EstimateCostUSD(record.Model, b.Input.UncachedTokens+b.Input.CacheWriteTokens, b.Input.CacheReadTokens, b.Output.TotalTokens)
	}
	cached := d.CachedTokens
	if cached == 0 {
		cached = d.CacheReadTokens
	}
	return EstimateCostUSD(record.Model, d.InputTokens-cached, cached, d.OutputTokens)
}

func usageSampleFromRecord(record coreusage.Record) UsageSample {
	cost := recordCostUSD(record)
	return UsageSample{
		OK:        !record.Failed,
		TokensIn:  record.Detail.InputTokens,
		TokensOut: record.Detail.OutputTokens,
		CostUSD:   cost,
	}
}

// eventFromRecord keeps only the API Manager key id; raw client keys are never persisted.
func eventFromRecord(record coreusage.Record) Event {
	keyID := ""
	if strings.TrimSpace(record.AccessProvider) == AccessProviderName {
		keyID = strings.TrimSpace(record.APIKey)
	}
	tier := strings.TrimSpace(record.ResponseServiceTier)
	if tier == "" {
		tier = strings.TrimSpace(record.EffectiveServiceTier)
	}
	cost := recordCostUSD(record)
	cached := record.Detail.CachedTokens
	if cached == 0 {
		cached = record.Detail.CacheReadTokens
	}
	authID := strings.TrimSpace(record.AuthID)
	if authID == "" {
		authID = strings.TrimSpace(record.AuthIndex)
	}
	return Event{
		At:              record.RequestedAt,
		RequestID:       record.RequestID,
		TraceID:         record.TraceID,
		APIKeyID:        keyID,
		Provider:        strings.TrimSpace(record.Provider),
		Model:           strings.TrimSpace(record.Model),
		Alias:           strings.TrimSpace(record.Alias),
		AuthID:          authID,
		ServiceTier:     tier,
		OK:              !record.Failed,
		StatusCode:      record.Fail.StatusCode,
		Stream:          record.Stream,
		TokensIn:        record.Detail.InputTokens,
		TokensOut:       record.Detail.OutputTokens,
		TokensReasoning: record.Detail.ReasoningTokens,
		TokensCached:    cached,
		CostUSD:         cost,
		LatencyMS:       record.Latency.Milliseconds(),
		TTFTMS:          record.TTFT.Milliseconds(),
	}
}
