package chatgptweb

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/google/uuid"
)

// ConvertOpenAIChat maps an OpenAI chat-completions body to a ChatGPT Web conversation request.
func ConvertOpenAIChat(body []byte, stream bool) (ConversationRequest, error) {
	if !ojson.ValidBytes(body) {
		return ConversationRequest{}, fmt.Errorf("chatgptweb: invalid chat request json")
	}
	return convertOpenAIDoc(ojson.NewDoc(body), stream, false)
}

// ConvertOpenAIResponses maps an OpenAI Responses body to a ChatGPT Web conversation request.
func ConvertOpenAIResponses(body []byte, stream bool) (ConversationRequest, error) {
	if !ojson.ValidBytes(body) {
		return ConversationRequest{}, fmt.Errorf("chatgptweb: invalid responses request json")
	}
	return convertOpenAIDoc(ojson.NewDoc(body), stream, true)
}

func convertOpenAIDoc(doc *ojson.Doc, stream, responses bool) (ConversationRequest, error) {
	req := ConversationRequest{
		HistoryAndTrainingDisabled: true,
		ForceUseSse:                stream,
		SystemHints:                []string{},
	}
	if !responses {
		req.IncludeUsage = doc.Get("stream_options.include_usage").Bool()
	}

	model := strings.TrimSpace(doc.Get("model").String())
	if model == "" {
		model = "auto"
	}

	reasoningEffort := ""
	if responses {
		reasoningEffort = doc.Get("reasoning.effort").String()
	} else {
		reasoningEffort = doc.Get("reasoning_effort").String()
	}
	req.ThinkingEffort = normalizeThinkingEffort(reasoningEffort)

	if IsMediaModel(model) {
		return ConversationRequest{}, fmt.Errorf("chatgptweb: media model %q is outside phase-1 text capabilities", model)
	}
	switch {
	case usesReasonSystemHint(model, reasoningEffort):
		req.Model = "auto"
		req.SystemHints = []string{"reason"}
	default:
		req.Model = model
	}

	var (
		systemParts []string
		messages    []openAIMessage
		toolsBlock  string
		hasTools    bool
	)

	if responses {
		if instructions := strings.TrimSpace(doc.Get("instructions").String()); instructions != "" {
			systemParts = append(systemParts, instructions)
		}
		var err error
		messages, err = parseResponsesInput(doc.Get("input"))
		if err != nil {
			return ConversationRequest{}, err
		}
		toolsBlock = buildToolInstructions(doc.Get("tools"), doc.Get("tool_choice"), true)
	} else {
		messages = parseChatMessages(doc.Get("messages"))
		for _, msg := range messages {
			if msg.Role == "system" && msg.Text != "" {
				systemParts = append(systemParts, msg.Text)
			}
		}
		toolsBlock = buildToolInstructions(doc.Get("tools"), doc.Get("tool_choice"), false)
	}
	hasTools = toolsBlock != ""

	if hint := responseFormatHint(doc, responses); hint != "" {
		systemParts = append(systemParts, hint)
	}
	if hint := stopHint(doc.Get("stop")); hint != "" {
		systemParts = append(systemParts, hint)
	}
	if hint := maxTokenHint(doc, responses); hint != "" {
		systemParts = append(systemParts, hint)
	}
	if hint := samplingHint("temperature", doc.Get("temperature")); hint != "" {
		systemParts = append(systemParts, hint)
	}
	if hint := samplingHint("top_p", doc.Get("top_p")); hint != "" {
		systemParts = append(systemParts, hint)
	}
	if len(systemParts) > 0 {
		req.Messages = append(req.Messages, newTextMessage("system", strings.Join(systemParts, "\n\n"), nil))
	}

	for _, msg := range messages {
		if !responses && msg.Role == "system" {
			continue
		}
		switch msg.Role {
		case "tool", "function":
			name := msg.Name
			if name == "" {
				name = "tool"
			}
			req.Messages = append(req.Messages, newTextMessage("user", "[tool result of "+name+"]:\n"+msg.Text, userMetadata(req.SystemHints)))
		default:
			text := msg.Text
			if len(msg.Files) > 0 {
				files, err := lookupFiles(msg.Files)
				if err != nil {
					return ConversationRequest{}, err
				}
				req.Files = append(req.Files, files...)
				req.Messages = append(req.Messages, NewFileMessage(msg.Role, text, files, req.SystemHints))
				continue
			}
			if msg.Role == "assistant" && len(msg.ToolCalls) > 0 {
				text += serializeToolCallsForHistory(msg.ToolCalls)
			}
			var metadata map[string]any
			if msg.Role == "user" {
				metadata = userMetadata(req.SystemHints)
			}
			req.Messages = append(req.Messages, newTextMessage(msg.Role, text, metadata))
		}
	}

	if hasTools {
		appendToolProtocol(&req, toolsBlock)
	}
	if responses && len(req.Messages) == 0 {
		return ConversationRequest{}, fmt.Errorf("chatgptweb: missing required parameter: input")
	}
	return req, nil
}

