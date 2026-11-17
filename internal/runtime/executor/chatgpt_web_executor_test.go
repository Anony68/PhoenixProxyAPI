package executor

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	authchatgptweb "github.com/Anony68/PhoenixProxyAPI/internal/auth/chatgptweb"
	clientchatgptweb "github.com/Anony68/PhoenixProxyAPI/internal/client/chatgptweb"
	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	"github.com/Anony68/PhoenixProxyAPI/internal/registry"
	"github.com/Anony68/PhoenixProxyAPI/sdk/api/handlers"
	cliproxyauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/executor"
	sdktranslator "github.com/Anony68/PhoenixProxyAPI/sdk/translator"
	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
)

type chatGPTWebAuthStore struct {
	mu      sync.Mutex
	records map[string]*cliproxyauth.Auth
}

func newChatGPTWebAuthStore() *chatGPTWebAuthStore {
	return &chatGPTWebAuthStore{records: make(map[string]*cliproxyauth.Auth)}
}

func (s *chatGPTWebAuthStore) List(context.Context) ([]*cliproxyauth.Auth, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*cliproxyauth.Auth, 0, len(s.records))
	for _, record := range s.records {
		out = append(out, record.Clone())
	}
	return out, nil
}

func (s *chatGPTWebAuthStore) Save(_ context.Context, record *cliproxyauth.Auth) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records[record.ID] = record.Clone()
	return record.ID, nil
}

func (s *chatGPTWebAuthStore) Delete(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.records, id)
	return nil
}

func (s *chatGPTWebAuthStore) get(id string) *cliproxyauth.Auth {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.records[id].Clone()
}

type fakeChatGPTWebClient struct {
	mu       sync.Mutex
	bodies   [][]byte
	response func(attempt int, body []byte) *http.Response
	cookies  []*http.Cookie
}

func (c *fakeChatGPTWebClient) Do(_ context.Context, _ string, rawURL string, _ http.Header, body []byte) (*http.Response, error) {
	if !strings.HasSuffix(rawURL, "/backend-api/f/conversation") {
		return chatGPTWebHTTPResponse(http.StatusOK, `{}`), nil
	}
	c.mu.Lock()
	attempt := len(c.bodies)
	c.bodies = append(c.bodies, bytes.Clone(body))
	c.mu.Unlock()
	if c.response != nil {
		return c.response(attempt, bytes.Clone(body)), nil
	}
	return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE("ok", "message-1", "conversation-1")), nil
}

func (c *fakeChatGPTWebClient) Cookies(string) []*http.Cookie {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]*http.Cookie(nil), c.cookies...)
}
func (c *fakeChatGPTWebClient) SetCookies(_ string, cookies []*http.Cookie) {
	c.mu.Lock()
	c.cookies = append(c.cookies, cookies...)
	c.mu.Unlock()
}
func (c *fakeChatGPTWebClient) SetProxy(string) error { return nil }
func (c *fakeChatGPTWebClient) conversationBodies() [][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([][]byte(nil), c.bodies...)
}
func chatGPTWebHTTPResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}
func chatGPTWebTestAuth() *cliproxyauth.Auth {
	return &cliproxyauth.Auth{ID: "auth-a", Provider: authchatgptweb.Provider, Metadata: map[string]any{"access_token": "access-a", "device_id": "device-a", "auth_method": authchatgptweb.MethodAccess}}
}
func chatGPTWebExecutorRequest(model string, payload []byte) cliproxyexecutor.Request {
	return cliproxyexecutor.Request{Model: model, Payload: payload}
}

type chatGPTWebExecutorFixture struct {
	executor       *ChatGPTWebExecutor
	client         *fakeChatGPTWebClient
	prepareCalls   int
	prepareRequest []clientchatgptweb.ConversationRequest
}

func newChatGPTWebExecutorFixture(cfg *config.Config) *chatGPTWebExecutorFixture {
	if cfg == nil {
		cfg = &config.Config{}
	}
	fixture := &chatGPTWebExecutorFixture{client: &fakeChatGPTWebClient{}}
	fixture.executor = NewChatGPTWebExecutor(cfg)
	fixture.executor.newClient = func(*authchatgptweb.Runtime) (clientchatgptweb.Client, error) {
		return fixture.client, nil
	}
	fixture.executor.prepareConversation = func(_ context.Context, _ clientchatgptweb.Client, req clientchatgptweb.ConversationRequest) (*clientchatgptweb.TurnState, error) {
		fixture.prepareCalls++
		if req.SessionID == "" {
			req.SessionID = "session-a"
		}
		fixture.prepareRequest = append(fixture.prepareRequest, req)
		return &clientchatgptweb.TurnState{Request: req, ConversationID: req.ConversationID, ParentMessageID: req.ParentMessageID}, nil
	}
	now := time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)
	fixture.executor.now = func() time.Time { return now }
	fixture.executor.continuations = clientchatgptweb.NewContinuationStore(fixture.executor.now)
	return fixture
}

