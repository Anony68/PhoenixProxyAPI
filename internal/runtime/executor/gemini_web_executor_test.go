package executor

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	authgeminiweb "github.com/Anony68/PhoenixProxyAPI/internal/auth/geminiweb"
	clientchatgptweb "github.com/Anony68/PhoenixProxyAPI/internal/client/chatgptweb"
	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	cliproxyauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/executor"
	sdktranslator "github.com/Anony68/PhoenixProxyAPI/sdk/translator"
	"github.com/MoeForge/moego/ojson"
)

type geminiWebFake struct {
	mu       sync.Mutex
	answers  [][]string // frames per StreamGenerate call
	prompts  []string
	cookies  []string
	signedIn bool
	server   *httptest.Server
}

func geminiWebFrame(text string) string {
	inner := ojson.NewDocString(`[null,["c_1","r_1"],null,null,[["rc_1",[""]]]]`)
	_ = inner.Set("4.0.1.0", text)
	outer := ojson.NewDocString(`[["wrb.fr",null,""]]`)
	_ = outer.Set("0.2", inner.String())
	return outer.String()
}

func newGeminiWebFake(t *testing.T, answers ...[]string) (*geminiWebFake, *GeminiWebExecutor) {
	t.Helper()
	fake := &geminiWebFake{answers: answers, signedIn: true}
	fake.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		fake.cookies = append(fake.cookies, r.Header.Get("Cookie"))
		switch r.URL.Path {
		case "/app":
			if !fake.signedIn {
				_, _ = io.WriteString(w, "<html>Sign in</html>")
				return
			}
			// Current Gemini carries the xsrf token under the obfuscated key "thykhd".
			_, _ = io.WriteString(w, `<script>{"thykhd":"at-token","cfb2h":"bl","FdrFJe":"sid"}</script>`)
		case "/gen":
			raw, _ := io.ReadAll(r.Body)
			form, _ := url.ParseQuery(string(raw))
			if form.Get("at") != "at-token" {
				t.Errorf("at=%q", form.Get("at"))
			}
			fake.prompts = append(fake.prompts, ojson.Get(ojson.Get(form.Get("f.req"), "1").String(), "0.0").String())
			frames := []string{"fallback"}
			if len(fake.answers) > 0 {
				frames, fake.answers = fake.answers[0], fake.answers[1:]
			}
			_, _ = io.WriteString(w, ")]}'\n")
			for _, text := range frames {
				line := geminiWebFrame(text)
				_, _ = io.WriteString(w, "\n"+string(rune('0'+len(line)%10))+"\n"+line+"\n")
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fake.server.Close)
	e := NewGeminiWebExecutor(&config.Config{})
	e.appURL, e.generateURL = fake.server.URL+"/app", fake.server.URL+"/gen"
	e.httpClient = func(context.Context, *cliproxyauth.Auth) *http.Client { return fake.server.Client() }
	return fake, e
}

func geminiWebTestAuth(t *testing.T) *cliproxyauth.Auth {
	t.Helper()
	record, err := authgeminiweb.CreateAuthRecord(authgeminiweb.RecordInput{Cookie: "__Secure-1PSID=psid-" + t.Name() + "; __Secure-1PSIDTS=old"})
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func geminiWebOptions(format sdktranslator.Format, updates *[]*cliproxyauth.Auth) cliproxyexecutor.Options {
	return cliproxyexecutor.Options{SourceFormat: format, Metadata: map[string]any{
		cliproxyexecutor.AuthUpdateCallbackMetadataKey: func(_ context.Context, _ *cliproxyauth.Auth, updated *cliproxyauth.Auth) (*cliproxyauth.Auth, error) {
			*updates = append(*updates, updated)
			return updated, nil
		},
	}}
}

func TestGeminiWebExecuteChatStripsRotatingCookie(t *testing.T) {
	fake, e := newGeminiWebFake(t, []string{"Hel", "Hello"})
	var updates []*cliproxyauth.Auth
	resp, err := e.Execute(context.Background(), geminiWebTestAuth(t), cliproxyexecutor.Request{Model: "gemini-web/gemini-3-pro", Payload: []byte(`{"model":"gemini-web/gemini-3-pro","messages":[{"role":"user","content":"hi"}]}`)}, geminiWebOptions(sdktranslator.FormatOpenAI, &updates))
	if err != nil {
		t.Fatal(err)
	}
	if got := ojson.GetBytes(resp.Payload, "choices.0.message.content").String(); got != "Hello" {
		t.Fatalf("payload=%s", resp.Payload)
	}
	if ojson.GetBytes(resp.Payload, "model").String() != "gemini-web/gemini-3-pro" || ojson.GetBytes(resp.Payload, "usage.completion_tokens").Int() == 0 {
		t.Fatalf("payload=%s", resp.Payload)
	}
	if len(fake.prompts) != 1 || fake.prompts[0] != "hi" {
		t.Fatalf("prompts=%q", fake.prompts)
	}
	// Both the /app and /gen requests carry __Secure-1PSID but never the stale rotating cookie.
	for i, c := range fake.cookies {
		if !strings.Contains(c, "__Secure-1PSID=psid-") {
			t.Fatalf("request %d missing __Secure-1PSID", i)
		}
		if strings.Contains(c, "__Secure-1PSIDTS") {
			t.Fatalf("request %d sent the stale rotating cookie: %q", i, c)
		}
	}
	if len(updates) != 0 {
		t.Fatalf("gemini-web must not rewrite the credential on a turn: %d updates", len(updates))
	}
}

func TestGeminiWebStreamChatEmitsDeltas(t *testing.T) {
	_, e := newGeminiWebFake(t, []string{"Hel", "Hello", "Hello world"})
	var updates []*cliproxyauth.Auth
	stream, err := e.ExecuteStream(context.Background(), geminiWebTestAuth(t), cliproxyexecutor.Request{Model: "gemini-web/gemini-3-flash", Payload: []byte(`{"messages":[{"role":"user","content":"hi"}],"stream":true}`)}, geminiWebOptions(sdktranslator.FormatOpenAI, &updates))
	if err != nil {
		t.Fatal(err)
	}
	var deltas []string
	finish := ""
	for chunk := range stream.Chunks {
		if chunk.Err != nil {
			t.Fatal(chunk.Err)
		}
		if d := ojson.GetBytes(chunk.Payload, "choices.0.delta.content").String(); d != "" {
			deltas = append(deltas, d)
		}
		if f := ojson.GetBytes(chunk.Payload, "choices.0.finish_reason").String(); f != "" {
			finish = f
		}
	}
	if strings.Join(deltas, "|") != "Hel|lo| world" || finish != "stop" {
		t.Fatalf("deltas=%q finish=%q", deltas, finish)
	}
}

func TestGeminiWebResponsesStreamCompletes(t *testing.T) {
	_, e := newGeminiWebFake(t, []string{"Answer"})
	var updates []*cliproxyauth.Auth
	stream, err := e.ExecuteStream(context.Background(), geminiWebTestAuth(t), cliproxyexecutor.Request{Model: "gemini-web/gemini-3-pro", Payload: []byte(`{"input":"hi","stream":true}`)}, geminiWebOptions(sdktranslator.FormatOpenAIResponse, &updates))
	if err != nil {
		t.Fatal(err)
	}
	completed := ""
	for chunk := range stream.Chunks {
		if chunk.Err != nil {
			t.Fatal(chunk.Err)
		}
		if ojson.GetBytes(chunk.Payload, "type").String() == "response.completed" {
			completed = ojson.GetBytes(chunk.Payload, "response.output.0.content.0.text").String()
		}
	}
	if completed != "Answer" {
		t.Fatalf("completed text=%q", completed)
	}
}

func TestGeminiWebResponsesRejectsPreviousResponseID(t *testing.T) {
	_, e := newGeminiWebFake(t)
	_, err := e.Execute(context.Background(), geminiWebTestAuth(t), cliproxyexecutor.Request{Model: "gemini-web/gemini-3-pro", Payload: []byte(`{"input":"hi","previous_response_id":"resp_1"}`)}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse})
	if chatGPTWebErrorStatus(err) != http.StatusBadRequest {
		t.Fatalf("err=%v", err)
	}
}

const geminiWebToolPayload = `{"messages":[{"role":"user","content":"list files"}],"tools":[{"type":"function","function":{"name":"ls","description":"List","parameters":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}}}]}`

// A refusal gets one stateless retry carrying the correction; the second answer's tool call wins.
func TestGeminiWebToolCallRetriesRefusal(t *testing.T) {
	fake, e := newGeminiWebFake(t,
		[]string{"I can't access your files."},
		[]string{`<tool_call>{"name":"ls","arguments":{"path":"."}}</tool_call>`},
	)
	var updates []*cliproxyauth.Auth
	resp, err := e.Execute(context.Background(), geminiWebTestAuth(t), cliproxyexecutor.Request{Model: "gemini-web/gemini-3-pro", Payload: []byte(geminiWebToolPayload)}, geminiWebOptions(sdktranslator.FormatOpenAI, &updates))
	if err != nil {
		t.Fatal(err)
	}
	if ojson.GetBytes(resp.Payload, "choices.0.message.tool_calls.0.function.name").String() != "ls" || ojson.GetBytes(resp.Payload, "choices.0.finish_reason").String() != "tool_calls" {
		t.Fatalf("payload=%s", resp.Payload)
	}
	if len(fake.prompts) != 2 || !strings.Contains(fake.prompts[0], "<tool_calling_protocol>") || !strings.Contains(fake.prompts[1], "SYSTEM OVERRIDE") {
		t.Fatalf("prompts=%q", fake.prompts)
	}
}

func TestGeminiWebToolStreamEmitsToolCalls(t *testing.T) {
	_, e := newGeminiWebFake(t, []string{`<tool_call>{"name":"ls","arguments":{"path":"/"}}</tool_call>`})
	var updates []*cliproxyauth.Auth
	stream, err := e.ExecuteStream(context.Background(), geminiWebTestAuth(t), cliproxyexecutor.Request{Model: "gemini-web/gemini-3-pro", Payload: []byte(geminiWebToolPayload)}, geminiWebOptions(sdktranslator.FormatOpenAI, &updates))
	if err != nil {
		t.Fatal(err)
	}
	name, finish := "", ""
	for chunk := range stream.Chunks {
		if chunk.Err != nil {
			t.Fatal(chunk.Err)
		}
		if strings.Contains(string(chunk.Payload), "<tool_call>") {
			t.Fatalf("raw tool protocol leaked: %s", chunk.Payload)
		}
		if n := ojson.GetBytes(chunk.Payload, "choices.0.delta.tool_calls.0.function.name").String(); n != "" {
			name = n
		}
		if f := ojson.GetBytes(chunk.Payload, "choices.0.finish_reason").String(); f != "" {
			finish = f
		}
	}
	if name != "ls" || finish != "tool_calls" {
		t.Fatalf("name=%q finish=%q", name, finish)
	}
}

// Payload rules are the last change to the business payload on the first turn and on every
// tool retry; framing into f.req follows them unchanged.
func TestGeminiWebPayloadConfigIsFinalBarrier(t *testing.T) {
	fake, e := newGeminiWebFake(t, []string{"no tool here"}, []string{`<tool_call>{"name":"ls","arguments":{"path":"."}}</tool_call>`})
	e.cfg = &config.Config{Payload: config.PayloadConfig{
		Override: []config.PayloadRule{{Models: []config.PayloadModelRule{{Name: "*"}}, Params: map[string]any{"prompt": "operator prompt"}}},
	}}
	payload := strings.Replace(geminiWebToolPayload, `"tools"`, `"tool_choice":"required","tools"`, 1)
	if _, err := e.Execute(context.Background(), geminiWebTestAuth(t), cliproxyexecutor.Request{Model: "gemini-web/gemini-3-pro", Payload: []byte(payload)}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI}); err != nil {
		t.Fatal(err)
	}
	if len(fake.prompts) != 2 || fake.prompts[0] != "operator prompt" || fake.prompts[1] != "operator prompt" {
		t.Fatalf("prompts=%q", fake.prompts)
	}
}

