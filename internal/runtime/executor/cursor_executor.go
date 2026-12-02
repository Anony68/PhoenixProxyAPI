package executor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	cursorauth "github.com/Anony68/PhoenixProxyAPI/internal/auth/cursor"
	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	"github.com/Anony68/PhoenixProxyAPI/internal/runtime/executor/helps"
	"github.com/Anony68/PhoenixProxyAPI/internal/thinking"
	"github.com/Anony68/PhoenixProxyAPI/internal/util"
	cliproxyauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/executor"
	coreusage "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/usage"
	sdktranslator "github.com/Anony68/PhoenixProxyAPI/sdk/translator"
	"github.com/MoeForge/moego/ojson"
	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
)

const (
	cursorAgentRunPath        = "/agent.v1.AgentService/Run"
	cursorServerConfigPath    = "/aiserver.v1.ServerConfigService/GetServerConfig"
	cursorDefaultAgentOrigin  = "https://agent.api5.cursor.sh"
	cursorAgentURLCacheTTL    = time.Hour
	cursorConnectUserAgent    = "connect-es/1.6.1"
	cursorEndReasonToolCalls  = "tool_calls"
	cursorEndReasonTurnEnded  = "turn_ended"
	cursorEndReasonServerDone = "server_end"
)

// CursorExecutor talks to Cursor's agent.v1.AgentService/Run (Connect-RPC
// bidirectional stream over HTTP/2). Requests are translated to OpenAI chat
// completions first, so every client format reaches Cursor the same way.
type CursorExecutor struct {
	cfg *config.Config

	agentURLMu    sync.Mutex
	agentURLCache map[string]cursorAgentURLEntry
}

type cursorAgentURLEntry struct {
	origin  string
	expires time.Time
}

// NewCursorExecutor creates a Cursor executor.
func NewCursorExecutor(cfg *config.Config) *CursorExecutor {
	return &CursorExecutor{cfg: cfg, agentURLCache: map[string]cursorAgentURLEntry{}}
}

// Identifier returns the provider key.
func (e *CursorExecutor) Identifier() string { return cursorauth.Provider }

func cursorAccessToken(auth *cliproxyauth.Auth) string {
	if auth == nil || auth.Metadata == nil {
		return ""
	}
	token, _ := auth.Metadata["access_token"].(string)
	return cursorauth.StripTokenPrefix(strings.TrimSpace(token))
}

// PrepareRequest injects the Cursor bearer token.
func (e *CursorExecutor) PrepareRequest(req *http.Request, auth *cliproxyauth.Auth) error {
	if req == nil {
		return nil
	}
	if token := cursorAccessToken(auth); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	var attrs map[string]string
	if auth != nil {
		attrs = auth.Attributes
	}
	util.ApplyCustomHeadersFromAttrs(req, attrs)
	return nil
}

// HttpRequest injects Cursor credentials and executes req.
func (e *CursorExecutor) HttpRequest(ctx context.Context, auth *cliproxyauth.Auth, req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("cursor executor: request is nil")
	}
	if ctx == nil {
		ctx = req.Context()
	}
	httpReq := req.WithContext(ctx)
	if err := e.PrepareRequest(httpReq, auth); err != nil {
		return nil, err
	}
	return helps.NewProxyAwareHTTPClient(ctx, e.cfg, auth, 0).Do(httpReq)
}

// Refresh exchanges the stored refresh token via auth/exchange_user_api_key.
func (e *CursorExecutor) Refresh(ctx context.Context, auth *cliproxyauth.Auth) (*cliproxyauth.Auth, error) {
	if refreshed, handled, err := helps.RefreshAuthViaHome(ctx, e.cfg, auth); handled {
		return refreshed, err
	}
	if auth == nil {
		return nil, fmt.Errorf("cursor executor: auth is nil")
	}
	refreshToken, _ := auth.Metadata["refresh_token"].(string)
	if strings.TrimSpace(refreshToken) == "" {
		// Access-only imports cannot refresh; the user re-imports when the token expires.
		return auth, nil
	}
	// Timeouts are allowed during credential acquisition.
	client := helps.NewProxyAwareHTTPClient(ctx, e.cfg, auth, 30*time.Second)
	td, err := cursorauth.Refresh(ctx, client, refreshToken)
	if err != nil {
		if errors.Is(err, cursorauth.ErrRefreshUnauthorized) {
			return nil, statusErr{code: http.StatusUnauthorized, msg: err.Error()}
		}
		return nil, err
	}
	updated := auth.Clone()
	if updated.Metadata == nil {
		updated.Metadata = map[string]any{}
	}
	updated.Metadata["access_token"] = td.AccessToken
	updated.Metadata["refresh_token"] = td.RefreshToken
	updated.Metadata["expired"] = td.ExpiresAt.UTC().Format(time.RFC3339)
	updated.Metadata["last_refresh"] = time.Now().UTC().Format(time.RFC3339)
	return updated, nil
}

// CountTokens estimates tokens; Cursor has no count endpoint.
func (e *CursorExecutor) CountTokens(_ context.Context, _ *cliproxyauth.Auth, req cliproxyexecutor.Request, _ cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	tokens := int64(len(req.Payload) / 4)
	return cliproxyexecutor.Response{Payload: []byte(fmt.Sprintf(`{"total_tokens":%d,"input_tokens":%d}`, tokens, tokens))}, nil
}

// cursorRequest is a request translated to OpenAI chat with payload rules applied.
type cursorRequest struct {
	openAIBody     []byte
	parsed         ojson.Result
	tools          ojson.Result
	conversationID string
	// wireConversationID is the session-stable id Cursor sees for prompt-cache affinity;
	// conversationID stays the per-request session-manager key.
	wireConversationID string
	hasConversationID  bool
	bridgeTools        []helps.CursorBridgeTool
	platform           string
	todoHistory        []helps.CursorTodoHistoryItem
}

