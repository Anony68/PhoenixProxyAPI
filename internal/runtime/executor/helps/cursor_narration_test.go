package helps

import (
	"strings"
	"testing"
)

func TestRecoverCursorToolCallNarration(t *testing.T) {
	text := "I'll read the file.\nAssistant called tool Read (call_abc123) with arguments: {\"path\":\"/a.go\"}"
	content, call := RecoverCursorToolCallNarration(text)
	if call == nil {
		t.Fatal("expected recovered call")
	}
	if call.Name != "Read" || call.ID != "call_abc123" || call.Arguments != `{"path":"/a.go"}` {
		t.Fatalf("call = %+v", call)
	}
	if content != "I'll read the file." {
		t.Fatalf("content = %q", content)
	}
}

func TestRecoverCursorToolCallNarrationStripsDelimiters(t *testing.T) {
	text := "Assistant called tool Bash (unknown) with arguments: {\"command\":\"ls\"}" + " \nDone."
	content, call := RecoverCursorToolCallNarration(text)
	if call == nil {
		t.Fatal("expected recovered call")
	}
	if !strings.HasPrefix(call.ID, "call_") || call.Name != "Bash" {
		t.Fatalf("call = %+v", call)
	}
	if content != "Done." {
		t.Fatalf("content = %q", content)
	}
}

func TestScrubCursorNarrationTextDropsToolResultLines(t *testing.T) {
	text := "Before\nTool result (call_1): some output\nAfter"
	content, changed := ScrubCursorNarrationText(text)
	if !changed {
		t.Fatal("expected change")
	}
	if strings.Contains(content, "Tool result") {
		t.Fatalf("tool result line leaked: %q", content)
	}
	if !strings.Contains(content, "Before") || !strings.Contains(content, "After") {
		t.Fatalf("prose lost: %q", content)
	}
}

func TestScrubCursorNarrationTextDropsXMLBlocks(t *testing.T) {
	text := "User: <tool_result><tool_call_id>x</tool_call_id><result>y</result></tool_result>hello"
	content, changed := ScrubCursorNarrationText(text)
	if !changed || strings.Contains(content, "tool_result") {
		t.Fatalf("xml block leaked: %q changed=%v", content, changed)
	}
	if !strings.Contains(content, "hello") {
		t.Fatalf("trailing prose lost: %q", content)
	}
}

func TestCursorNarrationScrubberStreamingRecoversCall(t *testing.T) {
	var calls []CursorNarratedToolCall
	s := NewCursorNarrationScrubber(func(tc CursorNarratedToolCall) { calls = append(calls, tc) })
	full := "Sure.\nAssistant called tool Read (r1) with arguments: {\"path\":\"x\"}"
	var emitted strings.Builder
	// Feed byte-by-byte to stress the holdback machine.
	for i := 0; i < len(full); i++ {
		emitted.WriteString(s.Feed(full[i : i+1]))
	}
	emitted.WriteString(s.Finish())
	if len(calls) != 1 || calls[0].Name != "Read" || calls[0].ID != "r1" {
		t.Fatalf("calls = %+v", calls)
	}
	out := emitted.String()
	if strings.Contains(out, "Assistant called tool") {
		t.Fatalf("narration leaked: %q", out)
	}
	if !strings.Contains(out, "Sure.") {
		t.Fatalf("prose lost: %q", out)
	}
}

func TestCursorNarrationScrubberKeepsOrdinaryProse(t *testing.T) {
	s := NewCursorNarrationScrubber(nil)
	full := "Assistant called tools are discussed here.\nUser: hello, how are you?\nTool results are nice."
	var emitted strings.Builder
	for i := 0; i < len(full); i++ {
		emitted.WriteString(s.Feed(full[i : i+1]))
	}
	emitted.WriteString(s.Finish())
	if emitted.String() != full {
		t.Fatalf("prose altered:\n got %q\nwant %q", emitted.String(), full)
	}
}
