package chatgptweb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/ojson"
)

// TurnState contains all challenge and conduit state for one conversation attempt.
type TurnState struct {
	TurnStileToken               string
	ProofOfWorkToken             string
	TurnstileToken               string
	ChatRequirementsPrepareToken string
	ChatRequirementsToken        string
	SentinelReqToken             string
	SentinelReqPersona           string
	SOToken                      string
	RequirementsToken            string
	ConduitToken                 string
	TurnTraceID                  string
	Request                      ConversationRequest
	ConversationID               string
	ParentMessageID              string
	soSession                    *soSession
	soSnapshotDX                 string
	soChatToken                  string
	soFlow                       string
	soOnce                       sync.Once
	soMu                         sync.Mutex
	soResult                     string
	soErr                        error
}

type statusError struct {
	status int
	msg    string
	cause  error
}

func (e *statusError) Error() string {
	if e.msg != "" {
		return e.msg
	}
	if e.cause != nil {
		return e.cause.Error()
	}
	return ""
}

func (e *statusError) Unwrap() error { return e.cause }

func (e *statusError) StatusCode() int {
	if e == nil {
		return 0
	}
	return e.status
}

func newStatusError(status int, msg string) error {
	return &statusError{status: status, msg: msg}
}

// ProofWork describes a sentinel proof-of-work challenge.
type ProofWork struct {
	Difficulty string `json:"difficulty,omitempty"`
	Required   bool   `json:"required"`
	Seed       string `json:"seed,omitempty"`
}

// SoSegment describes sentinel session-observer challenges.
type SoSegment struct {
	Required    bool   `json:"required"`
	CollectorDX string `json:"collector_dx,omitempty"`
	SnapshotDX  string `json:"snapshot_dx,omitempty"`
}

// ChatRequire is the sentinel chat-requirements prepare response.
type ChatRequire struct {
	Persona      string    `json:"persona,omitempty"`
	Token        string    `json:"token"`
	PrepareToken string    `json:"prepare_token,omitempty"`
	Proof        ProofWork `json:"proofofwork"`
	Turnstile    struct {
		Required bool   `json:"required"`
		DX       string `json:"dx,omitempty"`
	} `json:"turnstile"`
	So         SoSegment `json:"so"`
	ForceLogin bool      `json:"force_login"`
}

// CalcProofToken solves the proof-of-work challenge with the turn's config.
func CalcProofToken(require *ChatRequire, config *Config) string {
	return config.SolveProofOfWork(require.Proof.Seed, require.Proof.Difficulty)
}

type sentinelFinalizeResponse struct {
	Persona     string `json:"persona,omitempty"`
	Token       string `json:"token"`
	ExpireAfter int    `json:"expire_after,omitempty"`
}

type sentinelReqResponse struct {
	Token     string `json:"token"`
	Flow      string `json:"flow"`
	ExpiresAt int64  `json:"expires_at,omitempty"`
	ChatReq   string `json:"chat_req,omitempty"`
	Persona   string `json:"persona,omitempty"`
}

type sentinelExtraData struct {
	Version        int                  `json:"v"`
	SequenceNumber int                  `json:"sequence_number"`
	Signals        sentinelExtraSignals `json:"signals"`
	ConversationID string               `json:"conversation_id,omitempty"`
	LastMessageID  string               `json:"last_message_id,omitempty"`
}

type sentinelExtraSignals struct {
	PingSource                   string `json:"ping_source"`
	SOTokenPresent               string `json:"so_token_present"`
	TurnstileTokenPresent        string `json:"turnstile_token_present"`
	ProofTokenPresent            string `json:"proof_token_present"`
	PrepareTokenPresent          string `json:"prepare_token_present"`
	ChatRequirementsTokenPresent string `json:"chat_requirements_token_present"`
}

func sentinelURL(req ConversationRequest, path string) (string, string) {
	if req.Anonymous {
		return "https://chatgpt.com/backend-anon" + path, "/backend-anon" + path
	}
	return "https://chatgpt.com/backend-api" + path, "/backend-api" + path
}