func chatGPTWebTextSSE(text, messageID, conversationID string) string {
	doc := ojson.NewDocString(`{"id":"","conversation_id":"","model":"gpt-5","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`)
	_ = doc.Set("id", messageID)
	_ = doc.Set("conversation_id", conversationID)
	_ = doc.Set("choices.0.delta.content", text)
	finish := ojson.NewDocString(`{"id":"","conversation_id":"","model":"gpt-5","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
	_ = finish.Set("id", messageID)
	_ = finish.Set("conversation_id", conversationID)
	return "data: " + string(doc.Bytes()) + "\n\ndata: " + string(finish.Bytes()) + "\n\ndata: [DONE]\n\n"
}

func TestChatGPTWebExecutorRebuildsPayloadOnCredentialRetry(t *testing.T) {
	cfg := &config.Config{Payload: config.PayloadConfig{
		Override: []config.PayloadRule{{Models: []config.PayloadModelRule{{Name: "*"}}, Params: map[string]any{"payload-rule": "final"}}},
		Filter:   []config.PayloadFilterRule{{Models: []config.PayloadModelRule{{Name: "*"}}, Params: []string{"messages"}}},
	}}
	fixture := newChatGPTWebExecutorFixture(cfg)
	fixture.client.response = func(attempt int, _ []byte) *http.Response {
		if attempt == 0 {
			return chatGPTWebHTTPResponse(http.StatusUnauthorized, `{"error":"unauthorized"}`)
		}
		return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE("done", "message-retry", "conversation-retry"))
	}
	renewCalls := 0
	fixture.executor.renew = func(_ context.Context, record *cliproxyauth.Auth, _ authchatgptweb.BrowserFunc, _ time.Time) (*cliproxyauth.Auth, error) {
		renewCalls++
		return record.Clone(), nil
	}

	resp, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"hello"}]}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if err != nil {
		t.Fatal(err)
	}
	if renewCalls != 1 || fixture.prepareCalls != 2 {
		t.Fatalf("renew=%d prepare=%d, want one renewal and two fresh turns", renewCalls, fixture.prepareCalls)
	}
	bodies := fixture.client.conversationBodies()
	if len(bodies) != 2 {
		t.Fatalf("upstream bodies=%d, want 2", len(bodies))
	}
	for i, body := range bodies {
		if got := ojson.GetBytes(body, "payload-rule").String(); got != "final" {
			t.Fatalf("body %d lost final payload rule: %s", i, body)
		}
		if ojson.GetBytes(body, "messages").Exists() {
			t.Fatalf("body %d restored filtered messages: %s", i, body)
		}
		if got := ojson.GetBytes(body, "model").String(); got != "gpt-5" {
			t.Fatalf("body %d model=%q, want unprefixed upstream model", i, got)
		}
	}
	if got := ojson.GetBytes(resp.Payload, "model").String(); got != "chatgpt-web/gpt-5" {
		t.Fatalf("public response model=%q", got)
	}
}

func TestChatGPTWebExecutorRetryInstallsAndPersistsRenewedAuth(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.client.response = func(attempt int, _ []byte) *http.Response {
		if attempt == 0 {
			return chatGPTWebHTTPResponse(http.StatusUnauthorized, `{"error":"unauthorized"}`)
		}
		return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE("renewed", "message-renewed", "conversation-renewed"))
	}
	fixture.executor.renew = func(_ context.Context, record *cliproxyauth.Auth, _ authchatgptweb.BrowserFunc, _ time.Time) (*cliproxyauth.Auth, error) {
		updated := record.Clone()
		updated.Metadata["access_token"] = "access-renewed"
		updated.Metadata["refresh_token"] = "refresh-rotated"
		storage := &authchatgptweb.TokenStorage{}
		storage.SetMetadata(updated.Metadata)
		updated.Storage = storage
		return updated, nil
	}
	store := newChatGPTWebAuthStore()
	manager := cliproxyauth.NewManager(store, nil, nil)
	manager.RegisterExecutor(fixture.executor)
	record := chatGPTWebTestAuth()
	record.Status = cliproxyauth.StatusActive
	record.ModelStates = map[string]*cliproxyauth.ModelState{"chatgpt-web/gpt-5": {Status: cliproxyauth.StatusActive}}
	if _, err := manager.Register(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	registry.GetGlobalRegistry().RegisterClient(record.ID, authchatgptweb.Provider, []*registry.ModelInfo{{ID: "chatgpt-web/gpt-5"}})
	t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(record.ID) })
	_, err := manager.Execute(context.Background(), []string{authchatgptweb.Provider}, chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"hello"}]}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if err != nil {
		t.Fatal(err)
	}
	managed, ok := manager.GetByID(record.ID)
	if !ok {
		t.Fatal("manager lost selected auth")
	}
	if managed.Metadata["access_token"] != "access-renewed" || managed.Metadata["refresh_token"] != "refresh-rotated" {
		t.Fatalf("manager retained stale credentials: access=%v refresh=%v", managed.Metadata["access_token"], managed.Metadata["refresh_token"])
	}
	storage, ok := managed.Storage.(*authchatgptweb.TokenStorage)
	if !ok || storage.AccessToken != "access-renewed" || storage.RefreshToken != "refresh-rotated" {
		t.Fatalf("manager retained stale storage: %#v", managed.Storage)
	}
	persisted := store.get(record.ID)
	if persisted == nil || persisted.Metadata["access_token"] != "access-renewed" || persisted.Metadata["refresh_token"] != "refresh-rotated" {
		t.Fatalf("store did not receive rotated credentials: %#v", persisted)
	}
}

func TestChatGPTWebExecutor401And403PermitOneRenewal(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			fixture := newChatGPTWebExecutorFixture(nil)
			fixture.client.response = func(int, []byte) *http.Response {
				return chatGPTWebHTTPResponse(status, `{"error":"renew"}`)
			}
			renewCalls := 0
			fixture.executor.renew = func(_ context.Context, record *cliproxyauth.Auth, browser authchatgptweb.BrowserFunc, _ time.Time) (*cliproxyauth.Auth, error) {
				renewCalls++
				if browser == nil {
					t.Fatal("renewal did not receive browser function")
				}
				return record.Clone(), nil
			}
			_, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"hello"}]}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
			if err == nil {
				t.Fatal("expected exhausted renewal error")
			}
			if renewCalls != 1 || fixture.prepareCalls != 2 || len(fixture.client.conversationBodies()) != 2 {
				t.Fatalf("renew=%d prepare=%d posts=%d, want bounded single retry", renewCalls, fixture.prepareCalls, len(fixture.client.conversationBodies()))
			}
		})
	}
}

func TestChatGPTWebExecutorRenewsPrepare401And403(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			fixture := newChatGPTWebExecutorFixture(nil)
			prepare := fixture.executor.prepareConversation
			prepareAttempts := 0
			fixture.executor.prepareConversation = func(ctx context.Context, client clientchatgptweb.Client, req clientchatgptweb.ConversationRequest) (*clientchatgptweb.TurnState, error) {
				prepareAttempts++
				if prepareAttempts == 1 {
					return nil, statusErr{code: status, msg: "prepare rejected"}
				}
				return prepare(ctx, client, req)
			}
			renewCalls := 0
			fixture.executor.renew = func(_ context.Context, record *cliproxyauth.Auth, _ authchatgptweb.BrowserFunc, _ time.Time) (*cliproxyauth.Auth, error) {
				renewCalls++
				return record.Clone(), nil
			}
			resp, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"hello"}]}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
			if err != nil {
				t.Fatal(err)
			}
			if renewCalls != 1 || prepareAttempts != 2 || len(fixture.client.conversationBodies()) != 1 {
				t.Fatalf("renew=%d prepare=%d posts=%d", renewCalls, prepareAttempts, len(fixture.client.conversationBodies()))
			}
			if got := ojson.GetBytes(resp.Payload, "choices.0.message.content").String(); got != "ok" {
				t.Fatalf("content=%q", got)
			}
		})
	}
}

func TestChatGPTWebExecutorMissingContinuation(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	req := chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","previous_response_id":"resp_missing","input":"next"}`))
	_, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), req, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse})
	if err == nil {
		t.Fatal("expected missing continuation error")
	}
	status, ok := err.(interface{ StatusCode() int })
	if !ok || status.StatusCode() != http.StatusNotFound {
		t.Fatalf("error=%T %v, want status 404", err, err)
	}
	if !strings.Contains(err.Error(), "previous_response_not_found") {
		t.Fatalf("error=%v, want previous_response_not_found", err)
	}
	if scoped, ok := err.(interface{ IsCredentialScoped() bool }); ok && scoped.IsCredentialScoped() {
		t.Fatal("missing continuation must remain request-scoped")
	}
	if fixture.prepareCalls != 0 || len(fixture.client.conversationBodies()) != 0 {
		t.Fatal("missing continuation silently started a new conversation")
	}
}

