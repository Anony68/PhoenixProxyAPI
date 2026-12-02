package executor

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	"github.com/Anony68/PhoenixProxyAPI/internal/runtime/executor/helps"
	cliproxyexecutor "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/executor"
	sdktranslator "github.com/Anony68/PhoenixProxyAPI/sdk/translator"
	"github.com/MoeForge/moego/ojson"
	"google.golang.org/protobuf/encoding/protowire"
)

func pbMsg(num protowire.Number, parts ...[]byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(nil, num, protowire.BytesType), bytes.Join(parts, nil))
}

func pbStr(num protowire.Number, s string) []byte {
	return protowire.AppendString(protowire.AppendTag(nil, num, protowire.BytesType), s)
}

func pbVarint(num protowire.Number, v uint64) []byte {
	return protowire.AppendVarint(protowire.AppendTag(nil, num, protowire.VarintType), v)
}

func TestCursorTurnTextAndToolCall(t *testing.T) {
	var stream bytes.Buffer
	// request_context handshake, a built-in read request, text, then an MCP tool call.
	stream.Write(helps.CursorConnectFrame(pbMsg(2, pbVarint(1, 1), pbStr(15, "ctx"), pbMsg(10))))
	stream.Write(helps.CursorConnectFrame(pbMsg(2, pbVarint(1, 2), pbStr(15, "rd"), pbMsg(7, pbStr(1, "/etc/passwd")))))
	stream.Write(helps.CursorConnectFrame(pbMsg(1, pbMsg(1, pbStr(1, "Checking")))))
	cityValue := pbStr(3, "Paris")
	mcp := pbMsg(11, pbStr(1, "get_weather"), pbMsg(2, pbStr(1, "city"), pbMsg(2, cityValue)), pbStr(3, "tc1"))
	stream.Write(helps.CursorConnectFrame(pbMsg(2, pbVarint(1, 3), pbStr(15, "mcp"), mcp)))

	var writes [][]byte
	var lines []string
	turn := newCursorTurn("cursor/auto", func(b []byte) { lines = append(lines, string(b)) })
	err := turn.drive(context.Background(), &stream, func(b []byte) error { writes = append(writes, b); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if len(writes) != 2 {
		t.Fatalf("writes = %d, want request_context ack + read rejection", len(writes))
	}
	if turn.endReason != cursorEndReasonToolCalls || len(turn.toolCalls) != 1 || turn.toolCalls[0].Arguments != `{"city":"Paris"}` {
		t.Fatalf("turn = %s %+v", turn.endReason, turn.toolCalls)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, `"content":"Checking"`) || !strings.Contains(joined, `"name":"get_weather"`) {
		t.Fatalf("stream lines = %s", joined)
	}

	body := ojson.ParseBytes(turn.completion([]byte(`{"messages":[{"role":"user","content":"hi"}]}`)))
	if body.Get("choices.0.finish_reason").String() != "tool_calls" || body.Get("choices.0.message.tool_calls.0.function.name").String() != "get_weather" {
		t.Fatalf("completion = %s", body.Raw)
	}
	if body.Get("usage.prompt_tokens").Int() == 0 || !body.Get("usage.estimated").Bool() {
		t.Fatalf("usage = %s", body.Get("usage").Raw)
	}
}

func TestCursorTurnUpstreamError(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(helps.CursorConnectFrame([]byte(`{"error":{"code":"resource_exhausted","message":"quota hit"}}`)))
	turn := newCursorTurn("auto", nil)
	err := turn.drive(context.Background(), &stream, func([]byte) error { return nil })
	se, ok := err.(statusErr)
	if !ok || se.code != 429 {
		t.Fatalf("err = %v", err)
	}
}

func TestCursorTurnEmptyIsError(t *testing.T) {
	turn := newCursorTurn("auto", nil)
	if err := turn.drive(context.Background(), &bytes.Buffer{}, func([]byte) error { return nil }); err == nil {
		t.Fatal("empty stream must error")
	}
}

func TestCursorPreparePayloadOverrideReachesProtobuf(t *testing.T) {
	e := NewCursorExecutor(&config.Config{Payload: config.PayloadConfig{Override: []config.PayloadRule{{
		Models: []config.PayloadModelRule{{Name: "cursor/auto", Protocol: "openai"}},
		Params: map[string]any{"max_tokens": 77},
	}}}})
	req := cliproxyexecutor.Request{Model: "cursor/auto", Payload: []byte(`{"model":"cursor/auto","messages":[{"role":"user","content":"hi"}],"max_tokens":5}`)}
	r, err := e.translate(context.Background(), req, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI}, "cursor/auto", false)
	if err != nil {
		t.Fatal(err)
	}
	frame, _, userText, err := r.buildFrame(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(userText, "about 77 output tokens") {
		t.Fatalf("payload override did not reach the Cursor prompt: %q", userText)
	}
	if !bytes.Contains(frame, []byte("about 77 output tokens")) {
		t.Fatal("encoded frame does not carry the overridden prompt")
	}
}

func TestCursorComposerInlineToolCallsInTurn(t *testing.T) {
	var stream bytes.Buffer
	thinking := "plan</think>Checking.\n<｜tool▁calls▁begin｜><｜tool▁call▁begin｜>get_weather\n<｜tool▁sep｜>city\nParis\n<｜tool▁call▁end｜><｜tool▁calls▁end｜>"
	stream.Write(helps.CursorConnectFrame(pbMsg(1, pbMsg(4, pbStr(1, thinking)))))
	stream.Write(helps.CursorConnectFrame(pbMsg(1, pbMsg(14))))
	var lines []string
	turn := newCursorTurn("cursor/composer-2.5", func(b []byte) { lines = append(lines, string(b)) })
	if err := turn.drive(context.Background(), &stream, func([]byte) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if len(turn.toolCalls) != 1 || turn.toolCalls[0].Arguments != `{"city":"Paris"}` || turn.content.String() != "Checking.\n" {
		t.Fatalf("calls=%+v content=%q", turn.toolCalls, turn.content.String())
	}
	if turn.finishReason() != "tool_calls" {
		t.Fatal("finish reason")
	}
}

func TestCursorSessionInlineResumeThroughExecutor(t *testing.T) {
	reqR, reqW := io.Pipe()
	respR, respW := io.Pipe()
	conn := &cursorConn{url: "https://agent.example/run", resp: &http.Response{Body: respR, Header: http.Header{}}, pw: reqW, cancel: func() {}}
	session := helps.CursorSessions.Open("", "conv-inline-test", conn, nil)
	helps.CursorSessions.AddPending(session, "call_1", helps.CursorPendingCall{MsgID: 7, ExecID: "e7"})
	helps.CursorSessions.Release(session, true)

	written := make(chan []byte, 1)
	go func() {
		_, frame, err := helps.ReadCursorConnectFrame(reqR)
		if err == nil {
			written <- frame
		}
		close(written)
		_, _ = io.Copy(io.Discard, reqR)
	}()
	go func() {
		_, _ = respW.Write(helps.CursorConnectFrame(pbMsg(1, pbMsg(1, pbStr(1, "Sunny today")))))
		_, _ = respW.Write(helps.CursorConnectFrame(pbMsg(1, pbMsg(14))))
	}()

	e := NewCursorExecutor(&config.Config{})
	payload := []byte(`{"model":"cursor/auto","conversation_id":"conv-inline-test","messages":[{"role":"user","content":"weather?"},{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_1","content":"Sunny"}]}`)
	r, err := e.translate(context.Background(), cliproxyexecutor.Request{Model: "cursor/auto", Payload: payload}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI}, "cursor/auto", false)
	if err != nil {
		t.Fatal(err)
	}
	run, err := e.start(context.Background(), nil, r, nil)
	if err != nil {
		t.Fatal(err)
	}
	if run.conn != conn {
		t.Fatal("expected inline resume on the retained stream")
	}
	turn := newCursorTurn("cursor/auto", nil)
	err = run.drive(context.Background(), turn)
	run.finish(turn, err)
	if err != nil || turn.content.String() != "Sunny today" {
		t.Fatalf("turn = %q err=%v", turn.content.String(), err)
	}
	frame := <-written
	_, want, _ := helps.ReadCursorConnectFrame(bytes.NewReader(helps.EncodeCursorMcpResult(7, "e7", "Sunny", false)))
	if !bytes.Equal(frame, want) {
		t.Fatal("tool result was not sent on the retained stream")
	}
	if helps.CursorSessions.Acquire("", "conv-inline-test") != nil {
		t.Fatal("session must close after turn_ended")
	}
}

func TestCursorSessionResumesHeldBuiltinFromEmbeddedResult(t *testing.T) {
	reqR, reqW := io.Pipe()
	defer reqR.Close()
	conn := &cursorConn{pw: reqW, cancel: func() {}}
	session := helps.CursorSessions.Open("", "conv-held-test", conn, nil)
	t.Cleanup(func() { helps.CursorSessions.Close(session) })
	helps.CursorSessions.AddPendingBuiltin(session, "call-held-read", helps.CursorPendingBuiltinExec{
		MsgID: 7, ExecID: "test-read", Variant: helps.CursorExecRead, Path: "probe.txt",
	})
	helps.CursorSessions.Release(session, true)
	written := make(chan []byte, 1)
	go func() {
		_, payload, _ := helps.ReadCursorConnectFrame(reqR)
		written <- payload
	}()
	e := NewCursorExecutor(&config.Config{})
	ctx := context.Background()
	payload := []byte(`{"model":"cursor/auto","messages":[{"role":"user","content":"<tool_result><tool_call_id>call-held-read</tool_call_id><result>probe data</result></tool_result>"}]}`)
	r, err := e.translate(ctx, cliproxyexecutor.Request{Model: "cursor/auto", Payload: payload}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI}, "cursor/auto", false)
	if err != nil {
		t.Fatal(err)
	}
	run, err := e.start(ctx, nil, r, nil)
	if err != nil || run.conn != conn {
		t.Fatalf("expected original connection, got %v", err)
	}
	_, want, err := helps.ReadCursorConnectFrame(bytes.NewReader(helps.EncodeCursorExecReadSuccess(7, "test-read", "probe.txt", "probe data", nil)))
	if err != nil || !bytes.Equal(<-written, want) {
		t.Fatal("embedded result did not produce a typed ReadSuccess on the original stream")
	}
}

func TestCursorSessionMissFallsBackToColdPath(t *testing.T) {
	e := NewCursorExecutor(&config.Config{})
	payload := []byte(`{"model":"cursor/auto","messages":[{"role":"user","content":"q"},{"role":"tool","tool_call_id":"call_unknown","content":"r"}]}`)
	r, err := e.translate(context.Background(), cliproxyexecutor.Request{Model: "cursor/auto", Payload: payload}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI}, "cursor/auto", false)
	if err != nil {
		t.Fatal(err)
	}
	// No retained session: start takes the cold path, which fails fast here on the missing token.
	_, err = e.start(context.Background(), nil, r, nil)
	if se, ok := err.(statusErr); !ok || se.code != http.StatusUnauthorized {
		t.Fatalf("err = %v, want cold-path 401", err)
	}
}

