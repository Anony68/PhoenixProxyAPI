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
		Antigravity,
		nil,
		interfaces.TranslateResponse{
			Stream:    ConvertAntigravityResponseToOpenAIResponses,
			NonStream: ConvertAntigravityResponseToOpenAIResponsesNonStream,
		},
	)
	sdktranslator.RegisterRequestEnvelope(
		sdktranslator.FormatOpenAIResponse,
		sdktranslator.FormatAntigravity,
		ConvertOpenAIResponsesRequestEnvelopeToAntigravity,
	)
}
