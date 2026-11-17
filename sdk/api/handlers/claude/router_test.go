package claude

import (
	"strings"
	"testing"

	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	"github.com/MoeForge/moego/ojson"
)

func TestRouteClaudeCodeModel(t *testing.T) {
	cfg := &config.SDKConfig{ClaudeCodeRouter: config.ClaudeCodeRouterConfig{
		Enabled:              true,
		Default:              "gpt-5",
		Background:           "gemini-flash",
		Think:                "o3",
		LongContext:          "gemini-pro",
		LongContextThreshold: 50,
		WebSearch:            "grok-4",
	}}
	long := strings.Repeat("lorem ipsum dolor sit amet ", 40)
	tests := []struct {
		name, body, want string
	}{
		{"default", `{"model":"claude-sonnet-4-6","messages":[]}`, "gpt-5"},
		{"background", `{"model":"claude-haiku-4-5","messages":[]}`, "gemini-flash"},
		{"think", `{"model":"claude-opus-4-7","thinking":{"type":"adaptive"}}`, "o3"},
		{"thinking disabled", `{"model":"claude-opus-4-7","thinking":{"type":"disabled"}}`, "gpt-5"},
		{"web search", `{"model":"claude-opus-4-7","tools":[{"type":"web_search_20250305","name":"web_search"}]}`, "grok-4"},
		{"long context", `{"model":"claude-haiku-4-5","messages":[{"role":"user","content":"` + long + `"}]}`, "gemini-pro"},
		{"explicit model untouched", `{"model":"kimi-k2","thinking":{"type":"enabled"}}`, "kimi-k2"},
		{"subagent tag on explicit model", `{"model":"kimi-k2","system":[{"type":"text","text":"x"},{"type":"text","text":"<CCR-SUBAGENT-MODEL>deepseek-v4</CCR-SUBAGENT-MODEL>You are"}]}`, "deepseek-v4"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := routeClaudeCodeModel(cfg, []byte(tt.body))
			if got := ojson.GetBytes(out, "model").String(); got != tt.want {
				t.Fatalf("model = %q, want %q", got, tt.want)
			}
			if strings.Contains(string(out), "CCR-SUBAGENT-MODEL") {
				t.Fatalf("subagent tag not stripped: %s", out)
			}
		})
	}
}

func TestRouteClaudeCodeModelSubagentStringSystem(t *testing.T) {
	cfg := &config.SDKConfig{ClaudeCodeRouter: config.ClaudeCodeRouterConfig{Enabled: true}}
	out := routeClaudeCodeModel(cfg, []byte(`{"model":"claude-sonnet-4-6","system":"a<CCR-SUBAGENT-MODEL> qwen3 </CCR-SUBAGENT-MODEL>b"}`))
	if got := ojson.GetBytes(out, "model").String(); got != "qwen3" {
		t.Fatalf("model = %q, want qwen3", got)
	}
	if got := ojson.GetBytes(out, "system").String(); got != "ab" {
		t.Fatalf("system = %q, want ab", got)
	}
}

func TestRouteClaudeCodeModelDisabledOrUnset(t *testing.T) {
	body := []byte(`{"model":"claude-sonnet-4-6","system":"<CCR-SUBAGENT-MODEL>x</CCR-SUBAGENT-MODEL>"}`)
	if out := routeClaudeCodeModel(&config.SDKConfig{}, body); string(out) != string(body) {
		t.Fatalf("disabled router changed body: %s", out)
	}
	cfg := &config.SDKConfig{ClaudeCodeRouter: config.ClaudeCodeRouterConfig{Enabled: true}}
	plain := []byte(`{"model":"claude-sonnet-4-6"}`)
	if out := routeClaudeCodeModel(cfg, plain); string(out) != string(plain) {
		t.Fatalf("router with no targets changed body: %s", out)
	}
}

func TestEstimatePromptTokensSkipsImages(t *testing.T) {
	body := []byte(`{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"` + strings.Repeat("A", 10000) + `"}},{"type":"text","text":"hi"}]}]}`)
	if n := estimatePromptTokens(body, 100); n > 10 {
		t.Fatalf("tokens = %d, image data was counted", n)
	}
}