func TestChatGPTWebMissingContinuationHTTPResponse(t *testing.T) {
	err := chatGPTWebMissingContinuationError()
	msg := handlers.ExecutionErrorMessage(err)
	if msg == nil || msg.StatusCode != http.StatusNotFound {
		t.Fatalf("error message=%#v, want HTTP 404", msg)
	}
	recorder := httptest.NewRecorder()
	ginCtx, _ := gin.CreateTestContext(recorder)
	(&handlers.BaseAPIHandler{}).WriteErrorResponse(ginCtx, msg)
	want := `{"error":{"message":"Unknown previous_response_id","type":"invalid_request_error","code":"previous_response_not_found","param":"previous_response_id"}}`
	if recorder.Code != http.StatusNotFound || recorder.Body.String() != want {
		t.Fatalf("status=%d body=%s, want 404 %s", recorder.Code, recorder.Body.String(), want)
	}
}

func TestChatGPTWebExecutorRetriesSandboxRefusal(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.client.response = func(attempt int, _ []byte) *http.Response {
		if attempt == 0 {
			return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE("I cannot access /mnt/data in this container", "message-refusal", "conversation-refusal"))
		}
		return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE(`<tool_call>{"name":"list_files","arguments":{}}</tool_call>`, "message-tool", "conversation-refusal"))
	}
	payload := []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"list files"}],"tools":[{"type":"function","function":{"name":"list_files","parameters":{"type":"object"}}}]}`)
	resp, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", payload), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if err != nil {
		t.Fatal(err)
	}
	bodies := fixture.client.conversationBodies()
	if len(bodies) != 2 {
		t.Fatalf("posts=%d, want one refusal retry", len(bodies))
	}
	if !bytes.Contains(bodies[1], []byte("SYSTEM OVERRIDE")) {
		t.Fatalf("retry did not include Aurora refusal instruction: %s", bodies[1])
	}
	if got := ojson.GetBytes(bodies[1], "conversation_id").String(); got != "conversation-refusal" {
		t.Fatalf("retry conversation_id=%q", got)
	}
	if got := ojson.GetBytes(bodies[1], "parent_message_id").String(); got != "message-refusal" {
		t.Fatalf("retry parent_message_id=%q", got)
	}
	if got := ojson.GetBytes(resp.Payload, "choices.0.message.tool_calls.0.function.name").String(); got != "list_files" {
		t.Fatalf("tool call name=%q; response=%s", got, resp.Payload)
	}
}

func chatGPTWebRepeatedDeltaSSE() string {
	chunk := ojson.NewDocString(`{"id":"message-repeat","conversation_id":"conversation-repeat","choices":[{"index":0,"delta":{"role":"assistant","content":"ha"},"finish_reason":null}]}`)
	finish := ojson.NewDocString(`{"id":"message-repeat","conversation_id":"conversation-repeat","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
	return "data: " + string(chunk.Bytes()) + "\n\ndata: " + string(chunk.Bytes()) + "\n\ndata: " + string(finish.Bytes()) + "\n\ndata: [DONE]\n\n"
}

