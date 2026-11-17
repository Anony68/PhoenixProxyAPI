package chatgptweb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/google/uuid"
)

// ConversationMessage is one ChatGPT web message.
type ConversationMessage struct {
	ID         string              `json:"id"`
	Author     ConversationAuthor  `json:"author"`
	CreateTime float64             `json:"create_time,omitempty"`
	Content    ConversationContent `json:"content"`
	Metadata   map[string]any      `json:"metadata,omitempty"`
}

type ConversationAuthor struct {
	Role string `json:"role"`
}

type ConversationContent struct {
	ContentType string `json:"content_type"`
	Parts       []any  `json:"parts"`
}

// ConversationRequest contains both upstream conversation fields and the
// explicit connection identity used by the challenge flow.
type ConversationRequest struct {
	Proxy                            string                `json:"-"`
	UserAgent                        string                `json:"-"`
	DeviceID                         string                `json:"-"`
	SessionID                        string                `json:"-"`
	AccessToken                      string                `json:"-"`
	Anonymous                        bool                  `json:"-"`
	PUID                             string                `json:"-"`
	TeamAccountID                    string                `json:"-"`
	BuildID                          string                `json:"-"`
	Action                           string                `json:"action"`
	Messages                         []ConversationMessage `json:"messages"`
	ParentMessageID                  string                `json:"parent_message_id"`
	ConversationID                   string                `json:"conversation_id,omitempty"`
	Model                            string                `json:"model"`
	ClientPrepareState               string                `json:"client_prepare_state,omitempty"`
	TimezoneOffsetMin                int                   `json:"timezone_offset_min"`
	Timezone                         string                `json:"timezone"`
	ConversationMode                 map[string]string     `json:"conversation_mode"`
	EnableMessageFollowups           bool                  `json:"enable_message_followups,omitempty"`
	SystemHints                      []string              `json:"system_hints"`
	SupportsBuffering                bool                  `json:"supports_buffering,omitempty"`
	SupportedEncodings               []string              `json:"supported_encodings,omitempty"`
	ClientContextualInfo             map[string]any        `json:"client_contextual_info,omitempty"`
	Suggestions                      []any                 `json:"suggestions,omitempty"`
	HistoryAndTrainingDisabled       bool                  `json:"history_and_training_disabled,omitempty"`
	ParagenCotSummaryDisplayOverride string                `json:"paragen_cot_summary_display_override"`
	ForceParallelSwitch              string                `json:"force_parallel_switch"`
	ThinkingEffort                   string                `json:"thinking_effort"`
	ForceRateLimit                   bool                  `json:"force_rate_limit,omitempty"`
	ResetRateLimits                  bool                  `json:"reset_rate_limits,omitempty"`
	ForceUseSse                      bool                  `json:"force_use_sse,omitempty"`
	PartialUserText                  string                `json:"-"`
	IncludeUsage                     bool                  `json:"-"`
	Files                            []UploadedFile        `json:"-"`
	FinalPayload                     *ojson.Doc            `json:"-"`
}

type PrepareState string

const (
	PrepareStateNone    PrepareState = "none"
	PrepareStateSent    PrepareState = "sent"
	PrepareStateSuccess PrepareState = "success"
)

func withConversationDefaults(req ConversationRequest) ConversationRequest {
	if req.UserAgent == "" {
		req.UserAgent = DefaultUserAgent
	}
	if req.BuildID == "" {
		req.BuildID = DefaultBuildID
	}
	if req.DeviceID == "" {
		req.DeviceID = uuid.NewString()
	}
	if req.SessionID == "" {
		req.SessionID = uuid.NewString()
	}
	if req.Action == "" {
		req.Action = "next"
	}
	if req.ParentMessageID == "" {
		req.ParentMessageID = "client-created-root"
	}
	if req.Model == "" {
		req.Model = "auto"
	}
	if req.TimezoneOffsetMin == 0 {
		req.TimezoneOffsetMin = 420
	}
	if req.Timezone == "" {
		req.Timezone = "America/Los_Angeles"
	}
	if req.ConversationMode == nil {
		req.ConversationMode = map[string]string{"kind": "primary_assistant"}
	}
	if req.SystemHints == nil {
		req.SystemHints = []string{}
	}
	if req.ParagenCotSummaryDisplayOverride == "" {
		req.ParagenCotSummaryDisplayOverride = "allow"
	}
	if req.ForceParallelSwitch == "" {
		req.ForceParallelSwitch = "auto"
	}
	req.ThinkingEffort = normalizeThinkingEffort(req.ThinkingEffort)
	return req
}