func (e *CursorExecutor) translate(ctx context.Context, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, baseModel string, stream bool) (*cursorRequest, error) {
	from := opts.SourceFormat
	to := sdktranslator.FormatOpenAI
	original := req.Payload
	if len(opts.OriginalRequest) > 0 {
		original = opts.OriginalRequest
	}
	originalTranslated := helps.TranslateRequestWithCodexMultiAgentV2(ctx, opts.Headers, e.cfg, from, to, baseModel, bytes.Clone(original), stream)
	body, err := helps.TranslateRequestReturningError(ctx, opts.Headers, e.cfg, from, to, baseModel, bytes.Clone(req.Payload), stream, false)
	if err != nil {
		return nil, err
	}
	doc := ojson.NewDoc(body)
	if err = doc.Set("model", baseModel); err != nil {
		return nil, fmt.Errorf("cursor executor: set model: %w", err)
	}
	// Payload rules are the last semantic step; the protobuf below only re-encodes the result.
	helps.ApplyPayloadConfigWithRequestDoc(e.cfg, baseModel, to.String(), from.String(), "", doc, originalTranslated, helps.PayloadRequestedModel(opts, req.Model), helps.PayloadRequestPath(opts), opts.Headers)
	body = doc.Bytes()

	parsed := ojson.ParseBytes(body)
	tools := parsed.Get("tools")
	if parsed.Get("tool_choice").String() == "none" || !tools.IsArray() || len(tools.Array()) == 0 {
		tools = ojson.Result{}
	}
	r := &cursorRequest{openAIBody: body, parsed: parsed, tools: tools, conversationID: parsed.Get("conversation_id").String()}
	r.hasConversationID = r.conversationID != ""
	r.bridgeTools = helps.CursorBridgeTools(tools, parsed.Get("tool_choice"))
	r.platform = helps.InferCursorClientPlatform(parsed.Get("messages"))
	r.todoHistory = helps.ExtractCursorTodoHistory(parsed.Get("messages"))
	if !r.hasConversationID {
		r.conversationID = uuid.NewString()
	}
	return r, nil
}

// buildFrame encodes the cold-path RunRequest: full flattened history plus
// images from every user message. Image bytes are also stored in blobs.
func (r *cursorRequest) buildFrame(ctx context.Context) ([]byte, map[string][]byte, string, error) {
	var urls []string
	for _, m := range r.parsed.Get("messages").Array() {
		if m.Get("role").String() == "user" {
			urls = append(urls, helps.ExtractCursorImageURLs(m.Get("content"))...)
		}
	}
	var images []helps.CursorImage
	if len(urls) > 0 {
		var err error
		if images, err = helps.ResolveCursorImages(ctx, urls); err != nil {
			var imageErr *helps.CursorImageError
			if errors.As(err, &imageErr) {
				return nil, nil, "", statusErr{code: http.StatusBadRequest, msg: imageErr.Msg}
			}
			return nil, nil, "", err
		}
	}
	blobs := map[string][]byte{}
	userText := helps.BuildCursorUserText(r.parsed, r.tools.IsArray())
	conversationID := r.wireConversationID
	if conversationID == "" {
		conversationID = r.conversationID
	}
	frame := helps.EncodeCursorRunRequest(helps.CursorRunInput{
		Model:          r.parsed.Get("model").String(),
		UserText:       userText,
		ConversationID: conversationID,
		Tools:          r.tools,
		Images:         images,
		Blobs:          blobs,
	})
	return frame, blobs, userText, nil
}

// resolveAgentOrigin asks GetServerConfig which agent host serves this account
// (privacy-mode URL), caching it per token for an hour.
func (e *CursorExecutor) resolveAgentOrigin(ctx context.Context, client *http.Client, token string) string {
	sum := sha256.Sum256([]byte(token))
	key := fmt.Sprintf("%x", sum[:16])
	e.agentURLMu.Lock()
	if entry, ok := e.agentURLCache[key]; ok && time.Now().Before(entry.expires) {
		e.agentURLMu.Unlock()
		return entry.origin
	}
	e.agentURLMu.Unlock()

	origin := cursorDefaultAgentOrigin
	req, errReq := http.NewRequestWithContext(ctx, http.MethodPost, cursorauth.APIBaseURL+cursorServerConfigPath, bytes.NewReader(nil))
	if errReq == nil {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Connect-Protocol-Version", "1")
		req.Header.Set("Content-Type", "application/proto")
		req.Header.Set("User-Agent", cursorConnectUserAgent)
		req.Header.Set("X-Cursor-Client-Type", "cli")
		req.Header.Set("X-Cursor-Client-Version", helps.CursorAgentClientVersion())
		if resp, errDo := client.Do(req); errDo == nil {
			data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				if parsed := helps.ParseCursorAgentOrigin(data); parsed != "" {
					origin = parsed
				}
			}
		}
	}
	e.agentURLMu.Lock()
	e.agentURLCache[key] = cursorAgentURLEntry{origin: origin, expires: time.Now().Add(cursorAgentURLCacheTTL)}
	e.agentURLMu.Unlock()
	return origin
}

// cursorConn is an open bidirectional Run stream. Its context is detached from
// the request that opened it so a retained session survives that request.
type cursorConn struct {
	url    string
	resp   *http.Response
	pw     *io.PipeWriter
	cancel context.CancelFunc
	writeM sync.Mutex
	once   sync.Once
}

// Write sends one frame on the request half of the stream.
func (c *cursorConn) Write(frame []byte) error {
	c.writeM.Lock()
	defer c.writeM.Unlock()
	_, err := c.pw.Write(frame)
	return err
}

// Close tears the stream down; safe to call more than once.
func (c *cursorConn) Close() {
	c.once.Do(func() {
		_ = c.pw.Close()
		c.cancel()
		if c.resp != nil {
			if errClose := c.resp.Body.Close(); errClose != nil {
				log.Debugf("cursor executor: close response body: %v", errClose)
			}
		}
	})
}

