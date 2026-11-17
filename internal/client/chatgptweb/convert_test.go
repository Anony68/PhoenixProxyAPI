package chatgptweb

import (
	"strings"
	"testing"

	sdktranslator "github.com/Anony68/PhoenixProxyAPI/sdk/translator"
	"github.com/MoeForge/moego/ojson"
	"github.com/tiktoken-go/tokenizer"
)

func TestConvertOpenAIChatBasicUserMessage(t *testing.T) {
	body := []byte(`{"model":"gpt-5","messages":[{"role":"user","content":"hi"}]}`)
	got, err := ConvertOpenAIChat(body, false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Model != "gpt-5" {
		t.Fatalf("Model = %q, want gpt-5", got.Model)
	}
	if !got.HistoryAndTrainingDisabled {
		t.Fatal("HistoryAndTrainingDisabled should be true by default")
	}
	if got.ForceUseSse {
		t.Fatal("ForceUseSse should be false for non-stream")
	}
	if got.ThinkingEffort != "standard" {
		t.Fatalf("ThinkingEffort = %q, want standard", got.ThinkingEffort)
	}
	if len(got.Messages) != 1 || got.Messages[0].Author.Role != "user" {
		t.Fatalf("messages = %#v", got.Messages)
	}
	text, _ := got.Messages[0].Content.Parts[0].(string)
	if text != "hi" {
		t.Fatalf("user text = %q", text)
	}
}

func TestConvertOpenAIChatStreamSetsForceUseSse(t *testing.T) {
	body := []byte(`{"model":"gpt-5","messages":[{"role":"user","content":"hi"}]}`)
	got, err := ConvertOpenAIChat(body, true)
	if err != nil {
		t.Fatal(err)
	}
	if !got.ForceUseSse {
		t.Fatal("ForceUseSse should be true for stream")
	}
}

func TestConvertOpenAIChatPreservesStreamOptionsIncludeUsage(t *testing.T) {
	trueBody := []byte(`{"model":"gpt-5","stream_options":{"include_usage":true},"messages":[{"role":"user","content":"hi"}]}`)
	got, err := ConvertOpenAIChat(trueBody, true)
	if err != nil {
		t.Fatal(err)
	}
	if !got.IncludeUsage {
		t.Fatal("IncludeUsage should be true when stream_options.include_usage is true")
	}

	falseBody := []byte(`{"model":"gpt-5","stream_options":{"include_usage":false},"messages":[{"role":"user","content":"hi"}]}`)
	got, err = ConvertOpenAIChat(falseBody, true)
	if err != nil {
		t.Fatal(err)
	}
	if got.IncludeUsage {
		t.Fatal("IncludeUsage should be false when stream_options.include_usage is false")
	}

	absentBody := []byte(`{"model":"gpt-5","messages":[{"role":"user","content":"hi"}]}`)
	got, err = ConvertOpenAIChat(absentBody, true)
	if err != nil {
		t.Fatal(err)
	}
	if got.IncludeUsage {
		t.Fatal("IncludeUsage should be false when stream_options is absent")
	}
}

func TestConvertOpenAIChatReasoningEffortAndSystemHint(t *testing.T) {
	tests := []struct {
		name  string
		body  string
		want  string
		hints bool
		model string
	}{
		{name: "high", body: `{"model":"gpt-5-6","reasoning_effort":"high","messages":[{"role":"user","content":"hi"}]}`, want: "max", hints: true, model: "auto"},
		{name: "medium", body: `{"model":"gpt-4o-mini","reasoning_effort":"medium","messages":[{"role":"user","content":"hi"}]}`, want: "extended", hints: true, model: "auto"},
		{name: "thinking-model", body: `{"model":"gpt-5-6-thinking","messages":[{"role":"user","content":"hi"}]}`, want: "standard", hints: true, model: "auto"},
		{name: "plain", body: `{"model":"gpt-5-6-pro","messages":[{"role":"user","content":"hi"}]}`, want: "standard", hints: false, model: "gpt-5-6-pro"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ConvertOpenAIChat([]byte(tt.body), false)
			if err != nil {
				t.Fatal(err)
			}
			if got.ThinkingEffort != tt.want {
				t.Fatalf("ThinkingEffort = %q, want %q", got.ThinkingEffort, tt.want)
			}
			if got.Model != tt.model {
				t.Fatalf("Model = %q, want %q", got.Model, tt.model)
			}
			hasReason := len(got.SystemHints) == 1 && got.SystemHints[0] == "reason"
			if hasReason != tt.hints {
				t.Fatalf("SystemHints = %#v, want reason=%v", got.SystemHints, tt.hints)
			}
		})
	}
}

func TestConvertOpenAIChatPreservesStopTemperatureTopPMaxTokensResponseFormat(t *testing.T) {
	body := []byte(`{
		"model":"gpt-5",
		"temperature":0.2,
		"top_p":0.8,
		"max_tokens":64,
		"stop":["END","STOP"],
		"response_format":{"type":"json_object"},
		"messages":[{"role":"user","content":"return json"}]
	}`)
	got, err := ConvertOpenAIChat(body, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) < 2 {
		t.Fatalf("messages = %d, want system + user", len(got.Messages))
	}
	systemText, _ := got.Messages[0].Content.Parts[0].(string)
	for _, want := range []string{
		"valid JSON",
		`stop when you see: "END"`,
		"at most 64 tokens",
		"temperature 0.2",
		"top_p 0.8",
	} {
		if !strings.Contains(systemText, want) {
			t.Fatalf("system text missing %q\n%s", want, systemText)
		}
	}
}

