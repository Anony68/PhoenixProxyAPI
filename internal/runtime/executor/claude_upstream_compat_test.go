package executor

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	cliproxyauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/executor"
	sdktranslator "github.com/Anony68/PhoenixProxyAPI/sdk/translator"
	"github.com/MoeForge/moego/ojson"
)

const claudeCodeNewFeaturesPayload = `{"model":"M","max_tokens":4096,"thinking":{"type":"adaptive","display":"updates"},"output_config":{"effort":"high","format":{"type":"json_schema","schema":{"type":"object"}}},"system":[{"type":"text","text":"base"}],"messages":[` +
	`{"role":"user","content":"hello"},` +
	`{"role":"system","content":[{"type":"text","text":"MIDSYS"},{"type":"tool_addition","tools":[{"name":"t"}]}]},` +
	`{"role":"system","content":[{"type":"tool_removal","names":["u"]}]},` +
	`{"role":"user","content":"again"}]}`

func compatDoc(model string) *ojson.Doc {
	return ojson.NewDocString(strings.Replace(claudeCodeNewFeaturesPayload, `"M"`, `"`+model+`"`, 1))
}

// A combo rerouted a newer-model Claude Code request to Haiku 4.5, which rejects adaptive
// thinking, effort and system-role messages.
func TestClaudeCompatOlderModelOnAnthropic(t *testing.T) {
	doc := compatDoc("claude-haiku-4-5-20251001")
	normalizeClaudeUpstreamCompatDoc(doc, "claude-haiku-4-5-20251001", "Coding Low (Haiku 4.5)", "https://api.anthropic.com")
	out := doc.String()
	if doc.Get("thinking.type").String() != "enabled" || doc.Get("thinking.display").Exists() {
		t.Fatalf("thinking not converted: %s", doc.Get("thinking").Raw)
	}
	if b := doc.Get("thinking.budget_tokens").Int(); b < 1024 || b >= 4096 {
		t.Fatalf("budget=%d", b)
	}
	if doc.Get("output_config.effort").Exists() || !doc.Get("output_config.format").Exists() {
		t.Fatalf("output_config=%s", doc.Get("output_config").Raw)
	}
	if strings.Contains(out, `"role":"system"`) || strings.Contains(out, "tool_addition") || strings.Contains(out, "tool_removal") {
		t.Fatalf("system messages or tool change blocks remain: %s", out)
	}
	if !strings.Contains(doc.Get("system").Raw, "MIDSYS") {
		t.Fatalf("mid-conversation system text lost: %s", doc.Get("system").Raw)
	}
}

// A newer model on the Anthropic API supports all of it, so nothing changes.
func TestClaudeCompatNewerModelOnAnthropicUnchanged(t *testing.T) {
	doc := compatDoc("claude-opus-5-5")
	before := doc.String()
	normalizeClaudeUpstreamCompatDoc(doc, "claude-opus-5-5", "Coding High", "https://api.anthropic.com")
	if doc.String() != before {
		t.Fatalf("newer model payload changed:\n%s\n%s", before, doc.String())
	}
}

// A client that asked for the older model itself is left to the existing mid-system policy.
func TestClaudeCompatClientChoseOlderModelUnchanged(t *testing.T) {
	doc := compatDoc("claude-haiku-4-5-20251001")
	before := doc.String()
	normalizeClaudeUpstreamCompatDoc(doc, "claude-haiku-4-5-20251001", "claude-haiku-4-5-20251001", "https://api.anthropic.com")
	if doc.String() != before {
		t.Fatalf("payload changed for a client that chose the older model:\n%s", doc.String())
	}
}

// A model without thinking support loses the thinking field entirely.
func TestClaudeCompatModelWithoutThinking(t *testing.T) {
	doc := compatDoc("claude-3-5-haiku-20241022")
	normalizeClaudeUpstreamCompatDoc(doc, "claude-3-5-haiku-20241022", "claude-fable-5", "")
	if doc.Get("thinking").Exists() {
		t.Fatalf("thinking kept: %s", doc.Get("thinking").Raw)
	}
}

// A non-Anthropic backend with an unknown model keeps system messages and thinking, but loses
// the tool change blocks.
func TestClaudeCompatGatewayStripsOnlyToolChangeBlocks(t *testing.T) {
	doc := compatDoc("some-gateway-model")
	normalizeClaudeUpstreamCompatDoc(doc, "some-gateway-model", "some-gateway-model", "https://gateway.example.com")
	out := doc.String()
	if strings.Contains(out, "tool_addition") || strings.Contains(out, "tool_removal") {
		t.Fatalf("tool change blocks remain: %s", out)
	}
	if !strings.Contains(out, `"role":"system"`) || doc.Get("thinking.type").String() != "adaptive" || !doc.Get("output_config.effort").Exists() {
		t.Fatalf("gateway payload changed beyond the blocks: %s", out)
	}
	if n := len(doc.Get("messages").Array()); n != 3 {
		t.Fatalf("empty system message should be dropped, messages=%d", n)
	}
}

// Wiring: a Claude-compatible gateway reached through the executor gets no tool change blocks.
func TestClaudeExecutorGatewayRequestHasNoToolChangeBlocks(t *testing.T) {
	var upstream []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstream, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"msg","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	defer server.Close()
	executor := NewClaudeExecutor(&config.Config{})
	auth := &cliproxyauth.Auth{Attributes: map[string]string{"api_key": "k", "base_url": server.URL}}
	payload := []byte(strings.Replace(claudeCodeNewFeaturesPayload, `"M"`, `"gateway-model"`, 1))
	if _, err := executor.Execute(context.Background(), auth, cliproxyexecutor.Request{Model: "gateway-model", Payload: payload}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatClaude, OriginalRequest: payload}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(upstream) == 0 || strings.Contains(string(upstream), "tool_addition") || strings.Contains(string(upstream), "tool_removal") {
		t.Fatalf("upstream body: %s", upstream)
	}
}

// Payload rules stay the final barrier: the compat step removes effort for an older model, and a
// configured override still puts it back on the wire.
func TestClaudeCompatRunsBeforePayloadRules(t *testing.T) {
	var upstream []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstream, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"msg","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	defer server.Close()
	cfg := &config.Config{Payload: config.PayloadConfig{
		Override: []config.PayloadRule{{Models: []config.PayloadModelRule{{Name: "*"}}, Params: map[string]any{"output_config.effort": "low"}}},
	}}
	executor := NewClaudeExecutor(cfg)
	auth := &cliproxyauth.Auth{Attributes: map[string]string{"api_key": "k", "base_url": server.URL}}
	const model = "claude-haiku-4-5-20251001"
	payload := []byte(strings.Replace(claudeCodeNewFeaturesPayload, `"M"`, `"`+model+`"`, 1))
	// A combo already rewrote the body to the older model; the handler recorded the name the
	// client asked for as requested_model.
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatClaude, OriginalRequest: payload,
		Metadata: map[string]any{cliproxyexecutor.RequestedModelMetadataKey: "Coding Low (Haiku 4.5)"}}
	if _, err := executor.Execute(context.Background(), auth, cliproxyexecutor.Request{Model: model, Payload: payload}, opts); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if got := ojson.GetBytes(upstream, "output_config.effort").String(); got != "low" {
		t.Fatalf("payload rule lost: effort=%q body=%s", got, upstream)
	}
	if strings.Contains(string(upstream), `"role":"system"`) || ojson.GetBytes(upstream, "thinking.type").String() == "adaptive" {
		t.Fatalf("compat step did not run: %s", upstream)
	}
}