func (e *CursorExecutor) open(ctx context.Context, auth *cliproxyauth.Auth, frame, logBody []byte, reporter *helps.UsageReporter) (*cursorConn, error) {
	token := cursorAccessToken(auth)
	if token == "" {
		return nil, statusErr{code: http.StatusUnauthorized, msg: "cursor access token missing"}
	}
	connCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	client := reporter.TrackHTTPClient(helps.NewProxyAwareHTTPClient(connCtx, e.cfg, auth, 0))
	target := e.resolveAgentOrigin(ctx, client, token) + cursorAgentRunPath

	pr, pw := io.Pipe()
	conn := &cursorConn{url: target, pw: pw, cancel: cancel}
	httpReq, errReq := http.NewRequestWithContext(connCtx, http.MethodPost, target, pr)
	if errReq != nil {
		conn.Close()
		return nil, errReq
	}
	requestID := uuid.NewString()
	traceParent := fmt.Sprintf("00-%s-%s-01", strings.ReplaceAll(uuid.NewString(), "-", ""), strings.ReplaceAll(uuid.NewString(), "-", "")[:16])
	httpReq.ContentLength = -1
	httpReq.Header.Set("Authorization", "Bearer "+token)
	httpReq.Header.Set("Backend-Traceparent", traceParent)
	httpReq.Header.Set("Traceparent", traceParent)
	httpReq.Header.Set("Connect-Accept-Encoding", "gzip")
	// Go adds "Accept-Encoding: gzip" by default; an HTTP-level gzip of the Connect
	// stream would buffer frames until the compressor flushes. Node sends none.
	httpReq.Header.Set("Accept-Encoding", "identity")
	httpReq.Header.Set("Connect-Protocol-Version", "1")
	httpReq.Header.Set("Content-Type", "application/connect+proto")
	httpReq.Header.Set("User-Agent", cursorConnectUserAgent)
	httpReq.Header.Set("X-Cursor-Client-Type", "cli")
	httpReq.Header.Set("X-Cursor-Client-Version", helps.CursorAgentClientVersion())
	httpReq.Header.Set("X-Ghost-Mode", "true")
	httpReq.Header.Set("X-Original-Request-Id", requestID)
	httpReq.Header.Set("X-Request-Id", requestID)
	var attrs map[string]string
	if auth != nil {
		attrs = auth.Attributes
	}
	util.ApplyCustomHeadersFromAttrs(httpReq, attrs)
	e.recordRequest(ctx, auth, target, httpReq.Header.Clone(), logBody)

	// The request body stays open: Cursor stops responding once the client half-closes.
	go func() {
		if errWrite := conn.Write(frame); errWrite != nil {
			log.Debugf("cursor executor: write run request: %v", errWrite)
		}
	}()
	resp, errDo := client.Do(httpReq)
	if errDo != nil {
		_ = pw.CloseWithError(errDo)
		conn.Close()
		helps.RecordAPIResponseError(ctx, e.cfg, errDo)
		return nil, errDo
	}
	conn.resp = resp
	helps.RecordAPIResponseMetadata(ctx, e.cfg, resp.StatusCode, resp.Header.Clone())
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		conn.Close()
		helps.AppendAPIResponseChunk(ctx, e.cfg, body)
		code, msg := cursorErrorFromJSON(body)
		if code == 0 {
			code, msg = resp.StatusCode, string(body)
		}
		return nil, cursorStatusErr(code, msg)
	}
	return conn, nil
}

func (e *CursorExecutor) recordRequest(ctx context.Context, auth *cliproxyauth.Auth, target string, headers http.Header, body []byte) {
	var authID, authLabel, authType, authValue string
	if auth != nil {
		authID, authLabel = auth.ID, auth.Label
		authType, authValue = auth.AccountInfo()
	}
	helps.RecordAPIRequest(ctx, e.cfg, helps.UpstreamRequestLog{
		URL: target, Method: http.MethodPost, Headers: headers, Body: body,
		Provider: e.Identifier(), AuthID: authID, AuthLabel: authLabel, AuthType: authType, AuthValue: authValue,
	})
}

// cursorRun is one request bound to a session: either an inline resume of a
// retained stream or a freshly opened one.
type cursorRun struct {
	req     *cursorRequest
	session *helps.CursorSession
	conn    *cursorConn
}

// start resumes a retained session when the request carries tool results for
// its pending calls; otherwise it opens a new stream with the full history.
func (e *CursorExecutor) start(ctx context.Context, auth *cliproxyauth.Auth, r *cursorRequest, reporter *helps.UsageReporter) (*cursorRun, error) {
	messages := r.parsed.Get("messages").Array()
	sessions := helps.CursorSessions
	var scope string
	if auth != nil {
		scope = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%q/%q/%q", coreusage.AccessProviderFromContext(ctx), coreusage.APIKeyFromContext(ctx), auth.ID))))
	}
	embeddedResults := helps.ExtractEmbeddedCursorToolResults(r.parsed.Get("messages"))
	var ids []string
	for _, m := range messages {
		if id := m.Get("tool_call_id").String(); m.Get("role").String() == "tool" && id != "" {
			ids = append(ids, id)
		}
	}
	for _, embedded := range embeddedResults {
		ids = append(ids, embedded.ToolCallID)
	}
	var conversationID string
	if r.hasConversationID {
		conversationID = r.conversationID
	}
	session := sessions.FindByToolCallIDs(scope, conversationID, ids)
	if session != nil {
		matched, failed := 0, false
		for _, m := range messages {
			id := m.Get("tool_call_id").String()
			if m.Get("role").String() != "tool" || !sessions.HasPending(session, id) {
				continue
			}
			content := ""
			if c := m.Get("content"); c.Type == ojson.String {
				content = c.String()
			}
			if !sessions.SendToolResult(session, id, content, false) {
				failed = true
				break
			}
			matched++
		}
		// The translator also embeds <tool_result> XML in user messages. Those never appear
		// as role:"tool", so send any id still pending.
		if !failed {
			for _, embedded := range embeddedResults {
				if !sessions.HasPending(session, embedded.ToolCallID) {
					continue
				}
				if !sessions.SendToolResult(session, embedded.ToolCallID, embedded.Result, false) {
					failed = true
					break
				}
				matched++
			}
		}
		conn, ok := session.Conn.(*cursorConn)
		if matched > 0 && !failed && ok {
			e.recordRequest(ctx, auth, conn.url+" (inline resume)", nil, r.openAIBody)
			return &cursorRun{req: r, session: session, conn: conn}, nil
		}
		sessions.Close(session)
	}
	r.wireConversationID = helps.CursorWireConversationID(r.parsed, util.SessionIDFromContext(ctx), scope)
	frame, blobs, _, err := r.buildFrame(ctx)
	if err != nil {
		return nil, err
	}
	conn, err := e.open(ctx, auth, frame, r.openAIBody, reporter)
	if err != nil {
		return nil, err
	}
	return &cursorRun{req: r, session: sessions.Open(scope, r.conversationID, conn, blobs), conn: conn}, nil
}

