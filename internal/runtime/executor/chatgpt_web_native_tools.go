package executor

import (
	"strings"

	clientchatgptweb "github.com/Anony68/PhoenixProxyAPI/internal/client/chatgptweb"
	"github.com/Anony68/PhoenixProxyAPI/internal/runtime/executor/helps"
	"github.com/MoeForge/moego/ojson"
	"github.com/google/uuid"
)

// chatGPTWebShellToolNames are client tools that run a shell command (Claude Code, Crush, Gemini
// CLI, Cursor-style clients).
var chatGPTWebShellToolNames = map[string]bool{
	"bash": true, "shell": true, "run_shell_command": true, "exec_command": true, "run_terminal_cmd": true, "terminal": true,
}

// chatGPTWebTurnToolCalls returns the client tool calls of a finished turn. When the model used
// ChatGPT's own python or container tool instead (it cannot reach the user's machine), the call
// is rewritten into the client's shell tool, the way Cursor's built-in Shell is mapped to Bash.
func chatGPTWebTurnToolCalls(plan *chatGPTWebRequestPlan, acc *chatGPTWebAccumulator) []clientchatgptweb.ToolCall {
	calls := normalizeChatGPTWebToolCalls(plan, parseChatGPTWebToolCalls(acc.result.Text))
	if len(calls) > 0 || !acc.nativeToolCall {
		return calls
	}
	if call, ok := chatGPTWebNativeShellCall(plan, acc.nativeRecipient, acc.nativeText); ok {
		return []clientchatgptweb.ToolCall{call}
	}
	return nil
}

// normalizeChatGPTWebToolCalls maps tool names and argument keys borrowed from other agents
// (read_file, run_shell_command, Grep, path, cmd) onto the client's declared tools. A call that fits
// no declared tool is dropped when other calls remain, so one stray TodoWrite does not fail the turn.
func normalizeChatGPTWebToolCalls(plan *chatGPTWebRequestPlan, calls []clientchatgptweb.ToolCall) []clientchatgptweb.ToolCall {
	if plan == nil || !plan.tools || len(plan.toolSchemas) == 0 || len(calls) == 0 {
		return calls
	}
	mapped := make([]clientchatgptweb.ToolCall, 0, len(calls))
	for _, call := range calls {
		name, args, ok := helps.NormalizeWebToolCall(call.Function.Name, call.Function.Arguments, plan.toolSchemas)
		if !ok {
			continue
		}
		call.Function.Name, call.Function.Arguments = name, args
		mapped = append(mapped, call)
	}
	if len(mapped) == 0 {
		return calls // nothing fits: keep the originals so validation triggers the retry
	}
	return mapped
}

// chatGPTWebNativeShellCall maps a built-in "python" or "container.exec" call to the client's
// shell tool. It returns false when the client has no string-command shell tool or the
// recipient is not a code tool (web.run, canvas, ...).
func chatGPTWebNativeShellCall(plan *chatGPTWebRequestPlan, recipient, text string) (clientchatgptweb.ToolCall, bool) {
	if plan == nil || strings.TrimSpace(text) == "" {
		return clientchatgptweb.ToolCall{}, false
	}
	var command string
	switch r := strings.ToLower(recipient); {
	case strings.HasPrefix(r, "python"):
		command = "python3 - <<'PHOENIX_PY'\n" + strings.TrimRight(text, "\n") + "\nPHOENIX_PY"
	case strings.HasPrefix(r, "container."), strings.HasPrefix(r, "functions."):
		command = chatGPTWebContainerCommand(text)
	}
	if command == "" {
		return clientchatgptweb.ToolCall{}, false
	}
	for name, rawSchema := range plan.toolSchemas {
		if !chatGPTWebShellToolNames[strings.ToLower(name)] {
			continue
		}
		props := ojson.Parse(rawSchema).Get("properties")
		for _, key := range []string{"command", "cmd"} {
			if props.Get(key+".type").String() != "string" {
				continue
			}
			doc := ojson.NewDocString("{}")
			_ = doc.Set(key, command)
			if props.Get("description").Exists() {
				_ = doc.Set("description", "Run code the model wrote for ChatGPT's built-in "+recipient+" tool")
			}
			call := clientchatgptweb.ToolCall{ID: "call_" + uuid.NewString(), Type: "function", Function: clientchatgptweb.ToolCallFunction{Name: name, Arguments: doc.String()}}
			if chatGPTWebToolCallsSatisfy(plan, []clientchatgptweb.ToolCall{call}) {
				return call, true
			}
		}
	}
	return clientchatgptweb.ToolCall{}, false
}

// chatGPTWebContainerCommand reads the command of a container.exec call: {"cmd":["bash","-lc","ls"]}
// becomes "ls"; any other argv is joined with single-quote shell quoting.
func chatGPTWebContainerCommand(text string) string {
	doc := ojson.Parse(text)
	cmd := doc.Get("cmd")
	if !cmd.Exists() {
		cmd = doc.Get("command")
	}
	if cmd.Type == ojson.String {
		return cmd.String()
	}
	if !cmd.IsArray() {
		return ""
	}
	var argv []string
	for _, a := range cmd.Array() {
		argv = append(argv, a.String())
	}
	if len(argv) == 3 && (argv[0] == "bash" || argv[0] == "sh" || argv[0] == "zsh") && (argv[1] == "-lc" || argv[1] == "-c") {
		return argv[2]
	}
	quoted := make([]string, len(argv))
	for i, a := range argv {
		quoted[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
}

// chatGPTWebRetryRequest continues the conversation of an unusable tool turn with a correction;
// the conversation already holds the original messages.
func chatGPTWebRetryRequest(plan *chatGPTWebRequestPlan, acc *chatGPTWebAccumulator, prev clientchatgptweb.ConversationRequest) clientchatgptweb.ConversationRequest {
	req := plan.request
	req.DeviceID, req.SessionID, req.UserAgent = prev.DeviceID, prev.SessionID, prev.UserAgent
	req.ConversationID = acc.patch.conversationID
	req.ParentMessageID = acc.patch.messageID
	req.Messages = []clientchatgptweb.ConversationMessage{{
		ID:      uuid.NewString(),
		Author:  clientchatgptweb.ConversationAuthor{Role: "user"},
		Content: clientchatgptweb.ConversationContent{ContentType: "text", Parts: []any{chatGPTWebRefusalRetryInstruction}},
	}}
	return req
}
