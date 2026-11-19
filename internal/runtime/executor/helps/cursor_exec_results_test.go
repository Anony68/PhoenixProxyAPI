package helps

import (
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/google/uuid"
)

func TestFitCursorToolOutputUnderLimit(t *testing.T) {
	text := "short"
	out, truncated := FitCursorToolOutput(text, 1000)
	if truncated || out != text {
		t.Fatalf("out=%q truncated=%v", out, truncated)
	}
}

func TestFitCursorToolOutputNamesLine(t *testing.T) {
	lines := make([]string, 0, 5000)
	for i := 0; i < 5000; i++ {
		lines = append(lines, "line content here")
	}
	text := strings.Join(lines, "\n")
	out, truncated := FitCursorToolOutput(text, 38000)
	if !truncated {
		t.Fatal("expected truncation")
	}
	if !strings.Contains(out, "Output truncated by the router") {
		t.Fatalf("missing notice: %q", out[len(out)-400:])
	}
	if len(out) > 38000+600 {
		t.Fatalf("output too large: %d", len(out))
	}
}

func TestEncodeCursorExecReadSuccessShape(t *testing.T) {
	frame := EncodeCursorExecReadSuccess(1, "e1", "/a.go", "line1\nline2", nil)
	if len(frame) == 0 {
		t.Fatal("empty frame")
	}
	// Decode the frame back and verify the success variant carries the path.
	_, payload, err := ReadCursorConnectFrame(strings.NewReader(string(frame)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(payload), "/a.go") || !strings.Contains(string(payload), "line1") {
		t.Fatalf("payload missing content: %v", payload)
	}
}

func TestLooksLikeCursorFileNotFound(t *testing.T) {
	if !LooksLikeCursorFileNotFound("File not found: /a.go") {
		t.Fatal("should detect")
	}
	if !LooksLikeCursorFileNotFound("cat: /a.go: No such file or directory") {
		t.Fatal("should detect posix")
	}
	if LooksLikeCursorFileNotFound("file contents here") {
		t.Fatal("false positive")
	}
}

func TestCursorWireConversationIDStable(t *testing.T) {
	body := []byte(`{"model":"cursor/auto","messages":[{"role":"system","content":"sys"},{"role":"user","content":"hello"}]}`)
	parsed := ojson.ParseBytes(body)
	a := CursorWireConversationID(parsed, "", "scope-a")
	b := CursorWireConversationID(parsed, "", "scope-a")
	if a == "" || a != b {
		t.Fatalf("unstable fingerprint id: %q vs %q", a, b)
	}
	c := CursorWireConversationID(parsed, "session-123", "scope-a")
	if c == "" || c == a {
		t.Fatalf("session id should differ from fingerprint: %q vs %q", c, a)
	}
	for _, value := range []string{a, c} {
		id, err := uuid.Parse(value)
		if err != nil || id.Version() != 4 || id.Variant() != uuid.RFC4122 {
			t.Fatalf("derived conversation id %q must be a valid RFC 4122 v4 UUID: %v", value, err)
		}
	}
	if got := CursorWireConversationID(parsed, "session-123", "scope-b"); got == c {
		t.Fatal("different caller scopes must derive different conversation IDs")
	}
	explicit := ojson.ParseBytes([]byte(`{"conversation_id":"fixed-id","messages":[]}`))
	if got := CursorWireConversationID(explicit, "session-123", "scope-a"); got != "fixed-id" {
		t.Fatalf("explicit id = %q", got)
	}
}

func TestExtractEmbeddedCursorToolResults(t *testing.T) {
	body := []byte(`{"messages":[{"role":"user","content":"User: <tool_result><tool_call_id>call_1</tool_call_id><result>output here</result></tool_result>"},{"role":"tool","tool_call_id":"call_2","content":"skipped"}]}`)
	found := ExtractEmbeddedCursorToolResults(ojson.ParseBytes(body).Get("messages"))
	if len(found) != 1 || found[0].ToolCallID != "call_1" || found[0].Result != "output here" {
		t.Fatalf("found = %+v", found)
	}
}

func TestCursorInteractionQueryRoundTrip(t *testing.T) {
	// interaction_query: field 7 {id(1)=5, variant 2 (webSearch)}
	payload := pbMessage(7, pbAppendUint(nil, 1, 5), pbMessage(2))
	id, variant, ok := DecodeCursorInteractionQuery(payload)
	if !ok || id != 5 || variant != 2 {
		t.Fatalf("id=%d variant=%d ok=%v", id, variant, ok)
	}
	response := EncodeCursorInteractionResponse(id, variant)
	if len(response) == 0 {
		t.Fatal("expected approval response for webSearch")
	}
	if got := EncodeCursorInteractionResponse(1, 8); got != nil {
		t.Fatal("setupVm must stay unanswered")
	}
}

func TestCursorSessionHeldBuiltinResult(t *testing.T) {
	mgr := NewCursorSessionManager()
	conn := &testCursorConn{}
	s := mgr.Open("", "conv", conn, nil)
	mgr.AddPendingBuiltin(s, "call_1", CursorPendingBuiltinExec{MsgID: 7, ExecID: "e1", Variant: CursorExecRead, Path: "/a.go"})
	if !mgr.HasPending(s, "call_1") {
		t.Fatal("held exec not pending")
	}
	if !mgr.SendToolResult(s, "call_1", "file contents", false) {
		t.Fatal("send builtin result failed")
	}
	if len(conn.writes) != 1 {
		t.Fatalf("writes = %d", len(conn.writes))
	}
	_, payload, _ := ReadCursorConnectFrame(strings.NewReader(string(conn.writes[0])))
	if !strings.Contains(string(payload), "file contents") || !strings.Contains(string(payload), "/a.go") {
		t.Fatalf("result payload missing content: %v", payload)
	}
	if mgr.HasPending(s, "call_1") {
		t.Fatal("held exec should be consumed")
	}
}

type testCursorConn struct {
	writes [][]byte
}

func (c *testCursorConn) Write(frame []byte) error {
	c.writes = append(c.writes, frame)
	return nil
}

func (c *testCursorConn) Close() {}
