package cliproxy

import (
	"testing"

	"github.com/Anony68/PhoenixProxyAPI/internal/config"
)

func TestAppendExtraModels(t *testing.T) {
	base := []*ModelInfo{{ID: "gpt-5.5", Type: "openai", OwnedBy: "openai", Object: "model", MetadataModelID: "gpt-5.5", DisplayName: "GPT 5.5"}}
	got := appendExtraModels(base, []string{"gpt-5.6", "GPT-5.5", "gpt-5.6-mini"}, []string{"*-mini"})
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2 (dup and excluded dropped)", len(got))
	}
	m := got[1]
	if m.ID != "gpt-5.6" || m.Type != "openai" || m.OwnedBy != "openai" || m.MetadataModelID != "" || m.DisplayName != "gpt-5.6" {
		t.Fatalf("extra model = %+v", m)
	}
	if base[0].ID != "gpt-5.5" {
		t.Fatal("template must not be mutated")
	}
	if out := appendExtraModels(nil, []string{"x"}, nil); len(out) != 0 {
		t.Fatal("empty catalog must not gain untyped models")
	}
}

func TestOAuthExtraModelsForConfigSkipsAPIKeys(t *testing.T) {
	cfg := &config.Config{OAuthExtraModels: map[string][]string{"codex": {"gpt-5.6"}}}
	if got := oauthExtraModelsForConfig(cfg, "Codex", "oauth"); len(got) != 1 {
		t.Fatalf("oauth = %v", got)
	}
	if got := oauthExtraModelsForConfig(cfg, "codex", "apikey"); got != nil {
		t.Fatalf("apikey = %v", got)
	}
}