func sentinelHeaders(req ConversationRequest, targetPath string) http.Header {
	return BuildHeaders(HeaderState{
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
		Accept:         "*/*",
		TargetPath:     targetPath,
	})
}

func solveTurnstileWithRetry(requirementsToken, dx string, solve func(string, string) (string, error)) (string, error) {
	token, _ := solve(requirementsToken, dx)
	if token != "" {
		return token, nil
	}
	token, err := solve(requirementsToken, dx)
	if err != nil {
		return "", err
	}
	if token == "" {
		return "", errors.New("turnstile token is empty")
	}
	return token, nil
}

func initSentinel(ctx context.Context, client Client, req ConversationRequest) (*TurnState, error) {
	proofConfig := NewConfig(req.UserAgent)
	proofConfig.DeviceID = req.DeviceID
	requirementsToken := proofConfig.RequirementsToken()

	prepare, err := postSentinelPrepare(ctx, client, req, requirementsToken)
	if err != nil {
		return nil, err
	}
	if prepare.ForceLogin {
		if !req.Anonymous {
			return nil, newStatusError(http.StatusUnauthorized, "force login required: ChatGPT access token is expired or not accepted")
		}
		return nil, newStatusError(http.StatusForbidden, "force login required")
	}
	if prepare.PrepareToken == "" {
		return nil, errors.New("sentinel prepare token is missing")
	}

	var proofToken string
	if prepare.Proof.Required {
		proofToken = CalcProofToken(prepare, proofConfig)
		if proofToken == "" {
			return nil, newStatusError(http.StatusForbidden, "calculation proof token failure. Please retry the operation")
		}
	}
	var turnstileToken string
	if prepare.Turnstile.DX != "" {
		resolvedToken, solveErr := solveTurnstileWithRetry(requirementsToken, prepare.Turnstile.DX, SolveDX)
		if solveErr != nil {
			return nil, solveErr
		}
		turnstileToken = resolvedToken
	}

	state := &TurnState{
		ProofOfWorkToken:             proofToken,
		TurnstileToken:               turnstileToken,
		ChatRequirementsPrepareToken: prepare.PrepareToken,
		RequirementsToken:            requirementsToken,
		Request:                      req,
		ConversationID:               req.ConversationID,
		ParentMessageID:              req.ParentMessageID,
	}

	chatToken := prepare.Token
	if chatToken == "" {
		chatToken = prepare.PrepareToken
	}
	if prepare.So.Required && prepare.So.CollectorDX != "" && prepare.So.SnapshotDX != "" && chatToken != "" {
		state.soSession = newSOSession(requirementsToken, prepare.So.CollectorDX)
		state.soSnapshotDX = prepare.So.SnapshotDX
		state.soChatToken = chatToken
		state.soFlow = conversationFlow(req)
		state.soSession.Start(ctx)
	}

	finalize, err := postSentinelFinalize(ctx, client, req, prepare.PrepareToken, proofToken, turnstileToken)
	if err != nil {
		return nil, err
	}
	if finalize.Token == "" {
		return nil, errors.New("sentinel finalize token is missing")
	}
	state.TurnStileToken = finalize.Token
	state.ChatRequirementsToken = finalize.Token
	return state, nil
}

func conversationFlow(req ConversationRequest) string {
	if req.DeviceID != "" {
		return req.DeviceID
	}
	if req.UserAgent != "" {
		return "chatgpt-freeaccount"
	}
	return DefaultFlow
}

