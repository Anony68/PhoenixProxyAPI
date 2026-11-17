package executor

import (
	"context"
	"net/http"
	"runtime"
	"strings"
	"testing"
	"time"

	clientchatgptweb "github.com/Anony68/PhoenixProxyAPI/internal/client/chatgptweb"
	cliproxyexecutor "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/executor"
	sdktranslator "github.com/Anony68/PhoenixProxyAPI/sdk/translator"
	"github.com/MoeForge/moego/ojson"
)

func TestChatGPTWebResponsesStreamEmitsCompleteTextAndReasoningLifecycle(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.client.response = func(int, []byte) *http.Response {
		return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebReasoningAndTextSSE())
	}
	result, err := fixture.executor.ExecuteStream(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","stream":true,"input":"hello"}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse, Stream: true})
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	for chunk := range result.Chunks {
		if chunk.Err != nil {
			t.Fatal(chunk.Err)
		}
		types = append(types, ojson.GetBytes(chunk.Payload, "type").String())
	}
	want := []string{
		"response.created",
		"response.output_item.added",
		"response.content_part.added",
		"response.reasoning_text.delta",
		"response.reasoning_text.done",
		"response.content_part.done",
		"response.output_item.done",
		"response.output_item.added",
		"response.content_part.added",
		"response.output_text.delta",
		"response.output_text.done",
		"response.content_part.done",
		"response.output_item.done",
		"response.completed",
	}
	if strings.Join(types, ",") != strings.Join(want, ",") {
		t.Fatalf("Responses lifecycle=\n%v\nwant\n%v", types, want)
	}
}

func TestChatGPTWebResponsesToolStreamEmitsFunctionCallLifecycle(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.client.response = func(int, []byte) *http.Response {
		return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebToolAttemptSSE("", `<tool_call>{"name":"lookup","arguments":{"query":"phoenix"}}</tool_call>`, "message-tool-events"))
	}
	payload := []byte(`{"model":"chatgpt-web/gpt-5","stream":true,"input":"lookup","tools":[{"type":"function","name":"lookup","parameters":{"type":"object"}}]}`)
	result, err := fixture.executor.ExecuteStream(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", payload), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse, Stream: true})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	arguments := ""
	for chunk := range result.Chunks {
		if chunk.Err != nil {
			t.Fatal(chunk.Err)
		}
		typ := ojson.GetBytes(chunk.Payload, "type").String()
		seen[typ]++
		if typ == "response.function_call_arguments.delta" {
			arguments += ojson.GetBytes(chunk.Payload, "delta").String()
		}
	}
	for _, typ := range []string{"response.output_item.added", "response.function_call_arguments.delta", "response.function_call_arguments.done", "response.output_item.done", "response.completed"} {
		if seen[typ] == 0 {
			t.Fatalf("missing %s in function-call lifecycle: %#v", typ, seen)
		}
	}
	if arguments != `{"query":"phoenix"}` {
		t.Fatalf("function arguments delta=%q", arguments)
	}
}

func TestChatGPTWebContinuationIsStoredBeforeTerminalStreamEvent(t *testing.T) {
	oldProcs := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(oldProcs)
	fixture := newChatGPTWebExecutorFixture(nil)
	first, err := fixture.executor.ExecuteStream(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","stream":true,"input":"first"}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse, Stream: true})
	if err != nil {
		t.Fatal(err)
	}
	for chunk := range first.Chunks {
		if chunk.Err != nil {
			t.Fatal(chunk.Err)
		}
		if ojson.GetBytes(chunk.Payload, "type").String() != "response.completed" {
			continue
		}
		id := ojson.GetBytes(chunk.Payload, "response.id").String()
		secondPayload := []byte(`{"model":"chatgpt-web/gpt-5","previous_response_id":"` + id + `","input":"immediate next"}`)
		if _, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", secondPayload), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse}); err != nil {
			t.Fatalf("immediate continuation failed after terminal event: %v", err)
		}
		return
	}
	t.Fatal("missing response.completed")
}

