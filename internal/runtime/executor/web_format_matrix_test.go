package executor

import (
	"context"
	"net/http"
	"strings"
	"testing"

	cliproxyauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/executor"
	sdktranslator "github.com/Anony68/PhoenixProxyAPI/sdk/translator"
	"github.com/MoeForge/moego/ojson"
)

// webToolParams carries prefixItems so the matrix also covers the relaxed tool-schema path.
const webToolParams = `{"type":"object","properties":{"pair":{"type":"array","prefixItems":[{"type":"string"},{"type":"number"}]},"serial":{"type":"string"}},"required":["serial"]}`

func webRequestPayload(format sdktranslator.Format, model string, stream, tools bool) []byte {
	prompt := "say hi"
	switch format {
	case sdktranslator.FormatOpenAIResponse:
		doc := ojson.NewDocString(`{"model":"","input":""}`)
		_ = doc.Set("model", model)
		_ = doc.Set("input", prompt)
		if stream {
			_ = doc.Set("stream", true)
		}
		if tools {
			_ = doc.SetRaw("tools", `[{"type":"function","name":"probe","description":"probe","parameters":`+webToolParams+`}]`)
		}
		return doc.Bytes()
	case sdktranslator.FormatClaude:
		doc := ojson.NewDocString(`{"model":"","max_tokens":128,"messages":[{"role":"user","content":""}]}`)
		_ = doc.Set("model", model)
		_ = doc.Set("messages.0.content", prompt)
		if stream {
			_ = doc.Set("stream", true)
		}
		if tools {
			_ = doc.SetRaw("tools", `[{"name":"probe","description":"probe","input_schema":`+webToolParams+`}]`)
		}
		return doc.Bytes()
	case sdktranslator.FormatGemini:
		doc := ojson.NewDocString(`{"contents":[{"role":"user","parts":[{"text":""}]}]}`)
		_ = doc.Set("contents.0.parts.0.text", prompt)
		if tools {
			_ = doc.SetRaw("tools", `[{"functionDeclarations":[{"name":"probe","description":"probe","parameters":`+webToolParams+`}]}]`)
		}
		return doc.Bytes()
	default:
		doc := ojson.NewDocString(`{"model":"","messages":[{"role":"user","content":""}]}`)
		_ = doc.Set("model", model)
		_ = doc.Set("messages.0.content", prompt)
		if stream {
			_ = doc.Set("stream", true)
		}
		if tools {
			_ = doc.SetRaw("tools", `[{"type":"function","function":{"name":"probe","description":"probe","parameters":`+webToolParams+`}}]`)
		}
		return doc.Bytes()
	}
}

// assertNonStreamShape checks the payload is in the client format and carries a tool call or text.
func assertNonStreamShape(t *testing.T, format sdktranslator.Format, tools bool, payload []byte) {
	t.Helper()
	if strings.Contains(string(payload), "<tool_call>") {
		t.Fatalf("[%s] raw tool protocol leaked: %s", format, payload)
	}
	g := func(path string) ojson.Result { return ojson.GetBytes(payload, path) }
	switch format {
	case sdktranslator.FormatOpenAIResponse:
		if g("output").Type == 0 {
			t.Fatalf("[resp] no output: %s", payload)
		}
		if tools && !strings.Contains(string(payload), "function_call") {
			t.Fatalf("[resp] expected function_call: %s", payload)
		}
	case sdktranslator.FormatClaude:
		if g("type").String() != "message" {
			t.Fatalf("[claude] not a message: %s", payload)
		}
		if tools && g("content.0.type").String() != "tool_use" {
			t.Fatalf("[claude] expected tool_use: %s", payload)
		}
		if !tools && g("content.0.text").String() == "" {
			t.Fatalf("[claude] expected text: %s", payload)
		}
	case sdktranslator.FormatGemini:
		if !g("candidates.0.content.parts").IsArray() {
			t.Fatalf("[gemini] no candidate parts: %s", payload)
		}
		if tools && !strings.Contains(string(payload), "functionCall") {
			t.Fatalf("[gemini] expected functionCall: %s", payload)
		}
	default:
		if g("choices.0.message").Type == 0 {
			t.Fatalf("[openai] no message: %s", payload)
		}
		if tools && g("choices.0.message.tool_calls.0.function.name").String() != "probe" {
			t.Fatalf("[openai] expected tool_calls: %s", payload)
		}
		if !tools && g("choices.0.message.content").String() == "" {
			t.Fatalf("[openai] expected content: %s", payload)
		}
	}
}

