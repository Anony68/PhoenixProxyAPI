package helps

// Cursor session reuse across tool turns, ported from OmniRoute
// open-sse/services/cursorSessionManager.ts. When a turn ends on an MCP tool
// call, the open Run stream is kept so the next request carrying role:"tool"
// results can answer on the same stream (ExecClientMessage.mcp_result) instead
// of replaying the whole history. Misses fall back to the cold full-history path.

import (
	"strings"
	"sync"
	"time"
)

const (
	cursorSessionIdleTTL     = 5 * time.Minute
	cursorSessionMaxSessions = 100
)

// CursorSessionConn is the open bidirectional stream a session owns.
type CursorSessionConn interface {
	Write(frame []byte) error
	Close()
}

// CursorPendingCall maps an OpenAI tool_call_id to Cursor's exec ids.
type CursorPendingCall struct {
	MsgID    uint64
	ExecID   string
	ToolName string
}

// CursorPendingBuiltinExec maps an OpenAI tool_call_id to a held native exec. The exec was NOT
// rejected: the client tool's result returns to Cursor as this exec's success on the same
// stream, so the model never believes its own tool failed and retries it forever.
type CursorPendingBuiltinExec struct {
	MsgID                       uint64
	ExecID                      string
	Variant                     int
	Path                        string
	Command                     string
	WorkingDir                  string
	FileText                    string
	Pattern                     string
	OutputMode                  string
	URL                         string
	ReadRange                   *CursorReadRange
	ReturnFileContentAfterWrite bool
}

type cursorSessionState int

const (
	cursorSessionRunning cursorSessionState = iota
	cursorSessionAwaiting
	cursorSessionClosed
)

// CursorSession is one retained stream. Conn and Blobs belong to the request
// that currently holds the session (state running); other fields are guarded
// by the manager mutex.
type CursorSession struct {
	ConversationID string
	scope          string
	Conn           CursorSessionConn
	Blobs          map[string][]byte

	pending        map[string]CursorPendingCall
	pendingBuiltin map[string]CursorPendingBuiltinExec
	state          cursorSessionState
	lastActivity   time.Time
	stopTimer      func() bool
	timerGen       uint64
}

type cursorSessionKey struct {
	scope, conversationID string
}

// CursorSessionManager holds retained streams by caller scope and conversation id.
type CursorSessionManager struct {
	mu          sync.Mutex
	sessions    map[cursorSessionKey]*CursorSession
	idleTTL     time.Duration
	maxSessions int
	now         func() time.Time
	afterFunc   func(d time.Duration, f func()) (stop func() bool)
}

// NewCursorSessionManager builds a manager with OmniRoute's defaults (5 min idle, 100 sessions).
func NewCursorSessionManager() *CursorSessionManager {
	return &CursorSessionManager{
		sessions:    map[cursorSessionKey]*CursorSession{},
		idleTTL:     cursorSessionIdleTTL,
		maxSessions: cursorSessionMaxSessions,
		now:         time.Now,
		afterFunc: func(d time.Duration, f func()) func() bool {
			return time.AfterFunc(d, f).Stop
		},
	}
}

// CursorSessions is the process-wide manager used by the Cursor executor.
var CursorSessions = NewCursorSessionManager()

// Acquire returns the session for conversationID if it is awaiting a tool result.
func (m *CursorSessionManager) Acquire(scope, conversationID string) *CursorSession {
	m.mu.Lock()
	expired := m.collectExpiredLocked()
	s := m.sessions[cursorSessionKey{scope, conversationID}]
	if s != nil && s.state == cursorSessionAwaiting {
		m.takeLocked(s)
	} else {
		s = nil
	}
	m.mu.Unlock()
	closeConns(expired)
	return s
}

// FindByToolCallIDs finds an awaiting session that has any of ids pending. It
// optionally restricts the lookup to the explicit conversation ID.
func (m *CursorSessionManager) FindByToolCallIDs(scope, conversationID string, ids []string) *CursorSession {
	if len(ids) == 0 {
		return nil
	}
	m.mu.Lock()
	expired := m.collectExpiredLocked()
	var found *CursorSession
	for _, id := range ids {
		for _, s := range m.sessions {
			if s.scope != scope || s.state != cursorSessionAwaiting || (conversationID != "" && s.ConversationID != conversationID) {
				continue
			}
			_, mcp := s.pending[id]
			_, builtin := s.pendingBuiltin[id]
			if mcp || builtin {
				found = s
				break
			}
		}
		if found != nil {
			m.takeLocked(found)
			break
		}
	}
	m.mu.Unlock()
	closeConns(expired)
	return found
}