func TestChatGPTWebToolContinuationIsStoredBeforeTerminalStreamEvent(t *testing.T) {
	oldProcs := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(oldProcs)
	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.client.response = func(attempt int, _ []byte) *http.Response {
		if attempt == 0 {
			return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebToolAttemptSSE("", `<tool_call>{"name":"lookup","arguments":{}}</tool_call>`, "message-tool-race"))
		}
		return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE("done", "message-after-tool-race", "conversation-tool-attempt"))
	}
	payload := []byte(`{"model":"chatgpt-web/gpt-5","stream":true,"input":"lookup","tools":[{"type":"function","name":"lookup","parameters":{"type":"object"}}]}`)
	first, err := fixture.executor.ExecuteStream(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", payload), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse, Stream: true})
	if err != nil {
		t.Fatal(err)
	}
	for chunk := range first.Chunks {
		if chunk.Err != nil {
			t.Fatal(chunk.Err)
		}
		if ojson.GetBytes(chunk.Payload, "type").String() != "response.completed" {
			continue
		}
		id := ojson.GetBytes(chunk.Payload, "response.id").String()
		callID := ojson.GetBytes(chunk.Payload, "response.output.0.call_id").String()
		next := []byte(`{"model":"chatgpt-web/gpt-5","previous_response_id":"` + id + `","input":[{"type":"function_call_output","call_id":"` + callID + `","output":"done"}]}`)
		if _, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", next), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse}); err != nil {
			t.Fatalf("immediate tool continuation failed: %v", err)
		}
		return
	}
	t.Fatal("missing tool response.completed")
}

func TestChatGPTWebCompletionUsageIncludesReasoningAndSerializedTools(t *testing.T) {
	t.Run("reasoning only", func(t *testing.T) {
		e := NewChatGPTWebExecutor(nil)
		accumulator := newChatGPTWebAccumulator("chatgpt-web/gpt-5", e.now(), nil)
		accumulator.result.ReasoningContent = "reasoning without visible text"
		result := e.completeResult(&chatGPTWebRequestPlan{publicModel: "chatgpt-web/gpt-5"}, accumulator)
		if result.ReasoningTokens == 0 || result.CompletionTokens != result.ReasoningTokens {
			t.Fatalf("reasoning usage completion=%d reasoning=%d", result.CompletionTokens, result.ReasoningTokens)
		}
	})
	t.Run("tool only", func(t *testing.T) {
		e := NewChatGPTWebExecutor(nil)
		accumulator := newChatGPTWebAccumulator("chatgpt-web/gpt-5", e.now(), nil)
		accumulator.result.ToolCalls = []clientchatgptweb.ToolCall{{ID: "call-1", Type: "function", Function: clientchatgptweb.ToolCallFunction{Name: "lookup", Arguments: `{"query":"phoenix"}`}}}
		result := e.completeResult(&chatGPTWebRequestPlan{publicModel: "chatgpt-web/gpt-5"}, accumulator)
		doc := ojson.NewDocString(`{"tool_calls":[]}`)
		_ = doc.Set("tool_calls", result.ToolCalls)
		want := chatGPTWebTokenCount(string(doc.Bytes()))
		if want == 0 || result.CompletionTokens != want {
			t.Fatalf("tool usage completion=%d, want serialized tool tokens=%d", result.CompletionTokens, want)
		}
	})
}

func TestChatGPTWebRequiredToolChoiceRetriesAndRejectsPlainText(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.client.response = func(int, []byte) *http.Response {
		return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE("plain answer", "message-required", "conversation-required"))
	}
	payload := []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"lookup"}],"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}],"tool_choice":"required"}`)
	_, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", payload), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if err == nil {
		t.Fatal("required tool choice accepted a plain-text response")
	}
	if len(fixture.client.conversationBodies()) != 3 {
		t.Fatalf("required tool choice posts=%d, want bounded validation retries", len(fixture.client.conversationBodies()))
	}
}

func TestChatGPTWebRejectsInvalidJSONSchemaOutput(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.client.response = func(int, []byte) *http.Response {
		return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE("not json", "message-json", "conversation-json"))
	}
	payload := []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"extract"}],"response_format":{"type":"json_schema","json_schema":{"name":"result","schema":{"type":"object"}}}}`)
	_, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", payload), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if err == nil {
		t.Fatal("invalid JSON was returned as a successful json_schema response")
	}
}

func TestChatGPTWebValidatesRequiredJSONSchemaFields(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.client.response = func(int, []byte) *http.Response {
		return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE(`{}`, "message-schema-fields", "conversation-schema-fields"))
	}
	payload := []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"extract"}],"response_format":{"type":"json_schema","json_schema":{"name":"result","schema":{"type":"object","properties":{"answer":{"type":"string"}},"required":["answer"],"additionalProperties":false}}}}`)
	_, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", payload), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if err == nil {
		t.Fatal("JSON schema violation was returned as a successful response")
	}
}

