package executor

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	clientchatgptweb "github.com/Anony68/PhoenixProxyAPI/internal/client/chatgptweb"
	cliproxyexecutor "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/executor"
	sdktranslator "github.com/Anony68/PhoenixProxyAPI/sdk/translator"
	"github.com/MoeForge/moego/ojson"
)

// ChatGPT can stream two copies of one answer under different message ids, alternating. The
// final text must be one copy, not the two interleaved (which broke tool-call JSON).
func TestChatGPTWebAccumulatorDropsInterleavedDuplicateMessage(t *testing.T) {
	full := "<tool_call>\n{\"name\":\"mcp__rea__inspect_adb_device\",\"arguments\":{\"serial\":\"0076ba750804\"}}\n</tool_call>"
	snap := func(id, text string) []byte {
		return []byte(`{"message":{"id":"` + id + `","author":{"role":"assistant"},"recipient":"all","content":{"content_type":"text","parts":[` + jsonString(text) + `]}}}`)
	}
	a := newChatGPTWebAccumulator("m", time.Unix(0, 0), nil)
	for _, frame := range [][]byte{snap("a", full[:1]), snap("b", full[:25]), snap("a", full), snap("b", full)} {
		if err := a.consume(frame); err != nil {
			t.Fatal(err)
		}
	}
	if a.result.Text == full {
		t.Fatalf("precondition: deltas should interleave, got %q", a.result.Text)
	}
	if got := a.answerText(); got != full {
		t.Fatalf("answer=%q", got)
	}
	if calls := parseChatGPTWebToolCalls(a.answerText()); len(calls) != 1 || calls[0].Function.Name != "mcp__rea__inspect_adb_device" {
		t.Fatalf("calls=%v", calls)
	}
}

// Distinct messages are still joined in order.
func TestChatGPTWebAccumulatorKeepsDistinctMessages(t *testing.T) {
	a := newChatGPTWebAccumulator("m", time.Unix(0, 0), nil)
	for _, frame := range []string{
		`{"message":{"id":"a","author":{"role":"assistant"},"recipient":"all","content":{"content_type":"text","parts":["first. "]}}}`,
		`{"message":{"id":"b","author":{"role":"assistant"},"recipient":"all","content":{"content_type":"text","parts":["second."]}}}`,
	} {
		if err := a.consume([]byte(frame)); err != nil {
			t.Fatal(err)
		}
	}
	if got := a.answerText(); got != "first. second." {
		t.Fatalf("answer=%q", got)
	}
}

func TestGeminiWebAppExtensionAnswerDetected(t *testing.T) {
	if !geminiWebAppExtensionAnswer("Sure. First, I'll need your permission to turn on the Google Ads app.") {
		t.Fatal("Gemini app-extension answer must be detected")
	}
	if !geminiWebAppExtensionAnswer("I can't use Google Drive because required Gmail settings are off. Turn on these settings to continue.") {
		t.Fatal("Gemini settings-off answer must be detected")
	}
	if geminiWebAppExtensionAnswer("Here is the list of files.") {
		t.Fatal("ordinary answer flagged as app extension")
	}
}

func jsonString(s string) string {
	r := strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "\n", "\\n")
	return "\"" + r.Replace(s) + "\""
}

// With tool_choice auto, a call whose arguments miss the local schema still reaches the client
// after the retries (the client validates arguments itself) instead of failing the turn with 502.
func TestChatGPTWebAutoToolChoiceAcceptsSchemaMismatchAfterRetries(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	calls := 0
	fixture.client.response = func(int, []byte) *http.Response {
		calls++
		return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE(`<tool_call>{"name":"lookup","arguments":{"filter":{"mode":"invalid"}}}</tool_call>`, "message-auto", "conversation-auto"))
	}
	payload := []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"lookup"}],"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object","properties":{"filter":{"type":"object","properties":{"mode":{"type":"string","enum":["exact","prefix"]}},"required":["mode"]}},"required":["filter"]}}}]}`)
	resp, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", payload), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if ojson.GetBytes(resp.Payload, "choices.0.message.tool_calls.0.function.name").String() != "lookup" {
		t.Fatalf("payload=%s", resp.Payload)
	}
	if calls != 3 {
		t.Fatalf("schema mismatch should still be retried before accepting: calls=%d", calls)
	}
}

// An unknown tool name is still rejected: the client cannot run a tool it never declared.
func TestChatGPTWebUnknownToolNameStillFails(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.client.response = func(int, []byte) *http.Response {
		return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE(`<tool_call>{"name":"nope","arguments":{}}</tool_call>`, "message-unknown", "conversation-unknown"))
	}
	payload := []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"lookup"}],"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}]}`)
	if _, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", payload), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI}); err == nil {
		t.Fatal("unknown tool name must fail")
	}
}