func TestConvertOpenAIChatInjectsToolProtocolAndHistory(t *testing.T) {
	body := []byte(`{
		"model":"gpt-5",
		"tools":[{"type":"function","function":{"name":"bash","description":"Run a shell command","parameters":{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}}}],
		"messages":[
			{"role":"system","content":"You are helpful."},
			{"role":"user","content":"list files"},
			{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"bash","arguments":"{\"command\":\"ls\"}"}}]},
			{"role":"tool","tool_call_id":"c1","name":"bash","content":"a.txt"}
		]
	}`)
	got, err := ConvertOpenAIChat(body, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) < 3 {
		t.Fatalf("messages = %#v", got.Messages)
	}
	systemText, _ := got.Messages[0].Content.Parts[0].(string)
	if !strings.HasPrefix(systemText, "You are helpful.") {
		t.Fatalf("system prompt should lead: %s", systemText)
	}
	if strings.Contains(systemText, "<tool_calling_protocol>") {
		t.Fatalf("tool protocol belongs after the newest user message, not in the system prompt: %s", systemText)
	}
	// The protocol follows the newest user-written message; after a tool result it makes
	// the model repeat the same call.
	for _, msg := range got.Messages {
		text, _ := msg.Content.Parts[0].(string)
		hasProtocol := strings.Contains(text, "<tool_calling_protocol>")
		switch {
		case strings.HasPrefix(text, "list files"):
			if !hasProtocol || !strings.Contains(text, "bash") {
				t.Fatalf("user message should end with the tool protocol: %s", text)
			}
		case hasProtocol:
			t.Fatalf("only the newest user-written message carries the protocol: %s", text)
		}
	}
	var sawToolCall, sawToolResult bool
	for _, msg := range got.Messages {
		text, _ := msg.Content.Parts[0].(string)
		if msg.Author.Role == "assistant" && strings.Contains(text, "<tool_call>") {
			sawToolCall = true
		}
		if msg.Author.Role == "user" && strings.Contains(text, "[tool result of bash]") {
			sawToolResult = true
		}
	}
	if !sawToolCall || !sawToolResult {
		t.Fatalf("tool history missing: tool_call=%v tool_result=%v messages=%#v", sawToolCall, sawToolResult, got.Messages)
	}
}

func TestConvertOpenAIResponsesMapsInputAndReasoning(t *testing.T) {
	body := []byte(`{
		"model":"gpt-5",
		"instructions":"Be terse.",
		"input":"hello",
		"reasoning":{"effort":"high"},
		"text":{"format":{"type":"json_object"}},
		"max_output_tokens":32,
		"temperature":0.5,
		"top_p":0.9
	}`)
	got, err := ConvertOpenAIResponses(body, true)
	if err != nil {
		t.Fatal(err)
	}
	if !got.ForceUseSse {
		t.Fatal("ForceUseSse should follow stream flag")
	}
	if got.ThinkingEffort != "max" {
		t.Fatalf("ThinkingEffort = %q", got.ThinkingEffort)
	}
	if got.Model != "auto" {
		t.Fatalf("Model = %q, want auto for reason hint", got.Model)
	}
	if len(got.SystemHints) != 1 || got.SystemHints[0] != "reason" {
		t.Fatalf("SystemHints = %#v", got.SystemHints)
	}
	foundUser := false
	for _, msg := range got.Messages {
		text, _ := msg.Content.Parts[0].(string)
		if msg.Author.Role == "system" {
			for _, want := range []string{"Be terse.", "valid JSON", "at most 32 tokens", "temperature 0.5", "top_p 0.9"} {
				if !strings.Contains(text, want) {
					t.Fatalf("system missing %q\n%s", want, text)
				}
			}
		}
		if msg.Author.Role == "user" && text == "hello" {
			foundUser = true
		}
	}
	if !foundUser {
		t.Fatalf("user input missing: %#v", got.Messages)
	}
}

func TestConvertOpenAIResponsesFunctionCallHistory(t *testing.T) {
	body := []byte(`{
		"model":"gpt-5",
		"tools":[{"type":"function","name":"bash","description":"shell","parameters":{"type":"object","properties":{"command":{"type":"string"}}}}],
		"input":[
			{"type":"message","role":"user","content":[{"type":"input_text","text":"list"}]},
			{"type":"function_call","call_id":"call_1","name":"bash","arguments":"{\"command\":\"ls\"}"},
			{"type":"function_call_output","call_id":"call_1","output":"ok"}
		]
	}`)
	got, err := ConvertOpenAIResponses(body, false)
	if err != nil {
		t.Fatal(err)
	}
	var sawCall, sawResult bool
	for _, msg := range got.Messages {
		text, _ := msg.Content.Parts[0].(string)
		if msg.Author.Role == "assistant" && strings.Contains(text, "<tool_call>") && strings.Contains(text, "bash") {
			sawCall = true
		}
		if msg.Author.Role == "user" && strings.Contains(text, "[tool result of bash]") {
			sawResult = true
		}
	}
	if !sawCall || !sawResult {
		t.Fatalf("responses tool history missing: call=%v result=%v %#v", sawCall, sawResult, got.Messages)
	}
}

