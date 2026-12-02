package auth

import (
	"context"
	"testing"

	"github.com/Anony68/PhoenixProxyAPI/internal/combo"
	cliproxyexecutor "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/executor"
)

const stallToolTurn = `{"tools":[{"name":"Bash"}],"messages":[{"role":"user","content":"fix it"},{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}]}`

func stallOpts(on bool) cliproxyexecutor.Options {
	return cliproxyexecutor.Options{OriginalRequest: []byte(stallToolTurn), Metadata: map[string]any{
		cliproxyexecutor.ComboFailoverMetadataKey:      "c",
		cliproxyexecutor.ComboStallFailoverMetadataKey: on,
	}}
}

func TestAgenticStallClassifier(t *testing.T) {
	if !requestExpectsToolCall([]byte(stallToolTurn)) {
		t.Fatal("Claude tool_result tail must expect a tool call")
	}
	if requestExpectsToolCall([]byte(`{"tools":[{"name":"x"}],"messages":[{"role":"user","content":"hi"}]}`)) {
		t.Fatal("plain user turn must not expect a tool call")
	}
	if !requestExpectsToolCall([]byte(`{"tools":[{"type":"function"}],"input":[{"type":"function_call_output","call_id":"c","output":"1"}]}`)) {
		t.Fatal("Responses function_call_output tail must expect a tool call")
	}
	cases := []struct {
		payload string
		stalled bool
	}{
		{`{"content":[{"type":"text","text":"Summary: I ran the command and it worked."}],"stop_reason":"end_turn"}`, true},
		{`{"content":[{"type":"text","text":"Done, the file is updated."}],"stop_reason":"end_turn"}`, true},
		{`{"content":[{"type":"text","text":"Next."},{"type":"tool_use","id":"t2","name":"Read","input":{}}],"stop_reason":"tool_use"}`, false},
		{`{"content":[{"type":"text","text":"Blocked: CI is still red."}]}`, false},
		{`{"content":[{"type":"text","text":"[SILENT]"}]}`, false},
		{`{"choices":[{"message":{"content":"- step one\n- step two"},"finish_reason":"stop"}]}`, false},
		{"data: {\"choices\":[{\"delta\":{\"content\":\"All set.\"}}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}", true},
	}
	for _, c := range cases {
		if got := responseStalled(stallOpts(true), cliproxyexecutor.Response{Payload: []byte(c.payload)}); got != c.stalled {
			t.Errorf("%s: stalled=%v want %v", c.payload, got, c.stalled)
		}
	}
	if responseStalled(stallOpts(false), cliproxyexecutor.Response{Payload: []byte(cases[0].payload)}) {
		t.Fatal("stall failover must stay off unless the combo enables it")
	}
}

func TestHoldStreamForStallReplaysChunks(t *testing.T) {
	run := func(chunks ...string) ([]string, bool) {
		in := make(chan cliproxyexecutor.StreamChunk, len(chunks))
		for _, c := range chunks {
			in <- cliproxyexecutor.StreamChunk{Payload: []byte(c)}
		}
		close(in)
		out, stalled := holdStreamForStall(context.Background(), stallOpts(true), &cliproxyexecutor.StreamResult{Chunks: in})
		var got []string
		for c := range out.Chunks {
			got = append(got, string(c.Payload))
		}
		return got, stalled
	}
	got, stalled := run(`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"Done."}}`, `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}`)
	if !stalled || len(got) != 2 {
		t.Fatalf("short summary stream: stalled=%v chunks=%d", stalled, len(got))
	}
	got, stalled = run(`data: {"type":"content_block_start","content_block":{"type":"tool_use","id":"t","name":"Bash","input":{}}}`, `data: {"type":"message_delta","delta":{"stop_reason":"tool_use"}}`)
	if stalled || len(got) != 2 {
		t.Fatalf("tool stream: stalled=%v chunks=%d", stalled, len(got))
	}
}

func TestComboStallFailoverExecute(t *testing.T) {
	withQuotaCooldownEnabled(t)
	manager := NewManager(nil, &FillFirstSelector{}, nil)
	manager.SetRetryConfig(0, 0, 0)
	registerComboTestAuth(t, manager, "stall-a", "stall-model-a")
	registerComboTestAuth(t, manager, "stall-b", "stall-model-b")
	setupComboTestService(t, "stall-pool", combo.Options{StallFailover: true},
		combo.Member{Model: "stall-model-a"}, combo.Member{Model: "stall-model-b"})
	answers := map[string]string{
		"stall-model-a": `{"content":[{"type":"text","text":"Summary: done."}],"stop_reason":"end_turn"}`,
		"stall-model-b": `{"content":[{"type":"tool_use","id":"t","name":"Bash","input":{}}],"stop_reason":"tool_use"}`,
	}
	manager.RegisterExecutor(&customStreamMockExecutor{
		identifier: "codex",
		mockCustomErrorExecutor: mockCustomErrorExecutor{executeFn: func(_ context.Context, _ *Auth, req cliproxyexecutor.Request, _ cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
			return cliproxyexecutor.Response{Payload: []byte(answers[req.Model])}, nil
		}},
	})
	opts := stallOpts(true)
	opts.Metadata[cliproxyexecutor.ComboFailoverMetadataKey] = "stall-pool"
	resp, err := manager.Execute(context.Background(), []string{"codex"}, cliproxyexecutor.Request{Model: "stall-model-a", Payload: []byte(`{"model":"stall-model-a"}`)}, opts)
	if err != nil || string(resp.Payload) != answers["stall-model-b"] {
		t.Fatalf("stall did not fail over: err=%v payload=%s", err, resp.Payload)
	}
	// Every member stalls: the last summary is returned instead of an error.
	answers["stall-model-b"] = answers["stall-model-a"]
	opts = stallOpts(true)
	opts.Metadata[cliproxyexecutor.ComboFailoverMetadataKey] = "stall-pool"
	resp, err = manager.Execute(context.Background(), []string{"codex"}, cliproxyexecutor.Request{Model: "stall-model-a", Payload: []byte(`{"model":"stall-model-a"}`)}, opts)
	if err != nil || string(resp.Payload) != answers["stall-model-a"] {
		t.Fatalf("all-stall: err=%v payload=%s", err, resp.Payload)
	}
}