// drive runs one turn on the run's stream; a cancelled caller context closes the stream.
func (run *cursorRun) drive(ctx context.Context, turn *cursorTurn) error {
	turn.blobs = run.session.Blobs
	if turn.blobs == nil {
		turn.blobs = map[string][]byte{}
	}
	turn.bridgeTools, turn.platform, turn.todoHistory = run.req.bridgeTools, run.req.platform, run.req.todoHistory
	stop := context.AfterFunc(ctx, run.conn.Close)
	defer stop()
	// OmniRoute parity (CURSOR_STREAM_TIMEOUT_MS, default 300 s): an idle timeout
	// on one turn. The timer resets on every successful frame read so a long but
	// active turn is not killed; only a stuck upstream triggers it.
	turn.resetTimeout = func() {}
	timer := time.AfterFunc(cursorStreamTimeout(), func() {
		turn.timedOut.Store(true)
		log.Debug("cursor executor: stream idle timeout fired")
		run.conn.Close()
	})
	defer timer.Stop()
	turn.resetTimeout = func() { timer.Reset(cursorStreamTimeout()) }
	turn.watchUnknownExec = func(expire func()) func() {
		watchdog := time.AfterFunc(15*time.Second, func() {
			expire()
			run.conn.Close()
		})
		return func() { watchdog.Stop() }
	}
	return turn.drive(ctx, run.conn.resp.Body, run.conn.Write)
}

// cursorStreamTimeout reads CURSOR_STREAM_TIMEOUT_MS; invalid or non-positive values use 300000.
func cursorStreamTimeout() time.Duration {
	if ms, err := strconv.Atoi(strings.TrimSpace(os.Getenv("CURSOR_STREAM_TIMEOUT_MS"))); err == nil && ms > 0 {
		return time.Duration(ms) * time.Millisecond
	}
	return 300 * time.Second
}

// finish keeps the stream for the next tool-result request when the turn ended
// on MCP tool calls; otherwise it closes the session.
func (run *cursorRun) finish(turn *cursorTurn, err error) {
	sessions := helps.CursorSessions
	for id, call := range turn.pending {
		sessions.AddPending(run.session, id, call)
	}
	for id, call := range turn.pendingBuiltin {
		sessions.AddPendingBuiltin(run.session, id, call)
	}
	held := len(turn.pending) > 0 || len(turn.pendingBuiltin) > 0
	sessions.Release(run.session, err == nil && turn.endReason == cursorEndReasonToolCalls && held && !turn.coldResume)
}

// cursorRetryableTurn reports a 503 that ended the turn before any text or tool call was emitted.
func cursorRetryableTurn(turn *cursorTurn, err error) bool {
	var se statusErr
	if !errors.As(err, &se) || se.code != http.StatusServiceUnavailable {
		return false
	}
	return turn.content.Len() == 0 && len(turn.toolCalls) == 0 && len(turn.pending) == 0 && len(turn.pendingBuiltin) == 0
}

// cursorStatusErr carries the reset time of a usage-limit 429 ("It resets in 3 days") as the
// retry hint, so the account is not called again until then. Account-wide limits are
// credential-scoped; a model entitlement (404) cools only that model.
func cursorStatusErr(code int, msg string) statusErr {
	err := statusErr{code: code, msg: msg}
	if code == http.StatusTooManyRequests {
		err.retryAfter = helps.CursorResetHint(msg)
		// Cursor usage limits are account-wide (OmniRoute keeps Cursor off its per-model quota list).
		err.credentialScoped = true
	}
	return err
}

// cursorErrorFromJSON maps a Connect JSON error ({"error":{"code","message"}}) to an HTTP status.
func cursorErrorFromJSON(body []byte) (int, string) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return 0, ""
	}
	errNode := ojson.ParseBytes(trimmed).Get("error")
	if !errNode.Exists() {
		return 0, ""
	}
	code := errNode.Get("code").String()
	msg := firstNonEmpty(helps.CursorErrorDetailText(errNode.Get("details.0")), errNode.Get("message").String(), code, "cursor upstream error")
	if status := helps.ClassifyCursorError(code, msg); status != 0 {
		return status, msg
	}
	lower := strings.ToLower(code + " " + msg)
	switch {
	case strings.Contains(lower, "resource_exhausted"), strings.Contains(lower, "rate limit"), strings.Contains(lower, "quota"), strings.Contains(lower, "too many requests"):
		return http.StatusTooManyRequests, msg
	case strings.Contains(lower, "unauthenticated"):
		return http.StatusUnauthorized, msg
	case strings.Contains(lower, "permission_denied"):
		return http.StatusForbidden, msg
	case strings.Contains(lower, "invalid_argument"), strings.Contains(lower, "not found"):
		return http.StatusBadRequest, msg
	case strings.Contains(lower, "unavailable"):
		return http.StatusServiceUnavailable, msg
	default:
		return http.StatusBadGateway, msg
	}
}

type cursorToolCall struct {
	ID, Name, Arguments string
}

// cursorTurn accumulates one Run response and emits OpenAI chat.completion.chunk lines.
type cursorTurn struct {
	id       string
	created  int64
	model    string
	composer bool
	emit     func([]byte)

	roleSent        bool
	content         strings.Builder
	thinking        strings.Builder
	composerEmitted int
	composerStream  helps.CursorComposerStream
	composerInline  bool
	toolCalls       []cursorToolCall
	pending         map[string]helps.CursorPendingCall
	tokens          int64
	receivedText    bool
	endReason       string
	upstreamErr     error
	acked           map[string]bool
	blobs           map[string][]byte
	bridgeTools     []helps.CursorBridgeTool
	platform        string
	todoHistory     []helps.CursorTodoHistoryItem
	// coldResume marks a bridged built-in call whose result cannot resume on this stream.
	coldResume bool
	// pendingBuiltin holds native execs kept open for a client tool result, answered as the
	// exec's success on this stream instead of a rejection (OmniRoute pendingBuiltinExecs).
	pendingBuiltin map[string]helps.CursorPendingBuiltinExec
	// toolActivitySinceText guards the composer KV-after-text terminator: a KV checkpoint after
	// an internal or streaming tool call is a save, not the end of the turn.
	toolActivitySinceText bool
	// unknownExecVariant records an exec this build cannot answer; an idle watchdog fails the
	// turn fast instead of burning the full safety timeout on heartbeats.
	unknownExecVariant int
	watchUnknownExec   func(expire func()) func()
	scrubber           *helps.CursorNarrationScrubber
	timedOut           atomic.Bool
	truncatedByTimeout bool
	resetTimeout       func()
}

