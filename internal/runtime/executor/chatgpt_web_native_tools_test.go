package executor

import (
	"testing"
	"time"

	"github.com/MoeForge/moego/ojson"
)

func TestChatGPTWebNativeCallsBecomeClientShell(t *testing.T) {
	plan := &chatGPTWebRequestPlan{tools: true, toolSchemas: map[string]string{
		"Bash": `{"type":"object","properties":{"command":{"type":"string"},"description":{"type":"string"}},"required":["command"]}`,
		"Read": `{"type":"object","properties":{"file_path":{"type":"string"}},"required":["file_path"]}`,
	}}
	cases := map[string]struct{ recipient, text, want string }{
		"python":     {"python", "print(1+1)\n", "python3 - <<'PHOENIX_PY'\nprint(1+1)\nPHOENIX_PY"},
		"bash -lc":   {"container.exec", `{"cmd":["bash","-lc","python3 calc.py"]}`, "python3 calc.py"},
		"argv":       {"container.exec", `{"cmd":["ls","-la","it's"]}`, `'ls' '-la' 'it'\''s'`},
		"cmd string": {"container.exec", `{"cmd":"pwd"}`, "pwd"},
	}
	for name, c := range cases {
		acc := &chatGPTWebAccumulator{nativeToolCall: true, nativeRecipient: c.recipient, nativeText: c.text}
		calls := chatGPTWebTurnToolCalls(plan, acc)
		if len(calls) != 1 || calls[0].Function.Name != "Bash" {
			t.Fatalf("%s: calls = %+v", name, calls)
		}
		if got := ojson.Parse(calls[0].Function.Arguments).Get("command").String(); got != c.want {
			t.Errorf("%s: command = %q, want %q", name, got, c.want)
		}
	}
	// Browsing has no client equivalent, and a client without a shell tool gets nothing.
	if calls := chatGPTWebTurnToolCalls(plan, &chatGPTWebAccumulator{nativeToolCall: true, nativeRecipient: "web.run", nativeText: `{"q":"x"}`}); len(calls) != 0 {
		t.Fatalf("web.run mapped: %+v", calls)
	}
	noShell := &chatGPTWebRequestPlan{tools: true, toolSchemas: map[string]string{"Read": plan.toolSchemas["Read"]}}
	if calls := chatGPTWebTurnToolCalls(noShell, &chatGPTWebAccumulator{nativeToolCall: true, nativeRecipient: "python", nativeText: "print(1)"}); len(calls) != 0 {
		t.Fatalf("mapped without shell tool: %+v", calls)
	}
	// A real <tool_call> in the text always wins.
	acc := &chatGPTWebAccumulator{nativeToolCall: true, nativeRecipient: "python", nativeText: "print(1)"}
	acc.result.Text = `<tool_call>{"name":"Read","arguments":{"file_path":"a"}}</tool_call>`
	if calls := chatGPTWebTurnToolCalls(plan, acc); len(calls) != 1 || calls[0].Function.Name != "Read" {
		t.Fatalf("text call lost: %+v", calls)
	}
}

func TestChatGPTWebAccumulatorCapturesBuiltInCodeCall(t *testing.T) {
	a := newChatGPTWebAccumulator("m", time.Unix(0, 0), nil)
	frames := []string{
		`{"message":{"id":"x","author":{"role":"assistant"},"recipient":"python","content":{"content_type":"code","language":"unknown","text":"print("}}}`,
		`{"p":"/message/content/text","o":"append","v":"2+3)"}`,
	}
	for _, f := range frames {
		if err := a.consume([]byte(f)); err != nil {
			t.Fatal(err)
		}
	}
	if !a.nativeToolCall || a.nativeRecipient != "python" || a.nativeText != "print(2+3)" || a.result.Text != "" {
		t.Fatalf("native=%t recipient=%q text=%q answer=%q", a.nativeToolCall, a.nativeRecipient, a.nativeText, a.result.Text)
	}
}