// PrepareConversation creates fresh challenge and conduit state for one turn.
func PrepareConversation(ctx context.Context, client Client, req ConversationRequest) (*TurnState, error) {
	if client == nil {
		return nil, errors.New("chatgpt-web: client is nil")
	}
	req = withConversationDefaults(req)
	if strings.TrimSpace(req.Proxy) != "" {
		if err := client.SetProxy(req.Proxy); err != nil {
			return nil, err
		}
	}
	turnTraceID := uuid.NewString()
	state, err := initSentinel(ctx, client, req)
	if err != nil {
		return nil, err
	}
	state.TurnTraceID = turnTraceID
	state.Request = req

	_ = postConversationInit(ctx, client, req)
	warmConversationCookies(ctx, client, req)

	token1, err := getConduitToken(ctx, client, state, PrepareStateNone, "")
	if err != nil {
		return nil, fmt.Errorf("prepare(none) failed: %w", err)
	}
	token2, err := getConduitToken(ctx, client, state, PrepareStateSent, token1)
	if err != nil {
		return nil, fmt.Errorf("prepare(sent) failed: %w", err)
	}
	token3, err := getConduitToken(ctx, client, state, PrepareStateSuccess, token2)
	if err != nil {
		return nil, fmt.Errorf("prepare(success) failed: %w", err)
	}
	state.ConduitToken = token3
	return state, nil
}

func postConversationInit(ctx context.Context, client Client, req ConversationRequest) error {
	apiURL, targetPath := sentinelURL(req, "/conversation/init")
	doc := ojson.NewDocString(`{"requested_default_model":null,"conversation_id":null,"timezone_offset_min":-480,"conversation_origin":null}`)
	if req.HistoryAndTrainingDisabled {
		_ = doc.Set("history_and_training_disabled", true)
	}
	response, err := client.Do(ctx, http.MethodPost, apiURL, sentinelHeaders(req, targetPath), doc.Bytes())
	if err != nil {
		return err
	}
	if response == nil {
		return errors.New("conversation init failed: empty response")
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, response.Body)
	if response.StatusCode != http.StatusOK {
		return newStatusError(response.StatusCode, "conversation init failed")
	}
	return nil
}

func warmConversationCookies(ctx context.Context, client Client, req ConversationRequest) {
	if hasUsableCookies(client.Cookies("https://chatgpt.com")) {
		return
	}
	header := BuildHeaders(HeaderState{
		DeviceID:      req.DeviceID,
		SessionID:     req.SessionID,
		UserAgent:     req.UserAgent,
		BuildID:       req.BuildID,
		AccessToken:   req.AccessToken,
		Anonymous:     req.Anonymous,
		PUID:          req.PUID,
		TeamAccountID: req.TeamAccountID,
		Accept:        "*/*",
	})
	for _, target := range []string{
		"https://chatgpt.com/",
		"https://chatgpt.com/api/auth/session",
		"https://chatgpt.com/cdn-cgi/trace",
	} {
		response, err := client.Do(ctx, http.MethodGet, target, header.Clone(), nil)
		if err != nil || response == nil {
			continue
		}
		if response.Body != nil {
			_, _ = io.Copy(io.Discard, response.Body)
			_ = response.Body.Close()
		}
	}
}

func hasUsableCookies(cookies []*http.Cookie) bool {
	for _, cookie := range cookies {
		if cookie == nil {
			continue
		}
		if cookie.Name == "cf_clearance" || cookie.Name == "__Secure-next-auth.session-token.0" {
			return true
		}
	}
	return false
}

