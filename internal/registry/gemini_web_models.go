package registry

// geminiWebModels is the current gemini.google.com chat lineup (model ids read from the live app
// 2026-11). The executor does not send a model switch, so every id routes to the account's
// selected default model; the ids are routing labels, not independent upstream models.
var geminiWebModels = []struct{ id, name string }{
	{"gemini-3-pro", "Gemini 3 Pro"},
	{"gemini-3-flash", "Gemini 3 Flash"},
	{"gemini-3.5-flash-lite", "Gemini 3.5 Flash-Lite"},
	{"gemini-2.5-flash", "Gemini 2.5 Flash"},
	{"gemini-4-argon", "Gemini 4 Argon"},
	{"gemini-4-hydrogen", "Gemini 4 Hydrogen"},
	{"gemini-4-neon", "Gemini 4 Neon"},
}

// geminiWebContextTokens is the largest prompt gemini.google.com answered, measured with
// `phoenix-proxy webprobe` (2026-11): 768,000 characters (~192K o200k tokens) passed and 1,000,000
// got no answer. All ids share it because they route to the same account model.
const geminiWebContextTokens = 192000

// GetGeminiWebModels returns the gemini-web/<id> catalog.
func GetGeminiWebModels() []*ModelInfo {
	out := make([]*ModelInfo, 0, len(geminiWebModels))
	for _, model := range geminiWebModels {
		out = append(out, &ModelInfo{
			ID:            "gemini-web/" + model.id,
			Object:        "model",
			OwnedBy:       "google",
			Type:          "gemini-web",
			DisplayName:   model.name,
			Name:          model.id,
			Description:   "Gemini consumer web app (gemini.google.com) through browser cookies.",
			ContextLength: geminiWebContextTokens,
		})
	}
	return out
}
