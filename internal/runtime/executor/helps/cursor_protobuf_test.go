package helps

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
)

func TestCursorValueRoundTrip(t *testing.T) {
	src := `{"type":"object","n":3.5,"ok":true,"none":null,"list":["a",1,{"x":false}],"nested":{"k":"v"}}`
	got, err := decodeCursorValue(encodeCursorValue(ojson.Parse(src)))
	if err != nil {
		t.Fatal(err)
	}
	var want any
	if errJSON := json.Unmarshal([]byte(src), &want); errJSON != nil {
		t.Fatal(errJSON)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip = %#v, want %#v", got, want)
	}
}

func TestCursorConnectFrameRoundTrip(t *testing.T) {
	payload := []byte("hello")
	flags, got, err := ReadCursorConnectFrame(bytes.NewReader(CursorConnectFrame(payload)))
	if err != nil || flags != 0 || string(got) != "hello" {
		t.Fatalf("plain frame = %d %q %v", flags, got, err)
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write(payload)
	_ = zw.Close()
	frame := []byte{1, 0, 0, 0, 0}
	binary.BigEndian.PutUint32(frame[1:], uint32(gz.Len()))
	frame = append(frame, gz.Bytes()...)
	flags, got, err = ReadCursorConnectFrame(bytes.NewReader(frame))
	if err != nil || flags != 1 || string(got) != "hello" {
		t.Fatalf("gzip frame = %d %q %v", flags, got, err)
	}
}

func findPB(t *testing.T, buf []byte, path ...int) pbField {
	t.Helper()
	var cur pbField
	for _, num := range path {
		fields, err := pbDecode(buf)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, f := range fields {
			if f.Num == num {
				cur, found = f, true
				break
			}
		}
		if !found {
			t.Fatalf("field path %v missing at %d", path, num)
		}
		buf = cur.Bytes
	}
	return cur
}

func TestEncodeCursorRunRequest(t *testing.T) {
	tools := ojson.Parse(`[{"type":"function","function":{"name":"get_weather","description":"d","parameters":{"type":"object","properties":{"city":{"type":"string"}}}}}]`)
	frame := EncodeCursorRunRequest(CursorRunInput{Model: "cursor/claude-opus-4-8-high", UserText: "hi", ConversationID: "c1", MessageID: "m1", Tools: tools})
	_, payload, err := ReadCursorConnectFrame(bytes.NewReader(frame))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(findPB(t, payload, 1, 2, 1, 1, 1).Bytes); got != "hi" {
		t.Fatalf("user text = %q", got)
	}
	if got := string(findPB(t, payload, 1, 9, 1).Bytes); got != "claude-opus-4-8" {
		t.Fatalf("requested model = %q", got)
	}
	if got := string(findPB(t, payload, 1, 9, 3, 2).Bytes); got != "high" {
		t.Fatalf("effort param = %q", got)
	}
	if got := string(findPB(t, payload, 1, 5).Bytes); got != "c1" {
		t.Fatalf("conversation id = %q", got)
	}
	if got := string(findPB(t, payload, 1, 4, 1, 1).Bytes); got != "get_weather" {
		t.Fatalf("tool name = %q", got)
	}
	schema, err := decodeCursorValue(findPB(t, payload, 1, 4, 1, 3).Bytes)
	if err != nil || schema.(map[string]any)["type"] != "object" {
		t.Fatalf("tool schema = %#v %v", schema, err)
	}
}

func TestResolveCursorModel(t *testing.T) {
	cases := map[string]struct {
		model  string
		params []CursorModelParam
	}{
		"auto":                      {"default", nil},
		"auto-cost":                 {"default", []CursorModelParam{{"optimization", "cost"}}},
		"composer-2.5-fast":         {"composer-2.5", []CursorModelParam{{"fast", "true"}}},
		"gpt-5.5-high":              {"gpt-5.5", []CursorModelParam{{"reasoning", "high"}}},
		"cursor-grok-4.5-high":      {"cursor-grok-4.5", []CursorModelParam{{"effort", "high"}}},
		"grok-4.5-fast-high":        {"cursor-grok-4.5-high-fast", nil},
		"cursor/gemini-3.1-pro":     {"gemini-3.1-pro", nil},
		"cursor-grok-4.6-high-fast": {"cursor-grok-4.6-high-fast", nil},
		"grok-4.6-fast-high":        {"grok-4.6-fast-high", nil},
	}
	for in, want := range cases {
		model, params := ResolveCursorModel(in)
		if model != want.model || !reflect.DeepEqual(params, want.params) {
			t.Errorf("%s -> %s %v, want %s %v", in, model, params, want.model, want.params)
		}
	}
}

func TestDecodeCursorServerMessage(t *testing.T) {
	update := pbMessage(1, pbMessage(1, pbAppendString(nil, 1, "Hello")), pbMessage(8, pbAppendUint(nil, 1, 7)), pbMessage(14))
	msg, err := DecodeCursorServerMessage(update)
	if err != nil {
		t.Fatal(err)
	}
	want := []CursorDelta{{Kind: CursorDeltaText, Text: "Hello"}, {Kind: CursorDeltaTokens, Tokens: 7}, {Kind: CursorDeltaTurnEnded}}
	if !reflect.DeepEqual(msg.Deltas, want) {
		t.Fatalf("deltas = %#v", msg.Deltas)
	}

	argValue := encodeCursorValue(ojson.Parse(`"Paris"`))
	mcpArgs := bytes.Join([][]byte{
		pbAppendString(nil, 1, "get_weather"),
		pbAppendBytes(nil, 2, append(pbAppendString(nil, 1, "city"), pbAppendBytes(nil, 2, argValue)...)),
		pbAppendString(nil, 3, "call_1"),
	}, nil)
	execMsg := pbMessage(2, pbAppendUint(nil, 1, 4), pbAppendString(nil, 15, "e1"), pbAppendBytes(nil, CursorExecMCP, mcpArgs))
	msg, err = DecodeCursorServerMessage(execMsg)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Exec == nil || msg.Exec.Variant != CursorExecMCP || msg.Exec.ToolName != "get_weather" || msg.Exec.Args["city"] != "Paris" || msg.Exec.MsgID != 4 || msg.Exec.ExecID != "e1" {
		t.Fatalf("exec = %#v", msg.Exec)
	}
}

func TestEncodeCursorExecRejection(t *testing.T) {
	ev := &CursorExecEvent{Variant: CursorExecShellStream, MsgID: 2, ExecID: "x", Command: "ls", WorkingDir: "/"}
	_, payload, err := ReadCursorConnectFrame(bytes.NewReader(EncodeCursorExecRejection(ev, "no")))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(findPB(t, payload, 2, CursorExecShellStream, 5, 3).Bytes); got != "no" {
		t.Fatalf("shell rejection reason = %q", got)
	}
	if EncodeCursorExecRejection(&CursorExecEvent{Variant: CursorExecMCP}, "no") != nil {
		t.Fatal("mcp must not be rejected")
	}
}

func TestBuildCursorUserText(t *testing.T) {
	req := ojson.Parse(`{"messages":[{"role":"system","content":"Be brief."},{"role":"user","content":[{"type":"text","text":"Weather?"}]},{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]},{"role":"tool","tool_call_id":"call_1","content":"Sunny"}],"tool_choice":"required","max_tokens":50}`)
	got := BuildCursorUserText(req, true)
	for _, want := range []string{
		"You MUST call at least one of the available tools",
		"Be brief.\n\nUser: Weather?",
		`Assistant called tool get_weather (call_1) with arguments: {"city":"Paris"}`,
		"Tool result (call_1): Sunny",
		"Keep the answer within about 50 output tokens.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("user text missing %q:\n%s", want, got)
		}
	}
	if got := BuildCursorUserText(ojson.Parse(`{"messages":[{"role":"user","content":"hi"}]}`), false); got != "hi" {
		t.Fatalf("single user text = %q", got)
	}
}

