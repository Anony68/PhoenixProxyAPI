package helps

// Bridge Cursor-native built-in tool requests (Read, Shell, TodoWrite) onto the
// client's declared OpenAI tools, ported from OmniRoute
// open-sse/executors/cursor/builtinToolBridge.ts. The native request is still
// rejected upstream; the bridged call ends the turn and the tool result
// returns through the cold full-history path. Unknown schemas fail closed.

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/MoeForge/moego/ojson"
)

// CursorBridgeTool is one declared client tool with its decoded JSON schema.
type CursorBridgeTool struct {
	Name   string
	Schema any
}

// CursorBridgeCall is a bridged client tool call; Arguments is JSON.
type CursorBridgeCall struct {
	ToolName  string
	Arguments string
}

// CursorTodoHistoryItem is a todo from the latest client TodoWrite call.
type CursorTodoHistoryItem struct {
	Content  string
	Priority string
}

const cursorBridgeDescription = "Run Cursor-requested shell command"

var (
	cursorDirectShellNames = []string{"bash", "shell", "run_terminal_cmd"}
	cursorTodoWriteNames   = []string{"todowrite", "todo_write"}
	cursorRootSchemaKeys   = keySet("$schema", "$id", "$comment", "title", "description", "type", "properties", "required", "additionalProperties")
	cursorAnnotationKeys   = []string{"$comment", "title", "description", "default", "examples", "deprecated", "readOnly", "writeOnly"}
	cursorScalarKeys       = keySet(append([]string{"type"}, cursorAnnotationKeys...)...)
	cursorArrayKeys        = keySet(append([]string{"type", "items"}, cursorAnnotationKeys...)...)
	cursorTodoScalarKeys   = keySet(append([]string{"type", "enum"}, cursorAnnotationKeys...)...)
	cursorPlatformRe       = regexp.MustCompile(`(?i)\b(?:client\s+)?(?:platform|os|operating\s+system)\s*[:=]\s*["']?(win32|windows|linux|darwin|macos|posix)\b`)
)

func keySet(keys ...string) map[string]bool {
	m := make(map[string]bool, len(keys))
	for _, k := range keys {
		m[k] = true
	}
	return m
}

func hasOnlyKeys(v map[string]any, allowed map[string]bool) bool {
	for k := range v {
		if !allowed[k] {
			return false
		}
	}
	return true
}

// CursorBridgeTools decodes declared tools, restricted by tool_choice like
// OmniRoute selectCursorBridgeTools.
func CursorBridgeTools(tools, toolChoice ojson.Result) []CursorBridgeTool {
	var all []CursorBridgeTool
	for _, t := range tools.Array() {
		name := t.Get("function.name").String()
		if name == "" {
			continue
		}
		var schema any
		raw := t.Get("function.parameters").Raw
		if raw == "" {
			raw = `{"type":"object","properties":{}}`
		}
		_ = json.Unmarshal([]byte(raw), &schema)
		all = append(all, CursorBridgeTool{Name: name, Schema: schema})
	}
	switch {
	case !toolChoice.Exists() || toolChoice.Type == ojson.Null:
		return all
	case toolChoice.Type == ojson.String:
		if c := toolChoice.String(); c == "auto" || c == "required" {
			return all
		}
		return nil
	case toolChoice.IsObject() && toolChoice.Get("type").String() == "function" && toolChoice.Get("function.name").String() != "":
		want := toolChoice.Get("function.name").String()
		var out []CursorBridgeTool
		for _, t := range all {
			if t.Name == want {
				out = append(out, t)
			}
		}
		return out
	}
	return nil
}

func objectSchema(v any) map[string]any {
	m, ok := v.(map[string]any)
	if !ok || m["type"] != "object" || !hasOnlyKeys(m, cursorRootSchemaKeys) {
		return nil
	}
	if p, exists := m["properties"]; exists {
		if _, okP := p.(map[string]any); !okP {
			return nil
		}
	}
	if r, exists := m["required"]; exists {
		list, okR := r.([]any)
		if !okR {
			return nil
		}
		for _, k := range list {
			if _, okS := k.(string); !okS {
				return nil
			}
		}
	}
	if a, exists := m["additionalProperties"]; exists {
		if _, okB := a.(bool); !okB {
			return nil
		}
	}
	return m
}

