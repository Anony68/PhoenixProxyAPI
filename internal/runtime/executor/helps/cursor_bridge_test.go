package helps

import (
	"encoding/json"
	"testing"
)

func schemaFromJSON(t *testing.T, raw string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func bridgeTool(t *testing.T, name, schema string) CursorBridgeTool {
	t.Helper()
	return CursorBridgeTool{Name: name, Schema: schemaFromJSON(t, schema)}
}

func TestBridgeCursorBuiltinToolGrep(t *testing.T) {
	tools := []CursorBridgeTool{
		bridgeTool(t, "Grep", `{"type":"object","properties":{"pattern":{"type":"string"},"path":{"type":"string"},"include":{"type":"string"}},"required":["pattern"]}`),
	}
	ev := &CursorExecEvent{Variant: CursorExecGrep, Pattern: "foo", Path: "/src", Glob: "*.go"}
	call := BridgeCursorBuiltinTool(ev, tools, "")
	if call == nil || call.ToolName != "Grep" {
		t.Fatalf("call = %+v", call)
	}
	var args map[string]any
	_ = json.Unmarshal([]byte(call.Arguments), &args)
	if args["pattern"] != "foo" || args["path"] != "/src" || args["include"] != "*.go" {
		t.Fatalf("args = %v", args)
	}
}

func TestBridgeCursorBuiltinToolGrepFileSearchMapsToList(t *testing.T) {
	tools := []CursorBridgeTool{
		bridgeTool(t, "Glob", `{"type":"object","properties":{"pattern":{"type":"string"},"path":{"type":"string"}},"required":["pattern"]}`),
	}
	ev := &CursorExecEvent{Variant: CursorExecGrep, Glob: "**/*", Path: "/src"}
	call := BridgeCursorBuiltinTool(ev, tools, "")
	if call == nil || call.ToolName != "Glob" {
		t.Fatalf("call = %+v", call)
	}
}

func TestBridgeCursorBuiltinToolLs(t *testing.T) {
	tools := []CursorBridgeTool{
		bridgeTool(t, "Glob", `{"type":"object","properties":{"pattern":{"type":"string"},"path":{"type":"string"}},"required":["pattern","path"]}`),
	}
	call := BridgeCursorBuiltinTool(&CursorExecEvent{Variant: CursorExecLs, Path: "/src"}, tools, "")
	if call == nil {
		t.Fatal("expected ls bridge")
	}
	var args map[string]any
	_ = json.Unmarshal([]byte(call.Arguments), &args)
	if args["pattern"] != "*" || args["path"] != "/src" {
		t.Fatalf("args = %v", args)
	}
}

func TestBridgeCursorBuiltinToolWrite(t *testing.T) {
	tools := []CursorBridgeTool{
		bridgeTool(t, "Write", `{"type":"object","properties":{"file_path":{"type":"string"},"content":{"type":"string"}},"required":["file_path","content"]}`),
	}
	ev := &CursorExecEvent{Variant: CursorExecWrite, Path: "/tmp/a.txt", FileText: "hello"}
	call := BridgeCursorBuiltinTool(ev, tools, "")
	if call == nil || call.ToolName != "Write" {
		t.Fatalf("call = %+v", call)
	}
	// Binary payloads stay rejected.
	ev.HasFileBytes = true
	if call := BridgeCursorBuiltinTool(ev, tools, ""); call != nil {
		t.Fatalf("binary write bridged: %+v", call)
	}
}

func TestBridgeCursorBuiltinToolFetch(t *testing.T) {
	tools := []CursorBridgeTool{
		bridgeTool(t, "WebFetch", `{"type":"object","properties":{"url":{"type":"string"}},"required":["url"]}`),
	}
	call := BridgeCursorBuiltinTool(&CursorExecEvent{Variant: CursorExecFetch, URL: "https://example.com"}, tools, "")
	if call == nil || call.ToolName != "WebFetch" {
		t.Fatalf("call = %+v", call)
	}
}

func TestBridgeCursorBuiltinToolShapeFallbackSingleCandidate(t *testing.T) {
	// Tool name is not in any allowlist, but its schema alone expresses the read.
	tools := []CursorBridgeTool{
		bridgeTool(t, "custom_reader", `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`),
	}
	call := BridgeCursorBuiltinTool(&CursorExecEvent{Variant: CursorExecRead, Path: "/a.go"}, tools, "")
	if call == nil || call.ToolName != "custom_reader" {
		t.Fatalf("call = %+v", call)
	}
}

func TestBridgeCursorBuiltinToolShapeFallbackAmbiguousFailsClosed(t *testing.T) {
	tools := []CursorBridgeTool{
		bridgeTool(t, "custom_reader", `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`),
		bridgeTool(t, "other_reader", `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`),
	}
	if call := BridgeCursorBuiltinTool(&CursorExecEvent{Variant: CursorExecRead, Path: "/a.go"}, tools, ""); call != nil {
		t.Fatalf("ambiguous bridge must fail closed, got %+v", call)
	}
}

func TestBridgeCursorBuiltinToolShapeFallbackShell(t *testing.T) {
	tools := []CursorBridgeTool{
		bridgeTool(t, "my_terminal", `{"type":"object","properties":{"command":{"type":"string"},"description":{"type":"string"}},"required":["command"]}`),
	}
	call := BridgeCursorBuiltinTool(&CursorExecEvent{Variant: CursorExecShell, Command: "ls"}, tools, "")
	if call == nil || call.ToolName != "my_terminal" {
		t.Fatalf("call = %+v", call)
	}
}

func TestBridgeCursorBuiltinToolReadRange(t *testing.T) {
	offset, limit := int64(10), int64(50)
	tools := []CursorBridgeTool{
		bridgeTool(t, "custom_reader", `{"type":"object","properties":{"path":{"type":"string"},"offset":{"type":"integer"},"limit":{"type":"integer"}},"required":["path"]}`),
	}
	call := BridgeCursorBuiltinTool(&CursorExecEvent{Variant: CursorExecRead, Path: "/a.go", Offset: &offset, Limit: &limit}, tools, "")
	if call == nil {
		t.Fatal("expected read bridge with range")
	}
	var args map[string]any
	_ = json.Unmarshal([]byte(call.Arguments), &args)
	if args["offset"] != float64(10) || args["limit"] != float64(50) {
		t.Fatalf("args = %v", args)
	}
	// A schema without offset cannot express the range: fail closed.
	plain := []CursorBridgeTool{
		bridgeTool(t, "custom_reader", `{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`),
	}
	if call := BridgeCursorBuiltinTool(&CursorExecEvent{Variant: CursorExecRead, Path: "/a.go", Offset: &offset}, plain, ""); call != nil {
		t.Fatalf("range-less schema must not bridge a ranged read, got %+v", call)
	}
}

func TestBridgeCursorBuiltinToolShellWithTimeouts(t *testing.T) {
	tools := []CursorBridgeTool{
		bridgeTool(t, "Bash", `{"type":"object","properties":{"command":{"type":"string"},"timeout":{"type":"number"},"description":{"type":"string"}},"required":["command"]}`),
	}
	ev := &CursorExecEvent{Variant: CursorExecShellStream, Command: "ls -la", Timeout: 30000, HardTimeout: 86400000}
	call := BridgeCursorBuiltinTool(ev, tools, "")
	if call == nil || call.ToolName != "Bash" {
		t.Fatalf("call = %+v", call)
	}
	var args map[string]any
	_ = json.Unmarshal([]byte(call.Arguments), &args)
	if args["command"] != "ls -la" || args["timeout"] != float64(30000) {
		t.Fatalf("args = %v", args)
	}
}

func TestBridgeCursorBuiltinToolGrepAcceptsLengthBoundedPattern(t *testing.T) {
	tools := []CursorBridgeTool{
		bridgeTool(t, "grep", `{"type":"object","properties":{"pattern":{"type":"string","minLength":1,"maxLength":200},"path":{"type":"string","minLength":1}},"required":["pattern"]}`),
	}
	call := BridgeCursorBuiltinTool(&CursorExecEvent{Variant: CursorExecGrep, Pattern: "foo", Path: "/src"}, tools, "")
	if call == nil || call.ToolName != "grep" {
		t.Fatalf("call = %+v, want grep bridge", call)
	}
	var args map[string]any
	_ = json.Unmarshal([]byte(call.Arguments), &args)
	if args["pattern"] != "foo" || args["path"] != "/src" {
		t.Fatalf("args = %v", args)
	}
	tooLong := []CursorBridgeTool{
		bridgeTool(t, "grep", `{"type":"object","properties":{"pattern":{"type":"string","maxLength":2}},"required":["pattern"]}`),
	}
	if call := BridgeCursorBuiltinTool(&CursorExecEvent{Variant: CursorExecGrep, Pattern: "foo"}, tooLong, ""); call != nil {
		t.Fatalf("call = %+v, want nil for a pattern over maxLength", call)
	}
}