func newCursorTurn(model string, emit func([]byte)) *cursorTurn {
	return &cursorTurn{
		id:             fmt.Sprintf("chatcmpl-cursor-%d", time.Now().UnixMilli()),
		created:        time.Now().Unix(),
		model:          model,
		composer:       helps.IsCursorComposerModel(model),
		emit:           emit,
		pending:        map[string]helps.CursorPendingCall{},
		acked:          map[string]bool{},
		blobs:          map[string][]byte{},
		pendingBuiltin: map[string]helps.CursorPendingBuiltinExec{},
	}
}

// initScrubber wires the narration holdback machine; recovered calls become structured calls.
func (t *cursorTurn) initScrubber() {
	t.scrubber = helps.NewCursorNarrationScrubber(func(tc helps.CursorNarratedToolCall) {
		idx := len(t.toolCalls)
		t.toolCalls = append(t.toolCalls, cursorToolCall{ID: tc.ID, Name: tc.Name, Arguments: tc.Arguments})
		t.chunk(map[string]any{"tool_calls": []any{map[string]any{"index": idx, "id": tc.ID, "type": "function", "function": map[string]any{"name": tc.Name, "arguments": tc.Arguments}}}}, nil)
	})
}

func (t *cursorTurn) chunk(delta map[string]any, finish any) {
	if t.emit == nil {
		return
	}
	if !t.roleSent {
		t.roleSent = true
		t.chunk(map[string]any{"role": "assistant", "content": ""}, nil)
	}
	data, _ := json.Marshal(map[string]any{
		"id": t.id, "object": "chat.completion.chunk", "created": t.created, "model": t.model,
		"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
	})
	t.emit(append([]byte("data: "), data...))
}

// addToolCall emits an exec_mcp tool call as an init chunk plus an arguments chunk.
func (t *cursorTurn) addToolCall(name string, args map[string]any) string {
	if args == nil {
		args = map[string]any{}
	}
	argsJSON, _ := json.Marshal(args)
	return t.addStructuredCall(name, string(argsJSON))
}

