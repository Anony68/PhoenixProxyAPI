package chatgptweb

import (
	"fmt"
	"strings"
	"time"

	sdktranslator "github.com/Anony68/PhoenixProxyAPI/sdk/translator"
	"github.com/MoeForge/moego/ojson"
	"github.com/google/uuid"
	"github.com/tiktoken-go/tokenizer"
)

// ToolCallFunction is the OpenAI function payload inside a tool call.
type ToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ToolCall is one OpenAI-compatible tool call returned to the client.
type ToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function ToolCallFunction `json:"function"`
}

// ConversationResult is the normalized ChatGPT Web turn result used by converters.
type ConversationResult struct {
	ID               string
	Model            string
	Text             string
	ReasoningContent string
	ToolCalls        []ToolCall
	PromptTokens     int
	CompletionTokens int
	ReasoningTokens  int
	CreatedAt        int64
}

// ConvertConversationResult serializes a ConversationResult into the requested OpenAI format.
func ConvertConversationResult(format sdktranslator.Format, result ConversationResult) ([]byte, error) {
	completionTokens := result.CompletionTokens
	if result.ReasoningTokens == 0 && result.ReasoningContent != "" {
		n, err := countOpenAITokens(result.ReasoningContent)
		if err != nil {
			return nil, err
		}
		result.ReasoningTokens = n
	}
	if completionTokens == 0 {
		completionTokens = result.ReasoningTokens
		if len(result.ToolCalls) > 0 {
			doc := ojson.NewDocString(`{"tool_calls":[]}`)
			_ = doc.Set("tool_calls", result.ToolCalls)
			n, err := countOpenAITokens(string(doc.Bytes()))
			if err != nil {
				return nil, err
			}
			completionTokens += n
		} else if result.Text != "" {
			n, err := countOpenAITokens(result.Text)
			if err != nil {
				return nil, err
			}
			completionTokens += n
		}
	}
	created := result.CreatedAt
	if created == 0 {
		created = time.Now().Unix()
	}
	model := result.Model
	if model == "" {
		model = "auto"
	}

	switch format {
	case sdktranslator.FormatOpenAI:
		return convertChatCompletion(result, model, created, completionTokens)
	case sdktranslator.FormatOpenAIResponse:
		return convertResponsesResult(result, model, created, completionTokens)
	default:
		return nil, fmt.Errorf("chatgptweb: unsupported format %q", format)
	}
}

func countOpenAITokens(text string) (int, error) {
	if text == "" {
		return 0, nil
	}
	enc, err := tokenizer.Get(tokenizer.O200kBase)
	if err != nil {
		return 0, err
	}
	return enc.Count(text)
}

func convertChatCompletion(result ConversationResult, model string, created int64, completionTokens int) ([]byte, error) {
	id := result.ID
	if id == "" {
		id = "chatcmpl-" + uuid.NewString()
	}
	finishReason := "stop"
	content := result.Text
	if len(result.ToolCalls) > 0 {
		finishReason = "tool_calls"
		content = ""
	}

	doc := ojson.NewDocString(`{"id":"","object":"chat.completion","created":0,"model":"","choices":[{"index":0,"message":{"role":"assistant","content":""},"finish_reason":"stop"}],"usage":{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0}}`)
	_ = doc.Set("id", id)
	_ = doc.Set("created", created)
	_ = doc.Set("model", model)
	_ = doc.Set("choices.0.message.content", content)
	if result.ReasoningContent != "" {
		_ = doc.Set("choices.0.message.reasoning_content", result.ReasoningContent)
	}
	if len(result.ToolCalls) > 0 {
		calls := make([]any, 0, len(result.ToolCalls))
		for _, call := range result.ToolCalls {
			typ := call.Type
			if typ == "" {
				typ = "function"
			}
			calls = append(calls, map[string]any{
				"id":   call.ID,
				"type": typ,
				"function": map[string]any{
					"name":      call.Function.Name,
					"arguments": call.Function.Arguments,
				},
			})
		}
		_ = doc.Set("choices.0.message.tool_calls", calls)
	}
	_ = doc.Set("choices.0.finish_reason", finishReason)
	_ = doc.Set("usage.prompt_tokens", result.PromptTokens)
	_ = doc.Set("usage.completion_tokens", completionTokens)
	_ = doc.Set("usage.total_tokens", result.PromptTokens+completionTokens)
	return doc.Bytes(), nil
}

func convertResponsesResult(result ConversationResult, model string, created int64, completionTokens int) ([]byte, error) {
	id := result.ID
	if id == "" {
		id = "resp_" + uuid.NewString()
	} else if !strings.HasPrefix(id, "resp_") {
		id = "resp_" + id
	}

	doc := ojson.NewDocString(`{"id":"","object":"response","created_at":0,"status":"completed","model":"","output":[],"output_text":"","usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0,"output_tokens_details":{"reasoning_tokens":0}}}`)
	_ = doc.Set("id", id)
	_ = doc.Set("created_at", created)
	_ = doc.Set("model", model)
	_ = doc.Set("usage.input_tokens", result.PromptTokens)
	_ = doc.Set("usage.output_tokens", completionTokens)
	_ = doc.Set("usage.total_tokens", result.PromptTokens+completionTokens)
	_ = doc.Set("usage.output_tokens_details.reasoning_tokens", result.ReasoningTokens)
	if result.ReasoningContent != "" {
		_ = doc.Set("reasoning_content", result.ReasoningContent)
	}

	if len(result.ToolCalls) > 0 {
		_ = doc.Set("output_text", "")
		output := make([]any, 0, len(result.ToolCalls)+1)
		if result.ReasoningContent != "" {
			output = append(output, map[string]any{
				"id":     "rs_" + uuid.NewString(),
				"type":   "reasoning",
				"status": "completed",
				"content": []any{
					map[string]any{"type": "reasoning_text", "text": result.ReasoningContent},
				},
			})
		}
		for i, call := range result.ToolCalls {
			output = append(output, map[string]any{
				"id":        fmt.Sprintf("fc_%d_%s", i, strings.TrimPrefix(call.ID, "call_")),
				"type":      "function_call",
				"status":    "completed",
				"call_id":   call.ID,
				"name":      call.Function.Name,
				"arguments": call.Function.Arguments,
			})
		}
		_ = doc.Set("output", output)
		return doc.Bytes(), nil
	}

	_ = doc.Set("output_text", result.Text)
	output := make([]any, 0, 2)
	if result.ReasoningContent != "" {
		output = append(output, map[string]any{
			"id":     "rs_" + uuid.NewString(),
			"type":   "reasoning",
			"status": "completed",
			"content": []any{
				map[string]any{"type": "reasoning_text", "text": result.ReasoningContent},
			},
		})
	}
	output = append(output, map[string]any{
		"id":     "msg_" + uuid.NewString(),
		"type":   "message",
		"status": "completed",
		"role":   "assistant",
		"content": []any{
			map[string]any{"type": "output_text", "text": result.Text},
		},
	})
	_ = doc.Set("output", output)
	return doc.Bytes(), nil
}
