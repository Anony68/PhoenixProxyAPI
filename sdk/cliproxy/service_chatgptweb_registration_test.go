package cliproxy

import (
	"testing"

	"github.com/Anony68/PhoenixProxyAPI/internal/registry"
	coreauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	"github.com/Anony68/PhoenixProxyAPI/sdk/config"
)

func TestChatGPTWebExecutorRegistersAndServesFallbackModels(t *testing.T) {
	service := &Service{
		cfg:         &config.Config{},
		coreManager: coreauth.NewManager(nil, nil, nil),
	}
	auth := &coreauth.Auth{
		ID:       "chatgpt-web",
		Provider: "chatgpt-web",
	}
	service.ensureExecutorsForAuth(auth)
	executor, ok := service.coreManager.Executor("chatgpt-web")
	if !ok || executor == nil || executor.Identifier() != "chatgpt-web" {
		t.Fatal("executor not registered")
	}
	if len(registry.GetChatGPTWebModels()) == 0 {
		t.Fatal("fallback catalog empty")
	}
}
