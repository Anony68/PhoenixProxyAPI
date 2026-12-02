package management

import (
	"bufio"
	"errors"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
)

// headroomStats is one aggregated group of Headroom request log rows.
type headroomStats struct {
	Date               string  `json:"date,omitempty"`
	Model              string  `json:"model,omitempty"`
	Requests           int64   `json:"requests"`
	CompressedRequests int64   `json:"compressed_requests"`
	TokensBefore       int64   `json:"tokens_before"`
	TokensAfter        int64   `json:"tokens_after"`
	TokensSaved        int64   `json:"tokens_saved"`
	CacheReadTokens    int64   `json:"cache_read_tokens"`
	CacheWriteTokens   int64   `json:"cache_write_tokens"`
	SavingsPct         float64 `json:"savings_pct"`
	AvgOptimizeMs      float64 `json:"avg_optimize_ms"`
	optimizeMs         float64
}

func (s *headroomStats) add(before, after, saved, cacheRead, cacheWrite int64, optimizeMs float64) {
	s.Requests++
	if saved > 0 {
		s.CompressedRequests++
	}
	s.TokensBefore += before
	s.TokensAfter += after
	s.TokensSaved += saved
	s.CacheReadTokens += cacheRead
	s.CacheWriteTokens += cacheWrite
	s.optimizeMs += optimizeMs
}

func (s *headroomStats) finish() {
	if s.TokensBefore > 0 {
		s.SavingsPct = float64(s.TokensSaved) * 100 / float64(s.TokensBefore)
	}
	if s.Requests > 0 {
		s.AvgOptimizeMs = s.optimizeMs / float64(s.Requests)
	}
}

type headroomStatsResponse struct {
	Enabled             bool             `json:"enabled"`
	From                string           `json:"from"`
	To                  string           `json:"to"`
	PassthroughRequests int64            `json:"passthrough_requests"`
	Summary             headroomStats    `json:"summary"`
	Daily               []headroomStats  `json:"daily"`
	ByModel             []headroomStats  `json:"by_model"`
	Transforms          map[string]int64 `json:"transforms"`
}

// GetHeadroomStats aggregates the Headroom proxy request log (claude-code-router.headroom-log).
// Query: from, to (RFC3339; default last 30 days), tz_offset (minutes east of UTC).
func (h *Handler) GetHeadroomStats(c *gin.Context) {
	f, ok := parseAnalyticsFilter(c)
	if !ok {
		return
	}
	resp := headroomStatsResponse{From: f.From.Format(time.RFC3339), To: f.To.Format(time.RFC3339), Daily: []headroomStats{}, ByModel: []headroomStats{}, Transforms: map[string]int64{}}
	cfg := h.configSnapshot()
	path := ""
	if cfg != nil {
		path = strings.TrimSpace(cfg.ClaudeCodeRouter.HeadroomLog)
	}
	if path == "" {
		c.JSON(http.StatusOK, resp)
		return
	}
	resp.Enabled = true
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		c.JSON(http.StatusOK, resp)
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "open headroom log: " + err.Error()})
		return
	}
	defer func() {
		if errClose := file.Close(); errClose != nil {
			log.Errorf("management: close headroom log: %v", errClose)
		}
	}()
	// shortcut: scans the whole JSONL per call (~1 KB/request); move to an indexed store if it grows past ~100 MB.
	if err = aggregateHeadroomLog(file, f.From, f.To, time.FixedZone("", f.TZOffsetMinutes*60), &resp); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "read headroom log: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, resp)
}

func aggregateHeadroomLog(r io.Reader, from, to time.Time, zone *time.Location, resp *headroomStatsResponse) error {
	daily := map[string]*headroomStats{}
	models := map[string]*headroomStats{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		row := ojson.ParseBytes(sc.Bytes())
		ts, err := time.Parse(time.RFC3339Nano, row.Get("timestamp").String())
		if err != nil || ts.Before(from) || ts.After(to) || row.Get("error").String() != "" {
			continue
		}
		model := row.Get("model").String()
		// models, count_tokens and other non-inference calls are relayed untouched.
		if strings.HasPrefix(model, "passthrough:") {
			resp.PassthroughRequests++
			continue
		}
		before, after := row.Get("input_tokens_original").Int(), row.Get("input_tokens_optimized").Int()
		saved := row.Get("tokens_saved").Int()
		cacheRead, cacheWrite := row.Get("cache_read_tokens").Int(), row.Get("cache_write_tokens").Int()
		optimizeMs := row.Get("optimization_latency_ms").Float()
		day := ts.In(zone).Format("2006-01-02")
		for key, groups := range map[string]map[string]*headroomStats{day: daily, model: models} {
			g := groups[key]
			if g == nil {
				g = &headroomStats{}
				groups[key] = g
			}
			g.add(before, after, saved, cacheRead, cacheWrite, optimizeMs)
		}
		resp.Summary.add(before, after, saved, cacheRead, cacheWrite, optimizeMs)
		row.Get("transforms_applied").ForEach(func(_, v ojson.Result) bool {
			resp.Transforms[v.String()]++
			return true
		})
	}
	if err := sc.Err(); err != nil {
		return err
	}
	resp.Summary.finish()
	for day, g := range daily {
		g.Date = day
		g.finish()
		resp.Daily = append(resp.Daily, *g)
	}
	for model, g := range models {
		g.Model = model
		g.finish()
		resp.ByModel = append(resp.ByModel, *g)
	}
	sort.Slice(resp.Daily, func(i, j int) bool { return resp.Daily[i].Date < resp.Daily[j].Date })
	sort.Slice(resp.ByModel, func(i, j int) bool { return resp.ByModel[i].TokensSaved > resp.ByModel[j].TokensSaved })
	return nil
}