func schemaProps(s map[string]any) map[string]any {
	p, _ := s["properties"].(map[string]any)
	if p == nil {
		return map[string]any{}
	}
	return p
}

func requiredKeys(s map[string]any) []string {
	list, _ := s["required"].([]any)
	var out []string
	for _, k := range list {
		if str, ok := k.(string); ok {
			out = append(out, str)
		}
	}
	return out
}

func hasAllRequired(s map[string]any, args *orderedArgs) bool {
	for _, k := range requiredKeys(s) {
		if _, ok := args.values[k]; !ok {
			return false
		}
	}
	return true
}

func propertySupports(v any, expected string) bool {
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	if expected == "string[]" {
		if !hasOnlyKeys(m, cursorArrayKeys) || m["type"] != "array" {
			return false
		}
		items, okItems := m["items"].(map[string]any)
		return okItems && hasOnlyKeys(items, cursorScalarKeys) && items["type"] == "string"
	}
	return hasOnlyKeys(m, cursorScalarKeys) && m["type"] == expected
}

func propertyAcceptsString(v any, actual string) bool {
	m, ok := v.(map[string]any)
	if !ok || !hasOnlyKeys(m, cursorTodoScalarKeys) || m["type"] != "string" {
		return false
	}
	enum, exists := m["enum"]
	if !exists {
		return true
	}
	list, okList := enum.([]any)
	if !okList {
		return false
	}
	found := false
	for _, e := range list {
		s, okS := e.(string)
		if !okS {
			return false
		}
		if s == actual {
			found = true
		}
	}
	return found
}

func namedBridgeTools(tools []CursorBridgeTool, names []string) []CursorBridgeTool {
	var out []CursorBridgeTool
	for _, name := range names {
		for _, t := range tools {
			if strings.ToLower(t.Name) == name {
				out = append(out, t)
			}
		}
	}
	return out
}

func selectProperty(s, props map[string]any, names []string, expected string) string {
	required := keySet(requiredKeys(s)...)
	for _, n := range names {
		if required[n] && propertySupports(props[n], expected) {
			return n
		}
	}
	for _, n := range names {
		if propertySupports(props[n], expected) {
			return n
		}
	}
	return ""
}

var cursorCwdNames = []string{"workdir", "cwd", "workingDirectory", "working_directory"}

func directShellBridge(ev *CursorExecEvent, tools []CursorBridgeTool) *CursorBridgeCall {
	for _, t := range namedBridgeTools(tools, cursorDirectShellNames) {
		s := objectSchema(t.Schema)
		if s == nil {
			continue
		}
		props := schemaProps(s)
		commandKey := selectProperty(s, props, []string{"command", "cmd"}, "string")
		if commandKey == "" {
			continue
		}
		args := &orderedArgs{values: map[string]any{}}
		args.set(commandKey, ev.Command)
		if cwdKey := selectProperty(s, props, cursorCwdNames, "string"); cwdKey != "" && ev.WorkingDir != "" {
			args.set(cwdKey, ev.WorkingDir)
		}
		if propertySupports(props["description"], "string") {
			args.set("description", cursorBridgeDescription)
		}
		if hasAllRequired(s, args) {
			return &CursorBridgeCall{ToolName: t.Name, Arguments: args.json()}
		}
	}
	return nil
}