func (state *TurnState) ensureSOToken(deviceID string, contexts ...context.Context) (string, error) {
	if state == nil {
		return "", nil
	}
	if state.soSession == nil {
		return state.SOToken, nil
	}
	state.soOnce.Do(func() {
		soResult, err := state.soSession.Snapshot(state.soSnapshotDX, contexts...)
		if err != nil {
			state.soErr = err
			return
		}
		state.soResult = soResult
	})
	if state.soErr != nil {
		// Aurora parity: an unsolvable SO challenge omits the optional SO header instead of
		// failing the turn. Only cancellation still aborts.
		if errors.Is(state.soErr, context.Canceled) || errors.Is(state.soErr, context.DeadlineExceeded) {
			return "", state.soErr
		}
		return "", nil
	}
	state.soMu.Lock()
	defer state.soMu.Unlock()
	if state.SOToken != "" {
		return state.SOToken, nil
	}
	tok, err := BuildToken(state.soResult, state.soChatToken, deviceID, state.soFlow)
	if err != nil {
		return "", err
	}
	state.SOToken = tok
	return state.SOToken, nil
}

func buildSentinelExtraData(conversationID, lastMessageID string, prepareToken string, chatRequirementsToken string, soTokenPresent bool, turnstileTokenPresent bool, proofTokenPresent bool, pingSource string, sequenceNumber int) string {
	if pingSource == "" {
		pingSource = "session_observer_background_submit"
	}
	signals := sentinelExtraSignals{
		PingSource:                   pingSource,
		SOTokenPresent:               boolToStr(soTokenPresent),
		TurnstileTokenPresent:        boolToStr(turnstileTokenPresent),
		ProofTokenPresent:            boolToStr(proofTokenPresent),
		PrepareTokenPresent:          boolToStr(prepareToken != ""),
		ChatRequirementsTokenPresent: boolToStr(chatRequirementsToken != ""),
	}
	data := sentinelExtraData{Version: 1, SequenceNumber: sequenceNumber, Signals: signals}
	if conversationID != "" {
		data.ConversationID = "WEB:" + conversationID
	}
	data.LastMessageID = lastMessageID

	doc := ojson.NewDocString(`{"v":1,"sequence_number":0,"signals":{"ping_source":"","so_token_present":"0","turnstile_token_present":"0","proof_token_present":"0","prepare_token_present":"0","chat_requirements_token_present":"0"}}`)
	_ = doc.Set("v", data.Version)
	_ = doc.Set("sequence_number", data.SequenceNumber)
	_ = doc.Set("signals.ping_source", data.Signals.PingSource)
	_ = doc.Set("signals.so_token_present", data.Signals.SOTokenPresent)
	_ = doc.Set("signals.turnstile_token_present", data.Signals.TurnstileTokenPresent)
	_ = doc.Set("signals.proof_token_present", data.Signals.ProofTokenPresent)
	_ = doc.Set("signals.prepare_token_present", data.Signals.PrepareTokenPresent)
	_ = doc.Set("signals.chat_requirements_token_present", data.Signals.ChatRequirementsTokenPresent)
	if data.ConversationID != "" {
		_ = doc.Set("conversation_id", data.ConversationID)
	}
	if data.LastMessageID != "" {
		_ = doc.Set("last_message_id", data.LastMessageID)
	}
	return base64.StdEncoding.EncodeToString(doc.Bytes())
}

func boolToStr(value bool) string {
	if value {
		return "1"
	}
	return "0"
}

// PostSentinelPing reuses the conversation's existing challenge state.
func PostSentinelPing(ctx context.Context, client Client, state *TurnState) error {
	return postSentinelPingWithSource(ctx, client, state, "session_observer_background_submit", 0)
}

