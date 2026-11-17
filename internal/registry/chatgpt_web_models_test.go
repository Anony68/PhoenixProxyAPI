package registry

import (
	"strings"
	"testing"
)

func TestGetChatGPTWebModelsFallback(t *testing.T) {
	models := GetChatGPTWebModels()
	if len(models) == 0 {
		t.Fatal("fallback catalog empty")
	}
	for _, model := range models {
		if model == nil {
			t.Fatal("nil model in fallback catalog")
		}
		if !strings.HasPrefix(model.ID, "chatgpt-web/") {
			t.Fatalf("expected namespaced id, got %q", model.ID)
		}
		if model.Type != "chatgpt-web" {
			t.Fatalf("expected type chatgpt-web, got %q", model.Type)
		}
	}
}

func TestSetChatGPTWebModelsReplacesCatalog(t *testing.T) {
	original := GetChatGPTWebModels()
	if len(original) == 0 {
		t.Fatal("fallback catalog empty")
	}
	t.Cleanup(func() {
		SetChatGPTWebModels(nil)
	})

	SetChatGPTWebModels([]*ModelInfo{
		{ID: "chatgpt-web/custom-model", Object: "model", Type: "chatgpt-web", OwnedBy: "openai"},
	})
	got := GetChatGPTWebModels()
	if len(got) != 1 || got[0].ID != "chatgpt-web/custom-model" {
		t.Fatalf("SetChatGPTWebModels did not replace catalog: %#v", got)
	}

	SetChatGPTWebModels(nil)
	restored := GetChatGPTWebModels()
	if len(restored) == 0 {
		t.Fatal("nil SetChatGPTWebModels should restore static fallback")
	}
	if !strings.HasPrefix(restored[0].ID, "chatgpt-web/") {
		t.Fatalf("restored catalog missing namespace: %q", restored[0].ID)
	}
}