// addStructuredCall emits one tool call whose arguments are already JSON.
func (t *cursorTurn) addStructuredCall(name, argsJSON string) string {
	call := cursorToolCall{ID: "call_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:24], Name: name, Arguments: argsJSON}
	idx := len(t.toolCalls)
	t.toolCalls = append(t.toolCalls, call)
	t.chunk(map[string]any{"tool_calls": []any{map[string]any{"index": idx, "id": call.ID, "type": "function", "function": map[string]any{"name": name, "arguments": ""}}}}, nil)
	t.chunk(map[string]any{"tool_calls": []any{map[string]any{"index": idx, "function": map[string]any{"arguments": call.Arguments}}}}, nil)
	return call.ID
}

// addComposerToolCalls emits inline composer tool calls, one complete chunk each.
func (t *cursorTurn) addComposerToolCalls(calls []helps.CursorComposerToolCall) {
	for _, c := range calls {
		idx := len(t.toolCalls)
		t.toolCalls = append(t.toolCalls, cursorToolCall{ID: c.ID, Name: c.Name, Arguments: c.Arguments})
		t.chunk(map[string]any{"tool_calls": []any{map[string]any{"index": idx, "id": c.ID, "type": "function", "function": map[string]any{"name": c.Name, "arguments": c.Arguments}}}}, nil)
	}
}

// reply sends one frame back on the stream and logs its kind (never its content).
func (t *cursorTurn) reply(kind string, frame []byte, write func([]byte) error) {
	if err := write(frame); err != nil {
		log.Debugf("cursor executor: send %s reply failed: %v", kind, err)
		return
	}
	log.Debugf("cursor executor: sent %s reply (%d bytes)", kind, len(frame))
}

// logFrame records the kinds in one server frame for stall diagnosis.
func logCursorFrame(flags byte, size int, msg helps.CursorServerMessage) {
	if !log.IsLevelEnabled(log.DebugLevel) {
		return
	}
	counts := map[string]int{}
	var unknownUpdates []int
	for _, d := range msg.Deltas {
		counts[d.Kind]++
		if d.Kind == helps.CursorDeltaUnknown {
			unknownUpdates = append(unknownUpdates, d.Field)
		}
	}
	execVariant, kv := 0, ""
	if msg.Exec != nil {
		execVariant = msg.Exec.Variant
	}
	if msg.KV != nil {
		kv = "set_blob"
		if msg.KV.Get {
			kv = "get_blob"
		}
	}
	log.Debugf("cursor executor: frame flags=%d bytes=%d updates=%v unknown_updates=%v exec_variant=%d kv=%s unknown_fields=%v", flags, size, counts, unknownUpdates, execVariant, kv, msg.Unknown)
}

// handleFrame processes one decoded frame payload; write sends replies on the open stream.
func (t *cursorTurn) handleFrame(flags byte, payload []byte, write func([]byte) error) {
	if code, msg := cursorErrorFromJSON(payload); code != 0 {
		log.Debugf("cursor executor: frame flags=%d bytes=%d error status=%d message=%q", flags, len(payload), code, msg)
		if t.content.Len() == 0 {
			t.upstreamErr = cursorStatusErr(code, msg)
		} else {
			log.Warnf("cursor executor: upstream error after partial output, reply is truncated (status=%d message=%q content_chars=%d tool_calls=%d)", code, msg, t.content.Len(), len(t.toolCalls))
		}
		t.endReason = cursorEndReasonServerDone
		return
	}
	if flags&2 != 0 {
		// End-of-stream trailer without an error.
		log.Debugf("cursor executor: frame flags=%d bytes=%d end-of-stream", flags, len(payload))
		t.endReason = cursorEndReasonServerDone
		return
	}
	msg, err := helps.DecodeCursorServerMessage(payload)
	if err != nil {
		log.Debugf("cursor executor: skip undecodable frame flags=%d bytes=%d: %v", flags, len(payload), err)
		return
	}
	logCursorFrame(flags, len(payload), msg)
	if id, variant, ok := helps.DecodeCursorInteractionQuery(payload); ok {
		if response := helps.EncodeCursorInteractionResponse(id, variant); response != nil {
			t.reply(fmt.Sprintf("interaction_response(variant=%d)", variant), response, write)
		}
	}
	if kv := msg.KV; kv != nil {
		key := fmt.Sprintf("%x", kv.BlobID)
		if !kv.Get {
			t.blobs[key] = kv.BlobData
		}
		kind := "kv_set_blob"
		if kv.Get {
			kind = "kv_get_blob"
		}
		t.reply(kind, helps.EncodeCursorKVReply(kv, t.blobs[key]), write)
	}
	if ev := msg.Exec; ev != nil {
		dedup := fmt.Sprintf("%d:%s:%d", ev.Variant, ev.ExecID, ev.MsgID)
		if !t.acked[dedup] {
			t.acked[dedup] = true
			switch ev.Variant {
			case helps.CursorExecRequestContext:
				t.reply("request_context", helps.EncodeCursorRequestContextAck(ev.MsgID, ev.ExecID), write)
			case helps.CursorExecMcpState:
				t.reply("mcp_state", helps.EncodeCursorMcpState(ev.MsgID, ev.ExecID), write)
			case helps.CursorExecMCP:
				id := t.addToolCall(ev.ToolName, ev.Args)
				t.pending[id] = helps.CursorPendingCall{MsgID: ev.MsgID, ExecID: ev.ExecID, ToolName: ev.ToolName}
				t.endReason = cursorEndReasonToolCalls
				log.Debugf("cursor executor: mcp tool call surfaced (exec msg %d)", ev.MsgID)
			default:
				// Cursor often picks its native Shell/Read even when client tools exist.
				// Held kinds keep the exec open and answer it with the client tool result;
				// other kinds are rejected upstream and cold-resumed.
				bridge := helps.BridgeCursorBuiltinTool(ev, t.bridgeTools, t.platform)
				held := bridge != nil && helps.CursorHeldExecVariant(ev.Variant)
				if !held {
					if rejection := helps.EncodeCursorExecRejection(ev, helps.CursorBuiltinToolRejectReason); rejection != nil {
						t.reply(fmt.Sprintf("exec_rejection(variant=%d)", ev.Variant), rejection, write)
					} else if bridge == nil {
						log.Debugf("cursor executor: no reply for unknown exec variant %d (msg %d)", ev.Variant, ev.MsgID)
						t.unknownExecVariant = ev.Variant
					}
				}
				if bridge != nil {
					id := t.addStructuredCall(bridge.ToolName, bridge.Arguments)
					if held {
						t.pendingBuiltin[id] = helps.CursorPendingBuiltinExecFromEvent(ev)
						t.endReason = cursorEndReasonToolCalls
						log.Debugf("cursor executor: bridged native exec variant %d to client tool (held)", ev.Variant)
					} else {
						t.coldResume = true
						t.endReason = cursorEndReasonToolCalls
						log.Debugf("cursor executor: bridged native exec variant %d to client tool", ev.Variant)
					}
				}
			}
		}
	}
	for _, d := range msg.Deltas {
		switch d.Kind {
		case helps.CursorDeltaNativeTodoWrite:
			dedup := "native_todo_write:" + d.Todo.ToolCallID
			if t.acked[dedup] {
				continue
			}
			t.acked[dedup] = true
			if bridge := helps.BridgeCursorNativeTodoWrite(d.Todo, t.bridgeTools, t.todoHistory); bridge != nil {
				t.addStructuredCall(bridge.ToolName, bridge.Arguments)
				t.coldResume = true
				t.endReason = cursorEndReasonToolCalls
				log.Debug("cursor executor: bridged native todo_write to client tool")
			}
		case helps.CursorDeltaText:
			if d.Text == "" {
				continue
			}
			t.receivedText = true
			t.toolActivitySinceText = false
			if t.scrubber != nil {
				safe := t.scrubber.Feed(d.Text)
				t.content.WriteString(safe)
				if safe != "" {
					t.chunk(map[string]any{"content": safe}, nil)
				}
			} else {
				t.content.WriteString(d.Text)
				t.chunk(map[string]any{"content": d.Text}, nil)
			}
		case helps.CursorDeltaThinking:
			if d.Text == "" {
				continue
			}
			t.receivedText = true
			t.toolActivitySinceText = false
			t.thinking.WriteString(d.Text)
			if !t.composer {
				t.chunk(map[string]any{"reasoning_content": d.Text}, nil)
				continue
			}
			// Composer streams its visible reply after the last </think> in the
			// thinking channel, with optional inline tool-call blocks.
			visible := helps.CursorComposerVisible(t.thinking.String())
			if len(visible) > t.composerEmitted {
				safe, ready, calls := t.composerStream.Feed(visible)
				t.composerEmitted = t.composerStream.Emitted
				if safe != "" {
					t.content.WriteString(safe)
					t.chunk(map[string]any{"content": safe}, nil)
				}
				if ready && len(calls) > 0 && !t.composerInline {
					t.composerInline = true
					t.addComposerToolCalls(calls)
				}
			}
		case helps.CursorDeltaTokens:
			t.tokens += d.Tokens
		case helps.CursorDeltaToolCallStarted:
			t.toolActivitySinceText = true
		case helps.CursorDeltaUnknown:
			// Field 7 is partial_tool_call: it streams a tool call before tool_call_started,
			// and Cursor can save KV blobs in between.
			if d.Field == 7 {
				t.toolActivitySinceText = true
			}
		case helps.CursorDeltaTurnEnded:
			if t.endReason != cursorEndReasonToolCalls {
				t.endReason = cursorEndReasonTurnEnded
			}
		case helps.CursorDeltaToolCallCompleted:
			if len(t.toolCalls) > 0 {
				t.endReason = cursorEndReasonToolCalls
			}
		case helps.CursorDeltaKV:
			// For composer models a KV checkpoint after text marks the end of a plain reply;
			// other models may still send a tool call after it.
			if t.composer && t.receivedText && !t.toolActivitySinceText && t.endReason != cursorEndReasonToolCalls {
				t.endReason = cursorEndReasonTurnEnded
			}
		}
	}
}

// drive reads frames until the turn ends, the stream closes, or ctx is cancelled.
func (t *cursorTurn) drive(ctx context.Context, body io.Reader, write func([]byte) error) error {
	t.initScrubber()
	var unknownExecExpired atomic.Bool
	var watchedVariant int
	var stopWatchdog func()
	defer func() {
		if stopWatchdog != nil {
			stopWatchdog()
		}
	}()
	for t.endReason == "" {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		flags, payload, err := helps.ReadCursorConnectFrame(body)
		// The caller hung up: report the cancel so the credential is not cooled down.
		if errCtx := ctx.Err(); errCtx != nil {
			return errCtx
		}
		if unknownExecExpired.Load() {
			return statusErr{code: http.StatusBadGateway, msg: fmt.Sprintf("cursor-agent stalled waiting for a reply to unsupported exec field %d", watchedVariant)}
		}
		if err != nil {
			if t.timedOut.Load() {
				// A timeout after partial output finishes the turn gracefully with
				// finish_reason "length" instead of an error (#14727).
				if t.content.Len() > 0 || t.thinking.Len() > 0 || len(t.toolCalls) > 0 {
					t.truncatedByTimeout = true
					t.endReason = cursorEndReasonServerDone
					break
				}
				return statusErr{code: http.StatusGatewayTimeout, msg: "cursor-agent stream timed out"}
			}
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				t.logEarlyClose(err)
				t.endReason = cursorEndReasonServerDone
				break
			}
			// A cancel after text or tool calls is Cursor ending the turn, not a failure.
			if ctx.Err() == nil && (t.content.Len() > 0 || len(t.pending) > 0) {
				t.logEarlyClose(err)
				t.endReason = cursorEndReasonServerDone
				break
			}
			return err
		}
		if t.resetTimeout != nil {
			t.resetTimeout()
		}
		t.handleFrame(flags, payload, write)
		if t.endReason == "" && t.unknownExecVariant != 0 && stopWatchdog == nil && t.watchUnknownExec != nil {
			watchedVariant = t.unknownExecVariant
			stopWatchdog = t.watchUnknownExec(func() { unknownExecExpired.Store(true) })
		}
	}
	if t.upstreamErr != nil {
		return t.upstreamErr
	}
	t.finalizeNarration()
	if t.content.Len() == 0 && t.thinking.Len() == 0 && len(t.toolCalls) == 0 && t.endReason != cursorEndReasonToolCalls {
		return statusErr{code: http.StatusBadGateway, msg: "cursor returned an empty response"}
	}
	return nil
}