// Open registers a new running session, closing any previous one for the conversation.
func (m *CursorSessionManager) Open(scope, conversationID string, conn CursorSessionConn, blobs map[string][]byte) *CursorSession {
	s := &CursorSession{ConversationID: conversationID, scope: scope, Conn: conn, Blobs: blobs, pending: map[string]CursorPendingCall{}, pendingBuiltin: map[string]CursorPendingBuiltinExec{}, state: cursorSessionRunning}
	m.mu.Lock()
	s.lastActivity = m.now()
	var toClose []CursorSessionConn
	if old := m.sessions[cursorSessionKey{scope, conversationID}]; old != nil {
		toClose = append(toClose, m.closeLocked(old)...)
	}
	m.sessions[cursorSessionKey{scope, conversationID}] = s
	if len(m.sessions) > m.maxSessions {
		var oldest *CursorSession
		for _, c := range m.sessions {
			if oldest == nil || c.lastActivity.Before(oldest.lastActivity) {
				oldest = c
			}
		}
		toClose = append(toClose, m.closeLocked(oldest)...)
	}
	m.mu.Unlock()
	closeConns(toClose)
	return s
}

// AddPending records a tool call the model is waiting on.
func (m *CursorSessionManager) AddPending(s *CursorSession, toolCallID string, call CursorPendingCall) {
	m.mu.Lock()
	if s.state != cursorSessionClosed {
		s.pending[toolCallID] = call
	}
	m.mu.Unlock()
}

// AddPendingBuiltin records a held built-in exec the model is waiting on.
func (m *CursorSessionManager) AddPendingBuiltin(s *CursorSession, toolCallID string, call CursorPendingBuiltinExec) {
	m.mu.Lock()
	if s.state != cursorSessionClosed {
		s.pendingBuiltin[toolCallID] = call
	}
	m.mu.Unlock()
}

// HasPending reports whether toolCallID is pending on s (MCP or held built-in).
func (m *CursorSessionManager) HasPending(s *CursorSession, toolCallID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := s.pending[toolCallID]; ok {
		return true
	}
	_, ok := s.pendingBuiltin[toolCallID]
	return ok
}

// SendToolResult writes an MCP result for a pending tool call on the open
// stream. It returns false when the id is not pending or the write fails.
func (m *CursorSessionManager) SendToolResult(s *CursorSession, toolCallID, content string, isError bool) bool {
	m.mu.Lock()
	if s.state == cursorSessionClosed {
		m.mu.Unlock()
		return false
	}
	builtin, isBuiltin := s.pendingBuiltin[toolCallID]
	if isBuiltin {
		delete(s.pendingBuiltin, toolCallID)
		s.lastActivity = m.now()
	}
	m.mu.Unlock()
	if isBuiltin {
		return writeCursorBuiltinResult(s.Conn, builtin, content, isError)
	}
	m.mu.Lock()
	call, ok := s.pending[toolCallID]
	if !ok || s.state == cursorSessionClosed {
		m.mu.Unlock()
		return false
	}
	m.mu.Unlock()
	if err := s.Conn.Write(EncodeCursorMcpResult(call.MsgID, call.ExecID, content, isError)); err != nil {
		return false
	}
	m.mu.Lock()
	delete(s.pending, toolCallID)
	s.lastActivity = m.now()
	m.mu.Unlock()
	return true
}

// Release ends the current request's hold. awaiting keeps the stream open for
// the next tool-result request; otherwise the session is closed.
func (m *CursorSessionManager) Release(s *CursorSession, awaiting bool) {
	if !awaiting {
		m.Close(s)
		return
	}
	m.mu.Lock()
	if s.state == cursorSessionClosed {
		m.mu.Unlock()
		return
	}
	s.state = cursorSessionAwaiting
	s.lastActivity = m.now()
	m.armTimerLocked(s)
	m.mu.Unlock()
}

// Close tears down the session and its stream.
func (m *CursorSessionManager) Close(s *CursorSession) {
	m.mu.Lock()
	conns := m.closeLocked(s)
	m.mu.Unlock()
	closeConns(conns)
}

// Size returns the number of live sessions.
func (m *CursorSessionManager) Size() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}

