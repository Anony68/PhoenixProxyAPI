package executor

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	authchatgptweb "github.com/Anony68/PhoenixProxyAPI/internal/auth/chatgptweb"
	clientchatgptweb "github.com/Anony68/PhoenixProxyAPI/internal/client/chatgptweb"
	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	cliproxyauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/executor"
	sdktranslator "github.com/Anony68/PhoenixProxyAPI/sdk/translator"
	"github.com/MoeForge/moego/ojson"
	"github.com/gorilla/websocket"
)

func TestChatGPTWebExecutorContinuesLengthSegmentsAndPingsOnce(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.client.response = func(attempt int, _ []byte) *http.Response {
		if attempt == 0 {
			body := strings.Replace(chatGPTWebTextSSE("first ", "message-first-segment", "conversation-segments"), `"finish_reason":"stop"`, `"finish_reason":"length"`, 1)
			return chatGPTWebHTTPResponse(http.StatusOK, body)
		}
		return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE("second", "message-second-segment", "conversation-segments"))
	}
	pings := 0
	// The fake client treats sentinel ping as a successful non-conversation call;
	// count it through a small wrapper without changing production interfaces.
	counting := &chatGPTWebCountingClient{Client: fixture.client, onRequest: func(rawURL string) {
		if strings.HasSuffix(rawURL, "/sentinel/ping") {
			pings++
		}
	}}
	fixture.executor.newClient = func(*authchatgptweb.Runtime) (clientchatgptweb.Client, error) { return counting, nil }

	resp, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"hello"}]}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if err != nil {
		t.Fatal(err)
	}
	if got := ojson.GetBytes(resp.Payload, "choices.0.message.content").String(); got != "first second" {
		t.Fatalf("content=%q, want both continuation segments", got)
	}
	bodies := fixture.client.conversationBodies()
	if len(bodies) != 2 {
		t.Fatalf("conversation posts=%d, want initial plus continue", len(bodies))
	}
	if got := ojson.GetBytes(bodies[1], "action").String(); got != "continue" {
		t.Fatalf("continuation action=%q body=%s", got, bodies[1])
	}
	if got := ojson.GetBytes(bodies[1], "conversation_id").String(); got != "conversation-segments" {
		t.Fatalf("continuation conversation_id=%q", got)
	}
	if got := ojson.GetBytes(bodies[1], "parent_message_id").String(); got != "message-first-segment" {
		t.Fatalf("continuation parent_message_id=%q", got)
	}
	if pings != 1 {
		t.Fatalf("sentinel pings=%d, want one after obtaining conversation ID", pings)
	}
}

func TestChatGPTWebRefreshReturnsTerminalCredentialError(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	updated := chatGPTWebTestAuth()
	updated.RequiresSignIn = true
	fixture.executor.renew = func(context.Context, *cliproxyauth.Auth, authchatgptweb.BrowserFunc, time.Time) (*cliproxyauth.Auth, error) {
		return updated, authchatgptweb.ErrBrowserLoginRequired
	}
	got, err := fixture.executor.Refresh(context.Background(), chatGPTWebTestAuth())
	if got == nil || !got.RequiresSignIn || !errors.Is(err, authchatgptweb.ErrBrowserLoginRequired) {
		t.Fatalf("Refresh updated=%#v err=%v", got, err)
	}
	if status, ok := err.(interface{ StatusCode() int }); !ok || status.StatusCode() != http.StatusUnauthorized {
		t.Fatalf("scheduled refresh terminal error lacks unauthorized classification: %T %v", err, err)
	}
}

type chatGPTWebCountingClient struct {
	clientchatgptweb.Client
	onRequest func(string)
}

func (c *chatGPTWebCountingClient) Do(ctx context.Context, method, rawURL string, header http.Header, body []byte) (*http.Response, error) {
	if c.onRequest != nil {
		c.onRequest(rawURL)
	}
	return c.Client.Do(ctx, method, rawURL, header, body)
}

type chatGPTWebScriptedClient struct {
	mu      sync.Mutex
	do      func(context.Context, string, string, http.Header, []byte) (*http.Response, error)
	cookies []*http.Cookie
}