// logEarlyClose warns when Cursor closes the stream after output but before turn_ended
// or a tool call: the client then receives a normal-looking reply that may be cut short.
func (t *cursorTurn) logEarlyClose(err error) {
	if t.content.Len() == 0 && t.thinking.Len() == 0 {
		return
	}
	if len(t.toolCalls) > 0 || len(t.pending) > 0 || len(t.pendingBuiltin) > 0 {
		return
	}
	log.Warnf("cursor executor: stream closed before turn_ended, reply may be truncated (model=%s err=%v content_chars=%d thinking_chars=%d)", t.model, err, t.content.Len(), t.thinking.Len())
}

// finalizeNarration flushes held-back prose, then recovers and scrubs dialect text. Recovery
// synthesizes a structured call when none was emitted; the scrub always runs so narration echo
// alongside a real structured call never re-enters history (OmniRoute applyKimiToolCallRecovery).
func (t *cursorTurn) finalizeNarration() {
	if t.scrubber != nil {
		if rest := t.scrubber.Finish(); rest != "" {
			t.content.WriteString(rest)
			t.chunk(map[string]any{"content": rest}, nil)
		}
	}
	if t.content.Len() == 0 {
		return
	}
	if len(t.toolCalls) == 0 {
		if content, call := helps.RecoverCursorToolCallNarration(t.content.String()); call != nil {
			t.content.Reset()
			t.content.WriteString(content)
			t.toolCalls = append(t.toolCalls, cursorToolCall{ID: call.ID, Name: call.Name, Arguments: call.Arguments})
			if t.endReason == "" || t.endReason == cursorEndReasonTurnEnded {
				t.endReason = cursorEndReasonToolCalls
			}
		}
	}
	if scrubbed, changed := helps.ScrubCursorNarrationText(t.content.String()); changed {
		t.content.Reset()
		t.content.WriteString(scrubbed)
	}
}

// composerFallback parses inline tool calls from the full composer reply when
// the streaming parser never saw a complete block.
func (t *cursorTurn) composerFallback() {
	if !t.composer || t.composerInline || t.content.Len() == 0 {
		return
	}
	residual, calls := helps.ParseCursorComposerToolCalls(t.content.String())
	if len(calls) == 0 {
		return
	}
	t.composerInline = true
	t.content.Reset()
	t.content.WriteString(residual)
	t.addComposerToolCalls(calls)
}

func (t *cursorTurn) finishReason() string {
	if len(t.toolCalls) > 0 {
		return "tool_calls"
	}
	if t.truncatedByTimeout {
		return "length"
	}
	return "stop"
}

// usage follows OmniRoute buildCursorUsage: Cursor's token_delta when sent,
// otherwise character estimates; always marked estimated (prompt is estimated).
func (t *cursorTurn) usage(openAIBody []byte) map[string]any {
	prompt := helps.EstimateCursorInputTokens(openAIBody)
	thinkingLen := helps.UTF16Len(t.thinking.String())
	completion := int(t.tokens)
	if completion <= 0 {
		completion = helps.EstimateCursorOutputTokens(helps.UTF16Len(t.content.String()) + thinkingLen)
	}
	usage := map[string]any{"prompt_tokens": prompt, "completion_tokens": completion, "total_tokens": prompt + completion, "estimated": true}
	if thinkingLen > 0 {
		usage["completion_tokens_details"] = map[string]any{"reasoning_tokens": helps.EstimateCursorOutputTokens(thinkingLen)}
	}
	return usage
}