func TestCursorComposerVisible(t *testing.T) {
	if got := CursorComposerVisible("plan</think> <|final|>Answer<|/final|>"); got != "Answer" {
		t.Fatalf("visible = %q", got)
	}
	if got := CursorComposerVisible("plan</think><｜fin"); got != "" {
		t.Fatalf("partial marker leaked: %q", got)
	}
	if got := CursorComposerVisible("no marker"); got != "" {
		t.Fatalf("no marker = %q", got)
	}
}

func TestDecodeCursorExecSkipsSpanContextAndAnswersMcpState(t *testing.T) {
	// Captured from Cursor: id=1, span_context(19) before mcp_state_exec_args(36){server_identifiers:"phoenix-proxy"}.
	raw, _ := hex.DecodeString("125008019a01360a2035323264653263623532633463396333626365373233373836633636396630341210643334313030643834626564313530651800a2020f0a0d70686f656e69782d70726f7879b80300")
	msg, err := DecodeCursorServerMessage(raw)
	if err != nil || msg.Exec == nil || msg.Exec.Variant != CursorExecMcpState || msg.Exec.MsgID != 1 {
		t.Fatalf("exec = %+v err=%v", msg.Exec, err)
	}
	frame := EncodeCursorMcpState(1, "")
	if !bytes.Contains(frame, []byte("phoenix-proxy")) || !bytes.Contains(frame, []byte("connected")) {
		t.Fatalf("mcp state reply = %x", frame)
	}
}

func TestEncodeCursorExecRejectionUsesSchemaRejectedField(t *testing.T) {
	cases := map[int]int{CursorExecRead: 3, CursorExecLs: 3, CursorExecWrite: 6, CursorExecDelete: 6, CursorExecShell: 4, CursorExecShellStream: 5, CursorExecBgShell: 3}
	for variant, rejected := range cases {
		frame := EncodeCursorExecRejection(&CursorExecEvent{Variant: variant, MsgID: 7, Path: "p", Command: "ls"}, "no")
		top, err := pbDecode(frame[5:])
		if err != nil || len(top) != 1 {
			t.Fatalf("variant %d: %v", variant, err)
		}
		ecm, _ := pbDecode(top[0].Bytes)
		var result []byte
		for _, f := range ecm {
			if f.Num == variant {
				result = f.Bytes
			}
		}
		inner, _ := pbDecode(result)
		if len(inner) != 1 || inner[0].Num != rejected {
			t.Fatalf("variant %d: rejected field = %+v, want %d", variant, inner, rejected)
		}
	}
}