func assertStreamShape(t *testing.T, format sdktranslator.Format, tools bool, chunks [][]byte) {
	t.Helper()
	joined := ""
	for _, c := range chunks {
		if strings.Contains(string(c), "<tool_call>") {
			t.Fatalf("[%s stream] raw tool protocol leaked: %s", format, c)
		}
		joined += string(c)
	}
	if len(chunks) == 0 {
		t.Fatalf("[%s stream] no chunks", format)
	}
	toolMarkers := []string{`"tool_calls"`, `"tool_use"`, "function_call", "functionCall"}
	if tools {
		found := false
		for _, m := range toolMarkers {
			if strings.Contains(joined, m) {
				found = true
			}
		}
		if !found {
			t.Fatalf("[%s stream] expected a tool call: %s", format, joined)
		}
	}
}

// runWebExecutor is the small seam the matrix drives both web executors through.
type webExecutor interface {
	Execute(ctx context.Context, record *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error)
	ExecuteStream(ctx context.Context, record *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error)
}

func runWebMatrix(t *testing.T, name, model string, record *cliproxyauth.Auth, newExec func(answer string) webExecutor) {
	formats := []sdktranslator.Format{sdktranslator.FormatOpenAI, sdktranslator.FormatOpenAIResponse, sdktranslator.FormatClaude, sdktranslator.FormatGemini}
	toolAnswer := `<tool_call>{"name":"probe","arguments":{"serial":"abc123"}}</tool_call>`
	for _, format := range formats {
		for _, tools := range []bool{false, true} {
			answer := "hello there"
			if tools {
				answer = toolAnswer
			}
			// non-stream
			e := newExec(answer)
			payload := webRequestPayload(format, model, false, tools)
			resp, err := e.Execute(context.Background(), record, cliproxyexecutor.Request{Model: model, Payload: payload}, cliproxyexecutor.Options{SourceFormat: format})
			if err != nil {
				t.Fatalf("%s %s tools=%v non-stream: %v", name, format, tools, err)
			}
			assertNonStreamShape(t, format, tools, resp.Payload)
			// stream
			es := newExec(answer)
			payloadS := webRequestPayload(format, model, true, tools)
			stream, err := es.ExecuteStream(context.Background(), record, cliproxyexecutor.Request{Model: model, Payload: payloadS}, cliproxyexecutor.Options{SourceFormat: format, Stream: true})
			if err != nil {
				t.Fatalf("%s %s tools=%v stream: %v", name, format, tools, err)
			}
			var chunks [][]byte
			for chunk := range stream.Chunks {
				if chunk.Err != nil {
					t.Fatalf("%s %s tools=%v stream chunk: %v", name, format, tools, chunk.Err)
				}
				chunks = append(chunks, chunk.Payload)
			}
			assertStreamShape(t, format, tools, chunks)
		}
	}
}

func TestGeminiWebFormatMatrix(t *testing.T) {
	runWebMatrix(t, "gemini-web", "gemini-web/gemini-3-pro", geminiWebTestAuth(t), func(answer string) webExecutor {
		_, e := newGeminiWebFake(t, []string{answer})
		return e
	})
}

func TestChatGPTWebFormatMatrix(t *testing.T) {
	runWebMatrix(t, "chatgpt-web", "chatgpt-web/gpt-5", chatGPTWebTestAuth(), func(answer string) webExecutor {
		fixture := newChatGPTWebExecutorFixture(nil)
		fixture.client.response = func(_ int, _ []byte) *http.Response {
			return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE(answer, "message-1", "conversation-1"))
		}
		return fixture.executor
	})
}
