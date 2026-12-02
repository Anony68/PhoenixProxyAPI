package management

import (
	"strings"
	"testing"
	"time"
)

func TestAggregateHeadroomLog(t *testing.T) {
	log := strings.Join([]string{
		`{"timestamp":"2026-11-19T22:00:02+00:00","model":"coding-low","input_tokens_original":9544,"input_tokens_optimized":1511,"tokens_saved":8033,"cache_write_tokens":4501,"optimization_latency_ms":300,"transforms_applied":["router:tool_result:smart_crusher"],"error":null}`,
		`{"timestamp":"2026-11-19T16:30:00+00:00","model":"coding-low","input_tokens_original":100,"input_tokens_optimized":100,"tokens_saved":0,"cache_read_tokens":90,"optimization_latency_ms":100,"transforms_applied":[],"error":null}`,
		`{"timestamp":"2026-11-19T22:01:00+00:00","model":"passthrough:models"}`,
		`{"timestamp":"2026-11-19T22:02:00+00:00","model":"x","input_tokens_original":5,"error":"upstream 500"}`,
		`{"timestamp":"2026-10-01T00:00:00+00:00","model":"old","input_tokens_original":5}`,
		`not json`,
	}, "\n")
	resp := headroomStatsResponse{Transforms: map[string]int64{}}
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)
	// UTC+7: 16:30Z is still Nov 19 locally, 22:00Z is Nov 20.
	if err := aggregateHeadroomLog(strings.NewReader(log), from, to, time.FixedZone("", 7*3600), &resp); err != nil {
		t.Fatal(err)
	}
	s := resp.Summary
	if s.Requests != 2 || s.CompressedRequests != 1 || s.TokensBefore != 9644 || s.TokensSaved != 8033 || s.CacheReadTokens != 90 || s.AvgOptimizeMs != 200 {
		t.Fatalf("summary = %+v", s)
	}
	if resp.PassthroughRequests != 1 || len(resp.ByModel) != 1 || resp.Transforms["router:tool_result:smart_crusher"] != 1 {
		t.Fatalf("resp = %+v", resp)
	}
	if len(resp.Daily) != 2 || resp.Daily[0].Date != "2026-11-19" || resp.Daily[1].Date != "2026-11-20" {
		t.Fatalf("daily = %+v", resp.Daily)
	}
}
