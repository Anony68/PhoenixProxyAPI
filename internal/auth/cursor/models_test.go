package cursor

import (
	"testing"
	"time"
)

func ids(models []LiveModel) []string {
	out := make([]string, len(models))
	for i, m := range models {
		out[i] = m.ID
	}
	return out
}

// Payload shapes taken from OmniRoute tests/unit/cursor-available-models.test.ts.
func TestNormalizeAvailableModels(t *testing.T) {
	models, err := NormalizeAvailableModels([]byte(`{"models":[{"name":"claude-opus-5-high","displayName":"Opus 5"},{"name":"grok-4.7-fast"},{"name":"disabled-model","disabled":true},{"name":"off","usable":false}]}`))
	if err != nil {
		t.Fatal(err)
	}
	got := ids(models)
	want := []string{"auto", "claude-opus-5-high", "grok-4.7-fast", "auto-cost", "auto-balance", "auto-intelligence"}
	if len(got) != len(want) {
		t.Fatalf("ids = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ids = %v, want %v", got, want)
		}
	}
	if models[1].Name != "Opus 5" || models[2].Name != "Grok 4.7 Fast" {
		t.Fatalf("names = %q %q", models[1].Name, models[2].Name)
	}

	models, _ = NormalizeAvailableModels([]byte(`{"availableModels":["auto","composer-2.5","auto",""]}`))
	if got := ids(models); got[0] != "auto" || got[1] != "composer-2.5" || len(got) != 5 {
		t.Fatalf("string list ids = %v", got)
	}

	models, _ = NormalizeAvailableModels([]byte(`{"models":[{"name":"default","displayName":"Auto"},{"name":"composer-2.5"}]}`))
	if models[0].ID != "auto" || models[0].Name != "Auto" || models[1].ID != "default" {
		t.Fatalf("default alias = %+v", models[:2])
	}

	models, _ = NormalizeAvailableModels([]byte(`{"models":[]}`))
	if got := ids(models); len(got) != 4 || got[0] != "auto" {
		t.Fatalf("empty ids = %v", got)
	}
}

func TestHumanizeAndIDEChecksum(t *testing.T) {
	if got := HumanizeModelID("claude-opus-4-7-thinking-high"); got != "Claude Opus 4.7 Thinking High" {
		t.Fatalf("humanize = %q", got)
	}
	if got := HumanizeModelID("gpt-1-2-3-4"); got != "GPT 1.2 3.4" {
		t.Fatalf("humanize = %q", got)
	}
	// Expected value from OmniRoute CursorService.generateChecksum at unix 1763000000.
	if got := IDEChecksum("m1", time.Unix(1763000000, 0)); got != "lOE7cEaW5jYGVg==,m1" {
		t.Fatalf("checksum = %q", got)
	}
}