func getConduitToken(ctx context.Context, client Client, state *TurnState, prepareState PrepareState, previousConduitToken string) (string, error) {
	req := state.Request
	apiURL, targetPath := sentinelURL(req, "/f/conversation/prepare")
	parentMessageID := req.ParentMessageID
	if parentMessageID == "" {
		parentMessageID = "client-created-root"
	}
	doc := ojson.NewDocString(`{}`)
	_ = doc.Set("action", "next")
	_ = doc.Set("parent_message_id", parentMessageID)
	_ = doc.Set("model", conversationPrepareModel(req.Model))
	_ = doc.Set("client_prepare_state", string(prepareState))
	_ = doc.Set("client_prepare_dispatch", "debounced")
	_ = doc.Set("client_prepare_source", "composer_editor_state")
	_ = doc.Set("timezone_offset_min", req.TimezoneOffsetMin)
	_ = doc.Set("timezone", "America/Los_Angeles")
	_ = doc.Set("conversation_mode", map[string]string{"kind": "primary_assistant"})
	_ = doc.Set("system_hints", append([]string(nil), req.SystemHints...))
	_ = doc.Set("supports_buffering", true)
	_ = doc.Set("supported_encodings", []string{"v1"})
	_ = doc.Set("client_contextual_info", conversationPrepareClientContext(req))
	_ = doc.Set("local_function_names", []string{"local.continue_in_work"})
	if prepareState == PrepareStateSent || prepareState == PrepareStateSuccess {
		partial := ojson.NewDocString(`{"id":"","author":{"role":"user"},"content":{"content_type":"text","parts":[""]}}`)
		_ = partial.Set("id", uuid.NewString())
		_ = partial.Set("content.parts.0", conversationPartialText(req))
		_ = doc.SetRawBytes("partial_query", partial.Bytes())
	}
	if req.ConversationID != "" {
		_ = doc.Set("conversation_id", req.ConversationID)
	}
	if req.HistoryAndTrainingDisabled {
		_ = doc.Set("history_and_training_disabled", true)
	}
	header, err := conversationHeaders(state, "*/*", targetPath, previousConduitToken, ctx)
	if err != nil {
		return "", err
	}
	response, err := client.Do(ctx, http.MethodPost, apiURL, header, doc.Bytes())
	if err != nil {
		return "", err
	}
	if response == nil {
		return "", errors.New("conversation prepare failed: empty response")
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return "", err
	}
	if response.StatusCode != http.StatusOK {
		return "", newStatusError(response.StatusCode, "conversation prepare failed: "+snippet(body, 500))
	}
	if !ojson.ValidBytes(body) {
		return "", errors.New("conversation prepare: invalid JSON response")
	}
	token := strings.TrimSpace(ojson.GetBytes(body, "conduit_token").String())
	if token == "" {
		return "", errors.New("conversation prepare: conduit_token is missing")
	}
	return token, nil
}

func conversationPrepareModel(model string) string {
	if model == "" {
		return "auto"
	}
	return model
}

func conversationPartialText(req ConversationRequest) string {
	if strings.TrimSpace(req.PartialUserText) != "" {
		return runeSlice(req.PartialUserText, 5)
	}
	for i := len(req.Messages) - 1; i >= 0; i-- {
		msg := req.Messages[i]
		if msg.Author.Role != "user" {
			continue
		}
		for _, part := range msg.Content.Parts {
			if text, ok := part.(string); ok && strings.TrimSpace(text) != "" {
				return runeSlice(text, 5)
			}
		}
	}
	return "h"
}

func runeSlice(value string, maxRunes int) string {
	runes := []rune(value)
	if len(runes) > maxRunes {
		runes = runes[:maxRunes]
	}
	return string(runes)
}

func conversationPrepareClientContext(req ConversationRequest) map[string]any {
	info := map[string]any{"app_name": "chatgpt.com"}
	for key, value := range req.ClientContextualInfo {
		info[key] = value
	}
	info["app_name"] = "chatgpt.com"
	return info
}

func conversationHeaders(state *TurnState, accept, targetPath, conduitToken string, contexts ...context.Context) (http.Header, error) {
	req := state.Request
	header := BuildHeaders(HeaderState{
		ConversationID: req.ConversationID,
		DeviceID:       req.DeviceID,
		SessionID:      req.SessionID,
		UserAgent:      req.UserAgent,
		BuildID:        req.BuildID,
		AccessToken:    req.AccessToken,
		Anonymous:      req.Anonymous,
		PUID:           req.PUID,
		TeamAccountID:  req.TeamAccountID,
		ContentType:    "application/json",
		Accept:         accept,
		TargetPath:     targetPath,
	})
	header.Set("X-Conduit-Token", conduitToken)
	header.Set("X-Oai-Turn-Trace-Id", state.TurnTraceID)
	if err := applySentinelHeaders(header, state, contexts...); err != nil {
		return nil, err
	}
	if strings.HasSuffix(targetPath, "/f/conversation") && !strings.HasSuffix(targetPath, "/prepare") {
		header.Set("Oai-Echo-Logs", "0,943,1,65876,0,68124,1,68930")
		header.Set("Oai-Telemetry", "[1,null]")
	}
	return header, nil
}