func TestConvertConversationResultOpenAIChat(t *testing.T) {
	result := ConversationResult{
		ID:               "chatcmpl-test",
		Model:            "gpt-5",
		Text:             "hello",
		ReasoningContent: "thinking",
		PromptTokens:     3,
		CompletionTokens: 2,
		CreatedAt:        1700000000,
	}
	out, err := ConvertConversationResult(sdktranslator.FormatOpenAI, result)
	if err != nil {
		t.Fatal(err)
	}
	doc := ojson.NewDoc(out)
	if doc.Get("object").String() != "chat.completion" {
		t.Fatalf("object = %q", doc.Get("object").String())
	}
	if doc.Get("model").String() != "gpt-5" {
		t.Fatalf("model = %q", doc.Get("model").String())
	}
	if doc.Get("choices.0.message.content").String() != "hello" {
		t.Fatalf("content = %q", doc.Get("choices.0.message.content").String())
	}
	if doc.Get("choices.0.message.reasoning_content").String() != "thinking" {
		t.Fatalf("reasoning = %q", doc.Get("choices.0.message.reasoning_content").String())
	}
	if doc.Get("usage.prompt_tokens").Int() != 3 || doc.Get("usage.completion_tokens").Int() != 2 {
		t.Fatalf("usage = %s", out)
	}
	if doc.Get("choices.0.finish_reason").String() != "stop" {
		t.Fatalf("finish_reason = %q", doc.Get("choices.0.finish_reason").String())
	}
}

func TestConvertConversationResultOpenAIChatToolCalls(t *testing.T) {
	result := ConversationResult{
		Model: "gpt-5",
		ToolCalls: []ToolCall{{
			ID:   "call_1",
			Type: "function",
			Function: ToolCallFunction{
				Name:      "bash",
				Arguments: `{"command":"ls"}`,
			},
		}},
		PromptTokens:     1,
		CompletionTokens: 1,
	}
	out, err := ConvertConversationResult(sdktranslator.FormatOpenAI, result)
	if err != nil {
		t.Fatal(err)
	}
	doc := ojson.NewDoc(out)
	if doc.Get("choices.0.finish_reason").String() != "tool_calls" {
		t.Fatalf("finish_reason = %q", doc.Get("choices.0.finish_reason").String())
	}
	if doc.Get("choices.0.message.tool_calls.0.function.name").String() != "bash" {
		t.Fatalf("tool name missing: %s", out)
	}
}

func TestConvertConversationResultOpenAIResponses(t *testing.T) {
	result := ConversationResult{
		Model:            "gpt-5",
		Text:             "hello",
		ReasoningContent: "plan",
		PromptTokens:     4,
		CompletionTokens: 2,
		ReasoningTokens:  1,
	}
	out, err := ConvertConversationResult(sdktranslator.FormatOpenAIResponse, result)
	if err != nil {
		t.Fatal(err)
	}
	doc := ojson.NewDoc(out)
	if doc.Get("object").String() != "response" {
		t.Fatalf("object = %q", doc.Get("object").String())
	}
	if !strings.HasPrefix(doc.Get("id").String(), "resp_") && result.ID == "" {
		// id may be generated
	}
	if doc.Get("output_text").String() != "hello" {
		t.Fatalf("output_text = %q", doc.Get("output_text").String())
	}
	if doc.Get("usage.input_tokens").Int() != 4 || doc.Get("usage.output_tokens").Int() != 2 {
		t.Fatalf("usage = %s", out)
	}
	if doc.Get("reasoning_content").String() != "plan" {
		t.Fatalf("reasoning_content = %q", doc.Get("reasoning_content").String())
	}
}

func TestConvertConversationResultCountsTokensWithO200kBase(t *testing.T) {
	enc, err := tokenizer.Get(tokenizer.O200kBase)
	if err != nil {
		t.Fatal(err)
	}
	wantCompletion, err := enc.Count("counted-output")
	if err != nil {
		t.Fatal(err)
	}
	out, err := ConvertConversationResult(sdktranslator.FormatOpenAI, ConversationResult{
		Model:        "gpt-5",
		Text:         "counted-output",
		PromptTokens: 7,
	})
	if err != nil {
		t.Fatal(err)
	}
	doc := ojson.NewDoc(out)
	if doc.Get("usage.completion_tokens").Int() != int64(wantCompletion) {
		t.Fatalf("completion_tokens = %d, want %d", doc.Get("usage.completion_tokens").Int(), wantCompletion)
	}
	if doc.Get("usage.prompt_tokens").Int() != 7 {
		t.Fatalf("prompt_tokens = %d", doc.Get("usage.prompt_tokens").Int())
	}
}
