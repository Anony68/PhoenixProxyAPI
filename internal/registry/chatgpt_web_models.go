package registry

import (
	"strings"
	"sync"
)

// Static ChatGPT Web chat-model fallback seeded from Aurora's documented
// conversation IDs. Media models are listed separately in chatgptWebMediaModels.
var chatgptWebFallbackIDs = []string{
	"gpt-6",
	"gpt-6-pro",
	"gpt-6-thinking",
	"gpt-6-instant",
	"gpt-5-6",
	"gpt-5-6-pro",
	"gpt-5-6-thinking",
	"gpt-5-6-instant",
	"o3-pro",
	"research",
	"gpt-6-mini",
	"gpt-6-t-mini",
	"gpt-5-6-mini",
	"gpt-5-6-t-mini",
	"gpt-5-3-mini",
	"auto",
}

// chatgptWebMediaModels are Aurora's media aliases. The upstream catalog never lists them,
// so they are registered for every logged-in or anonymous ChatGPT Web auth.
var chatgptWebMediaModels = []struct{ id, description string }{
	{"gpt-image-2", "ChatGPT Web image generation, edits and variations."},
	{"gpt-image-2.5", "ChatGPT Web image generation, edits and variations."},
	{"gpt-image-2.5-flare", "ChatGPT Web image generation, edits and variations."},
	{"gpt-image-2.5-sunburst", "ChatGPT Web image generation, edits and variations."},
	{"dall-e-3", "ChatGPT Web image generation, edits and variations."},
	{"dall-e-2", "ChatGPT Web image generation, edits and variations."},
	{"tts-1", "ChatGPT Web read-aloud speech on /v1/audio/speech."},
	{"tts-1-hd", "ChatGPT Web read-aloud speech on /v1/audio/speech."},
	{"whisper-1", "ChatGPT Web dictation on /v1/audio/transcriptions and /v1/audio/translations."},
}

// GetChatGPTWebMediaModels returns the image, speech and transcription models.
func GetChatGPTWebMediaModels() []*ModelInfo {
	out := make([]*ModelInfo, 0, len(chatgptWebMediaModels))
	for _, model := range chatgptWebMediaModels {
		out = append(out, &ModelInfo{
			ID:          "chatgpt-web/" + model.id,
			Object:      "model",
			OwnedBy:     "openai",
			Type:        "chatgpt-web",
			DisplayName: model.id,
			Name:        model.id,
			Description: model.description,
		})
	}
	return out
}

var (
	chatgptWebModelsMu sync.RWMutex
	chatgptWebModels   []*ModelInfo
)

func init() {
	chatgptWebModels = buildChatGPTWebModelsFromIDs(chatgptWebFallbackIDs)
}

// GetChatGPTWebModels returns the active ChatGPT Web catalog.
// When the dynamic catalog is empty it returns the static fallback.
func GetChatGPTWebModels() []*ModelInfo {
	chatgptWebModelsMu.RLock()
	defer chatgptWebModelsMu.RUnlock()
	if len(chatgptWebModels) == 0 {
		return buildChatGPTWebModelsFromIDs(chatgptWebFallbackIDs)
	}
	return cloneModelInfos(chatgptWebModels)
}

// SetChatGPTWebModels replaces the active ChatGPT Web catalog.
// A nil or empty slice restores the static fallback.
func SetChatGPTWebModels(models []*ModelInfo) {
	chatgptWebModelsMu.Lock()
	defer chatgptWebModelsMu.Unlock()
	if len(models) == 0 {
		chatgptWebModels = buildChatGPTWebModelsFromIDs(chatgptWebFallbackIDs)
		return
	}
	chatgptWebModels = normalizeChatGPTWebModels(models)
}

// ChatGPTWebModelsFromUpstream converts upstream slug IDs into the public
// chatgpt-web/<id> catalog used by PhoenixProxy.
func ChatGPTWebModelsFromUpstream(slugs []string) []*ModelInfo {
	// "auto" is ChatGPT's default router and the default model of /v1/files; keep it routable.
	return buildChatGPTWebModelsFromIDs(append(append([]string(nil), slugs...), "auto"))
}

// chatgptWebContextTokens is the largest prompt chatgpt.com accepted on a Plus account, measured
// with `phoenix-proxy webprobe` (2026-11): 128,000 characters (~32K o200k tokens) passed and
// 256,000 returned 413 for gpt-6 and gpt-6.1-sol-wm. The cap is per message on the site, so every
// chat model gets it; Pro accounts may take more.
const chatgptWebContextTokens = 32000

func buildChatGPTWebModelsFromIDs(ids []string) []*ModelInfo {
	out := make([]*ModelInfo, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		id = strings.TrimPrefix(id, "chatgpt-web/")
		if id == "" || isChatGPTWebMediaModel(id) {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, &ModelInfo{
			ID:            "chatgpt-web/" + id,
			Object:        "model",
			Created:       0,
			OwnedBy:       "openai",
			Type:          "chatgpt-web",
			DisplayName:   id,
			Name:          id,
			ContextLength: chatgptWebContextTokens,
		})
	}
	return out
}

func isChatGPTWebMediaModel(model string) bool {
	m := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(model, "chatgpt-web/")))
	return strings.HasPrefix(m, "dall-e") || strings.HasPrefix(m, "gpt-image") ||
		strings.HasPrefix(m, "tts-") || strings.HasPrefix(m, "whisper-") ||
		strings.Contains(m, "audio") || strings.Contains(m, "realtime") ||
		strings.Contains(m, "transcribe") || strings.Contains(m, "speech")
}

func normalizeChatGPTWebModels(models []*ModelInfo) []*ModelInfo {
	out := make([]*ModelInfo, 0, len(models))
	seen := make(map[string]struct{}, len(models))
	for _, model := range models {
		if model == nil {
			continue
		}
		id := strings.TrimSpace(model.ID)
		id = strings.TrimPrefix(id, "chatgpt-web/")
		if id == "" || isChatGPTWebMediaModel(id) {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		cloned := cloneModelInfo(model)
		if cloned == nil {
			cloned = &ModelInfo{}
		}
		cloned.ID = "chatgpt-web/" + id
		if cloned.Object == "" {
			cloned.Object = "model"
		}
		if cloned.Type == "" {
			cloned.Type = "chatgpt-web"
		}
		if cloned.OwnedBy == "" {
			cloned.OwnedBy = "openai"
		}
		if cloned.DisplayName == "" {
			cloned.DisplayName = id
		}
		if cloned.Name == "" {
			cloned.Name = id
		}
		if cloned.ContextLength == 0 {
			cloned.ContextLength = chatgptWebContextTokens
		}
		out = append(out, cloned)
	}
	return out
}