func ptySpawnBridge(ev *CursorExecEvent, tools []CursorBridgeTool, platform string) *CursorBridgeCall {
	if platform == "" {
		return nil
	}
	for _, t := range namedBridgeTools(tools, []string{"pty_spawn"}) {
		s := objectSchema(t.Schema)
		if s == nil {
			continue
		}
		props := schemaProps(s)
		if !propertySupports(props["command"], "string") || !propertySupports(props["args"], "string[]") || !propertySupports(props["description"], "string") {
			continue
		}
		args := &orderedArgs{values: map[string]any{}}
		if platform == "windows" {
			args.set("command", "powershell.exe")
			args.set("args", []string{"-NoProfile", "-NonInteractive", "-Command", ev.Command})
		} else {
			args.set("command", "/bin/sh")
			args.set("args", []string{"-lc", ev.Command})
		}
		args.set("description", cursorBridgeDescription)
		if cwdKey := selectProperty(s, props, cursorCwdNames, "string"); cwdKey != "" && ev.WorkingDir != "" {
			args.set(cwdKey, ev.WorkingDir)
		}
		if propertySupports(props["notifyOnExit"], "boolean") {
			args.set("notifyOnExit", true)
		}
		if hasAllRequired(s, args) {
			return &CursorBridgeCall{ToolName: t.Name, Arguments: args.json()}
		}
	}
	return nil
}

func readBridge(ev *CursorExecEvent, tools []CursorBridgeTool) *CursorBridgeCall {
	for _, t := range namedBridgeTools(tools, []string{"read", "read_file"}) {
		s := objectSchema(t.Schema)
		if s == nil {
			continue
		}
		props := schemaProps(s)
		pathKey := selectProperty(s, props, []string{"filePath", "path", "file_path"}, "string")
		if pathKey == "" {
			continue
		}
		args := &orderedArgs{values: map[string]any{}}
		args.set(pathKey, ev.Path)
		if hasAllRequired(s, args) {
			return &CursorBridgeCall{ToolName: t.Name, Arguments: args.json()}
		}
	}
	return nil
}

// BridgeCursorBuiltinTool maps a native Read/Shell request onto a declared
// client tool, or returns nil to keep only the typed rejection.
func BridgeCursorBuiltinTool(ev *CursorExecEvent, tools []CursorBridgeTool, platform string) *CursorBridgeCall {
	if ev == nil {
		return nil
	}
	if ev.Variant == CursorExecRead {
		return readBridge(ev, tools)
	}
	if ev.Variant != CursorExecShell && ev.Variant != CursorExecShellStream && ev.Variant != CursorExecBgShell {
		return nil
	}
	if strings.TrimSpace(ev.Command) == "" {
		return nil
	}
	// Client schemas do not carry Cursor's timeout limits; dropping them could
	// broaden execution, so keep the rejection instead.
	if ev.Timeout > 0 || ev.HardTimeout > 0 {
		return nil
	}
	if ev.Variant == CursorExecBgShell || ev.IsBackground {
		return ptySpawnBridge(ev, tools, platform)
	}
	if call := directShellBridge(ev, tools); call != nil {
		return call
	}
	return ptySpawnBridge(ev, tools, platform)
}

// InferCursorClientPlatform reads "platform: <os>" metadata from system
// messages; it returns "windows", "posix", or "" when absent or ambiguous.
func InferCursorClientPlatform(messages ojson.Result) string {
	var systems []string
	for _, m := range messages.Array() {
		if m.Get("role").String() == "system" {
			if t := cursorContentText(m.Get("content")); t != "" {
				systems = append(systems, t)
			}
		}
	}
	found := map[string]bool{}
	for _, match := range cursorPlatformRe.FindAllStringSubmatch(strings.Join(systems, "\n\n"), -1) {
		if v := strings.ToLower(match[1]); v == "win32" || v == "windows" {
			found["windows"] = true
		} else {
			found["posix"] = true
		}
	}
	if len(found) != 1 {
		return ""
	}
	for k := range found {
		return k
	}
	return ""
}