func TestChatGPTWebExecutorRepeatedDirectDeltas(t *testing.T) {
	t.Run("non-streaming", func(t *testing.T) {
		fixture := newChatGPTWebExecutorFixture(nil)
		fixture.client.response = func(int, []byte) *http.Response {
			return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebRepeatedDeltaSSE())
		}
		resp, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"hello"}]}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
		if err != nil {
			t.Fatal(err)
		}
		if got := ojson.GetBytes(resp.Payload, "choices.0.message.content").String(); got != "haha" {
			t.Fatalf("content=%q, want repeated deltas preserved", got)
		}
	})
	t.Run("streaming", func(t *testing.T) {
		fixture := newChatGPTWebExecutorFixture(nil)
		fixture.client.response = func(int, []byte) *http.Response {
			return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebRepeatedDeltaSSE())
		}
		result, err := fixture.executor.ExecuteStream(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","stream":true,"messages":[{"role":"user","content":"hello"}]}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI, Stream: true})
		if err != nil {
			t.Fatal(err)
		}
		var text strings.Builder
		for chunk := range result.Chunks {
			if chunk.Err != nil {
				t.Fatal(chunk.Err)
			}
			text.WriteString(ojson.GetBytes(chunk.Payload, "choices.0.delta.content").String())
		}
		if got := text.String(); got != "haha" {
			t.Fatalf("streamed content=%q, want repeated deltas preserved", got)
		}
	})
}

func TestChatGPTWebExecutorRejectsInvalidOrTruncatedSSE(t *testing.T) {
	validDelta := ojson.NewDocString(`{"id":"message-partial","conversation_id":"conversation-partial","choices":[{"index":0,"delta":{"content":"partial"},"finish_reason":null}]}`)
	cases := map[string]string{
		"empty":                  "",
		"truncated frame":        "data: {\"choices\":[\n\n",
		"missing terminal event": "data: " + string(validDelta.Bytes()) + "\n\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			t.Run("non-streaming", func(t *testing.T) {
				fixture := newChatGPTWebExecutorFixture(nil)
				fixture.client.response = func(int, []byte) *http.Response {
					return chatGPTWebHTTPResponse(http.StatusOK, body)
				}
				_, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"hello"}]}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
				if err == nil {
					t.Fatal("invalid upstream SSE was converted into a successful response")
				}
			})
			t.Run("streaming", func(t *testing.T) {
				fixture := newChatGPTWebExecutorFixture(nil)
				fixture.client.response = func(int, []byte) *http.Response {
					return chatGPTWebHTTPResponse(http.StatusOK, body)
				}
				result, err := fixture.executor.ExecuteStream(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","stream":true,"messages":[{"role":"user","content":"hello"}]}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI, Stream: true})
				if err != nil {
					t.Fatal(err)
				}
				gotError := false
				for chunk := range result.Chunks {
					if chunk.Err != nil {
						gotError = true
					}
				}
				if !gotError {
					t.Fatal("invalid upstream SSE closed without a terminal error")
				}
			})
		})
	}
}

