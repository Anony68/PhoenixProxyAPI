package helps

// Bridge Cursor-native built-in tool requests (Read, Shell, TodoWrite) onto the
// client's declared OpenAI tools, ported from OmniRoute
// open-sse/executors/cursor/builtinToolBridge.ts. The native request is still
// rejected upstream; the bridged call ends the turn and the tool result
// returns through the cold full-history path. Unknown schemas fail closed.

import (
	"encoding/json"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"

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
	cursorGrepToolNames    = []string{"grep", "search", "ripgrep", "grep_search", "codebase_search", "file_search", "search_file", "search_code", "search_files", "content_search", "find_in_files"}
	cursorLsToolNames      = []string{"glob", "ls", "list", "list_dir", "list_directory", "listfiles", "list_files", "find_files", "file_search", "dir"}
	cursorWriteToolNames   = []string{"write", "write_file", "create_file", "edit_file", "apply_patch", "patch", "str_replace", "create", "save_file"}
	cursorFetchToolNames   = []string{"webfetch", "web_fetch", "http_get", "download", "browse", "web_search", "search_web"}
	cursorReadToolNames    = []string{"read", "read_file", "view", "cat", "open", "readlines", "read_file_range", "file_read", "get_file"}
	cursorDirectShellNames = []string{"bash", "shell", "run_terminal_cmd"}
	cursorTodoWriteNames   = []string{"todowrite", "todo_write"}
	cursorRootSchemaKeys   = keySet("$schema", "$id", "$comment", "title", "description", "type", "properties", "required", "additionalProperties")
	cursorAnnotationKeys   = []string{"$comment", "title", "description", "default", "examples", "deprecated", "readOnly", "writeOnly"}
	cursorScalarKeys       = keySet(append([]string{"type"}, cursorAnnotationKeys...)...)
	cursorArrayKeys        = keySet(append([]string{"type", "items"}, cursorAnnotationKeys...)...)
	cursorStringKeys       = keySet(append([]string{"type", "enum", "minLength", "maxLength"}, cursorAnnotationKeys...)...)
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

// propertyAcceptsString checks a string property against the literal about to be sent,
// including enum membership and minLength/maxLength bounds.
func propertyAcceptsString(v any, actual string) bool {
	m, ok := v.(map[string]any)
	if !ok || !hasOnlyKeys(m, cursorStringKeys) || m["type"] != "string" {
		return false
	}
	// A real MCP grep tool bounds `pattern` (minLength: 1 is common); check the literal.
	length := float64(utf8.RuneCountInString(actual))
	for _, key := range []string{"minLength", "maxLength"} {
		raw, has := m[key]
		if !has {
			continue
		}
		bound, okNum := raw.(float64)
		if !okNum || bound < 0 || bound != math.Trunc(bound) {
			return false
		}
		if (key == "minLength" && length < bound) || (key == "maxLength" && length > bound) {
			return false
		}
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

var cursorIntegerPropertyKeys = keySet(append([]string{"type", "minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum"}, cursorAnnotationKeys...)...)

// propertyAcceptsInteger matches OmniRoute: only a plain integer/number property whose bounds
// contain value.
func propertyAcceptsInteger(v any, value int64) bool {
	m, ok := v.(map[string]any)
	if !ok || !hasOnlyKeys(m, cursorIntegerPropertyKeys) {
		return false
	}
	if m["type"] != "integer" && m["type"] != "number" {
		return false
	}
	for _, key := range []string{"minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum"} {
		raw, exists := m[key]
		if !exists {
			continue
		}
		bound, okB := raw.(float64)
		if !okB {
			return false
		}
		switch key {
		case "minimum":
			if float64(value) < bound {
				return false
			}
		case "maximum":
			if float64(value) > bound {
				return false
			}
		case "exclusiveMinimum":
			if float64(value) <= bound {
				return false
			}
		case "exclusiveMaximum":
			if float64(value) >= bound {
				return false
			}
		}
	}
	return true
}

// nonCursorGenericToolNames are short names other clients own; never bridge onto them.
var nonCursorGenericToolNames = map[string]bool{"exec": true, "run": true, "command": true, "update": true, "edit": true, "fetch": true}

// bridgeSingleShapeCandidate tries tryBridge on every declared tool and adopts the result only
// when exactly one tool expresses the request. Zero matches means unsupported schema, two or
// more means ambiguous intent: both fail closed (OmniRoute parity).
func bridgeSingleShapeCandidate(tools []CursorBridgeTool, tryBridge func(CursorBridgeTool) *CursorBridgeCall) *CursorBridgeCall {
	var match *CursorBridgeCall
	for _, t := range tools {
		if nonCursorGenericToolNames[strings.ToLower(t.Name)] {
			continue
		}
		if call := tryBridge(t); call != nil {
			if match != nil {
				return nil
			}
			match = call
		}
	}
	return match
}

// singleToolReadBridge shape-matches one tool for exec_read, including the optional range.
func singleToolReadBridge(t CursorBridgeTool, ev *CursorExecEvent) *CursorBridgeCall {
	s := objectSchema(t.Schema)
	if s == nil {
		return nil
	}
	props := schemaProps(s)
	pathKey := selectProperty(s, props, []string{"filePath", "path", "file_path"}, "string")
	if pathKey == "" {
		return nil
	}
	args := &orderedArgs{values: map[string]any{}}
	args.set(pathKey, ev.Path)
	for _, entry := range []struct {
		key   string
		value *int64
	}{{"offset", ev.Offset}, {"limit", ev.Limit}} {
		if entry.value == nil {
			continue
		}
		if !propertyAcceptsInteger(props[entry.key], *entry.value) {
			return nil
		}
		args.set(entry.key, *entry.value)
	}
	if hasAllRequired(s, args) {
		return &CursorBridgeCall{ToolName: t.Name, Arguments: args.json()}
	}
	return nil
}

func singleToolGrepBridge(t CursorBridgeTool, ev *CursorExecEvent) *CursorBridgeCall {
	switch ev.OutputMode {
	case "", "content", "files_with_matches", "count":
	default:
		return nil
	}
	if objectSchema(t.Schema) == nil {
		return nil
	}
	if strings.TrimSpace(ev.Pattern) == "" {
		if strings.TrimSpace(ev.Glob) == "" {
			return nil
		}
		// File search only maps onto tools with ls semantics, not content grep tools.
		if !namedTool(t, cursorLsToolNames) {
			return nil
		}
	}
	var call *CursorBridgeCall
	if strings.TrimSpace(ev.Pattern) == "" {
		call = grepBridge(&CursorExecEvent{Variant: CursorExecGrep, Glob: ev.Glob, Path: ev.Path}, []CursorBridgeTool{t})
	} else {
		call = grepBridge(&CursorExecEvent{Variant: CursorExecGrep, Pattern: ev.Pattern, Path: ev.Path, Glob: ev.Glob}, []CursorBridgeTool{t})
	}
	return call
}

func namedTool(t CursorBridgeTool, names []string) bool {
	lower := strings.ToLower(t.Name)
	for _, n := range names {
		if lower == n {
			return true
		}
	}
	return false
}

func singleToolLsBridge(t CursorBridgeTool, ev *CursorExecEvent) *CursorBridgeCall {
	return lsBridge(ev, []CursorBridgeTool{t})
}

func singleToolWriteBridge(t CursorBridgeTool, ev *CursorExecEvent) *CursorBridgeCall {
	return writeBridge(ev, []CursorBridgeTool{t})
}

func singleToolFetchBridge(t CursorBridgeTool, ev *CursorExecEvent) *CursorBridgeCall {
	return fetchBridge(ev, []CursorBridgeTool{t})
}

// singleToolDirectShellBridge shape-matches one tool for exec_shell*, including an optional
// timeout property (ms) when Cursor sent one.
func singleToolDirectShellBridge(t CursorBridgeTool, ev *CursorExecEvent) *CursorBridgeCall {
	s := objectSchema(t.Schema)
	if s == nil {
		return nil
	}
	props := schemaProps(s)
	commandKey := selectProperty(s, props, []string{"command", "cmd"}, "string")
	if commandKey == "" {
		return nil
	}
	args := &orderedArgs{values: map[string]any{}}
	args.set(commandKey, ev.Command)
	if cwdKey := selectProperty(s, props, cursorCwdNames, "string"); cwdKey != "" && ev.WorkingDir != "" {
		args.set(cwdKey, ev.WorkingDir)
	}
	if timeoutKey := selectProperty(s, props, []string{"timeout"}, "number"); timeoutKey != "" && ev.Timeout > 0 {
		args.set(timeoutKey, ev.Timeout)
	}
	if propertySupports(props["description"], "string") {
		args.set("description", cursorBridgeDescription)
	}
	if hasAllRequired(s, args) {
		return &CursorBridgeCall{ToolName: t.Name, Arguments: args.json()}
	}
	return nil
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

// selectStringProperty picks a string property that accepts actual (enum, minLength/maxLength).
func selectStringProperty(s, props map[string]any, names []string, actual string) string {
	required := keySet(requiredKeys(s)...)
	for _, n := range names {
		if required[n] && propertyAcceptsString(props[n], actual) {
			return n
		}
	}
	for _, n := range names {
		if propertyAcceptsString(props[n], actual) {
			return n
		}
	}
	return ""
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
		// Cursor stamps a timeout and a 24h hard timeout on every shell exec; the command runs on
		// the client under its own limits, so map the timeout when expressible and never refuse.
		if timeoutKey := selectProperty(s, props, []string{"timeout"}, "number"); timeoutKey != "" && ev.Timeout > 0 {
			args.set(timeoutKey, ev.Timeout)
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
	for _, t := range namedBridgeTools(tools, cursorReadToolNames) {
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

// grepBridge maps exec_grep onto a declared search tool. An empty pattern with a glob is
// Cursor's file search, so it maps onto a list tool instead (OmniRoute parity).
func grepBridge(ev *CursorExecEvent, tools []CursorBridgeTool) *CursorBridgeCall {
	switch ev.OutputMode {
	case "", "content", "files_with_matches", "count":
	default:
		return nil
	}
	if strings.TrimSpace(ev.Pattern) == "" {
		if strings.TrimSpace(ev.Glob) == "" {
			return nil
		}
		for _, t := range namedBridgeTools(tools, cursorLsToolNames) {
			s := objectSchema(t.Schema)
			if s == nil {
				continue
			}
			props := schemaProps(s)
			patternKey := selectStringProperty(s, props, []string{"pattern", "glob"}, ev.Glob)
			if patternKey == "" {
				continue
			}
			args := &orderedArgs{values: map[string]any{}}
			args.set(patternKey, ev.Glob)
			if pathKey := selectStringProperty(s, props, []string{"path", "dir", "directory"}, ev.Path); pathKey != "" && ev.Path != "" {
				args.set(pathKey, ev.Path)
			}
			if hasAllRequired(s, args) {
				return &CursorBridgeCall{ToolName: t.Name, Arguments: args.json()}
			}
		}
		return nil
	}
	for _, t := range namedBridgeTools(tools, cursorGrepToolNames) {
		s := objectSchema(t.Schema)
		if s == nil {
			continue
		}
		props := schemaProps(s)
		patternKey := selectStringProperty(s, props, []string{"pattern", "query", "regex"}, ev.Pattern)
		if patternKey == "" {
			continue
		}
		args := &orderedArgs{values: map[string]any{}}
		args.set(patternKey, ev.Pattern)
		if pathKey := selectStringProperty(s, props, []string{"path", "dir", "directory"}, ev.Path); pathKey != "" && ev.Path != "" {
			args.set(pathKey, ev.Path)
		}
		if globKey := selectStringProperty(s, props, []string{"include", "glob", "filePattern"}, ev.Glob); globKey != "" && ev.Glob != "" {
			args.set(globKey, ev.Glob)
		}
		if hasAllRequired(s, args) {
			return &CursorBridgeCall{ToolName: t.Name, Arguments: args.json()}
		}
	}
	return nil
}

// lsBridge maps exec_ls onto a declared list/glob tool. A pattern, when the schema has one,
// lists everything under the path.
func lsBridge(ev *CursorExecEvent, tools []CursorBridgeTool) *CursorBridgeCall {
	if strings.TrimSpace(ev.Path) == "" {
		return nil
	}
	for _, t := range namedBridgeTools(tools, cursorLsToolNames) {
		s := objectSchema(t.Schema)
		if s == nil {
			continue
		}
		props := schemaProps(s)
		pathKey := selectProperty(s, props, []string{"path", "dir", "directory"}, "string")
		if pathKey == "" {
			continue
		}
		args := &orderedArgs{values: map[string]any{}}
		args.set(pathKey, ev.Path)
		if patternKey := selectProperty(s, props, []string{"pattern", "glob"}, "string"); patternKey != "" {
			args.set(patternKey, "*")
		}
		if hasAllRequired(s, args) {
			return &CursorBridgeCall{ToolName: t.Name, Arguments: args.json()}
		}
	}
	return nil
}

// writeBridge maps exec_write onto a declared write tool. Binary payloads and non-UTF8
// encodings stay rejected: a text schema cannot express them.
func writeBridge(ev *CursorExecEvent, tools []CursorBridgeTool) *CursorBridgeCall {
	encoding := strings.ToLower(ev.EncodingHint)
	if strings.TrimSpace(ev.Path) == "" || ev.HasFileBytes || (encoding != "" && encoding != "utf8" && encoding != "utf-8") {
		return nil
	}
	for _, t := range namedBridgeTools(tools, cursorWriteToolNames) {
		s := objectSchema(t.Schema)
		if s == nil {
			continue
		}
		props := schemaProps(s)
		pathKey := selectProperty(s, props, []string{"filePath", "path", "file_path"}, "string")
		contentKey := selectProperty(s, props, []string{"content", "contents", "text", "file_text"}, "string")
		if pathKey == "" || contentKey == "" {
			continue
		}
		args := &orderedArgs{values: map[string]any{}}
		args.set(pathKey, ev.Path)
		args.set(contentKey, ev.FileText)
		if hasAllRequired(s, args) {
			return &CursorBridgeCall{ToolName: t.Name, Arguments: args.json()}
		}
	}
	return nil
}

// fetchBridge maps exec_fetch onto a declared fetch tool.
func fetchBridge(ev *CursorExecEvent, tools []CursorBridgeTool) *CursorBridgeCall {
	if strings.TrimSpace(ev.URL) == "" {
		return nil
	}
	for _, t := range namedBridgeTools(tools, cursorFetchToolNames) {
		s := objectSchema(t.Schema)
		if s == nil {
			continue
		}
		props := schemaProps(s)
		urlKey := selectProperty(s, props, []string{"url", "uri", "link"}, "string")
		if urlKey == "" {
			continue
		}
		args := &orderedArgs{values: map[string]any{}}
		args.set(urlKey, ev.URL)
		if hasAllRequired(s, args) {
			return &CursorBridgeCall{ToolName: t.Name, Arguments: args.json()}
		}
	}
	return nil
}

// BridgeCursorBuiltinTool maps a native Read/Grep/Ls/Write/Fetch/Shell request onto a declared
// client tool, or returns nil to keep only the typed rejection.
func BridgeCursorBuiltinTool(ev *CursorExecEvent, tools []CursorBridgeTool, platform string) *CursorBridgeCall {
	if ev == nil {
		return nil
	}
	switch ev.Variant {
	case CursorExecRead:
		if call := readBridge(ev, tools); call != nil {
			return call
		}
		return bridgeSingleShapeCandidate(tools, func(t CursorBridgeTool) *CursorBridgeCall { return singleToolReadBridge(t, ev) })
	case CursorExecGrep:
		if call := grepBridge(ev, tools); call != nil {
			return call
		}
		return bridgeSingleShapeCandidate(tools, func(t CursorBridgeTool) *CursorBridgeCall { return singleToolGrepBridge(t, ev) })
	case CursorExecLs:
		if call := lsBridge(ev, tools); call != nil {
			return call
		}
		return bridgeSingleShapeCandidate(tools, func(t CursorBridgeTool) *CursorBridgeCall { return singleToolLsBridge(t, ev) })
	case CursorExecWrite:
		if call := writeBridge(ev, tools); call != nil {
			return call
		}
		return bridgeSingleShapeCandidate(tools, func(t CursorBridgeTool) *CursorBridgeCall { return singleToolWriteBridge(t, ev) })
	case CursorExecFetch:
		if call := fetchBridge(ev, tools); call != nil {
			return call
		}
		return bridgeSingleShapeCandidate(tools, func(t CursorBridgeTool) *CursorBridgeCall { return singleToolFetchBridge(t, ev) })
	}
	if ev.Variant != CursorExecShell && ev.Variant != CursorExecShellStream && ev.Variant != CursorExecBgShell {
		return nil
	}
	if strings.TrimSpace(ev.Command) == "" {
		return nil
	}
	if ev.Variant == CursorExecBgShell || ev.IsBackground {
		return ptySpawnBridge(ev, tools, platform)
	}
	if call := directShellBridge(ev, tools); call != nil {
		return call
	}
	if call := ptySpawnBridge(ev, tools, platform); call != nil {
		return call
	}
	return bridgeSingleShapeCandidate(tools, func(t CursorBridgeTool) *CursorBridgeCall { return singleToolDirectShellBridge(t, ev) })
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
