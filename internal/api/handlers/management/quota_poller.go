package management

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/usage"
	coreauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
)

// QuotaPollInterval is how often the background poller refreshes every credential's quota.
const QuotaPollInterval = 5 * time.Minute

// quotaWindow is one quota limit normalized to remaining percent, matching the UI timeline labels.
type quotaWindow struct {
	Label     string  `json:"label"`
	Remaining float64 `json:"remaining"`
	ResetAtMS int64   `json:"reset_at_ms,omitempty"`
	// RemainingCount is set for limits reported as uses left without a total (ChatGPT Web);
	// Remaining is then 100 while any are left and 0 when exhausted.
	RemainingCount *int64 `json:"remaining_count,omitempty"`
}

// quotaFetcher reads one credential's quota windows from its upstream.
type quotaFetcher func(ctx context.Context, h *Handler, auth *coreauth.Auth) ([]quotaWindow, error)

// quotaFetchers lists providers the server can poll; others stay browser-only.
var quotaFetchers = map[string]quotaFetcher{}

type quotaLatest struct {
	Name     string `json:"name"`
	Provider string `json:"provider"`
	// Plan is the subscription tier (Plus, Pro, Max 20x, Ultra, ...) when the provider reports one.
	Plan      string        `json:"plan,omitempty"`
	FetchedAt int64         `json:"fetched_at_ms"`
	Windows   []quotaWindow `json:"windows"`
	Error     string        `json:"error,omitempty"`
}

type quotaPoller struct {
	mu     sync.Mutex
	latest map[string]quotaLatest
	planAt map[string]int64 // last plan lookup per credential (unix ms)
	cancel context.CancelFunc
	done   chan struct{}
	// running guards against overlapping polls (ticker plus manual trigger).
	running sync.Mutex
}

// StartQuotaPoller begins background quota polling; calling it again is a no-op until StopQuotaPoller.
func (h *Handler) StartQuotaPoller() {
	if h == nil {
		return
	}
	h.mu.Lock()
	if h.quotaPoll == nil {
		h.quotaPoll = &quotaPoller{latest: map[string]quotaLatest{}, planAt: map[string]int64{}}
	}
	p := h.quotaPoll
	h.mu.Unlock()

	p.mu.Lock()
	if p.cancel != nil {
		p.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel, p.done = cancel, make(chan struct{})
	done := p.done
	p.mu.Unlock()

	go func() {
		defer close(done)
		// Let auth loading settle before the first round.
		timer := time.NewTimer(30 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				h.pollQuotaOnce(ctx)
				timer.Reset(QuotaPollInterval)
			}
		}
	}()
}