func TestChatGPTWebExecutorAllowsIgnorableSSEFrames(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.client.response = func(int, []byte) *http.Response {
		return chatGPTWebHTTPResponse(http.StatusOK, ": keepalive\n\nevent: ping\ndata: {\"event\":\"ping\"}\n\n"+chatGPTWebTextSSE("ok", "message-ping", "conversation-ping"))
	}
	resp, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"hello"}]}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if err != nil {
		t.Fatal(err)
	}
	if got := ojson.GetBytes(resp.Payload, "choices.0.message.content").String(); got != "ok" {
		t.Fatalf("content=%q", got)
	}
}

func TestChatGPTWebExecutorLegacyPatchStream(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.client.response = func(int, []byte) *http.Response {
		body := `data: {"v":{"conversation_id":"conversation-legacy","message":{"id":"message-legacy","author":{"role":"assistant"},"recipient":"all","content":{"content_type":"text","parts":["Hel"]},"metadata":{"message_type":"next"}}}}` + "\n\n" +
			`data: {"p":"/message/content/parts/0","o":"append","v":"lo"}` + "\n\n" +
			`data: {"p":"/message/end_turn","o":"set","v":true}` + "\n\n" +
			"data: [DONE]\n\n"
		return chatGPTWebHTTPResponse(http.StatusOK, body)
	}
	resp, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"hello"}]}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if err != nil {
		t.Fatal(err)
	}
	if got := ojson.GetBytes(resp.Payload, "choices.0.message.content").String(); got != "Hello" {
		t.Fatalf("legacy patch content=%q; response=%s", got, resp.Payload)
	}
}

