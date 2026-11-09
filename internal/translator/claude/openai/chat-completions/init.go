package chat_completions

import (
	. "github.com/Anony68/PhoenixProxyAPI/internal/constant"
	"github.com/Anony68/PhoenixProxyAPI/internal/interfaces"
	"github.com/Anony68/PhoenixProxyAPI/internal/translator/translator"
)

func init() {
	translator.Register(
		OpenAI,
		Claude,
		ConvertOpenAIRequestToClaude,
		interfaces.TranslateResponse{
			Stream:    ConvertClaudeResponseToOpenAI,
			NonStream: ConvertClaudeResponseToOpenAINonStream,
		},
	)
}