func TestChatGPTWebValidatesNestedToolArguments(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.client.response = func(int, []byte) *http.Response {
		return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE(`<tool_call>{"name":"lookup","arguments":{"filter":{"mode":"invalid"}}}</tool_call>`, "message-nested-tool-schema", "conversation-nested-tool-schema"))
	}
	payload := []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"lookup"}],"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object","properties":{"filter":{"type":"object","properties":{"mode":{"type":"string","enum":["exact","prefix"]}},"required":["mode"]}},"required":["filter"]}}}],"tool_choice":"required"}`)
	_, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", payload), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if err == nil {
		t.Fatal("nested tool argument schema violation was returned as a successful tool call")
	}
}

func TestChatGPTWebParameterlessFunctionAcceptsEmptyArguments(t *testing.T) {
	for _, tc := range []struct {
		name     string
		format   sdktranslator.Format
		payload  string
		callPath string
	}{
		{
			name:     "chat completions",
			format:   sdktranslator.FormatOpenAI,
			payload:  `{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"ping"}],"tools":[{"type":"function","function":{"name":"ping"}}]}`,
			callPath: "choices.0.message.tool_calls.0.function.name",
		},
		{
			name:     "responses",
			format:   sdktranslator.FormatOpenAIResponse,
			payload:  `{"model":"chatgpt-web/gpt-5","input":"ping","tools":[{"type":"function","name":"ping"}]}`,
			callPath: "output.0.name",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newChatGPTWebExecutorFixture(nil)
			fixture.client.response = func(int, []byte) *http.Response {
				return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE(`<tool_call>{"name":"ping","arguments":{}}</tool_call>`, "message-parameterless", "conversation-parameterless"))
			}
			resp, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(tc.payload)), cliproxyexecutor.Options{SourceFormat: tc.format})
			if err != nil {
				t.Fatalf("parameterless function with {} arguments was rejected: %v", err)
			}
			if got := ojson.GetBytes(resp.Payload, tc.callPath).String(); got != "ping" {
				t.Fatalf("tool call name=%q response=%s", got, resp.Payload)
			}
			if len(fixture.client.conversationBodies()) != 1 {
				t.Fatalf("parameterless function was unnecessarily retried: posts=%d", len(fixture.client.conversationBodies()))
			}
		})
	}
}

func TestChatGPTWebUnknownFunctionRemainsRejected(t *testing.T) {
	for _, tc := range []struct {
		name    string
		format  sdktranslator.Format
		payload string
	}{
		{name: "chat completions", format: sdktranslator.FormatOpenAI, payload: `{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"ping"}],"tools":[{"type":"function","function":{"name":"known"}}]}`},
		{name: "responses", format: sdktranslator.FormatOpenAIResponse, payload: `{"model":"chatgpt-web/gpt-5","input":"ping","tools":[{"type":"function","name":"known"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newChatGPTWebExecutorFixture(nil)
			fixture.client.response = func(int, []byte) *http.Response {
				return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE(`<tool_call>{"name":"unknown","arguments":{}}</tool_call>`, "message-unknown-tool", "conversation-unknown-tool"))
			}
			_, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(tc.payload)), cliproxyexecutor.Options{SourceFormat: tc.format})
			if err == nil {
				t.Fatal("unknown tool name was accepted as a parameterless known tool")
			}
		})
	}
}