// A tool turn whose every attempt is empty must not end as a silent successful "done".
func TestChatGPTWebEmptyToolTurnErrorsAfterRetries(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	calls := 0
	fixture.client.response = func(int, []byte) *http.Response {
		calls++
		return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE("", "message-empty", "conversation-empty"))
	}
	payload := []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"list"}],"tools":[{"type":"function","function":{"name":"ls","parameters":{"type":"object"}}}]}`)
	if _, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", payload), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI}); err == nil {
		t.Fatal("empty tool turn must return an error")
	}
	if calls != 3 {
		t.Fatalf("empty reply should be retried: calls=%d", calls)
	}
	fixture2 := newChatGPTWebExecutorFixture(nil)
	fixture2.client.response = func(int, []byte) *http.Response {
		return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE("", "message-empty", "conversation-empty"))
	}
	payloadS := []byte(`{"model":"chatgpt-web/gpt-5","stream":true,"messages":[{"role":"user","content":"list"}],"tools":[{"type":"function","function":{"name":"ls","parameters":{"type":"object"}}}]}`)
	stream, err := fixture2.executor.ExecuteStream(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", payloadS), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatClaude, Stream: true})
	if err != nil {
		return
	}
	gotErr := false
	for chunk := range stream.Chunks {
		if chunk.Err != nil {
			gotErr = true
		}
	}
	if !gotErr {
		t.Fatal("empty streamed tool turn must end with an error, not a silent end_turn")
	}
}

func webMsg(role, text string) clientchatgptweb.ConversationMessage {
	return clientchatgptweb.ConversationMessage{Author: clientchatgptweb.ConversationAuthor{Role: role}, Content: clientchatgptweb.ConversationContent{ContentType: "text", Parts: []any{text}}}
}

func TestTrimChatGPTWebConversationDropsOldestTurns(t *testing.T) {
	big := strings.Repeat("x", 10000)
	msgs := []clientchatgptweb.ConversationMessage{
		webMsg("system", "sys"),
		webMsg("user", "old-1 "+big), webMsg("assistant", "old-2 "+big),
		webMsg("user", "ask <tool_calling_protocol>p</tool_calling_protocol>"),
		webMsg("user", "[tool result of ls]:\n"+big),
	}
	out, ok := trimChatGPTWebConversation(msgs, 15000)
	if !ok {
		t.Fatal("nothing trimmed")
	}
	joined := ""
	for _, m := range out {
		joined += m.Content.Parts[0].(string) + "|"
	}
	if strings.Contains(joined, "old-1") || strings.Contains(joined, "old-2") {
		t.Fatalf("oldest turns kept: %d messages", len(out))
	}
	if !strings.Contains(joined, "sys") || !strings.Contains(joined, "<tool_calling_protocol>") || !strings.Contains(joined, "[tool result of ls]") {
		t.Fatal("system, tool protocol or last message lost")
	}
	if !strings.Contains(joined, "were omitted") {
		t.Fatal("missing omission note")
	}
	// The original slice is not modified.
	if !strings.Contains(msgs[1].Content.Parts[0].(string), "old-1") {
		t.Fatal("input mutated")
	}
}

func TestTrimChatGPTWebConversationCutsOversizedLastMessage(t *testing.T) {
	msgs := []clientchatgptweb.ConversationMessage{webMsg("user", strings.Repeat("y", 50000))}
	out, ok := trimChatGPTWebConversation(msgs, 10000)
	if !ok || chatGPTWebConversationChars(out) > 12000 || !strings.Contains(out[0].Content.Parts[0].(string), "characters omitted") {
		t.Fatalf("ok=%v chars=%d", ok, chatGPTWebConversationChars(out))
	}
}

// ChatGPT web answers 413 for a history it finds too long; the turn is retried trimmed and
// succeeds instead of reaching the client as "request too large".
func TestChatGPTWebRetriesTrimmedAfter413(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	sizes := []int{}
	fixture.client.response = func(_ int, body []byte) *http.Response {
		sizes = append(sizes, len(body))
		if len(body) > 60000 {
			return chatGPTWebHTTPResponse(http.StatusRequestEntityTooLarge, `{"detail":"too large"}`)
		}
		return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE("fits now", "message-fit", "conversation-fit"))
	}
	big := strings.Repeat("z", 20000)
	payload := []byte(`{"model":"chatgpt-web/gpt-5","messages":[` +
		`{"role":"user","content":"` + big + `"},{"role":"assistant","content":"` + big + `"},` +
		`{"role":"user","content":"` + big + `"},{"role":"assistant","content":"` + big + `"},` +
		`{"role":"user","content":"latest question"}]}`)
	resp, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", payload), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if err != nil {
		t.Fatalf("err=%v sizes=%v", err, sizes)
	}
	if ojson.GetBytes(resp.Payload, "choices.0.message.content").String() != "fits now" {
		t.Fatalf("payload=%s", resp.Payload)
	}
	if len(sizes) < 2 || sizes[len(sizes)-1] >= sizes[0] {
		t.Fatalf("request was not shrunk: sizes=%v", sizes)
	}
}

// When nothing more can be trimmed, the client gets an explicit 413 message.
func TestChatGPTWeb413AfterTrimmingHasClearMessage(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.client.response = func(int, []byte) *http.Response {
		return chatGPTWebHTTPResponse(http.StatusRequestEntityTooLarge, `{"detail":"too large"}`)
	}
	_, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"hi"}]}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if chatGPTWebErrorStatus(err) != http.StatusRequestEntityTooLarge || !strings.Contains(err.Error(), "too long") {
		t.Fatalf("err=%v", err)
	}
}