// completion builds the non-streaming chat.completion JSON.
func (t *cursorTurn) completion(openAIBody []byte) []byte {
	t.composerFallback()
	message := map[string]any{"role": "assistant", "content": nil}
	if t.content.Len() > 0 {
		message["content"] = t.content.String()
	}
	reasoning := t.thinking.String()
	if t.composer {
		reasoning = helps.CursorComposerReasoning(reasoning)
	}
	if reasoning != "" {
		message["reasoning_content"] = reasoning
	}
	if len(t.toolCalls) > 0 {
		calls := make([]any, 0, len(t.toolCalls))
		for _, c := range t.toolCalls {
			calls = append(calls, map[string]any{"id": c.ID, "type": "function", "function": map[string]any{"name": c.Name, "arguments": c.Arguments}})
		}
		message["tool_calls"] = calls
	}
	data, _ := json.Marshal(map[string]any{
		"id": t.id, "object": "chat.completion", "created": t.created, "model": t.model,
		"choices": []any{map[string]any{"index": 0, "message": message, "finish_reason": t.finishReason()}},
		"usage":   t.usage(openAIBody),
	})
	return data
}

// finish emits the final finish_reason chunk and the usage chunk.
func (t *cursorTurn) finish(openAIBody []byte) {
	t.composerFallback()
	t.chunk(map[string]any{}, t.finishReason())
	data, _ := json.Marshal(map[string]any{
		"id": t.id, "object": "chat.completion.chunk", "created": t.created, "model": t.model,
		"choices": []any{}, "usage": t.usage(openAIBody),
	})
	t.emit(append([]byte("data: "), data...))
}

// Execute performs a non-streaming request.
func (e *CursorExecutor) Execute(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (resp cliproxyexecutor.Response, err error) {
	ctx = helps.EnsureSessionContext(ctx, opts, req.Payload)
	baseModel := thinking.ParseSuffix(req.Model).ModelName
	reporter := helps.NewExecutorUsageReporter(ctx, e, baseModel, auth)
	defer reporter.TrackFailure(ctx, &err)

	r, err := e.translate(ctx, req, opts, baseModel, false)
	if err != nil {
		return resp, err
	}
	run, err := e.start(ctx, auth, r, reporter)
	if err != nil {
		return resp, err
	}
	turn := newCursorTurn(baseModel, nil)
	err = run.drive(ctx, turn)
	run.finish(turn, err)
	if err != nil {
		helps.RecordAPIResponseError(ctx, e.cfg, err)
		return resp, err
	}
	data := turn.completion(r.openAIBody)
	helps.AppendAPIResponseChunk(ctx, e.cfg, data)
	reporter.Publish(ctx, helps.ParseOpenAIUsage(data))
	var param any
	out := sdktranslator.TranslateNonStream(ctx, sdktranslator.FormatOpenAI, cliproxyexecutor.ResponseFormatOrSource(opts), req.Model, helps.ApplyPatchOriginalRequest(req, opts), r.openAIBody, data, &param)
	return cliproxyexecutor.Response{Payload: out, Headers: run.conn.resp.Header.Clone()}, nil
}

// ExecuteStream performs a streaming request.
func (e *CursorExecutor) ExecuteStream(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (_ *cliproxyexecutor.StreamResult, err error) {
	ctx = helps.EnsureSessionContext(ctx, opts, req.Payload)
	baseModel := thinking.ParseSuffix(req.Model).ModelName
	reporter := helps.NewExecutorUsageReporter(ctx, e, baseModel, auth)
	defer reporter.TrackFailure(ctx, &err)

	r, err := e.translate(ctx, req, opts, baseModel, true)
	if err != nil {
		return nil, err
	}
	run, err := e.start(ctx, auth, r, reporter)
	if err != nil {
		return nil, err
	}
	responseFormat := cliproxyexecutor.ResponseFormatOrSource(opts)
	original := helps.ApplyPatchOriginalRequest(req, opts)
	out := make(chan cliproxyexecutor.StreamChunk)
	go func() {
		defer close(out)
		var streamUsage helps.StreamUsageBuffer
		defer streamUsage.Publish(ctx, reporter)
		var param any
		send := func(line []byte) {
			helps.AppendAPIResponseChunk(ctx, e.cfg, line)
			streamUsage.ObserveOpenAIStream(line)
			for _, c := range sdktranslator.TranslateStream(ctx, sdktranslator.FormatOpenAI, responseFormat, req.Model, original, r.openAIBody, line, &param) {
				select {
				case out <- cliproxyexecutor.StreamChunk{Payload: c}:
				case <-ctx.Done():
				}
			}
		}
		turn := newCursorTurn(baseModel, send)
		errDrive := run.drive(ctx, turn)
		run.finish(turn, errDrive)
		// Cursor sometimes ends a turn with 503 "Unable to reach the model provider" after
		// only thinking was streamed. Nothing the client keeps is lost, so reopen once and
		// continue the same response instead of failing it.
		if cursorRetryableTurn(turn, errDrive) && ctx.Err() == nil {
			log.Warnf("cursor executor: retrying turn after transient upstream error: %v", errDrive)
			if retryRun, errRetry := e.start(ctx, auth, r, reporter); errRetry == nil {
				run = retryRun
				roleSent := turn.roleSent
				turn = newCursorTurn(baseModel, send)
				turn.roleSent = roleSent
				errDrive = run.drive(ctx, turn)
				run.finish(turn, errDrive)
			}
		}
		if errDrive != nil {
			helps.RecordAPIResponseError(ctx, e.cfg, errDrive)
			if !streamUsage.PublishFailure(ctx, reporter, errDrive) {
				reporter.PublishFailure(ctx, errDrive)
			}
			select {
			case out <- cliproxyexecutor.StreamChunk{Err: errDrive}:
			case <-ctx.Done():
			}
			return
		}
		turn.finish(r.openAIBody)
		send([]byte("[DONE]"))
	}()
	return &cliproxyexecutor.StreamResult{Headers: run.conn.resp.Header.Clone(), Chunks: out}, nil
}
