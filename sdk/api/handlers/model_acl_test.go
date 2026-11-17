package handlers

import (
	"context"
	"net/http"
	"testing"

	apimanageraccess "github.com/Anony68/PhoenixProxyAPI/internal/access/apimanager_access"
	"github.com/Anony68/PhoenixProxyAPI/internal/apimanager"
	"github.com/Anony68/PhoenixProxyAPI/internal/combo"
	coreusage "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/usage"
)

func TestModelACLForAPIManagerKey(t *testing.T) {
	ctx := context.Background()
	svc, err := apimanager.OpenDefault(ctx, t.TempDir(), nil)
	if err != nil {
		t.Fatalf("OpenDefault: %v", err)
	}
	apimanageraccess.Register(svc)
	t.Cleanup(func() { apimanageraccess.Register(nil) })

	k, _, err := svc.Create(ctx, apimanager.CreateInput{
		Name:            "dev",
		ModelAccessMode: "allowlist",
		AllowedModels:   []string{"kimi-k2", "gemini-pro"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	keyCtx := coreusage.WithAPIKey(coreusage.WithAccessProvider(ctx, apimanageraccess.ProviderType), k.ID)

	models := []map[string]any{{"id": "kimi-k2"}, {"id": "gpt-5"}, {"name": "models/gemini-pro"}}
	got := FilterModelsForRequest(keyCtx, models)
	if len(got) != 2 || got[0]["id"] != "kimi-k2" || got[1]["name"] != "models/gemini-pro" {
		t.Fatalf("filtered = %v", got)
	}
	if len(FilterModelsForRequest(ctx, models)) != 3 {
		t.Fatal("requests without an API Manager key must see every model")
	}

	if errMsg := enforceModelACL(keyCtx, "kimi-k2(high)"); errMsg != nil {
		t.Fatalf("allowed model rejected: %v", errMsg.Error)
	}
	if errMsg := enforceModelACL(keyCtx, "gpt-5"); errMsg == nil || errMsg.StatusCode != http.StatusForbidden {
		t.Fatalf("blocked model got %v", errMsg)
	}
	if errMsg := enforceModelACL(ctx, "gpt-5"); errMsg != nil {
		t.Fatalf("no key must not be checked: %v", errMsg.Error)
	}
}

func TestComboMemberLimitsUsesSmallestMember(t *testing.T) {
	ctxLen, maxOut := comboMemberLimits([]combo.Member{{Model: "kimi-k2.8"}, {Model: "kimi-k2(high)"}, {Model: "no-such-model"}})
	if ctxLen != 131072 || maxOut != 32768 {
		t.Fatalf("limits = %d, %d", ctxLen, maxOut)
	}
}
