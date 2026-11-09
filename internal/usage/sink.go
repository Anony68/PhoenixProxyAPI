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
	if strings.TrimSpace(record.AccessProvider) != AccessProviderName {
		return
	}
	keyID := strings.TrimSpace(record.APIKey)
	if keyID == "" {
		return
	}
	_ = s.rec.Add(context.Background(), keyID, UsageSample{
		OK:        !record.Failed,
		TokensIn:  record.Detail.InputTokens,
		TokensOut: record.Detail.OutputTokens,
		CostUSD:   0,
	})
}