func chatGPTWebToolAttemptSSE(reasoning, text, messageID string) string {
	var body strings.Builder
	if reasoning != "" {
		doc := ojson.NewDocString(`{"id":"","conversation_id":"conversation-tool-attempt","choices":[{"index":0,"delta":{"channel":"analysis","content":""},"finish_reason":null}]}`)
		_ = doc.Set("id", messageID)
		_ = doc.Set("choices.0.delta.content", reasoning)
		body.WriteString("data: " + string(doc.Bytes()) + "\n\n")
	}
	textDoc := ojson.NewDocString(`{"id":"","conversation_id":"conversation-tool-attempt","choices":[{"index":0,"delta":{"channel":"final","content":""},"finish_reason":null}]}`)
	_ = textDoc.Set("id", messageID)
	_ = textDoc.Set("choices.0.delta.content", text)
	body.WriteString("data: " + string(textDoc.Bytes()) + "\n\n")
	finish := ojson.NewDocString(`{"id":"","conversation_id":"conversation-tool-attempt","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
	_ = finish.Set("id", messageID)
	body.WriteString("data: " + string(finish.Bytes()) + "\n\ndata: [DONE]\n\n")
	return body.String()
}

func TestChatGPTWebExecutorResponsesToolReasoningCompletionCoherent(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.client.response = func(int, []byte) *http.Response {
		return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebToolAttemptSSE("tool reasoning", `<tool_call>{"name":"list_files","arguments":{}}</tool_call>`, "message-tool-responses"))
	}
	payload := []byte(`{"model":"chatgpt-web/gpt-5","stream":true,"input":"list files","tools":[{"type":"function","name":"list_files","parameters":{"type":"object"}}]}`)
	result, err := fixture.executor.ExecuteStream(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", payload), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse, Stream: true})
	if err != nil {
		t.Fatal(err)
	}
	var reasoningID string
	var reasoningIndex int64 = -1
	var completed []byte
	for chunk := range result.Chunks {
		if chunk.Err != nil {
			t.Fatal(chunk.Err)
		}
		switch ojson.GetBytes(chunk.Payload, "type").String() {
		case "response.reasoning_text.delta":
			reasoningID = ojson.GetBytes(chunk.Payload, "item_id").String()
			reasoningIndex = ojson.GetBytes(chunk.Payload, "output_index").Int()
		case "response.completed":
			completed = bytes.Clone(chunk.Payload)
		}
	}
	output := ojson.GetBytes(completed, "response.output").Array()
	foundToolCall := false
	foundReasoning := false
	for i, item := range output {
		if item.Get("type").String() == "function_call" && item.Get("name").String() == "list_files" {
			foundToolCall = true
		}
		if reasoningID != "" && int64(i) == reasoningIndex && item.Get("type").String() == "reasoning" && item.Get("id").String() == reasoningID {
			foundReasoning = true
		}
	}
	if !foundToolCall {
		t.Fatalf("terminal function_call missing: %s", completed)
	}
	if reasoningID != "" && !foundReasoning {
		t.Fatalf("reasoning delta %q at index %d is orphaned by completion: %s", reasoningID, reasoningIndex, completed)
	}
}

func TestChatGPTWebExecutorResponsesRefusalRetryDoesNotLeakReasoning(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.client.response = func(attempt int, _ []byte) *http.Response {
		if attempt == 0 {
			return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebToolAttemptSSE("abandoned reasoning", "I cannot access /mnt/data", "message-refused-responses"))
		}
		return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebToolAttemptSSE("", "accepted", "message-accepted-responses"))
	}
	payload := []byte(`{"model":"chatgpt-web/gpt-5","stream":true,"input":"list files","tools":[{"type":"function","name":"list_files","parameters":{"type":"object"}}]}`)
	result, err := fixture.executor.ExecuteStream(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", payload), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse, Stream: true})
	if err != nil {
		t.Fatal(err)
	}
	var reasoningEvents, textEvents int
	var textID string
	var textIndex int64 = -1
	var completed []byte
	for chunk := range result.Chunks {
		if chunk.Err != nil {
			t.Fatal(chunk.Err)
		}
		switch ojson.GetBytes(chunk.Payload, "type").String() {
		case "response.reasoning_text.delta":
			reasoningEvents++
		case "response.output_text.delta":
			textEvents++
			textID = ojson.GetBytes(chunk.Payload, "item_id").String()
			textIndex = ojson.GetBytes(chunk.Payload, "output_index").Int()
		case "response.completed":
			completed = bytes.Clone(chunk.Payload)
		}
	}
	if reasoningEvents != 0 {
		t.Fatalf("refused attempt leaked %d reasoning events", reasoningEvents)
	}
	if textEvents != 1 || textIndex != 0 {
		t.Fatalf("accepted text events=%d index=%d, want one event at index 0", textEvents, textIndex)
	}
	if got := ojson.GetBytes(completed, "response.output.0.type").String(); got != "message" {
		t.Fatalf("completion output 0 type=%q; payload=%s", got, completed)
	}
	if got := ojson.GetBytes(completed, "response.output.0.id").String(); got != textID {
		t.Fatalf("accepted text ID=%q completion ID=%q", textID, got)
	}
	if got := ojson.GetBytes(completed, "response.output_text").String(); got != "accepted" {
		t.Fatalf("completion output_text=%q", got)
	}
	if len(fixture.client.conversationBodies()) != 2 {
		t.Fatalf("posts=%d, want one refused attempt and one accepted attempt", len(fixture.client.conversationBodies()))
	}
}

func TestChatGPTWebExecutorToolStreamReturnsBeforeUpstreamEOF(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	reader, writer := io.Pipe()
	fixture.client.response = func(int, []byte) *http.Response {
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: reader}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	waitCtx, waitCancel := context.WithTimeout(ctx, 2*time.Second)
	defer waitCancel()
	type streamResponse struct {
		result *cliproxyexecutor.StreamResult
		err    error
	}
	opened := make(chan streamResponse, 1)
	payload := []byte(`{"model":"chatgpt-web/gpt-5","stream":true,"messages":[{"role":"user","content":"list files"}],"tools":[{"type":"function","function":{"name":"list_files","parameters":{"type":"object"}}}]}`)
	go func() {
		result, err := fixture.executor.ExecuteStream(ctx, chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", payload), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI, Stream: true})
		opened <- streamResponse{result: result, err: err}
	}()
	var result *cliproxyexecutor.StreamResult
	select {
	case response := <-opened:
		if response.err != nil {
			t.Fatal(response.err)
		}
		result = response.result
	case <-waitCtx.Done():
		_ = writer.Close()
		t.Fatal("tool ExecuteStream did not return while upstream remained open")
	}

	finish := make(chan struct{})
	var finishOnce sync.Once
	finishUpstream := func() { finishOnce.Do(func() { close(finish) }) }
	defer finishUpstream()
	defer writer.Close()
	go func() {
		reasoning := ojson.NewDocString(`{"id":"message-tool-reasoning","conversation_id":"conversation-tool-stream","choices":[{"index":0,"delta":{"channel":"analysis","content":"think"},"finish_reason":null}]}`)
		_, _ = writer.Write([]byte("data: " + string(reasoning.Bytes()) + "\n\n"))
		<-finish
		text := ojson.NewDocString(`{"id":"message-tool-stream","conversation_id":"conversation-tool-stream","choices":[{"index":0,"delta":{"channel":"final","content":"<tool_call>{\"name\":\"list_files\",\"arguments\":{}}</tool_call>"},"finish_reason":null}]}`)
		_, _ = writer.Write([]byte("data: " + string(text.Bytes()) + "\n\n"))
		terminal := ojson.NewDocString(`{"id":"message-tool-stream","conversation_id":"conversation-tool-stream","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
		_, _ = writer.Write([]byte("data: " + string(terminal.Bytes()) + "\n\ndata: [DONE]\n\n"))
		_ = writer.Close()
	}()

	// Returning above while the writer is still blocked proves ExecuteStream did
	// not buffer the whole turn. Content is emitted only after classification.
	finishUpstream()
	gotReasoning := false
	gotToolCall := false
	for chunk := range result.Chunks {
		if chunk.Err != nil {
			t.Fatal(chunk.Err)
		}
		if ojson.GetBytes(chunk.Payload, "choices.0.delta.reasoning_content").String() == "think" {
			gotReasoning = true
		}
		if ojson.GetBytes(chunk.Payload, "choices.0.delta.tool_calls.0.function.name").String() == "list_files" {
			gotToolCall = true
		}
	}
	if !gotReasoning {
		t.Fatal("accepted tool stream did not emit its reasoning")
	}
	if !gotToolCall {
		t.Fatal("tool stream did not emit the parsed tool call")
	}
}

func TestChatGPTWebExecutorStreamEmitsBeforeUpstreamEOF(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	reader, writer := io.Pipe()
	finish := make(chan struct{})
	fixture.client.response = func(int, []byte) *http.Response {
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: reader}
	}
	go func() {
		doc := ojson.NewDocString(`{"id":"message-stream","conversation_id":"conversation-stream","choices":[{"index":0,"delta":{"role":"assistant","content":"first"},"finish_reason":null}]}`)
		_, _ = writer.Write([]byte("data: " + string(doc.Bytes()) + "\n\n"))
		<-finish
		_, _ = writer.Write([]byte("data: [DONE]\n\n"))
		_ = writer.Close()
	}()
	defer writer.Close()

	result, err := fixture.executor.ExecuteStream(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","stream":true,"messages":[{"role":"user","content":"hello"}]}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI, Stream: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for {
		select {
		case chunk, ok := <-result.Chunks:
			if !ok {
				t.Fatal("stream closed before first content delta")
			}
			if chunk.Err != nil {
				t.Fatal(chunk.Err)
			}
			if got := ojson.GetBytes(chunk.Payload, "choices.0.delta.content").String(); got == "first" {
				close(finish)
				return
			}
		case <-ctx.Done():
			t.Fatal("timed out waiting for incremental delta before upstream EOF")
		}
	}
}