func postSentinelPingWithSource(ctx context.Context, client Client, state *TurnState, pingSource string, sequenceNumber int) error {
	if state == nil {
		return errors.New("sentinel ping: turn state is nil")
	}
	req := state.Request
	apiURL, targetPath := sentinelURL(req, "/sentinel/ping")
	header := sentinelHeaders(req, targetPath)
	if err := applySentinelHeaders(header, state); err != nil {
		return err
	}
	soToken, err := state.ensureSOToken(req.DeviceID, ctx)
	if err != nil {
		return err
	}
	header.Set("Openai-Sentinel-Extra-Data", buildSentinelExtraData(
		state.ConversationID,
		state.ParentMessageID,
		state.ChatRequirementsPrepareToken,
		state.ChatRequirementsToken,
		soToken != "",
		state.TurnstileToken != "",
		state.ProofOfWorkToken != "",
		pingSource,
		sequenceNumber,
	))
	response, err := client.Do(ctx, http.MethodPost, apiURL, header, nil)
	if err != nil {
		return fmt.Errorf("sentinel ping failed: %w", err)
	}
	if response == nil {
		return errors.New("sentinel ping failed: empty response")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return newStatusError(response.StatusCode, "sentinel ping failed: "+readResponseSnippet(response.Body, 500))
	}
	_, _ = io.Copy(io.Discard, response.Body)
	return nil
}

func applySentinelHeaders(header http.Header, state *TurnState, contexts ...context.Context) error {
	if state == nil {
		return nil
	}
	if state.ChatRequirementsToken != "" {
		header.Set("Openai-Sentinel-Chat-Requirements-Token", state.ChatRequirementsToken)
	} else if state.TurnStileToken != "" {
		header.Set("Openai-Sentinel-Chat-Requirements-Token", state.TurnStileToken)
	}
	if state.ChatRequirementsPrepareToken != "" {
		header.Set("Openai-Sentinel-Chat-Requirements-Prepare-Token", state.ChatRequirementsPrepareToken)
	}
	if state.ProofOfWorkToken != "" {
		header.Set("Openai-Sentinel-Proof-Token", state.ProofOfWorkToken)
	}
	if state.TurnstileToken != "" {
		header.Set("Openai-Sentinel-Turnstile-Token", state.TurnstileToken)
	}
	soToken, err := state.ensureSOToken(state.Request.DeviceID, contexts...)
	if err != nil {
		return err
	}
	if soToken != "" {
		header.Set("Openai-Sentinel-So-Token", soToken)
	}
	return nil
}

func postSentinelPrepare(ctx context.Context, client Client, req ConversationRequest, requirementsToken string) (*ChatRequire, error) {
	apiURL, targetPath := sentinelURL(req, "/sentinel/chat-requirements/prepare")
	doc := ojson.NewDocString(`{"p":""}`)
	_ = doc.Set("p", requirementsToken)
	response, err := client.Do(ctx, http.MethodPost, apiURL, sentinelHeaders(req, targetPath), doc.Bytes())
	if err != nil {
		return nil, err
	}
	if response == nil {
		return nil, errors.New("sentinel prepare failed: empty response")
	}
	defer response.Body.Close()
	body, readErr := io.ReadAll(response.Body)
	if readErr != nil {
		return nil, readErr
	}
	if response.StatusCode != http.StatusOK {
		return nil, newStatusError(response.StatusCode, "sentinel prepare failed: "+snippet(body, 500))
	}
	if !ojson.ValidBytes(body) {
		return nil, errors.New("sentinel prepare: invalid JSON response")
	}
	root := ojson.ParseBytes(body)
	result := &ChatRequire{
		Persona:      root.Get("persona").String(),
		Token:        root.Get("token").String(),
		PrepareToken: root.Get("prepare_token").String(),
		Proof: ProofWork{
			Difficulty: root.Get("proofofwork.difficulty").String(),
			Required:   root.Get("proofofwork.required").Bool(),
			Seed:       root.Get("proofofwork.seed").String(),
		},
		So: SoSegment{
			Required:    root.Get("so.required").Bool(),
			CollectorDX: root.Get("so.collector_dx").String(),
			SnapshotDX:  root.Get("so.snapshot_dx").String(),
		},
		ForceLogin: root.Get("force_login").Bool(),
	}
	result.Turnstile.Required = root.Get("turnstile.required").Bool()
	result.Turnstile.DX = root.Get("turnstile.dx").String()
	return result, nil
}