// StopQuotaPoller stops background polling and waits for an in-flight round to end.
func (h *Handler) StopQuotaPoller() {
	if h == nil {
		return
	}
	h.mu.Lock()
	p := h.quotaPoll
	h.mu.Unlock()
	if p == nil {
		return
	}
	p.mu.Lock()
	cancel, done := p.cancel, p.done
	p.cancel, p.done = nil, nil
	p.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// uniqueWindowLabels suffixes repeated labels (" #2", " #3") so each limit keeps its own history series.
func uniqueWindowLabels(windows []quotaWindow) []quotaWindow {
	seen := map[string]int{}
	for i := range windows {
		seen[windows[i].Label]++
		if n := seen[windows[i].Label]; n > 1 {
			windows[i].Label = fmt.Sprintf("%s #%d", windows[i].Label, n)
		}
	}
	return windows
}

func quotaAuthName(auth *coreauth.Auth) string {
	if name := strings.TrimSpace(auth.FileName); name != "" {
		return name
	}
	return auth.ID
}

// pollQuotaOnce refreshes every pollable, enabled credential sequentially and records snapshots.
func (h *Handler) pollQuotaOnce(ctx context.Context) {
	h.pollQuota(ctx, "")
}

// pollQuota refreshes one credential (onlyName) or all of them when onlyName is empty.
func (h *Handler) pollQuota(ctx context.Context, onlyName string) {
	h.mu.Lock()
	p := h.quotaPoll
	manager := h.authManager
	h.mu.Unlock()
	if p == nil || manager == nil {
		return
	}
	if onlyName == "" {
		if !p.running.TryLock() {
			return
		}
		defer p.running.Unlock()
	}

	seen := map[string]bool{}
	for _, auth := range manager.List() {
		if ctx.Err() != nil {
			return
		}
		if auth == nil || auth.Disabled || auth.Status == coreauth.StatusDisabled {
			continue
		}
		provider := strings.ToLower(strings.TrimSpace(auth.Provider))
		if _, ok := quotaFetchers[provider]; !ok {
			continue
		}
		name := quotaAuthName(auth)
		seen[name] = true
		if onlyName != "" && name != onlyName {
			continue
		}
		h.pollQuotaAuth(ctx, p, auth, provider, name)
	}
	if onlyName != "" {
		return
	}
	p.mu.Lock()
	for name := range p.latest {
		if !seen[name] {
			delete(p.latest, name)
		}
	}
	p.mu.Unlock()
}

func (h *Handler) pollQuotaAuth(ctx context.Context, p *quotaPoller, auth *coreauth.Auth, provider, name string) {
	windows, err := quotaFetchers[provider](ctx, h, auth)
	windows = uniqueWindowLabels(windows)
	entry := quotaLatest{Name: name, Provider: provider, FetchedAt: time.Now().UnixMilli(), Windows: windows}
	p.mu.Lock()
	prev, okPrev := p.latest[name]
	planFresh := okPrev && prev.Plan != "" && time.Since(time.UnixMilli(p.planAt[name])) < quotaPlanTTL
	p.mu.Unlock()
	// Plans change rarely: look them up at most once per quotaPlanTTL per credential.
	if planFresh {
		entry.Plan = prev.Plan
	} else if lookup, ok := quotaPlanFetchers[provider]; ok && err == nil {
		entry.Plan = lookup(ctx, h, auth)
		if entry.Plan != prev.Plan {
			log.Infof("quota plan for %s credential %s: %q", provider, auth.ID, entry.Plan)
		}
		p.mu.Lock()
		p.planAt[name] = time.Now().UnixMilli()
		p.mu.Unlock()
	} else if okPrev {
		entry.Plan = prev.Plan
	}
	p.mu.Lock()
	if err != nil {
		entry.Error = err.Error()
		// Keep the last good windows so the page still shows numbers; warn only when the error changes.
		if okPrev {
			entry.Windows = prev.Windows
		}
		if !okPrev || prev.Error != entry.Error {
			log.Warnf("quota poll failed for %s credential %s: %v", provider, auth.ID, err)
		}
	}
	p.latest[name] = entry
	p.mu.Unlock()
	if err != nil || len(windows) == 0 {
		return
	}
	// The combo "most-quota" credential strategy ranks accounts by their tightest window.
	lowest := windows[0].Remaining
	for _, w := range windows[1:] {
		lowest = math.Min(lowest, w.Remaining)
	}
	coreauth.RecordQuotaRemaining(auth.ID, lowest)
	history := h.apiManagerUsage().QuotaHistory()
	if history == nil {
		return
	}
	snaps := make([]usage.QuotaSnapshot, 0, len(windows))
	for _, w := range windows {
		snaps = append(snaps, usage.QuotaSnapshot{AuthName: name, Provider: provider, Label: w.Label, Remaining: w.Remaining, ResetAtMS: w.ResetAtMS})
	}
	if _, errRecord := history.Record(ctx, snaps); errRecord != nil {
		log.WithError(errRecord).Warn("record quota snapshots")
	}
}

// GetQuotaLatest returns each credential's newest quota: the stored history from the DB,
// overlaid with this process's poll results (which also carry the last error).
// POST runs a poll first: for one credential with ?name=, otherwise a full round (409 while one runs).
func (h *Handler) GetQuotaLatest(c *gin.Context) {
	h.mu.Lock()
	if h.quotaPoll == nil {
		h.quotaPoll = &quotaPoller{latest: map[string]quotaLatest{}, planAt: map[string]int64{}}
	}
	p := h.quotaPoll
	h.mu.Unlock()
	if c.Request.Method == http.MethodPost {
		if name := strings.TrimSpace(c.Query("name")); name != "" {
			h.pollQuota(c.Request.Context(), name)
		} else {
			if !p.running.TryLock() {
				c.JSON(http.StatusConflict, gin.H{"error": "quota poll already running"})
				return
			}
			p.running.Unlock()
			h.pollQuotaOnce(c.Request.Context())
		}
	}

	merged := map[string]quotaLatest{}
	if history := h.apiManagerUsage().QuotaHistory(); history != nil {
		rows, err := history.Latest(c.Request.Context())
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		for _, r := range rows {
			e := merged[r.AuthName]
			e.Name, e.Provider = r.AuthName, r.Provider
			e.FetchedAt = max(e.FetchedAt, r.TSMS)
			e.Windows = append(e.Windows, quotaWindow{Label: r.Label, Remaining: r.Remaining, ResetAtMS: r.ResetAtMS})
			merged[r.AuthName] = e
		}
	}
	p.mu.Lock()
	for name, live := range p.latest {
		e := merged[name]
		if len(live.Windows) == 0 {
			live.Windows = e.Windows
		}
		// The DB row time is when the value last changed; the poll time is when it was last confirmed.
		live.FetchedAt = max(live.FetchedAt, e.FetchedAt)
		merged[name] = live
	}
	p.mu.Unlock()

	out := make([]quotaLatest, 0, len(merged))
	for _, v := range merged {
		if v.Windows == nil {
			v.Windows = []quotaWindow{} // encode as [] so clients can read .length
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	providers := make([]string, 0, len(quotaFetchers))
	for name := range quotaFetchers {
		providers = append(providers, name)
	}
	sort.Strings(providers)
	c.JSON(http.StatusOK, gin.H{
		"credentials":      out,
		"providers":        providers,
		"interval_seconds": int(QuotaPollInterval / time.Second),
	})
}

// quotaHTTP performs one upstream call for a credential with its resolved access token,
// using the same token refresh and proxy selection as the management api-call tool.
func (h *Handler) quotaHTTP(ctx context.Context, auth *coreauth.Auth, method, url string, headers map[string]string, body string) (int, []byte, error) {
	token, err := h.resolveTokenForAuth(ctx, auth, "")
	if err != nil || token == "" {
		return 0, nil, fmt.Errorf("resolve token: %w", err)
	}
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(strings.ReplaceAll(body, "$TOKEN$", token))
	}
	reqCtx, cancel := context.WithTimeout(ctx, defaultAPICallTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, method, url, reader)
	if err != nil {
		return 0, nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, strings.ReplaceAll(v, "$TOKEN$", token))
	}
	client := &http.Client{Transport: h.apiCallTransport(auth, "")}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return resp.StatusCode, data, err
}
