package responses

import (
	. "github.com/Anony68/PhoenixProxyAPI/internal/constant"
	"github.com/Anony68/PhoenixProxyAPI/internal/interfaces"
	"github.com/Anony68/PhoenixProxyAPI/internal/translator/translator"
	sdktranslator "github.com/Anony68/PhoenixProxyAPI/sdk/translator"
)

func init() {
	translator.Register(
		OpenaiResponse,
		Claude,
		nil,
		interfaces.TranslateResponse{
			Stream:    ConvertClaudeResponseToOpenAIResponses,
			NonStream: ConvertClaudeResponseToOpenAIResponsesNonStream,
		},
	)
	// The envelope form receives the request context, which carries the
	// upstream.claude.tool-search value the executor pinned for the request.
	sdktranslator.RegisterRequestEnvelope(
		sdktranslator.FormatOpenAIResponse,
		sdktranslator.FormatClaude,
		ConvertOpenAIResponsesRequestEnvelopeToClaude,
	)
}