func postSentinelFinalize(ctx context.Context, client Client, req ConversationRequest, prepareToken, proofToken, turnstileToken string) (*sentinelFinalizeResponse, error) {
	apiURL, targetPath := sentinelURL(req, "/sentinel/chat-requirements/finalize")
	doc := ojson.NewDocString(`{"prepare_token":""}`)
	_ = doc.Set("prepare_token", prepareToken)
	if proofToken != "" {
		_ = doc.Set("proofofwork", proofToken)
	}
	if turnstileToken != "" {
		_ = doc.Set("turnstile", turnstileToken)
	}
	response, err := client.Do(ctx, http.MethodPost, apiURL, sentinelHeaders(req, targetPath), doc.Bytes())
	if err != nil {
		return nil, err
	}
	if response == nil {
		return nil, errors.New("sentinel finalize failed: empty response")
	}
	defer response.Body.Close()
	body, readErr := io.ReadAll(response.Body)
	if readErr != nil {
		return nil, readErr
	}
	if response.StatusCode != http.StatusOK {
		return nil, newStatusError(response.StatusCode, "sentinel finalize failed: "+snippet(body, 500))
	}
	if !ojson.ValidBytes(body) {
		return nil, errors.New("sentinel finalize: invalid JSON response")
	}
	root := ojson.ParseBytes(body)
	return &sentinelFinalizeResponse{
		Persona:     root.Get("persona").String(),
		Token:       root.Get("token").String(),
		ExpireAfter: int(root.Get("expire_after").Int()),
	}, nil
}

func buildSentinelReqToken(req ConversationRequest) string {
	proofConfig := NewConfig(req.UserAgent)
	proofConfig.DeviceID = req.DeviceID
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	config := proofConfig.buildConfig(rng, nil, nil)
	config[3] = 2
	return PrefixRequirements + EncodeConfig(config) + Suffix
}

func postSentinelReq(ctx context.Context, client Client, req ConversationRequest, deviceID, flow string) (*sentinelReqResponse, error) {
	if flow == "" {
		flow = "conversation"
	}
	if deviceID == "" {
		deviceID = req.DeviceID
	}
	reqToken := buildSentinelReqToken(req)
	apiURL, targetPath := sentinelURL(req, "/sentinel/req")
	doc := ojson.NewDocString(`{"p":"","id":"","flow":""}`)
	_ = doc.Set("p", reqToken)
	_ = doc.Set("id", deviceID)
	_ = doc.Set("flow", flow)
	header := sentinelHeaders(req, targetPath)
	header.Set("Content-Type", "text/plain;charset=UTF-8")
	if req.ConversationID == "" {
		header.Set("Referer", "https://chatgpt.com/backend-api/sentinel/frame.html?sv=20260423af3c")
	}
	response, err := client.Do(ctx, http.MethodPost, apiURL, header, doc.Bytes())
	if err != nil {
		return nil, err
	}
	if response == nil {
		return nil, errors.New("sentinel req failed: empty response")
	}
	defer response.Body.Close()
	body, readErr := io.ReadAll(response.Body)
	if readErr != nil {
		return nil, readErr
	}
	if response.StatusCode != http.StatusOK {
		return nil, newStatusError(response.StatusCode, "sentinel req failed: "+snippet(body, 500))
	}
	if !ojson.ValidBytes(body) {
		return nil, errors.New("sentinel req: invalid JSON response")
	}
	root := ojson.ParseBytes(body)
	return &sentinelReqResponse{
		Token:     root.Get("token").String(),
		Flow:      root.Get("flow").String(),
		ExpiresAt: root.Get("expires_at").Int(),
		ChatReq:   root.Get("chat_req").String(),
		Persona:   root.Get("persona").String(),
	}, nil
}

func readResponseSnippet(body io.Reader, limit int64) string {
	if body == nil {
		return ""
	}
	data, _ := io.ReadAll(io.LimitReader(body, limit))
	return snippet(data, limit)
}

func snippet(body []byte, limit int64) string {
	if limit >= 0 && int64(len(body)) > limit {
		body = body[:limit]
	}
	return strings.TrimSpace(string(body))
}