func (c *chatGPTWebScriptedClient) Do(ctx context.Context, method, rawURL string, header http.Header, body []byte) (*http.Response, error) {
	c.mu.Lock()
	fn := c.do
	c.mu.Unlock()
	return fn(ctx, method, rawURL, header, body)
}
func (c *chatGPTWebScriptedClient) Cookies(string) []*http.Cookie { return c.cookies }
func (c *chatGPTWebScriptedClient) SetCookies(_ string, cookies []*http.Cookie) {
	c.cookies = append(c.cookies, cookies...)
}
func (c *chatGPTWebScriptedClient) SetProxy(string) error { return nil }

func TestChatGPTWebExecutorContinuationSnapshotDoesNotDropRepeatedPrefix(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.client.response = func(attempt int, _ []byte) *http.Response {
		messageID := "message-patch-second"
		finishType := "stop"
		part := "abc"
		if attempt == 0 {
			messageID = "message-patch-first"
			finishType = "max_tokens"
			part = "a"
		}
		doc := ojson.NewDocString(`{"v":{"conversation_id":"conversation-patch-segments","message":{"id":"","author":{"role":"assistant"},"recipient":"all","content":{"content_type":"text","parts":[""]},"metadata":{"message_type":"next","finish_details":{"type":""}}}}}`)
		_ = doc.Set("v.message.id", messageID)
		_ = doc.Set("v.message.content.parts.0", part)
		_ = doc.Set("v.message.metadata.finish_details.type", finishType)
		return chatGPTWebHTTPResponse(http.StatusOK, "data: "+string(doc.Bytes())+"\n\n")
	}
	resp, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"hello"}]}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if err != nil {
		t.Fatal(err)
	}
	if got := ojson.GetBytes(resp.Payload, "choices.0.message.content").String(); got != "aabc" {
		t.Fatalf("continuation snapshot content=%q, want %q", got, "aabc")
	}
}

func TestChatGPTWebExecutorStreamsContinuationSegments(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(&config.Config{Payload: config.PayloadConfig{Override: []config.PayloadRule{{Models: []config.PayloadModelRule{{Name: "*"}}, Params: map[string]any{"payload-rule": "final"}}}}})
	fixture.client.response = func(attempt int, _ []byte) *http.Response {
		if attempt == 0 {
			return chatGPTWebHTTPResponse(http.StatusOK, strings.Replace(chatGPTWebTextSSE("stream-first ", "message-stream-first", "conversation-stream-segments"), `"finish_reason":"stop"`, `"finish_reason":"length"`, 1))
		}
		return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE("stream-second", "message-stream-second", "conversation-stream-segments"))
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
	if text.String() != "stream-first stream-second" {
		t.Fatalf("streamed continuation text=%q", text.String())
	}
	bodies := fixture.client.conversationBodies()
	if len(bodies) != 2 || ojson.GetBytes(bodies[1], "action").String() != "continue" {
		t.Fatalf("stream continuation bodies=%d", len(bodies))
	}
	for i, body := range bodies {
		if ojson.GetBytes(body, "payload-rule").String() != "final" {
			t.Fatalf("body %d lost payload rules on continuation: %s", i, body)
		}
	}
}

