package cmd

import (
	"bytes"
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

type probeStatusErr int

func (e probeStatusErr) Error() string   { return "status " + strconv.Itoa(int(e)) }
func (e probeStatusErr) StatusCode() int { return int(e) }

func TestWebProbeFindsAcceptAndRecallLimits(t *testing.T) {
	const acceptLimit, recallLimit = 300_000, 90_000
	calls := 0
	send := func(_ context.Context, prompt string) (string, error) {
		calls++
		if len(prompt) > acceptLimit {
			return "", probeStatusErr(http.StatusRequestEntityTooLarge)
		}
		if code := regexp.MustCompile(`ZX-\d{6}`).FindString(prompt); code != "" {
			if len(prompt) <= recallLimit {
				return code, nil
			}
			return "I don't know", nil
		}
		return "OK", nil
	}
	var out bytes.Buffer
	code := runWebProbe(context.Background(), WebProbeOptions{Provider: "chatgpt-web", Model: "m", MinChars: 16_000, MaxChars: 4_000_000, Recall: true}, send, &out)
	if code != 0 {
		t.Fatalf("exit=%d\n%s", code, out.String())
	}
	m := regexp.MustCompile(`ACCEPT LIMIT: about (\d+) characters`).FindStringSubmatch(out.String())
	if m == nil {
		t.Fatalf("no accept limit:\n%s", out.String())
	}
	got, _ := strconv.Atoi(m[1])
	if got > acceptLimit || got < acceptLimit*90/100 {
		t.Fatalf("accept limit %d, want within 10%% below %d\n%s", got, acceptLimit, out.String())
	}
	if !strings.Contains(out.String(), "RECALL LIMIT: the model still reads the start of a") {
		t.Fatalf("no recall limit:\n%s", out.String())
	}
	if calls > 25 {
		t.Fatalf("too many real requests: %d", calls)
	}
}

// Auth and rate-limit errors stop the probe instead of being read as a size limit.
func TestWebProbeStopsOnRateLimit(t *testing.T) {
	send := func(context.Context, string) (string, error) { return "", probeStatusErr(http.StatusTooManyRequests) }
	var out bytes.Buffer
	if code := runWebProbe(context.Background(), WebProbeOptions{Provider: "gemini-web", Model: "m"}, send, &out); code == 0 || !strings.Contains(out.String(), "not a size limit") {
		t.Fatalf("exit=%d\n%s", code, out.String())
	}
}

func TestWebProbeFillerHasExactLength(t *testing.T) {
	for _, n := range []int{1, 100, 12345} {
		if got := len(webProbeFiller(n)); got != n {
			t.Fatalf("filler(%d) = %d", n, got)
		}
	}
}