func TestChatGPTWebExecutorContinuationRestoresStateAndToolNames(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.client.response = func(attempt int, _ []byte) *http.Response {
		if attempt == 0 {
			return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE(`<tool_call>{"name":"lookup","arguments":{}}</tool_call>`, "message-first", "conversation-first"))
		}
		return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE("continued", "message-second", "conversation-first"))
	}
	firstPayload := []byte(`{"model":"chatgpt-web/gpt-5","input":"look up","tools":[{"type":"function","name":"lookup","description":"lookup","parameters":{"type":"object"}}]}`)
	first, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", firstPayload), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse})
	if err != nil {
		t.Fatal(err)
	}
	responseID := ojson.GetBytes(first.Payload, "id").String()
	callID := ojson.GetBytes(first.Payload, "output.0.call_id").String()
	if responseID == "" || callID == "" {
		t.Fatalf("first response lacks continuation IDs: %s", first.Payload)
	}
	secondPayload := []byte(`{"model":"chatgpt-web/gpt-5","previous_response_id":"` + responseID + `","input":[{"type":"function_call_output","call_id":"` + callID + `","output":"found"}]}`)
	second, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", secondPayload), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse})
	if err != nil {
		t.Fatal(err)
	}
	bodies := fixture.client.conversationBodies()
	if len(bodies) != 2 {
		t.Fatalf("posts=%d", len(bodies))
	}
	if got := ojson.GetBytes(bodies[1], "conversation_id").String(); got != "conversation-first" {
		t.Fatalf("continuation conversation_id=%q", got)
	}
	if got := ojson.GetBytes(bodies[1], "parent_message_id").String(); got != "message-first" {
		t.Fatalf("continuation parent_message_id=%q", got)
	}
	if !bytes.Contains(bodies[1], []byte("[tool result of lookup]:")) {
		t.Fatalf("continuation lost saved tool name: %s", bodies[1])
	}
	secondID := ojson.GetBytes(second.Payload, "id").String()
	if _, ok := fixture.executor.continuations.Get(secondID, fixture.executor.now()); !ok {
		t.Fatal("second response did not register its continuation")
	}
}