// PostConversation posts the completion request using a prepared TurnState.
func PostConversation(ctx context.Context, client Client, req ConversationRequest, state *TurnState) (*http.Response, error) {
	if client == nil {
		return nil, errors.New("chatgpt-web: client is nil")
	}
	if state == nil {
		return nil, errors.New("conversation: turn state is nil")
	}
	req = withConversationDefaults(req)
	req.Proxy = state.Request.Proxy
	req.UserAgent = state.Request.UserAgent
	req.DeviceID = state.Request.DeviceID
	req.SessionID = state.Request.SessionID
	req.AccessToken = state.Request.AccessToken
	req.Anonymous = state.Request.Anonymous
	req.PUID = state.Request.PUID
	req.TeamAccountID = state.Request.TeamAccountID
	req.BuildID = state.Request.BuildID
	if strings.TrimSpace(req.Proxy) != "" {
		if err := client.SetProxy(req.Proxy); err != nil {
			return nil, err
		}
	}
	state.Request = req
	if req.ConversationID != "" {
		state.ConversationID = req.ConversationID
	}
	if req.ParentMessageID != "" {
		state.ParentMessageID = req.ParentMessageID
	}
	if req.Anonymous && req.AccessToken != "" {
		client.SetCookies("https://chatgpt.com", []*http.Cookie{{
			Name: "oai-device-id", Value: req.AccessToken, Path: "/", Domain: "chatgpt.com",
		}})
	}
	apiURL, targetPath := sentinelURL(req, "/f/conversation")
	header, err := conversationHeaders(state, "text/event-stream", targetPath, state.ConduitToken, ctx)
	if err != nil {
		return nil, err
	}
	payload := req.FinalPayload
	if payload == nil {
		payload = BuildConversationDocument(req)
	}
	return client.Do(ctx, http.MethodPost, apiURL, header, payload.Bytes())
}

// ContinueConversation reuses the original challenge, turn trace, and conduit token.
func ContinueConversation(ctx context.Context, client Client, state *TurnState) (*http.Response, error) {
	if state == nil {
		return nil, errors.New("conversation: turn state is nil")
	}
	req := state.Request
	rebuildPayload := req.Action != "continue"
	req.Messages = nil
	req.Action = "continue"
	// The initial final payload belongs to action=next. Rebuild it so a stale
	// serialized document cannot overwrite the continuation fields. An executor
	// supplied action=continue document has already crossed the payload barrier.
	if rebuildPayload {
		req.FinalPayload = nil
	}
	if state.ConversationID != "" {
		req.ConversationID = state.ConversationID
	}
	if state.ParentMessageID != "" {
		req.ParentMessageID = state.ParentMessageID
	}
	return PostConversation(ctx, client, req, state)
}

// BuildConversationDocument builds the final upstream business payload without
// serializing it, allowing the executor's payload-rule barrier to run last.
func BuildConversationDocument(req ConversationRequest) *ojson.Doc {
	req = withConversationDefaults(req)
	req.EnableMessageFollowups = false
	req.SupportsBuffering = false
	req.SupportedEncodings = nil
	req.ClientContextualInfo = nil
	req.ThinkingEffort = normalizeThinkingEffort(req.ThinkingEffort)

	doc := ojson.NewDocString(`{}`)
	_ = doc.Set("action", req.Action)
	_ = doc.Set("messages", req.Messages)
	_ = doc.Set("parent_message_id", req.ParentMessageID)
	if req.ConversationID != "" {
		_ = doc.Set("conversation_id", req.ConversationID)
	}
	_ = doc.Set("model", req.Model)
	if req.ClientPrepareState != "" {
		_ = doc.Set("client_prepare_state", req.ClientPrepareState)
	}
	_ = doc.Set("timezone_offset_min", req.TimezoneOffsetMin)
	_ = doc.Set("timezone", req.Timezone)
	_ = doc.Set("conversation_mode", req.ConversationMode)
	_ = doc.Set("system_hints", req.SystemHints)
	if len(req.Suggestions) > 0 {
		_ = doc.Set("suggestions", req.Suggestions)
	}
	if req.HistoryAndTrainingDisabled {
		_ = doc.Set("history_and_training_disabled", true)
	}
	_ = doc.Set("paragen_cot_summary_display_override", req.ParagenCotSummaryDisplayOverride)
	_ = doc.Set("force_parallel_switch", req.ForceParallelSwitch)
	_ = doc.Set("thinking_effort", req.ThinkingEffort)
	if req.ForceRateLimit {
		_ = doc.Set("force_rate_limit", true)
	}
	if req.ResetRateLimits {
		_ = doc.Set("reset_rate_limits", true)
	}
	if req.ForceUseSse {
		_ = doc.Set("force_use_sse", true)
	}
	return doc
}

func normalizeThinkingEffort(effort string) string {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "", "none", "minimal", "low", "standard":
		return "standard"
	case "medium", "extended":
		return "extended"
	case "high", "xhigh", "max":
		return "max"
	default:
		return "standard"
	}
}
