package helps

import (
	"bytes"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

type fakeCursorConn struct {
	mu      sync.Mutex
	writes  [][]byte
	closed  int
	failErr error
}

func (c *fakeCursorConn) Write(b []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failErr != nil {
		return c.failErr
	}
	c.writes = append(c.writes, b)
	return nil
}

func (c *fakeCursorConn) Close() {
	c.mu.Lock()
	c.closed++
	c.mu.Unlock()
}

type fakeTimers struct {
	mu  sync.Mutex
	fns []func()
}

func newTestSessionManager() (*CursorSessionManager, *time.Time, *fakeTimers) {
	now := time.Unix(1_800_000_000, 0)
	timers := &fakeTimers{}
	m := NewCursorSessionManager()
	m.now = func() time.Time { return now }
	m.afterFunc = func(_ time.Duration, f func()) func() bool {
		timers.mu.Lock()
		timers.fns = append(timers.fns, f)
		timers.mu.Unlock()
		return func() bool { return true }
	}
	return m, &now, timers
}

func TestCursorSessionInlineResume(t *testing.T) {
	m, _, _ := newTestSessionManager()
	conn := &fakeCursorConn{}
	s := m.Open("", "conv1", conn, map[string][]byte{})
	m.AddPending(s, "call_1", CursorPendingCall{MsgID: 7, ExecID: "e7", ToolName: "get_weather"})
	m.Release(s, true)

	got := m.Acquire("", "conv1")
	if got != s {
		t.Fatal("acquire missed the awaiting session")
	}
	if m.Acquire("", "conv1") != nil {
		t.Fatal("a running session must not be acquired twice")
	}
	if !m.SendToolResult(got, "call_1", "Sunny", false) {
		t.Fatal("send tool result failed")
	}
	want := EncodeCursorMcpResult(7, "e7", "Sunny", false)
	if len(conn.writes) != 1 || !bytes.Equal(conn.writes[0], want) {
		t.Fatal("mcp result frame not written")
	}
	if m.SendToolResult(got, "call_1", "again", false) {
		t.Fatal("tool call answered twice")
	}
}

func TestCursorSessionFallbackByToolCallIDs(t *testing.T) {
	m, _, _ := newTestSessionManager()
	conn := &fakeCursorConn{}
	s := m.Open("", "random-id", conn, nil)
	m.AddPending(s, "call_x", CursorPendingCall{MsgID: 1, ExecID: "e"})
	m.Release(s, true)
	if m.Acquire("", "other") != nil {
		t.Fatal("unexpected acquire hit")
	}
	if m.FindByToolCallIDs("", "", []string{"nope"}) != nil {
		t.Fatal("unexpected id match")
	}
	if m.FindByToolCallIDs("", "", []string{"nope", "call_x"}) != s {
		t.Fatal("fallback lookup missed")
	}
	// A failed write reports false so the caller cold-resumes.
	conn.failErr = errors.New("stream gone")
	if m.SendToolResult(s, "call_x", "r", false) {
		t.Fatal("failed write reported success")
	}
	m.Close(s)
	if conn.closed != 1 || m.Size() != 0 {
		t.Fatalf("closed=%d size=%d", conn.closed, m.Size())
	}
}

func TestCursorSessionHeldBuiltinLookupIsScoped(t *testing.T) {
	m, _, _ := newTestSessionManager()
	s := m.Open("caller-a", "conv", &fakeCursorConn{}, nil)
	m.AddPendingBuiltin(s, "call-read", CursorPendingBuiltinExec{Variant: CursorExecRead})
	m.Release(s, true)
	other := m.Open("caller-b", "conv", &fakeCursorConn{}, nil)
	m.Release(other, true)
	if got := m.FindByToolCallIDs("caller-b", "", []string{"call-read"}); got != nil {
		t.Fatal("lookup returned another caller's retained stream")
	}
	if got := m.FindByToolCallIDs("caller-a", "unrelated", []string{"call-read"}); got != nil {
		t.Fatal("lookup ignored the explicit conversation ID")
	}
	if got := m.FindByToolCallIDs("caller-a", "", []string{"call-read"}); got != s {
		t.Fatal("lookup missed a held native exec without an explicit conversation ID")
	}
}

func TestCursorSessionIdleExpiry(t *testing.T) {
	m, now, timers := newTestSessionManager()
	conn := &fakeCursorConn{}
	s := m.Open("", "conv", conn, nil)
	m.Release(s, true)
	*now = now.Add(cursorSessionIdleTTL + time.Second)
	if m.Acquire("", "conv") != nil {
		t.Fatal("expired session acquired")
	}
	if conn.closed != 1 || m.Size() != 0 {
		t.Fatalf("closed=%d size=%d", conn.closed, m.Size())
	}

	// The idle timer path closes an awaiting session; a stale timer leaves a re-acquired one alone.
	conn2 := &fakeCursorConn{}
	s2 := m.Open("", "conv2", conn2, nil)
	m.Release(s2, true)
	stale := timers.fns[len(timers.fns)-1]
	if m.Acquire("", "conv2") != s2 {
		t.Fatal("acquire failed")
	}
	stale()
	if conn2.closed != 0 {
		t.Fatal("stale timer closed a running session")
	}
	m.Release(s2, true)
	timers.fns[len(timers.fns)-1]()
	if conn2.closed != 1 || m.Size() != 0 {
		t.Fatalf("idle timer did not close: closed=%d size=%d", conn2.closed, m.Size())
	}
}

func TestCursorSessionConcurrentAcquire(t *testing.T) {
	m, _, _ := newTestSessionManager()
	for i := 0; i < 20; i++ {
		s := m.Open("", fmt.Sprintf("c%d", i), &fakeCursorConn{}, nil)
		m.AddPending(s, fmt.Sprintf("call_%d", i), CursorPendingCall{})
		m.Release(s, true)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	hits := map[*CursorSession]int{}
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				s := m.Acquire("", fmt.Sprintf("c%d", i))
				if s == nil {
					s = m.FindByToolCallIDs("", "", []string{fmt.Sprintf("call_%d", i)})
				}
				if s != nil {
					mu.Lock()
					hits[s]++
					mu.Unlock()
					m.SendToolResult(s, fmt.Sprintf("call_%d", i), "ok", false)
					m.Release(s, false)
				}
			}
		}()
	}
	wg.Wait()
	for s, n := range hits {
		if n != 1 {
			t.Fatalf("session %s held %d times", s.ConversationID, n)
		}
	}
	if len(hits) != 20 || m.Size() != 0 {
		t.Fatalf("hits=%d size=%d", len(hits), m.Size())
	}
}