// ExtractCursorTodoHistory returns todos from the latest client TodoWrite call,
// or nil when absent or malformed.
func ExtractCursorTodoHistory(messages ojson.Result) []CursorTodoHistoryItem {
	list := messages.Array()
	for mi := len(list) - 1; mi >= 0; mi-- {
		m := list[mi]
		if m.Get("role").String() != "assistant" || !m.Get("tool_calls").IsArray() {
			continue
		}
		calls := m.Get("tool_calls").Array()
		for ci := len(calls) - 1; ci >= 0; ci-- {
			name, args := calls[ci].Get("function.name"), calls[ci].Get("function.arguments")
			if name.Type != ojson.String || name.String() == "" || args.Type != ojson.String {
				return nil
			}
			lower := strings.ToLower(name.String())
			if lower != "todowrite" && lower != "todo_write" {
				continue
			}
			var parsed map[string]any
			if json.Unmarshal([]byte(args.String()), &parsed) != nil {
				return nil
			}
			todos, ok := parsed["todos"].([]any)
			if !ok {
				return nil
			}
			out := []CursorTodoHistoryItem{}
			seen := map[string]bool{}
			for _, v := range todos {
				item, okItem := v.(map[string]any)
				content, okContent := item["content"].(string)
				if !okItem || !okContent || content == "" || seen[content] {
					return nil
				}
				seen[content] = true
				entry := CursorTodoHistoryItem{Content: content}
				if p, exists := item["priority"]; exists {
					ps, okP := p.(string)
					if !okP || ps == "" {
						return nil
					}
					entry.Priority = ps
				}
				out = append(out, entry)
			}
			return out
		}
	}
	return nil
}

// BridgeCursorNativeTodoWrite maps Cursor's native TodoWrite onto a declared
// todowrite tool. merge=true is accepted only when the content set exactly
// matches history, so the call is provably a full replacement.
func BridgeCursorNativeTodoWrite(todo *CursorNativeTodoWrite, tools []CursorBridgeTool, history []CursorTodoHistoryItem) *CursorBridgeCall {
	native := map[string]bool{}
	for _, it := range todo.Todos {
		if native[it.Content] {
			return nil
		}
		native[it.Content] = true
	}
	byContent := map[string]CursorTodoHistoryItem{}
	for _, h := range history {
		if _, dup := byContent[h.Content]; dup {
			return nil
		}
		byContent[h.Content] = h
	}
	if todo.Merge {
		if history == nil || len(byContent) != len(native) {
			return nil
		}
		for c := range native {
			if _, ok := byContent[c]; !ok {
				return nil
			}
		}
	}
	for _, t := range namedBridgeTools(tools, cursorTodoWriteNames) {
		s := objectSchema(t.Schema)
		if s == nil {
			continue
		}
		todosProp, ok := schemaProps(s)["todos"].(map[string]any)
		if !ok || !hasOnlyKeys(todosProp, cursorArrayKeys) || todosProp["type"] != "array" {
			continue
		}
		if _, okItems := todosProp["items"].(map[string]any); !okItems {
			continue
		}
		itemSchema := objectSchema(todosProp["items"])
		if itemSchema == nil {
			continue
		}
		itemProps := schemaProps(itemSchema)
		if _, okC := itemProps["content"].(map[string]any); !okC {
			continue
		}
		if _, okS := itemProps["status"].(map[string]any); !okS {
			continue
		}
		var bridged []any
		compatible := true
		for _, it := range todo.Todos {
			if !propertyAcceptsString(itemProps["content"], it.Content) || !propertyAcceptsString(itemProps["status"], it.Status) {
				compatible = false
				break
			}
			entry := &orderedArgs{values: map[string]any{}}
			entry.set("content", it.Content)
			entry.set("status", it.Status)
			if p := byContent[it.Content].Priority; p != "" && propertyAcceptsString(itemProps["priority"], p) {
				entry.set("priority", p)
			}
			if !hasAllRequired(itemSchema, entry) {
				compatible = false
				break
			}
			bridged = append(bridged, entry)
		}
		if !compatible {
			continue
		}
		if bridged == nil {
			bridged = []any{}
		}
		args := &orderedArgs{values: map[string]any{}}
		args.set("todos", bridged)
		if hasAllRequired(s, args) {
			return &CursorBridgeCall{ToolName: t.Name, Arguments: args.json()}
		}
	}
	return nil
}