func TestChatGPTWebRejectsAnonymousToolsAndMediaBeforeUpstream(t *testing.T) {
	for _, tc := range []struct {
		name    string
		model   string
		payload string
	}{
		{name: "anonymous tools", model: "chatgpt-web/gpt-5", payload: `{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"lookup"}],"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}]}`},
		{name: "media", model: "chatgpt-web/gpt-image-2", payload: `{"model":"chatgpt-web/gpt-image-2","messages":[{"role":"user","content":"draw"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newChatGPTWebExecutorFixture(nil)
			record := chatGPTWebTestAuth()
			if tc.name == "anonymous tools" {
				record.Metadata["auth_method"] = "anonymous"
				record.Metadata["access_token"] = ""
			}
			_, err := fixture.executor.Execute(context.Background(), record, chatGPTWebExecutorRequest(tc.model, []byte(tc.payload)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
			if err == nil {
				t.Fatal("unsupported capability reached a successful upstream execution")
			}
			if fixture.prepareCalls != 0 || len(fixture.client.conversationBodies()) != 0 {
				t.Fatal("unsupported capability was not rejected before upstream execution")
			}
		})
	}
}

// A hidden system snapshot carries end_turn=true before the assistant answers; it must not end the turn.
func TestChatGPTWebHiddenSystemEndTurnDoesNotFinish(t *testing.T) {
	sse := `data: {"message":{"id":"sys","author":{"role":"system"},"content":{"content_type":"text","parts":[""]},"status":"finished_successfully","end_turn":true}}

data: {"message":{"id":"a1","author":{"role":"assistant"},"content":{"content_type":"text","parts":["PONG"]},"status":"finished_successfully","end_turn":true}}

data: [DONE]

`
	accumulator := newChatGPTWebAccumulator("chatgpt-web/auto", time.Now(), nil)
	if err := readChatGPTWebSSE(strings.NewReader(sse), accumulator); err != nil {
		t.Fatal(err)
	}
	if accumulator.result.Text != "PONG" {
		t.Fatalf("text = %q, want PONG", accumulator.result.Text)
	}
}

// A turn that ends in a ChatGPT built-in tool call (web.run, container.exec) has no client
// tool call and must be retried with the correction prompt.
func TestChatGPTWebNativeToolCallNeedsRetry(t *testing.T) {
	sse := `data: {"message":{"id":"a1","author":{"role":"assistant"},"recipient":"web.run","content":{"content_type":"text","parts":[""]},"status":"finished_successfully","end_turn":false,"metadata":{"finish_details":{"type":"stop"}}}}

`
	accumulator := newChatGPTWebAccumulator("chatgpt-web/auto", time.Now(), nil)
	if err := readChatGPTWebSSE(strings.NewReader(sse), accumulator); err != nil {
		t.Fatal(err)
	}
	if !accumulator.nativeToolCall || !chatGPTWebNeedsToolRetry(accumulator) {
		t.Fatalf("native=%v retry=%v, want a retry", accumulator.nativeToolCall, chatGPTWebNeedsToolRetry(accumulator))
	}

	refusal := newChatGPTWebAccumulator("chatgpt-web/auto", time.Now(), nil)
	refusal.result.Text = "I can’t directly access files on your machine. Please upload notes.txt."
	if !chatGPTWebNeedsToolRetry(refusal) {
		t.Fatal("English no-access refusal must be retried")
	}
	plain := newChatGPTWebAccumulator("chatgpt-web/auto", time.Now(), nil)
	plain.result.Text = "Hello! How can I help?"
	if chatGPTWebNeedsToolRetry(plain) {
		t.Fatal("ordinary answers must not be retried")
	}
}

// Upstream snapshots can alternate between two assistant messages; each one's text is emitted once.
// Messages this request sent (echoed back by ChatGPT) are not part of the answer.
func TestChatGPTWebAlternatingSnapshotsAndEchoes(t *testing.T) {
	sse := `data: {"message":{"id":"echo","author":{"role":"assistant"},"content":{"content_type":"text","parts":["old answer"]},"status":"finished_successfully"}}

data: {"message":{"id":"a","author":{"role":"assistant"},"content":{"content_type":"text","parts":["Hel"]},"status":"in_progress"}}

data: {"message":{"id":"b","author":{"role":"assistant"},"content":{"content_type":"text","parts":[""]},"status":"in_progress"}}

data: {"message":{"id":"a","author":{"role":"assistant"},"content":{"content_type":"text","parts":["Hello"]},"status":"in_progress"}}

data: {"message":{"id":"b","author":{"role":"assistant"},"content":{"content_type":"text","parts":[""]},"status":"in_progress"}}

data: {"message":{"id":"a","author":{"role":"assistant"},"content":{"content_type":"text","parts":["Hello world"]},"status":"finished_successfully","end_turn":true}}

data: [DONE]

`
	accumulator := newChatGPTWebAccumulator("chatgpt-web/auto", time.Now(), nil)
	accumulator.inputIDs = map[string]bool{"echo": true}
	if err := readChatGPTWebSSE(strings.NewReader(sse), accumulator); err != nil {
		t.Fatal(err)
	}
	if accumulator.result.Text != "Hello world" {
		t.Fatalf("text = %q, want Hello world", accumulator.result.Text)
	}
}

// A sporadic 5xx from sentinel preparation is retried once with a fresh preparation.
func TestChatGPTWebPrepare5xxRetriesOnce(t *testing.T) {
	prevDelay := chatGPTWebPrepareRetryDelay
	chatGPTWebPrepareRetryDelay = 0
	t.Cleanup(func() { chatGPTWebPrepareRetryDelay = prevDelay })

	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.client.response = func(int, []byte) *http.Response {
		return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE("PONG", "m1", "c1"))
	}
	okPrepare := fixture.executor.prepareConversation
	calls := 0
	fixture.executor.prepareConversation = func(ctx context.Context, client clientchatgptweb.Client, req clientchatgptweb.ConversationRequest) (*clientchatgptweb.TurnState, error) {
		calls++
		if calls == 1 {
			return nil, statusErr{code: http.StatusInternalServerError, msg: "sentinel finalize failed"}
		}
		return okPrepare(ctx, client, req)
	}
	resp, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"hi"}]}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if err != nil || calls != 2 || !strings.Contains(string(resp.Payload), "PONG") {
		t.Fatalf("err=%v calls=%d payload=%s", err, calls, resp.Payload)
	}
}
