package chatgptweb

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	authchatgptweb "github.com/Anony68/PhoenixProxyAPI/internal/auth/chatgptweb"
	cliproxyauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	"github.com/MoeForge/moego/ojson"
)

func TestNewClientFromRuntimePersistsResponseCookies(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "cf_clearance", Value: "renewed", Path: "/"})
		_, _ = io.WriteString(w, "ok")
	}))
	defer server.Close()
	record := &cliproxyauth.Auth{ID: "runtime-cookie-writeback", Provider: authchatgptweb.Provider, Metadata: map[string]any{"access_token": "a", "device_id": "d", "auth_method": authchatgptweb.MethodAccess}}
	rt, err := authchatgptweb.RuntimeFor(record)
	if err != nil {
		t.Fatal(err)
	}
	client, err := NewClientFromRuntime(rt)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(context.Background(), http.MethodGet, server.URL, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	rebuilt, err := NewClientFromRuntime(rt)
	if err != nil {
		t.Fatal(err)
	}
	cookies := rebuilt.Cookies(server.URL)
	if len(cookies) != 1 || cookies[0].Value != "renewed" {
		t.Fatalf("response cookie was not persisted in the auth runtime: %#v", cookies)
	}
}

func TestBuildHeadersMatchesExportedBrowserFingerprint(t *testing.T) {
	ua := "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	header := BuildHeaders(HeaderState{UserAgent: ua})
	if got := header.Get("Sec-Ch-Ua"); !strings.Contains(got, `v="131"`) || strings.Contains(got, `v="150"`) {
		t.Fatalf("Sec-Ch-Ua=%q does not match browser UA", got)
	}
	if got := header.Get("Sec-Ch-Ua-Platform"); got != `"macOS"` {
		t.Fatalf("Sec-Ch-Ua-Platform=%q, want macOS", got)
	}
}

func TestSOQueueHasDeterministicInstructionBound(t *testing.T) {
	solver := newSOSolver()
	instruction := []any{99}
	solver.setReg(99, soVMFunc(func(args ...any) (any, error) {
		solver.setReg(pcReg, []any{instruction})
		return nil, nil
	}))
	solver.setReg(pcReg, []any{instruction})
	done := make(chan error, 1)
	go func() { done <- solver.runQueue() }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "instruction") {
			t.Fatalf("runQueue error=%v, want deterministic instruction bound", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("runQueue executed forever without an instruction bound")
	}
}

func TestSOSnapshotHonorsCallerCancellation(t *testing.T) {
	session := newSOSession("requirements", "collector")
	session.collector = newSOSolver()
	session.started = true
	session.done = make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := session.Snapshot("snapshot", ctx)
	if err != context.Canceled {
		t.Fatalf("Snapshot error=%v, want context.Canceled", err)
	}
}

func TestConversationRejectsMissingConduitToken(t *testing.T) {
	client := fakeClient(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/backend-api/sentinel/chat-requirements/prepare":
			return jsonResponse(http.StatusOK, `{"prepare_token":"prepare"}`)
		case "/backend-api/sentinel/chat-requirements/finalize":
			return jsonResponse(http.StatusOK, `{"token":"final"}`)
		case "/backend-api/f/conversation/prepare":
			return jsonResponse(http.StatusOK, `{}`)
		default:
			return jsonResponse(http.StatusOK, `{}`)
		}
	})
	_, err := PrepareConversation(context.Background(), client, testRequest())
	if err == nil || !strings.Contains(err.Error(), "conduit_token") {
		t.Fatalf("PrepareConversation error=%v, want missing conduit_token", err)
	}
}

