package gemini

import (
	. "github.com/Anony68/PhoenixProxyAPI/internal/constant"
	"github.com/Anony68/PhoenixProxyAPI/internal/interfaces"
	"github.com/Anony68/PhoenixProxyAPI/internal/translator/translator"
)

// Register a no-op response translator and a request normalizer for Gemini→Gemini.
// The request converter ensures missing or invalid roles are normalized to valid values.
func init() {
	translator.Register(
		Gemini,
		Gemini,
		ConvertGeminiRequestToGemini,
		interfaces.TranslateResponse{
			Stream:     PassthroughGeminiResponseStream,
			NonStream:  PassthroughGeminiResponseNonStream,
			TokenCount: GeminiTokenCount,
		},
	)
}