func TestChatGPTWebExecutor403RetriesWithBrowserCookies(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	browserCalls := 0
	fixture.executor.browser = func(context.Context, *cliproxyauth.Auth, bool) (authchatgptweb.BrowserResult, error) {
		browserCalls++
		return authchatgptweb.BrowserResult{Cookies: []authchatgptweb.BrowserCookie{{Name: "cf_clearance", Value: "required-cookie", Domain: "chatgpt.com", Path: "/"}}}, nil
	}
	fixture.executor.renew = func(ctx context.Context, record *cliproxyauth.Auth, browser authchatgptweb.BrowserFunc, _ time.Time) (*cliproxyauth.Auth, error) {
		if record.Metadata["chatgpt_web_force_browser"] != true {
			t.Fatal("403 did not request browser cookie recovery")
		}
		updated := record.Clone()
		updated.Metadata["access_token"] = "session-grant-access"
		result, err := browser(ctx, updated, false)
		if err != nil {
			return nil, err
		}
		rt, err := authchatgptweb.RuntimeFor(updated)
		if err != nil {
			return nil, err
		}
		if err := rt.ImportBrowserCookies(result.Cookies, result.UserAgent); err != nil {
			return nil, err
		}
		return updated, nil
	}
	var posts int
	fixture.executor.newClient = func(rt *authchatgptweb.Runtime) (clientchatgptweb.Client, error) {
		client := &fakeChatGPTWebClient{}
		client.SetCookies("https://chatgpt.com", rt.Cookies("https://chatgpt.com"))
		client.response = func(_ int, _ []byte) *http.Response {
			posts++
			if posts == 1 {
				return chatGPTWebHTTPResponse(http.StatusForbidden, `{"error":"cloudflare"}`)
			}
			cookies := client.Cookies("https://chatgpt.com")
			if len(cookies) != 1 || cookies[0].Value != "required-cookie" {
				return chatGPTWebHTTPResponse(http.StatusForbidden, `{"error":"cookies missing"}`)
			}
			return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE("recovered", "message-cf", "conversation-cf"))
		}
		return client, nil
	}
	resp, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"hello"}]}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if err != nil {
		t.Fatal(err)
	}
	if browserCalls != 1 || posts != 2 {
		t.Fatalf("browser=%d posts=%d, want one browser recovery and successful second attempt", browserCalls, posts)
	}
	if got := ojson.GetBytes(resp.Payload, "choices.0.message.content").String(); got != "recovered" {
		t.Fatalf("recovery content=%q", got)
	}
}

func TestChatGPTWebExecutorOpensAndClosesWebSocketForStreaming(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	connected := make(chan struct{})
	closed := make(chan struct{})
	var connectOnce, closeOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		connectOnce.Do(func() { close(connected) })
		defer closeOnce.Do(func() { close(closed) })
		defer conn.Close()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	wsRequests := 0
	client := &chatGPTWebScriptedClient{}
	client.do = func(_ context.Context, _ string, rawURL string, _ http.Header, _ []byte) (*http.Response, error) {
		switch {
		case strings.HasSuffix(rawURL, "/celsius/ws/user"):
			wsRequests++
			return chatGPTWebHTTPResponse(http.StatusOK, `{"websocket_url":"`+wsURL+`"}`), nil
		case strings.HasSuffix(rawURL, "/f/conversation"):
			return chatGPTWebHTTPResponse(http.StatusOK, chatGPTWebTextSSE("ok", "message-ws", "conversation-ws")), nil
		default:
			return chatGPTWebHTTPResponse(http.StatusOK, `{}`), nil
		}
	}
	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.executor.newClient = func(*authchatgptweb.Runtime) (clientchatgptweb.Client, error) { return client, nil }
	result, err := fixture.executor.ExecuteStream(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","stream":true,"messages":[{"role":"user","content":"hello"}]}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI, Stream: true})
	if err != nil {
		t.Fatal(err)
	}
	for chunk := range result.Chunks {
		if chunk.Err != nil {
			t.Fatal(chunk.Err)
		}
	}
	if wsRequests != 1 {
		t.Fatalf("celsius websocket discovery calls=%d, want 1", wsRequests)
	}
	select {
	case <-connected:
	case <-time.After(2 * time.Second):
		t.Fatal("streaming request did not open its upstream WebSocket")
	}
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream WebSocket was not closed after the turn")
	}
}

func TestChatGPTWebExecutorReadsWebSocketHandoff(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if !strings.Contains(string(raw), "conversation-turn-handoff") {
				continue
			}
			frame := ojson.NewDocString(`{"type":"message","topic_id":"conversation-turn-handoff","payload":{"payload":{"encoded_item":""}}}`)
			_ = frame.Set("payload.payload.encoded_item", chatGPTWebTextSSE("via websocket", "message-handoff", "conversation-handoff"))
			_ = conn.WriteMessage(websocket.TextMessage, frame.Bytes())
		}
	}))
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	client := &chatGPTWebScriptedClient{}
	client.do = func(_ context.Context, _ string, rawURL string, _ http.Header, _ []byte) (*http.Response, error) {
		switch {
		case strings.HasSuffix(rawURL, "/celsius/ws/user"):
			return chatGPTWebHTTPResponse(http.StatusOK, `{"websocket_url":"`+wsURL+`"}`), nil
		case strings.HasSuffix(rawURL, "/f/conversation"):
			return chatGPTWebHTTPResponse(http.StatusOK, "event: server_ste_metadata\ndata: {\"type\":\"server_ste_metadata\",\"metadata\":{\"turn_exchange_id\":\"handoff\"}}\n\ndata: [DONE]\n\n"), nil
		default:
			return chatGPTWebHTTPResponse(http.StatusOK, `{}`), nil
		}
	}
	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.executor.newClient = func(*authchatgptweb.Runtime) (clientchatgptweb.Client, error) { return client, nil }
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	result, err := fixture.executor.ExecuteStream(ctx, chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","stream":true,"messages":[{"role":"user","content":"hello"}]}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI, Stream: true})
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
	if text.String() != "via websocket" {
		t.Fatalf("WebSocket handoff content=%q", text.String())
	}
}