func TestConversationCompleteChallengeContinueAndPingSequence(t *testing.T) {
	var prepareTokens, finalizeTokens, conduitTokens []string
	var posts, pings, continuations atomic.Int32
	attempt := 0
	warmups := 0
	client := fakeClient(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/backend-api/sentinel/chat-requirements/prepare":
			attempt++
			token := r.Header.Get("Openai-Sentinel-Chat-Requirements-Token")
			prepareTokens = append(prepareTokens, token)
			return jsonResponse(http.StatusOK, fmt.Sprintf(`{"prepare_token":"prepare-%d"}`, attempt))
		case "/backend-api/sentinel/chat-requirements/finalize":
			finalizeTokens = append(finalizeTokens, r.Header.Get("Openai-Sentinel-Chat-Requirements-Token"))
			return jsonResponse(http.StatusOK, fmt.Sprintf(`{"token":"requirements-%d"}`, attempt))
		case "/backend-api/f/conversation/prepare":
			conduitTokens = append(conduitTokens, r.Header.Get("X-Conduit-Token"))
			state := ojson.GetBytes(mustReadBody(r), "client_prepare_state").String()
			return jsonResponse(http.StatusOK, fmt.Sprintf(`{"conduit_token":"conduit-%d-%s"}`, attempt, state))
		case "/backend-api/f/conversation":
			posts.Add(1)
			if ojson.GetBytes(mustReadBody(r), "action").String() == "continue" {
				continuations.Add(1)
			}
			return jsonResponse(http.StatusOK, "data: [DONE]\n\n")
		case "/backend-api/sentinel/ping":
			pings.Add(1)
			return jsonResponse(http.StatusOK, `{}`)
		case "/":
			warmups++
			response := jsonResponse(http.StatusOK, `{}`)
			cookie := &http.Cookie{Name: "cf_clearance", Value: fmt.Sprintf("warm-%d", warmups), Path: "/"}
			response.Header.Add("Set-Cookie", cookie.String())
			return response
		default:
			return jsonResponse(http.StatusOK, `{}`)
		}
	})
	state, err := PrepareConversation(context.Background(), client, testRequest())
	if err != nil {
		t.Fatal(err)
	}
	if len(conduitTokens) != 3 || conduitTokens[0] != "" || conduitTokens[1] != "conduit-1-none" || conduitTokens[2] != "conduit-1-sent" || state.ConduitToken != "conduit-1-success" {
		t.Fatalf("conduit sequence=%#v final=%q", conduitTokens, state.ConduitToken)
	}
	response, err := PostConversation(context.Background(), client, testRequest(), state)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	state.ConversationID = "conversation-success"
	state.ParentMessageID = "message-success"
	if err := PostSentinelPing(context.Background(), client, state); err != nil {
		t.Fatal(err)
	}
	state.Request.FinalPayload = BuildConversationDocument(state.Request)
	response, err = ContinueConversation(context.Background(), client, state)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if posts.Load() != 2 || continuations.Load() != 1 || pings.Load() != 1 {
		t.Fatalf("posts=%d continuations=%d pings=%d", posts.Load(), continuations.Load(), pings.Load())
	}
	if len(prepareTokens) != 1 || len(finalizeTokens) != 1 {
		t.Fatalf("prepare/finalize calls=%d/%d", len(prepareTokens), len(finalizeTokens))
	}
	if cookies := client.Cookies("https://chatgpt.com"); len(cookies) != 1 || cookies[0].Value != "warm-1" {
		t.Fatalf("first warm-up cookies=%#v", cookies)
	}
	handler := client.(*handlerClient)
	handler.mu.Lock()
	handler.cookies = nil
	handler.mu.Unlock()
	second, err := PrepareConversation(context.Background(), client, testRequest())
	if err != nil {
		t.Fatal(err)
	}
	if second.ChatRequirementsPrepareToken == state.ChatRequirementsPrepareToken || second.ChatRequirementsToken == state.ChatRequirementsToken || second.ConduitToken == state.ConduitToken {
		t.Fatal("per-attempt challenge tokens were reused")
	}
	if cookies := client.Cookies("https://chatgpt.com"); len(cookies) != 1 || cookies[0].Value != "warm-2" {
		t.Fatalf("renewed warm-up cookies=%#v", cookies)
	}
}

func TestConvertOpenAIChatIncludesCompleteJSONSchema(t *testing.T) {
	payload := []byte(`{"model":"gpt-5","messages":[{"role":"user","content":"extract"}],"response_format":{"type":"json_schema","json_schema":{"name":"extraction","strict":true,"schema":{"type":"object","properties":{"items":{"type":"array","items":{"type":"object","properties":{"kind":{"type":"string","enum":["a","b"]}},"required":["kind"]}}},"required":["items"],"additionalProperties":false}}}}`)
	req, err := ConvertOpenAIChat(payload, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Messages) == 0 {
		t.Fatal("schema prompt was not injected")
	}
	prompt, _ := req.Messages[0].Content.Parts[0].(string)
	for _, wanted := range []string{`"additionalProperties":false`, `"enum":["a","b"]`, `"items":{"type":"object"`, `"required":["kind"]`} {
		if !strings.Contains(prompt, wanted) {
			t.Fatalf("schema prompt omitted %s: %s", wanted, prompt)
		}
	}
}

func TestToolInstructionsPreserveNestedSchemaAndChoices(t *testing.T) {
	tools := ojson.Parse(`[{"type":"function","function":{"name":"nested","parameters":{"type":"object","properties":{"filter":{"type":"object","properties":{"mode":{"type":"string","enum":["exact","prefix"]}},"required":["mode"]},"ids":{"type":"array","items":{"type":"integer","minimum":1}}},"required":["filter"]}}]`)
	choice := ojson.Parse(`"required"`)
	instructions := buildToolInstructions(tools, choice, false)
	for _, wanted := range []string{`"enum":["exact","prefix"]`, `"items":{"type":"integer","minimum":1}`, `"required":["filter"]`, "at least one tool"} {
		if !strings.Contains(instructions, wanted) {
			t.Fatalf("required tool instructions omitted %q: %s", wanted, instructions)
		}
	}
	forced := buildToolInstructions(tools, ojson.Parse(`{"type":"function","function":{"name":"nested"}}`), false)
	if !strings.Contains(forced, `MUST call the tool "nested"`) {
		t.Fatalf("forced tool choice not enforced in prompt: %s", forced)
	}
	if none := buildToolInstructions(tools, ojson.Parse(`"none"`), false); none != "" {
		t.Fatalf("tool_choice=none still injected tool calling instructions: %s", none)
	}
}

func TestConvertConversationResultCountsReasoningAndToolOnlyOutput(t *testing.T) {
	for _, result := range []ConversationResult{
		{Model: "gpt-5", ReasoningContent: "reasoning only"},
		{Model: "gpt-5", ToolCalls: []ToolCall{{ID: "call-1", Type: "function", Function: ToolCallFunction{Name: "lookup", Arguments: `{"query":"x"}`}}}},
	} {
		payload, err := ConvertConversationResult("openai", result)
		if err != nil {
			t.Fatal(err)
		}
		if got := ojson.GetBytes(payload, "usage.completion_tokens").Int(); got <= 0 {
			t.Fatalf("undercounted output usage=%d payload=%s", got, payload)
		}
	}
}

func TestConvertOpenAIChatRejectsPhase1MediaModel(t *testing.T) {
	_, err := ConvertOpenAIChat([]byte(`{"model":"gpt-image-2","messages":[{"role":"user","content":"draw"}]}`), false)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "media") {
		t.Fatalf("image model was converted instead of rejected: %v", err)
	}
}

func mustReadBody(r *http.Request) []byte {
	body, _ := io.ReadAll(r.Body)
	return body
}