func (m *CursorSessionManager) takeLocked(s *CursorSession) {
	m.stopTimerLocked(s)
	s.state = cursorSessionRunning
	s.lastActivity = m.now()
}

func (m *CursorSessionManager) closeLocked(s *CursorSession) []CursorSessionConn {
	if s == nil || s.state == cursorSessionClosed {
		return nil
	}
	s.state = cursorSessionClosed
	m.stopTimerLocked(s)
	s.pending = map[string]CursorPendingCall{}
	s.pendingBuiltin = map[string]CursorPendingBuiltinExec{}
	key := cursorSessionKey{s.scope, s.ConversationID}
	if m.sessions[key] == s {
		delete(m.sessions, key)
	}
	if s.Conn == nil {
		return nil
	}
	return []CursorSessionConn{s.Conn}
}

// collectExpiredLocked closes idle sessions past the TTL. Running sessions are
// skipped: a long in-flight turn must not be torn down by another request.
func (m *CursorSessionManager) collectExpiredLocked() []CursorSessionConn {
	now := m.now()
	var conns []CursorSessionConn
	for _, s := range m.sessions {
		if s.state == cursorSessionAwaiting && now.Sub(s.lastActivity) > m.idleTTL {
			conns = append(conns, m.closeLocked(s)...)
		}
	}
	return conns
}

func (m *CursorSessionManager) armTimerLocked(s *CursorSession) {
	m.stopTimerLocked(s)
	s.timerGen++
	gen := s.timerGen
	s.stopTimer = m.afterFunc(m.idleTTL, func() {
		m.mu.Lock()
		var conns []CursorSessionConn
		// A stale timer that fired after re-acquire must not close a running session.
		if s.timerGen == gen && s.state == cursorSessionAwaiting {
			conns = m.closeLocked(s)
		}
		m.mu.Unlock()
		closeConns(conns)
	})
}

func (m *CursorSessionManager) stopTimerLocked(s *CursorSession) {
	if s.stopTimer != nil {
		s.stopTimer()
		s.stopTimer = nil
	}
	s.timerGen++
}

func closeConns(conns []CursorSessionConn) {
	for _, c := range conns {
		c.Close()
	}
}

// writeCursorBuiltinResult encodes the client tool output as the held exec's typed result.
func writeCursorBuiltinResult(conn CursorSessionConn, call CursorPendingBuiltinExec, content string, isError bool) bool {
	var frame []byte
	switch call.Variant {
	case CursorExecRead:
		if !isError && LooksLikeCursorFileNotFound(content) {
			frame = EncodeCursorExecReadFileNotFound(call.MsgID, call.ExecID, call.Path)
		} else {
			frame = EncodeCursorExecReadSuccess(call.MsgID, call.ExecID, call.Path, content, call.ReadRange)
		}
	case CursorExecGrep:
		frame = EncodeCursorExecGrepSuccess(call.MsgID, call.ExecID, call.Pattern, call.Path, content, call.OutputMode)
	case CursorExecLs:
		frame = EncodeCursorExecLsSuccess(call.MsgID, call.ExecID, call.Path, content)
	case CursorExecWrite:
		writeFailed := isError || strings.HasPrefix(strings.ToLower(strings.TrimLeft(content, " \t\r\n")), "error:")
		if writeFailed {
			frame = EncodeCursorExecWriteError(call.MsgID, call.ExecID, call.Path)
		} else {
			frame = EncodeCursorExecWriteSuccess(call.MsgID, call.ExecID, call.Path, call.FileText, call.ReturnFileContentAfterWrite)
		}
	case CursorExecFetch:
		frame = EncodeCursorExecFetchSuccess(call.MsgID, call.ExecID, call.URL, content)
	case CursorExecShellStream:
		frame = EncodeCursorExecShellStreamResult(call.MsgID, call.ExecID, content, call.WorkingDir)
	case CursorExecMiniSweBash:
		frame = EncodeCursorExecShellSuccess(call.MsgID, call.ExecID, call.Command, call.WorkingDir, content, cursorECMMiniSweBashResult)
	case CursorExecShell:
		frame = EncodeCursorExecShellSuccess(call.MsgID, call.ExecID, call.Command, call.WorkingDir, content, CursorExecShell)
	default:
		return false
	}
	if len(frame) == 0 {
		return false
	}
	return conn.Write(frame) == nil
}