func chatGPTWebReasoningAndTextSSE() string {
	reasoning := ojson.NewDocString(`{"id":"message-reasoning","conversation_id":"conversation-reasoning","choices":[{"index":0,"delta":{"channel":"analysis","content":"think"},"finish_reason":null}]}`)
	text := ojson.NewDocString(`{"id":"message-text","conversation_id":"conversation-reasoning","choices":[{"index":0,"delta":{"channel":"final","content":"answer"},"finish_reason":null}]}`)
	finish := ojson.NewDocString(`{"id":"message-text","conversation_id":"conversation-reasoning","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
	return "data: " + string(reasoning.Bytes()) + "\n\ndata: " + string(text.Bytes()) + "\n\ndata: " + string(finish.Bytes()) + "\n\ndata: [DONE]\n\n"
}

func TestChatGPTWebExecutorResponsesStreamOutputIndicesMatchCompletion(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.client.response = func(int, []byte) *http.Response {
		return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebReasoningAndTextSSE())
	}
	result, err := fixture.executor.ExecuteStream(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","stream":true,"input":"hello"}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse, Stream: true})
	if err != nil {
		t.Fatal(err)
	}
	var reasoningID, textID string
	var reasoningIndex, textIndex int64 = -1, -1
	var completed []byte
	for chunk := range result.Chunks {
		if chunk.Err != nil {
			t.Fatal(chunk.Err)
		}
		switch ojson.GetBytes(chunk.Payload, "type").String() {
		case "response.reasoning_text.delta":
			reasoningID = ojson.GetBytes(chunk.Payload, "item_id").String()
			reasoningIndex = ojson.GetBytes(chunk.Payload, "output_index").Int()
		case "response.output_text.delta":
			textID = ojson.GetBytes(chunk.Payload, "item_id").String()
			textIndex = ojson.GetBytes(chunk.Payload, "output_index").Int()
		case "response.completed":
			completed = bytes.Clone(chunk.Payload)
		}
	}
	if reasoningIndex != 0 || textIndex != 1 {
		t.Fatalf("delta indices reasoning=%d text=%d, want distinct 0/1", reasoningIndex, textIndex)
	}
	if got := ojson.GetBytes(completed, "response.output.0.type").String(); got != "reasoning" {
		t.Fatalf("completion output 0 type=%q; payload=%s", got, completed)
	}
	if got := ojson.GetBytes(completed, "response.output.0.id").String(); got != reasoningID {
		t.Fatalf("reasoning delta ID=%q completion ID=%q", reasoningID, got)
	}
	if got := ojson.GetBytes(completed, "response.output.1.type").String(); got != "message" {
		t.Fatalf("completion output 1 type=%q; payload=%s", got, completed)
	}
	if got := ojson.GetBytes(completed, "response.output.1.id").String(); got != textID {
		t.Fatalf("text delta ID=%q completion ID=%q", textID, got)
	}
}

func TestChatGPTWebExecutorStreamStoresEmittedResponseID(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	result, err := fixture.executor.ExecuteStream(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","stream":true,"input":"hello"}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse, Stream: true})
	if err != nil {
		t.Fatal(err)
	}
	responseID := ""
	for chunk := range result.Chunks {
		if chunk.Err != nil {
			t.Fatal(chunk.Err)
		}
		if ojson.GetBytes(chunk.Payload, "type").String() == "response.completed" {
			responseID = ojson.GetBytes(chunk.Payload, "response.id").String()
		}
	}
	if responseID == "" {
		t.Fatal("missing response.completed ID")
	}
	if _, ok := fixture.executor.continuations.Get(responseID, fixture.executor.now()); !ok {
		t.Fatalf("emitted response ID %q has no continuation", responseID)
	}
}

func TestChatGPTWebExecutorStreamIncludeUsage(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	payload := []byte(`{"model":"chatgpt-web/gpt-5","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"hello"}]}`)
	result, err := fixture.executor.ExecuteStream(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", payload), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI, Stream: true})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for chunk := range result.Chunks {
		if chunk.Err != nil {
			t.Fatal(chunk.Err)
		}
		usage := ojson.GetBytes(chunk.Payload, "usage")
		if usage.Exists() && usage.Get("completion_tokens").Int() > 0 {
			found = true
			if usage.Get("prompt_tokens").Int() <= 0 || usage.Get("total_tokens").Int() != usage.Get("prompt_tokens").Int()+usage.Get("completion_tokens").Int() {
				t.Fatalf("invalid usage: %s", chunk.Payload)
			}
		}
	}
	if !found {
		t.Fatal("stream_options.include_usage did not produce usage")
	}
}

func TestChatGPTWebExecutorRefreshSuppliesBrowser(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(&config.Config{AuthDir: t.TempDir()})
	if fixture.executor.browser == nil {
		t.Fatal("constructor left browser refresh unwired")
	}
	called := 0
	fixture.executor.renew = func(_ context.Context, record *cliproxyauth.Auth, browser authchatgptweb.BrowserFunc, _ time.Time) (*cliproxyauth.Auth, error) {
		called++
		if browser == nil {
			t.Fatal("Refresh passed a nil browser function")
		}
		return record.Clone(), nil
	}
	if _, err := fixture.executor.Refresh(context.Background(), chatGPTWebTestAuth()); err != nil {
		t.Fatal(err)
	}
	if called != 1 {
		t.Fatalf("Refresh renewal calls=%d", called)
	}
}