func TestGeminiWebSignedOutIsCredentialError(t *testing.T) {
	fake, e := newGeminiWebFake(t)
	fake.signedIn = false
	_, err := e.Execute(context.Background(), geminiWebTestAuth(t), cliproxyexecutor.Request{Model: "gemini-web/gemini-3-pro", Payload: []byte(`{"messages":[{"role":"user","content":"hi"}]}`)}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	se, ok := err.(statusErr)
	if !ok || se.code != http.StatusUnauthorized || !se.credentialScoped {
		t.Fatalf("err=%#v", err)
	}
	if len(fake.prompts) != 0 {
		t.Fatal("no prompt may be sent without a session")
	}
}

// Refresh is a no-op: it returns the record unchanged and makes no upstream call.
func TestGeminiWebRefreshIsNoOp(t *testing.T) {
	fake, e := newGeminiWebFake(t)
	record := geminiWebTestAuth(t)
	updated, err := e.Refresh(context.Background(), record)
	if err != nil || updated != record {
		t.Fatalf("updated=%v err=%v", updated, err)
	}
	if len(fake.cookies) != 0 {
		t.Fatal("refresh must not call upstream")
	}
}

func TestGeminiWebPromptFlattensHistory(t *testing.T) {
	msg := func(role, text string) clientchatgptweb.ConversationMessage {
		return clientchatgptweb.ConversationMessage{Author: clientchatgptweb.ConversationAuthor{Role: role}, Content: clientchatgptweb.ConversationContent{Parts: []any{text}}}
	}
	if got := geminiWebPrompt([]clientchatgptweb.ConversationMessage{msg("user", "only")}); got != "only" {
		t.Fatalf("single turn=%q", got)
	}
	got := geminiWebPrompt([]clientchatgptweb.ConversationMessage{msg("system", "be brief"), msg("user", "I am in Berlin"), msg("assistant", "Noted."), msg("user", "What to wear?")})
	want := "System:\nbe brief\n\nPrevious conversation:\nUser: I am in Berlin\n\nAssistant: Noted.\n\nCurrent user message:\nWhat to wear?"
	if got != want {
		t.Fatalf("prompt=%q", got)
	}
}

// A Claude-format client is served by translating the OpenAI output to Claude, not rejected.
func TestGeminiWebClaudeClientNonStream(t *testing.T) {
	_, e := newGeminiWebFake(t, []string{"Hello there"})
	var updates []*cliproxyauth.Auth
	payload := []byte(`{"model":"gemini-web/gemini-3-pro","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`)
	resp, err := e.Execute(context.Background(), geminiWebTestAuth(t), cliproxyexecutor.Request{Model: "gemini-web/gemini-3-pro", Payload: payload}, geminiWebOptions(sdktranslator.FormatClaude, &updates))
	if err != nil {
		t.Fatal(err)
	}
	// Claude message shape: type=message, content[0].text carries the answer.
	if ojson.GetBytes(resp.Payload, "type").String() != "message" || ojson.GetBytes(resp.Payload, "content.0.text").String() != "Hello there" {
		t.Fatalf("not Claude format: %s", resp.Payload)
	}
	if ojson.GetBytes(resp.Payload, "choices").Exists() {
		t.Fatalf("OpenAI fields leaked: %s", resp.Payload)
	}
}

func TestGeminiWebClaudeClientStream(t *testing.T) {
	_, e := newGeminiWebFake(t, []string{"Hi", "Hi there"})
	var updates []*cliproxyauth.Auth
	payload := []byte(`{"model":"gemini-web/gemini-3-pro","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	stream, err := e.ExecuteStream(context.Background(), geminiWebTestAuth(t), cliproxyexecutor.Request{Model: "gemini-web/gemini-3-pro", Payload: payload}, geminiWebOptions(sdktranslator.FormatClaude, &updates))
	if err != nil {
		t.Fatal(err)
	}
	events, text := "", ""
	for chunk := range stream.Chunks {
		if chunk.Err != nil {
			t.Fatal(chunk.Err)
		}
		if strings.Contains(string(chunk.Payload), `"choices"`) {
			t.Fatalf("OpenAI chunk leaked to Claude client: %s", chunk.Payload)
		}
		events += ojson.GetBytes(chunk.Payload, "type").String() + ","
		if d := ojson.GetBytes(chunk.Payload, "delta.text").String(); d != "" {
			text += d
		}
	}
	if !strings.Contains(events, "message_start") || !strings.Contains(events, "message_stop") || text == "" {
		t.Fatalf("not a Claude stream: events=%q text=%q", events, text)
	}
}

// An OpenAI client still gets raw OpenAI output (no translation, no regression).
func TestGeminiWebOpenAIClientUnchanged(t *testing.T) {
	_, e := newGeminiWebFake(t, []string{"ok"})
	var updates []*cliproxyauth.Auth
	resp, err := e.Execute(context.Background(), geminiWebTestAuth(t), cliproxyexecutor.Request{Model: "gemini-web/gemini-3-pro", Payload: []byte(`{"messages":[{"role":"user","content":"hi"}]}`)}, geminiWebOptions(sdktranslator.FormatOpenAI, &updates))
	if err != nil {
		t.Fatal(err)
	}
	if ojson.GetBytes(resp.Payload, "object").String() != "chat.completion" {
		t.Fatalf("expected OpenAI chat.completion: %s", resp.Payload)
	}
}

// Agent clients send tool schemas with keywords the local validator does not know (prefixItems).
// The request must run; the tool call is accepted when its arguments are a JSON object.
func TestGeminiWebToolSchemaWithPrefixItemsIsAccepted(t *testing.T) {
	_, e := newGeminiWebFake(t, []string{`<tool_call>{"name":"pick","arguments":{"pair":["a",1]}}</tool_call>`})
	payload := []byte(`{"messages":[{"role":"user","content":"go"}],"tools":[{"type":"function","function":{"name":"pick","parameters":{"type":"object","properties":{"pair":{"type":"array","prefixItems":[{"type":"string"},{"type":"number"}]}}}}}]}`)
	resp, err := e.Execute(context.Background(), geminiWebTestAuth(t), cliproxyexecutor.Request{Model: "gemini-web/gemini-3-pro", Payload: payload}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if err != nil {
		t.Fatal(err)
	}
	if ojson.GetBytes(resp.Payload, "choices.0.message.tool_calls.0.function.name").String() != "pick" {
		t.Fatalf("payload=%s", resp.Payload)
	}
}

func TestRelaxToolSchemasKeepsKnownSchemas(t *testing.T) {
	schemas := map[string]string{
		"ok":  `{"type":"object","properties":{"a":{"type":"string"}}}`,
		"bad": `{"type":"object","properties":{"p":{"type":"array","prefixItems":[{"type":"string"}]}}}`,
	}
	relaxChatGPTWebToolSchemas(schemas)
	if schemas["ok"] == "" || schemas["bad"] != "" {
		t.Fatalf("schemas=%v", schemas)
	}
	if _, known := schemas["bad"]; !known {
		t.Fatal("relaxed tool must stay callable")
	}
}

// A response_format schema with an unsupported keyword is still rejected: structured output is a
// contract the local validator must be able to check.
func TestGeminiWebResponseSchemaStillStrict(t *testing.T) {
	_, e := newGeminiWebFake(t)
	payload := []byte(`{"messages":[{"role":"user","content":"go"}],"response_format":{"type":"json_schema","json_schema":{"name":"x","schema":{"type":"array","prefixItems":[{"type":"string"}]}}}}`)
	_, err := e.Execute(context.Background(), geminiWebTestAuth(t), cliproxyexecutor.Request{Model: "gemini-web/gemini-3-pro", Payload: payload}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if chatGPTWebErrorStatus(err) != http.StatusBadRequest {
		t.Fatalf("err=%v", err)
	}
}

const geminiAdsAnswer = "Sure. First, I'll need your permission to turn on the Google Ads app."

// Gemini answering with its own app extension is retried with the Gemini correction.
func TestGeminiWebAppExtensionAnswerIsRetried(t *testing.T) {
	fake, e := newGeminiWebFake(t, []string{geminiAdsAnswer}, []string{`<tool_call>{"name":"ls","arguments":{"path":"."}}</tool_call>`})
	resp, err := e.Execute(context.Background(), geminiWebTestAuth(t), cliproxyexecutor.Request{Model: "gemini-web/gemini-3-pro", Payload: []byte(geminiWebToolPayload)}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if err != nil {
		t.Fatal(err)
	}
	if ojson.GetBytes(resp.Payload, "choices.0.message.tool_calls.0.function.name").String() != "ls" {
		t.Fatalf("payload=%s", resp.Payload)
	}
	if len(fake.prompts) != 2 || !strings.Contains(fake.prompts[0], "Gemini apps and extensions") || !strings.Contains(fake.prompts[1], "Gemini apps (Google Ads") {
		t.Fatalf("prompts=%q", fake.prompts)
	}
}

// When every attempt is an app-extension answer, the client gets an error, not that text.
func TestGeminiWebAppExtensionAnswerErrorsAfterRetries(t *testing.T) {
	_, e := newGeminiWebFake(t, []string{geminiAdsAnswer}, []string{geminiAdsAnswer}, []string{geminiAdsAnswer})
	_, err := e.Execute(context.Background(), geminiWebTestAuth(t), cliproxyexecutor.Request{Model: "gemini-web/gemini-3-pro", Payload: []byte(geminiWebToolPayload)}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if chatGPTWebErrorStatus(err) != http.StatusBadGateway || !strings.Contains(err.Error(), "app extension") {
		t.Fatalf("err=%v", err)
	}
}

// Without tools the prompt is the user's text only; the no-apps rule is for tool requests.
func TestGeminiWebPlainPromptHasNoAppsRule(t *testing.T) {
	fake, e := newGeminiWebFake(t, []string{"hi"})
	if _, err := e.Execute(context.Background(), geminiWebTestAuth(t), cliproxyexecutor.Request{Model: "gemini-web/gemini-3-pro", Payload: []byte(`{"messages":[{"role":"user","content":"hello"}]}`)}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI}); err != nil {
		t.Fatal(err)
	}
	if len(fake.prompts) != 1 || fake.prompts[0] != "hello" {
		t.Fatalf("prompts=%q", fake.prompts)
	}
}

func TestGeminiWebRetriesCannedErrorAnswer(t *testing.T) {
	fake, e := newGeminiWebFake(t,
		[]string{"Sorry, something", "Sorry, something went wrong. Please try your request again."},
		[]string{"pong"},
	)
	var updates []*cliproxyauth.Auth
	payload := `{"model":"gemini-web/gemini-3-pro","messages":[{"role":"user","content":"ping"}]}`
	resp, err := e.Execute(context.Background(), geminiWebTestAuth(t), cliproxyexecutor.Request{Model: "gemini-web/gemini-3-pro", Payload: []byte(payload)}, geminiWebOptions(sdktranslator.FormatOpenAI, &updates))
	if err != nil {
		t.Fatal(err)
	}
	if got := ojson.GetBytes(resp.Payload, "choices.0.message.content").String(); got != "pong" || len(fake.prompts) != 2 {
		t.Fatalf("content=%q prompts=%d", got, len(fake.prompts))
	}
}

func TestGeminiWebCannedErrorEveryTurnIsBadGateway(t *testing.T) {
	msg := []string{"Something went wrong."}
	_, e := newGeminiWebFake(t, msg, msg, msg)
	var updates []*cliproxyauth.Auth
	payload := `{"model":"gemini-web/gemini-3-pro","messages":[{"role":"user","content":"ping"}]}`
	_, err := e.Execute(context.Background(), geminiWebTestAuth(t), cliproxyexecutor.Request{Model: "gemini-web/gemini-3-pro", Payload: []byte(payload)}, geminiWebOptions(sdktranslator.FormatOpenAI, &updates))
	if err == nil || !strings.Contains(err.Error(), "Something went wrong") {
		t.Fatalf("err = %v", err)
	}
}