// A non-streaming turn opens no socket up front; a handoff must open one on demand.
func TestChatGPTWebExecutorNonStreamingOpensSocketForHandoff(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if !strings.Contains(string(raw), "conversation-turn-handoff") {
				continue
			}
			frame := ojson.NewDocString(`{"type":"message","topic_id":"conversation-turn-handoff","payload":{"payload":{"encoded_item":""}}}`)
			_ = frame.Set("payload.payload.encoded_item", chatGPTWebTextSSE("via websocket", "message-handoff", "conversation-handoff"))
			_ = conn.WriteMessage(websocket.TextMessage, frame.Bytes())
		}
	}))
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	client := &chatGPTWebScriptedClient{}
	client.do = func(_ context.Context, _ string, rawURL string, _ http.Header, _ []byte) (*http.Response, error) {
		switch {
		case strings.HasSuffix(rawURL, "/celsius/ws/user"):
			return chatGPTWebHTTPResponse(http.StatusOK, `{"websocket_url":"`+wsURL+`"}`), nil
		case strings.HasSuffix(rawURL, "/f/conversation"):
			return chatGPTWebHTTPResponse(http.StatusOK, "event: server_ste_metadata\ndata: {\"type\":\"server_ste_metadata\",\"metadata\":{\"turn_exchange_id\":\"handoff\"}}\n\ndata: [DONE]\n\n"), nil
		default:
			return chatGPTWebHTTPResponse(http.StatusOK, `{}`), nil
		}
	}
	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.executor.newClient = func(*authchatgptweb.Runtime) (clientchatgptweb.Client, error) { return client, nil }
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resp, err := fixture.executor.Execute(ctx, chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"hello"}]}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if err != nil {
		t.Fatal(err)
	}
	if got := ojson.GetBytes(resp.Payload, "choices.0.message.content").String(); got != "via websocket" {
		t.Fatalf("WebSocket handoff content=%q", got)
	}
}

func TestChatGPTWebExecutorPersistsTerminalRenewalBeforeFailover(t *testing.T) {
	fixture := newChatGPTWebExecutorFixture(nil)
	fixture.client.response = func(int, []byte) *http.Response {
		return chatGPTWebHTTPResponse(http.StatusUnauthorized, `{"error":"invalid_grant"}`)
	}
	terminal := chatGPTWebTestAuth()
	terminal.RequiresSignIn = true
	fixture.executor.renew = func(_ context.Context, _ *cliproxyauth.Auth, _ authchatgptweb.BrowserFunc, _ time.Time) (*cliproxyauth.Auth, error) {
		return terminal.Clone(), errors.New("chatgpt-web: invalid_grant")
	}
	var installed *cliproxyauth.Auth
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI, Metadata: map[string]any{
		cliproxyexecutor.AuthUpdateCallbackMetadataKey: func(_ context.Context, _ *cliproxyauth.Auth, updated *cliproxyauth.Auth) (*cliproxyauth.Auth, error) {
			installed = updated.Clone()
			return updated, nil
		},
	}}
	_, err := fixture.executor.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"hello"}]}`)), opts)
	if err == nil {
		t.Fatal("expected terminal renewal error")
	}
	if installed == nil || !installed.RequiresSignIn {
		t.Fatalf("terminal auth update was discarded: %#v", installed)
	}
	if scoped, ok := err.(interface{ IsCredentialScoped() bool }); !ok || !scoped.IsCredentialScoped() {
		t.Fatalf("terminal renewal error is not credential scoped: %T %v", err, err)
	}
}
