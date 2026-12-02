package auth

import (
	"bytes"
	"context"
	"net/http"
	"regexp"
	"strings"

	cliproxyexecutor "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/executor"
	"github.com/MoeForge/moego/ojson"
)

// Agentic-stall failover (OmniRoute v3.8.54 parity, opt-in per combo with options.stall_failover).
// Some models answer a mid-agent turn (tools offered, last message a tool result) with a stop and a
// short summary instead of the next tool call. Agent clients read that as "done" and the loop
// stalls. Such a reply is treated as a 502 so the combo fails over to its next member.

const agenticStallShortNarration = 240

var (
	stallSummaryPrefix = regexp.MustCompile(`(?i)^\s*(?:<summary[\s>]|#{1,6}\s+(?:conversation\s+|context\s+)?summary\b|summary\s*[:—–-])`)
	stallStructure     = regexp.MustCompile("(?m)```|^\\s*(?:[-*•+]|\\d+[.)])\\s|^\\s*#{1,6}\\s|\\|\\s*-{2,}")
	stallBlockedOpener = regexp.MustCompile(`(?i)^\s*(?:still\s+|blocked[.:,\s]|cannot\s+proceed[\s:—–-]|unable\s+to\s+(?:proceed|continue|complete)[\s:—–-])`)
	stallSilence       = regexp.MustCompile(`(?i)^\s*\[?(?:silent|no_reply|no reply)\]?\s*$|^\s*\[silent\]`)
)

func comboStallFailover(opts cliproxyexecutor.Options) bool {
	on, _ := opts.Metadata[cliproxyexecutor.ComboStallFailoverMetadataKey].(bool)
	return on && comboFailoverName(opts) != ""
}

// requestExpectsToolCall reports a request that offers tools and ends with a tool result
// (Claude tool_result block, OpenAI role "tool", Responses function_call_output).
func requestExpectsToolCall(raw []byte) bool {
	if len(raw) == 0 || !ojson.ValidBytes(raw) {
		return false
	}
	root := ojson.ParseBytes(raw)
	if len(root.Get("tools").Array()) == 0 {
		return false
	}
	if msgs := root.Get("messages").Array(); len(msgs) > 0 {
		last := msgs[len(msgs)-1]
		if last.Get("role").String() == "tool" {
			return true
		}
		if last.Get("role").String() == "user" {
			for _, block := range last.Get("content").Array() {
				if block.Get("type").String() == "tool_result" {
					return true
				}
			}
		}
		return false
	}
	if input := root.Get("input").Array(); len(input) > 0 {
		return input[len(input)-1].Get("type").String() == "function_call_output"
	}
	return false
}

// stallInspector accumulates visible answer text and tool-call evidence across provider formats
// (Claude, OpenAI chat, Responses, Gemini; JSON or SSE).
type stallInspector struct {
	text strings.Builder
	tool bool
}

func (s *stallInspector) feed(payload []byte) {
	for _, line := range bytes.Split(payload, []byte("\n")) {
		line = bytes.TrimSpace(line)
		line = bytes.TrimPrefix(line, []byte("data:"))
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] != '{' || !ojson.ValidBytes(line) {
			continue
		}
		s.walk(ojson.ParseBytes(line), "")
	}
}

func (s *stallInspector) walk(v ojson.Result, key string) {
	switch {
	case v.IsObject():
		switch v.Get("type").String() {
		case "tool_use", "server_tool_use", "function_call", "custom_tool_call", "input_json_delta":
			s.tool = true
		}
		if v.Get("functionCall").Exists() || len(v.Get("tool_calls").Array()) > 0 || v.Get("stop_reason").String() == "tool_use" || v.Get("finish_reason").String() == "tool_calls" {
			s.tool = true
		}
		v.ForEach(func(k, child ojson.Result) bool {
			switch k.String() {
			case "thinking", "reasoning", "reasoning_content", "signature", "usage", "input", "arguments":
				return true
			}
			s.walk(child, k.String())
			return true
		})
	case v.IsArray():
		for _, child := range v.Array() {
			s.walk(child, key)
		}
	case v.Type == ojson.String:
		switch key {
		case "text", "content", "delta":
			s.text.WriteString(v.String())
		}
	}
}

// settled reports that the reply can no longer be a stall: it called a tool, or it is long prose
// that does not open as a summary.
func (s *stallInspector) settled() bool {
	if s.tool {
		return true
	}
	t := s.text.String()
	return len(t) > agenticStallShortNarration && !stallSummaryPrefix.MatchString(t)
}

func (s *stallInspector) stalled() bool {
	if s.tool {
		return false
	}
	t := strings.TrimSpace(s.text.String())
	if t == "" || stallBlockedOpener.MatchString(t) || stallSilence.MatchString(t) {
		return false
	}
	if stallSummaryPrefix.MatchString(t) {
		return true
	}
	return len(t) <= agenticStallShortNarration && !stallStructure.MatchString(t)
}

func newAgenticStallError() error {
	return &Error{Code: "agentic_stall_no_toolcall", Message: "combo member answered a tool turn with a summary and no tool call", HTTPStatus: http.StatusBadGateway}
}

// responseStalled checks a non-stream reply.
func responseStalled(opts cliproxyexecutor.Options, resp cliproxyexecutor.Response) bool {
	if !comboStallFailover(opts) || !requestExpectsToolCall(opts.OriginalRequest) {
		return false
	}
	var s stallInspector
	s.feed(resp.Payload)
	return s.stalled()
}

// holdStreamForStall reads a stream until it cannot be a stall, then returns a stream that replays
// the held chunks and forwards the rest. stalled is true when the stream ended as a stall; the
// returned result then replays the whole reply, for use when no combo member is left.
func holdStreamForStall(ctx context.Context, opts cliproxyexecutor.Options, result *cliproxyexecutor.StreamResult) (*cliproxyexecutor.StreamResult, bool) {
	if result == nil || result.Chunks == nil || !comboStallFailover(opts) || !requestExpectsToolCall(opts.OriginalRequest) {
		return result, false
	}
	var held []cliproxyexecutor.StreamChunk
	var s stallInspector
	open := true
	for open && !s.settled() {
		select {
		case <-ctx.Done():
			open = false
		case chunk, ok := <-result.Chunks:
			if !ok {
				open = false
				break
			}
			held = append(held, chunk)
			if chunk.Err != nil {
				return replayStream(result, held, true), false
			}
			s.feed(chunk.Payload)
		}
	}
	return replayStream(result, held, open), !open && s.stalled()
}

func replayStream(result *cliproxyexecutor.StreamResult, held []cliproxyexecutor.StreamChunk, forward bool) *cliproxyexecutor.StreamResult {
	out := make(chan cliproxyexecutor.StreamChunk, len(held)+1)
	go func() {
		defer close(out)
		for _, chunk := range held {
			out <- chunk
		}
		if forward {
			for chunk := range result.Chunks {
				out <- chunk
			}
		}
	}()
	return &cliproxyexecutor.StreamResult{Headers: result.Headers, Chunks: out}
}