// appendToolProtocol puts the tool protocol after the newest user-written message. Live ChatGPT Web
// models follow it there far more often than in the system message, where they tend to
// reach for their own browsing or container tools instead.
func appendToolProtocol(req *ConversationRequest, toolsBlock string) {
	protocol := "<tool_calling_protocol>\n" + toolsBlock + "\n</tool_calling_protocol>"
	for i := len(req.Messages) - 1; i >= 0; i-- {
		msg := &req.Messages[i]
		if msg.Author.Role != "user" || len(msg.Content.Parts) == 0 {
			continue
		}
		// Skip tool results: a protocol after the result makes the model repeat the same call.
		if text, ok := msg.Content.Parts[0].(string); ok && !strings.HasPrefix(text, "[tool result of ") {
			msg.Content.Parts[0] = text + "\n\n" + protocol
			return
		}
	}
	req.Messages = append(req.Messages, newTextMessage("user", protocol, userMetadata(req.SystemHints)))
}

type openAIMessage struct {
	Role      string
	Name      string
	Text      string
	Files     []string
	ToolCalls []openAIToolCall
}

// messageFileIDs returns the uploaded file IDs referenced by chat or Responses content parts.
func messageFileIDs(node ojson.Result) []string {
	if !node.IsArray() {
		return nil
	}
	var ids []string
	for _, part := range node.Array() {
		switch part.Get("type").String() {
		case "file", "input_file", "image", "input_image":
			if id := firstNonEmpty(part.Get("file_id").String(), part.Get("file.file_id").String()); id != "" {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// lookupFiles resolves file IDs through DefaultFileStore; an unknown ID is an error.
func lookupFiles(ids []string) ([]UploadedFile, error) {
	files := make([]UploadedFile, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		f, ok, err := DefaultFileStore.Get(context.Background(), id)
		if err != nil {
			return nil, fmt.Errorf("chatgpt-web: look up file %s: %w", id, err)
		}
		if !ok {
			return nil, &FileNotFoundError{ID: id}
		}
		files = append(files, f)
	}
	return files, nil
}

type openAIToolCall struct {
	ID        string
	Name      string
	Arguments string
	Index     int
}

func parseChatMessages(node ojson.Result) []openAIMessage {
	if !node.Exists() || !node.IsArray() {
		return nil
	}
	out := make([]openAIMessage, 0, len(node.Array()))
	for _, item := range node.Array() {
		msg := openAIMessage{
			Role:  item.Get("role").String(),
			Name:  item.Get("name").String(),
			Text:  messageText(item.Get("content")),
			Files: messageFileIDs(item.Get("content")),
		}
		if toolCalls := item.Get("tool_calls"); toolCalls.Exists() && toolCalls.IsArray() {
			for i, call := range toolCalls.Array() {
				msg.ToolCalls = append(msg.ToolCalls, openAIToolCall{
					ID:        call.Get("id").String(),
					Name:      call.Get("function.name").String(),
					Arguments: call.Get("function.arguments").String(),
					Index:     i,
				})
			}
		}
		out = append(out, msg)
	}
	return out
}

func parseResponsesInput(node ojson.Result) ([]openAIMessage, error) {
	if !node.Exists() || node.Type == ojson.Null {
		return nil, nil
	}
	if node.Type == ojson.String {
		return []openAIMessage{{Role: "user", Text: node.String()}}, nil
	}
	if !node.IsArray() {
		// Treat object-shaped content as a single user message when possible.
		if text := messageText(node); text != "" {
			return []openAIMessage{{Role: "user", Text: text}}, nil
		}
		return nil, fmt.Errorf("chatgptweb: invalid input")
	}

	items := node.Array()
	callNames := make(map[string]string)
	for _, item := range items {
		if item.Get("type").String() == "function_call" {
			callID := firstNonEmpty(item.Get("call_id").String(), item.Get("id").String())
			name := item.Get("name").String()
			if callID != "" && name != "" {
				callNames[callID] = name
			}
		}
	}

	out := make([]openAIMessage, 0, len(items))
	for _, item := range items {
		switch item.Get("type").String() {
		case "function_call":
			callID := firstNonEmpty(item.Get("call_id").String(), item.Get("id").String())
			out = append(out, openAIMessage{
				Role: "assistant",
				ToolCalls: []openAIToolCall{{
					ID:        callID,
					Name:      item.Get("name").String(),
					Arguments: item.Get("arguments").String(),
				}},
			})
		case "function_call_output":
			callID := item.Get("call_id").String()
			name := firstNonEmpty(item.Get("name").String(), callNames[callID])
			out = append(out, openAIMessage{
				Role: "tool",
				Name: name,
				Text: messageText(item.Get("output")),
			})
		default:
			role := item.Get("role").String()
			if role == "" {
				role = "user"
			}
			text := messageText(item.Get("content"))
			files := messageFileIDs(item.Get("content"))
			if text == "" && len(files) == 0 {
				continue
			}
			out = append(out, openAIMessage{Role: role, Text: text, Files: files})
		}
	}
	return out, nil
}

func messageText(node ojson.Result) string {
	if !node.Exists() || node.Type == ojson.Null {
		return ""
	}
	if node.Type == ojson.String {
		return node.String()
	}
	if node.IsArray() {
		var parts []string
		for _, part := range node.Array() {
			if part.Type == ojson.String {
				if s := part.String(); s != "" {
					parts = append(parts, s)
				}
				continue
			}
			if text := part.Get("text").String(); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "")
	}
	if text := node.Get("text").String(); text != "" {
		return text
	}
	return ""
}

func responseFormatHint(doc *ojson.Doc, responses bool) string {
	var typ string
	var schema ojson.Result
	if responses {
		typ = doc.Get("text.format.type").String()
		schema = doc.Get("text.format.schema")
	} else {
		typ = doc.Get("response_format.type").String()
		schema = doc.Get("response_format.json_schema.schema")
	}
	switch typ {
	case "json_object":
		return "You must respond in valid JSON format only. Do not include any text outside the JSON object."
	case "json_schema":
		if schema.Exists() && schema.Raw != "" {
			return "You must respond in valid JSON format only, following this complete JSON Schema exactly. Do not include any text outside the JSON value.\nJSON Schema:\n" + schema.Raw
		}
		return "You must respond in valid JSON format only, following the specified schema."
	default:
		return ""
	}
}

func stopHint(node ojson.Result) string {
	if !node.Exists() || node.Type == ojson.Null {
		return ""
	}
	var values []string
	if node.Type == ojson.String {
		if s := node.String(); s != "" {
			values = append(values, s)
		}
	} else if node.IsArray() {
		for _, item := range node.Array() {
			if s := item.String(); s != "" {
				values = append(values, s)
			}
		}
	}
	if len(values) == 0 {
		return ""
	}
	var b strings.Builder
	for i, s := range values {
		if i > 0 {
			b.WriteString(" or ")
		}
		b.WriteString(fmt.Sprintf("stop when you see: %q", s))
	}
	return b.String()
}

func maxTokenHint(doc *ojson.Doc, responses bool) string {
	var n int64
	if responses {
		n = doc.Get("max_output_tokens").Int()
	} else if doc.Get("max_completion_tokens").Exists() && doc.Get("max_completion_tokens").Int() > 0 {
		n = doc.Get("max_completion_tokens").Int()
	} else {
		n = doc.Get("max_tokens").Int()
	}
	if n <= 0 {
		return ""
	}
	return fmt.Sprintf("Limit your response to at most %d tokens.", n)
}

func samplingHint(name string, node ojson.Result) string {
	if !node.Exists() || node.Type == ojson.Null {
		return ""
	}
	return fmt.Sprintf("Use %s %v.", name, node.Float())
}

func buildToolInstructions(toolsNode, choiceNode ojson.Result, responsesTools bool) string {
	if isToolChoiceNone(choiceNode) {
		return ""
	}
	if !toolsNode.Exists() || !toolsNode.IsArray() || len(toolsNode.Array()) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("# YOUR ROLE: TOOL CALL TRANSLATOR\n")
	sb.WriteString("You are NOT the executor of any tool. You are a tool-call translator. ALL tools listed below run on the USER'S OWN real machine (client-side execution). You have NO execution environment of your own — and you never need one. Your ONLY job is to convert the user's request into the correct tool call format. The client executes the call on the user's machine and returns the result to you in the next message. Never refuse a tool call by claiming the tool is unavailable to you — availability is not your concern; the client handles execution.\n")
	sb.WriteString("# TOOLS AVAILABLE\n")
	sb.WriteString("You have access to the following tools. Use the EXACT tool name from the list below — do NOT rename, abbreviate or invent names.\n\n")
	for _, tool := range toolsNode.Array() {
		name, desc := toolNameAndDescription(tool, responsesTools)
		if name == "" {
			continue
		}
		if desc != "" {
			fmt.Fprintf(&sb, "- %s: %s\n", name, desc)
		} else {
			fmt.Fprintf(&sb, "- %s\n", name)
		}
		writeToolParams(&sb, tool, responsesTools)
	}
	sb.WriteString("\n# TOOL CALLING FORMAT (MANDATORY)\n")
	sb.WriteString("To call a tool, output a JSON object wrapped EXACTLY in these tags:\n")
	sb.WriteString("<tool_call>\n")
	sb.WriteString(`{"name": "tool_name", "arguments": {"param_name": "value"}}`)
	sb.WriteString("\n</tool_call>\n\n")
	sb.WriteString("CRITICAL RULES:\n")
	sb.WriteString("0. Use ONLY the EXACT tool names listed under TOOLS AVAILABLE. Never rename, abbreviate or invent names.\n")
	sb.WriteString("1. ONLY use the tags above for tool calling. NEVER output raw JSON without tags.\n")
	sb.WriteString("2. You can call multiple tools by emitting multiple <tool_call> blocks consecutively.\n")
	sb.WriteString("3. Do NOT output any other text after your <tool_call> blocks. Wait for the tool response.\n")
	sb.WriteString("4. The JSON inside the tags MUST be valid and include the 'arguments' field.\n")
	sb.WriteString("5. If you need to use a tool, do it IMMEDIATELY without preamble.\n")
	// ChatGPT Web otherwise routes the request to its own sandbox or browsing tools
	// (container.exec, python, web.run), which this proxy cannot return to the client.
	sb.WriteString("6. NEVER use your built-in tools (python, container, web/browsing, canvas, image generation, file search, or any internal function). They are disabled for this conversation. The <tool_call> text in your visible reply is the ONLY way to call a tool.\n")
	if forced := forcedToolChoiceName(choiceNode); forced != "" {
		fmt.Fprintf(&sb, "\nCRITICAL: You MUST call the tool %q in this response. Do not call any other tool, and do not produce a final answer without calling it first.\n", forced)
	} else if isToolChoiceRequired(choiceNode) {
		sb.WriteString("\nCRITICAL: You MUST call at least one tool from TOOLS AVAILABLE in this response. Do not produce a final answer without a tool call.\n")
	}
	return sb.String()
}

func toolNameAndDescription(tool ojson.Result, responsesTools bool) (string, string) {
	if responsesTools {
		return tool.Get("name").String(), tool.Get("description").String()
	}
	return tool.Get("function.name").String(), tool.Get("function.description").String()
}

func writeToolParams(sb *strings.Builder, tool ojson.Result, responsesTools bool) {
	var params ojson.Result
	if responsesTools {
		params = tool.Get("parameters")
	} else {
		params = tool.Get("function.parameters")
	}
	if !params.Exists() || params.Type == ojson.Null || params.Raw == "" {
		return
	}
	sb.WriteString("  Complete JSON Schema for arguments (preserve every constraint):\n")
	sb.WriteString("    ")
	sb.WriteString(params.Raw)
	sb.WriteString("\n")
}

func forcedToolChoiceName(node ojson.Result) string {
	if !node.Exists() || node.Type == ojson.Null {
		return ""
	}
	if node.Type == ojson.String {
		s := node.String()
		if s == "none" || s == "auto" || s == "required" {
			return ""
		}
		return s
	}
	if node.Get("type").String() == "function" {
		if name := node.Get("function.name").String(); name != "" {
			return name
		}
		return node.Get("name").String()
	}
	return ""
}

func isToolChoiceRequired(node ojson.Result) bool {
	if !node.Exists() {
		return false
	}
	if node.Type == ojson.String {
		return node.String() == "required"
	}
	return node.Get("type").String() == "required"
}

func isToolChoiceNone(node ojson.Result) bool {
	if !node.Exists() {
		return false
	}
	if node.Type == ojson.String {
		return node.String() == "none"
	}
	return node.Get("type").String() == "none"
}

func serializeToolCallsForHistory(calls []openAIToolCall) string {
	var sb strings.Builder
	for _, c := range calls {
		args := c.Arguments
		if args == "" {
			args = "{}"
		}
		sb.WriteString("\n<tool_call>")
		sb.WriteString(`{"name": "`)
		sb.WriteString(c.Name)
		sb.WriteString(`", "arguments": `)
		sb.WriteString(args)
		sb.WriteString(`}`)
		sb.WriteString("</tool_call>")
	}
	return sb.String()
}

func usesReasonSystemHint(model, reasoningEffort string) bool {
	switch strings.ToLower(strings.TrimSpace(model)) {
	case "gpt-5-6-t-mini", "gpt-5-6-thinking":
		return true
	}
	switch strings.ToLower(strings.TrimSpace(reasoningEffort)) {
	case "medium", "extended", "high", "xhigh", "max":
		return true
	}
	return false
}

// IsMediaModel identifies generation/audio capabilities excluded from phase 1.
func IsMediaModel(model string) bool {
	m := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(model, "chatgpt-web/")))
	return strings.HasPrefix(m, "dall-e") || strings.HasPrefix(m, "gpt-image") ||
		strings.HasPrefix(m, "tts-") || strings.HasPrefix(m, "whisper-") ||
		strings.Contains(m, "audio") || strings.Contains(m, "realtime") ||
		strings.Contains(m, "transcribe") || strings.Contains(m, "speech")
}

func newTextMessage(role, text string, metadata map[string]any) ConversationMessage {
	msg := ConversationMessage{
		ID:         uuid.NewString(),
		Author:     ConversationAuthor{Role: role},
		CreateTime: float64(time.Now().UnixMilli()) / 1000.0,
		Content: ConversationContent{
			ContentType: "text",
			Parts:       []any{text},
		},
	}
	if len(metadata) > 0 {
		msg.Metadata = metadata
	}
	return msg
}

func userMetadata(systemHints []string) map[string]any {
	if len(systemHints) == 0 {
		return nil
	}
	return map[string]any{"system_hints": append([]string(nil), systemHints...)}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
