package registry

import "testing"

func TestChatGPTWebModelsFromUpstreamFiltersMedia(t *testing.T) {
	models := ChatGPTWebModelsFromUpstream([]string{"gpt-5", "gpt-image-2", "dall-e-3", "tts-1", "whisper-1", "gpt-5-audio"})
	if len(models) != 2 || models[0].ID != "chatgpt-web/gpt-5" || models[1].ID != "chatgpt-web/auto" {
		t.Fatalf("chat catalog = %#v, want gpt-5 plus the always-routable auto", models)
	}
}

func TestChatGPTWebMediaModelsAreSeparateAndPrefixed(t *testing.T) {
	ids := map[string]bool{}
	for _, model := range GetChatGPTWebMediaModels() {
		if model.Type != "chatgpt-web" {
			t.Fatalf("%s type = %q", model.ID, model.Type)
		}
		ids[model.ID] = true
	}
	for _, want := range []string{"chatgpt-web/gpt-image-2", "chatgpt-web/dall-e-3", "chatgpt-web/tts-1", "chatgpt-web/whisper-1"} {
		if !ids[want] {
			t.Fatalf("media catalog lacks %s: %v", want, ids)
		}
	}
	for _, model := range GetChatGPTWebModels() {
		if ids[model.ID] {
			t.Fatalf("chat catalog contains media model %s", model.ID)
		}
	}
}