// crushTools mirrors the shape of Crush's bash/view/todos tool schemas.
const crushTools = `[
{"type":"function","function":{"name":"bash","description":"run","parameters":{"type":"object","properties":{"command":{"type":"string","description":"cmd"},"timeout":{"type":"number"}},"required":["command"]}}},
{"type":"function","function":{"name":"view","parameters":{"type":"object","properties":{"file_path":{"type":"string"}},"required":["file_path"]}}},
{"type":"function","function":{"name":"todowrite","parameters":{"type":"object","properties":{"todos":{"type":"array","items":{"type":"object","properties":{"content":{"type":"string"},"status":{"type":"string","enum":["pending","in_progress","completed","cancelled"]}},"required":["content","status"]}}},"required":["todos"]}}}]`

func newBridgeTurn(t *testing.T) (*cursorTurn, *[]string) {
	t.Helper()
	var lines []string
	turn := newCursorTurn("cursor/auto", func(b []byte) { lines = append(lines, string(b)) })
	turn.bridgeTools = helps.CursorBridgeTools(ojson.Parse(crushTools), ojson.Result{})
	return turn, &lines
}

// Replays a Run where Cursor asks for its native Shell after the context
// handshake. The old handler only rejected it and kept waiting; OmniRoute also
// surfaces it as the client's bash tool and ends the turn.
func TestCursorTurnNativeShellBridgesToClientTool(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(helps.CursorConnectFrame(pbMsg(2, pbVarint(1, 1), pbStr(15, "ctx"), pbMsg(10))))
	stream.Write(helps.CursorConnectFrame(pbMsg(1, pbMsg(13)))) // heartbeat
	stream.Write(helps.CursorConnectFrame(pbMsg(2, pbVarint(1, 2), pbStr(15, "sh1"), pbMsg(2, pbStr(1, "ls -la"), pbStr(2, "/repo")))))
	// Nothing else arrives: the old code would block here waiting for more frames.

	var writes [][]byte
	turn, lines := newBridgeTurn(t)
	if err := turn.drive(context.Background(), &stream, func(b []byte) error { writes = append(writes, b); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(writes) != 1 {
		t.Fatalf("writes = %d, want request_context ack only (shell exec is held open)", len(writes))
	}
	_, ack, _ := helps.ReadCursorConnectFrame(bytes.NewReader(writes[0]))
	_, wantAck, _ := helps.ReadCursorConnectFrame(bytes.NewReader(helps.EncodeCursorRequestContextAck(1, "ctx")))
	if !bytes.Equal(ack, wantAck) {
		t.Fatal("request_context ack shape mismatch")
	}
	if turn.endReason != cursorEndReasonToolCalls || turn.coldResume || len(turn.toolCalls) != 1 {
		t.Fatalf("turn end=%s cold=%v calls=%+v", turn.endReason, turn.coldResume, turn.toolCalls)
	}
	if len(turn.pendingBuiltin) != 1 {
		t.Fatalf("held builtin execs = %d, want 1", len(turn.pendingBuiltin))
	}
	if c := turn.toolCalls[0]; c.Name != "bash" || c.Arguments != `{"command":"ls -la"}` {
		t.Fatalf("bridged call = %+v", c)
	}
	if !strings.Contains(strings.Join(*lines, "\n"), `"name":"bash"`) {
		t.Fatal("bridged call not streamed")
	}
}

// Cursor stamps a timeout and a 24h hard timeout on every shell exec; it must still bridge.
func TestCursorTurnShellWithTimeoutBridges(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(helps.CursorConnectFrame(pbMsg(2, pbVarint(1, 2), pbStr(15, "sh"), pbMsg(14, pbStr(1, "sleep 1"), pbVarint(3, 30000), pbVarint(14, 86400000)))))
	turn, _ := newBridgeTurn(t)
	var writes int
	if err := turn.drive(context.Background(), &stream, func([]byte) error { writes++; return nil }); err != nil {
		t.Fatal(err)
	}
	if writes != 0 || len(turn.toolCalls) != 1 || len(turn.pendingBuiltin) != 1 {
		t.Fatalf("writes=%d calls=%+v held=%d", writes, turn.toolCalls, len(turn.pendingBuiltin))
	}
	if c := turn.toolCalls[0]; c.Name != "bash" || !strings.Contains(c.Arguments, `"command":"sleep 1"`) {
		t.Fatalf("bridged call = %+v", c)
	}
}

func TestCursorTurnNativeTodoWriteBridges(t *testing.T) {
	item := pbMsg(1, pbStr(2, "write tests"), pbVarint(3, 2))
	completed := pbMsg(3, pbStr(1, "tc9"), pbMsg(2, pbMsg(9, pbMsg(1, item))))
	var stream bytes.Buffer
	stream.Write(helps.CursorConnectFrame(pbMsg(1, completed)))
	turn, _ := newBridgeTurn(t)
	if err := turn.drive(context.Background(), &stream, func([]byte) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if len(turn.toolCalls) != 1 || turn.toolCalls[0].Name != "todowrite" || turn.toolCalls[0].Arguments != `{"todos":[{"content":"write tests","status":"in_progress"}]}` {
		t.Fatalf("calls = %+v", turn.toolCalls)
	}
}

func TestCursorRunSafetyTimeout(t *testing.T) {
	t.Setenv("CURSOR_STREAM_TIMEOUT_MS", "50")
	reqR, reqW := io.Pipe()
	respR, _ := io.Pipe()
	go func() { _, _ = io.Copy(io.Discard, reqR) }()
	conn := &cursorConn{resp: &http.Response{Body: respR}, pw: reqW, cancel: func() {}}
	run := &cursorRun{req: &cursorRequest{}, session: helps.CursorSessions.Open("", "timeout-test", conn, nil), conn: conn}
	turn := newCursorTurn("cursor/auto", nil)
	err := run.drive(context.Background(), turn)
	run.finish(turn, err)
	if se, ok := err.(statusErr); !ok || se.code != http.StatusGatewayTimeout {
		t.Fatalf("err = %v, want 504 timeout", err)
	}
}

func TestCursorRunIdleTimeoutResetsOnFrame(t *testing.T) {
	t.Setenv("CURSOR_STREAM_TIMEOUT_MS", "50")
	reqR, reqW := io.Pipe()
	respR, respW := io.Pipe()
	go func() { _, _ = io.Copy(io.Discard, reqR) }()
	conn := &cursorConn{resp: &http.Response{Body: respR}, pw: reqW, cancel: func() {}}
	run := &cursorRun{req: &cursorRequest{}, session: helps.CursorSessions.Open("", "idle-timeout-test", conn, nil), conn: conn}
	turn := newCursorTurn("cursor/auto", nil)

	// Feed a text frame every 30ms for 150ms, then close. Total elapsed exceeds
	// the 50ms timeout but each gap is shorter, so the turn must complete.
	go func() {
		for i := 0; i < 5; i++ {
			frame := helps.CursorConnectFrame(pbMsg(1, pbMsg(1, pbStr(1, "hello"))))
			if _, err := respW.Write(frame); err != nil {
				return
			}
			time.Sleep(30 * time.Millisecond)
		}
		respW.Close()
	}()

	err := run.drive(context.Background(), turn)
	run.finish(turn, err)
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if turn.content.Len() == 0 {
		t.Fatal("expected text content")
	}
}

func TestCursorComposerSubagentUnavailableContinuesTurn(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(helps.CursorConnectFrame(pbMsg(1, pbMsg(1, pbStr(1, "Checking. ")))))
	stream.Write(helps.CursorConnectFrame(pbMsg(2, pbVarint(1, 7), pbStr(15, "exec-1"), pbMsg(28, pbStr(6, "agent-1")))))
	stream.Write(helps.CursorConnectFrame(pbMsg(1, pbMsg(1, pbStr(1, "Done.")), pbMsg(14))))

	turn := newCursorTurn("cursor/composer-2.5", nil)
	turn.watchUnknownExec = func(func()) func() {
		t.Fatal("native subagent field must receive a typed reply")
		return nil
	}
	var writes [][]byte
	err := turn.drive(context.Background(), &stream, func(data []byte) error {
		writes = append(writes, data)
		return nil
	})
	if err != nil || turn.content.String() != "Checking. Done." || len(turn.toolCalls) != 0 {
		t.Fatalf("content = %q, tool calls = %d, err = %v", turn.content.String(), len(turn.toolCalls), err)
	}
	want := helps.CursorConnectFrame(pbMsg(2, pbVarint(1, 7), pbStr(15, "exec-1"),
		pbMsg(28, pbMsg(2, pbStr(1, "agent-1"), pbStr(2, "Subagents are unavailable in this client")))))
	if len(writes) != 1 || !bytes.Equal(writes[0], want) {
		t.Fatalf("expected one SubagentResult.error with the original exec and agent IDs, got %x", writes)
	}
}

// Cursor sends auxiliary execs (allowlist prechecks, classifier, hooks, git diff)
// in the middle of a long reply. Each must get a reply or the stream stalls.
func TestCursorAuxiliaryExecsAnsweredMidStream(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(helps.CursorConnectFrame(pbMsg(1, pbMsg(1, pbStr(1, "Part one. ")))))
	stream.Write(helps.CursorConnectFrame(pbMsg(2, pbVarint(1, 3), pbStr(15, "pre"), pbMsg(41, pbStr(1, "ls")))))
	stream.Write(helps.CursorConnectFrame(pbMsg(2, pbVarint(1, 4), pbStr(15, "cls"), pbMsg(38))))
	stream.Write(helps.CursorConnectFrame(pbMsg(2, pbVarint(1, 5), pbStr(15, "hook"), pbMsg(27, pbMsg(1, pbMsg(4))))))
	stream.Write(helps.CursorConnectFrame(pbMsg(2, pbVarint(1, 6), pbStr(15, "diff"), pbMsg(44, pbStr(1, "/repo")))))
	stream.Write(helps.CursorConnectFrame(pbMsg(1, pbMsg(1, pbStr(1, "Part two.")), pbMsg(14))))

	turn := newCursorTurn("cursor/auto", nil)
	turn.watchUnknownExec = func(func()) func() {
		t.Fatal("auxiliary exec must receive a typed reply")
		return nil
	}
	var writes [][]byte
	if err := turn.drive(context.Background(), &stream, func(b []byte) error { writes = append(writes, b); return nil }); err != nil {
		t.Fatal(err)
	}
	if turn.content.String() != "Part one. Part two." {
		t.Fatalf("content = %q", turn.content.String())
	}
	want := [][]byte{
		helps.CursorConnectFrame(pbMsg(2, pbVarint(1, 3), pbStr(15, "pre"), pbMsg(41, pbVarint(1, 0)))),
		helps.CursorConnectFrame(pbMsg(2, pbVarint(1, 4), pbStr(15, "cls"), pbMsg(38, pbMsg(2, pbStr(1, "This Cursor tool is unavailable in this client"))))),
		helps.CursorConnectFrame(pbMsg(2, pbVarint(1, 5), pbStr(15, "hook"), pbMsg(27, pbMsg(1, pbMsg(4))))),
		helps.CursorConnectFrame(pbMsg(5, pbMsg(2, pbVarint(1, 6), pbStr(2, "This Cursor operation is unavailable in this client")))),
	}
	if len(writes) != len(want) {
		t.Fatalf("writes = %d, want %d", len(writes), len(want))
	}
	for i := range want {
		if !bytes.Equal(writes[i], want[i]) {
			t.Fatalf("reply %d = %x, want %x", i, writes[i], want[i])
		}
	}
}

func TestCursorUnknownExecWatchdogInterruptsRead(t *testing.T) {
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	armed := make(chan func(), 1)
	stopped := false
	turn := newCursorTurn("cursor/auto", nil)
	turn.watchUnknownExec = func(expire func()) func() {
		armed <- func() {
			expire()
			_ = reader.Close()
		}
		return func() { stopped = true }
	}
	go func() { _, _ = writer.Write(helps.CursorConnectFrame(pbMsg(2, pbVarint(1, 1), pbMsg(99)))) }()
	result := make(chan error, 1)
	go func() { result <- turn.drive(context.Background(), reader, func([]byte) error { return nil }) }()
	select {
	case expire := <-armed:
		expire()
	case <-time.After(2 * time.Second):
		t.Fatal("watchdog did not arm")
	}
	select {
	case err := <-result:
		if se, ok := err.(statusErr); !ok || se.code != http.StatusBadGateway || !strings.Contains(se.msg, "field 99") || !stopped {
			t.Fatalf("err = %v, watcher stopped = %v", err, stopped)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watchdog did not interrupt the stream")
	}
}

func TestCursorRetryableTurnOnlyBeforeOutput(t *testing.T) {
	drive := func(turn *cursorTurn) error {
		var stream bytes.Buffer
		stream.Write(helps.CursorConnectFrame([]byte(`{"error":{"code":"unavailable","message":"Unable to reach the model provider"}}`)))
		return turn.drive(context.Background(), &stream, func([]byte) error { return nil })
	}
	turn := newCursorTurn("auto", nil)
	err := drive(turn)
	if !cursorRetryableTurn(turn, err) {
		t.Fatalf("503 before output must retry, err = %v", err)
	}
	withTool := newCursorTurn("auto", nil)
	withTool.toolCalls = append(withTool.toolCalls, cursorToolCall{ID: "c1", Name: "Read"})
	if cursorRetryableTurn(withTool, drive(withTool)) {
		t.Fatal("503 after a tool call must not retry")
	}
	if cursorRetryableTurn(newCursorTurn("auto", nil), statusErr{code: 429, msg: "quota"}) {
		t.Fatal("429 must not retry")
	}
}

func TestCursorErrorScopeEntitlementIsModelOnly(t *testing.T) {
	code, msg := cursorErrorFromJSON([]byte(`{"error":{"code":"unknown","message":"Error","details":[{"type":"aiserver.v1.ErrorDetails","debug":{"details":{"title":"Fable 5 is not included in your weekly usage"}}}]}}`))
	err := cursorStatusErr(code, msg)
	if err.code != http.StatusNotFound || err.credentialScoped {
		t.Fatalf("entitlement err = %+v, want model-only 404", err)
	}
	code, msg = cursorErrorFromJSON([]byte(`{"error":{"code":"resource_exhausted","message":"Usage limit reached. It resets in 3 days."}}`))
	err = cursorStatusErr(code, msg)
	if err.code != http.StatusTooManyRequests || !err.credentialScoped || err.retryAfter == nil || err.retryAfter.Hours() != 72 {
		t.Fatalf("usage limit err = %+v, want account-wide 429 with 72h reset", err)
	}
}
