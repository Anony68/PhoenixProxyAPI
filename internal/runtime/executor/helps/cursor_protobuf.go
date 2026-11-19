package helps

// Hand-written protobuf + Connect-RPC codec for Cursor's agent.v1.AgentService/Run,
// ported from OmniRoute open-sse/utils/cursorAgentProtobuf.ts. Field numbers come
// from cursor-agent wire captures; only the fields the proxy needs are modeled.

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/MoeForge/moego/ojson"
	"github.com/google/uuid"
)

const (
	pbVarint  = 0
	pbFixed64 = 1
	pbLen     = 2
	pbFixed32 = 5

	// CursorMaxFrameBytes bounds one Connect frame so a corrupt length cannot exhaust memory.
	CursorMaxFrameBytes = 16 << 20

	cursorToolProvider = "phoenix-proxy"
	// CursorBuiltinToolRejectReason is sent when Cursor asks to run one of its built-in tools.
	CursorBuiltinToolRejectReason = "Tool not available in this environment. Use the MCP tools provided instead."
)

// ---- primitive encoders ----

func pbAppendVarint(dst []byte, v uint64) []byte { return binary.AppendUvarint(dst, v) }

func pbAppendTag(dst []byte, field, wire int) []byte {
	return pbAppendVarint(dst, uint64(field)<<3|uint64(wire))
}

func pbAppendBytes(dst []byte, field int, value []byte) []byte {
	dst = pbAppendTag(dst, field, pbLen)
	dst = pbAppendVarint(dst, uint64(len(value)))
	return append(dst, value...)
}

func pbAppendString(dst []byte, field int, value string) []byte {
	return pbAppendBytes(dst, field, []byte(value))
}

func pbAppendUint(dst []byte, field int, value uint64) []byte {
	dst = pbAppendTag(dst, field, pbVarint)
	return pbAppendVarint(dst, value)
}

func pbMessage(field int, parts ...[]byte) []byte {
	return pbAppendBytes(nil, field, bytes.Join(parts, nil))
}

// ---- primitive decoder ----

type pbField struct {
	Num    int
	Wire   int
	Varint uint64
	Bytes  []byte
}

func pbDecode(buf []byte) ([]pbField, error) {
	var out []pbField
	for pos := 0; pos < len(buf); {
		tag, n := binary.Uvarint(buf[pos:])
		if n <= 0 {
			return nil, errors.New("protobuf: bad tag")
		}
		pos += n
		f := pbField{Num: int(tag >> 3), Wire: int(tag & 7)}
		switch f.Wire {
		case pbVarint:
			v, m := binary.Uvarint(buf[pos:])
			if m <= 0 {
				return nil, errors.New("protobuf: bad varint")
			}
			f.Varint = v
			pos += m
		case pbLen:
			l, m := binary.Uvarint(buf[pos:])
			if m <= 0 || l > uint64(len(buf)-pos-m) {
				return nil, errors.New("protobuf: length overruns buffer")
			}
			pos += m
			f.Bytes = buf[pos : pos+int(l)]
			pos += int(l)
		case pbFixed64:
			if pos+8 > len(buf) {
				return nil, errors.New("protobuf: truncated fixed64")
			}
			f.Varint = binary.LittleEndian.Uint64(buf[pos:])
			pos += 8
		case pbFixed32:
			if pos+4 > len(buf) {
				return nil, errors.New("protobuf: truncated fixed32")
			}
			f.Varint = uint64(binary.LittleEndian.Uint32(buf[pos:]))
			pos += 4
		default:
			return nil, fmt.Errorf("protobuf: unsupported wire type %d", f.Wire)
		}
		out = append(out, f)
	}
	return out, nil
}

func pbString(buf []byte, field int) string {
	fields, _ := pbDecode(buf)
	for _, f := range fields {
		if f.Num == field && f.Wire == pbLen {
			return string(f.Bytes)
		}
	}
	return ""
}

// ---- Connect framing ----

// CursorConnectFrame wraps a message in an uncompressed Connect envelope.
func CursorConnectFrame(payload []byte) []byte {
	out := make([]byte, 5, 5+len(payload))
	binary.BigEndian.PutUint32(out[1:], uint32(len(payload)))
	return append(out, payload...)
}

// ReadCursorConnectFrame reads one Connect frame, gunzipping it when flagged.
// flags&2 marks the end-of-stream frame, whose payload is JSON.
func ReadCursorConnectFrame(r io.Reader) (byte, []byte, error) {
	var header [5]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(header[1:])
	if n > CursorMaxFrameBytes {
		return 0, nil, fmt.Errorf("cursor frame too large (%d bytes)", n)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	if header[0]&1 == 0 {
		return header[0], payload, nil
	}
	zr, errGzip := gzip.NewReader(bytes.NewReader(payload))
	if errGzip != nil {
		return 0, nil, errGzip
	}
	defer func() { _ = zr.Close() }()
	out, errRead := io.ReadAll(io.LimitReader(zr, CursorMaxFrameBytes))
	return header[0], out, errRead
}

// ---- model id resolution ----

var cursorModelAliases = map[string]string{
	"":                      "composer-2.5",
	"composer-2-5":          "composer-2.5",
	"composer-2.5-sdk":      "composer-2.5",
	"composer-latest":       "composer-2.5",
	"composer-2-5-fast":     "composer-2.5-fast",
	"composer-2.5-sdk-fast": "composer-2.5-fast",
	"composer-latest-fast":  "composer-2.5-fast",
	"grok-4.5-medium":       "cursor-grok-4.5-medium",
	"grok-4.5-fast-medium":  "cursor-grok-4.5-medium-fast",
	"grok-4.5-high":         "cursor-grok-4.5-high",
	"grok-4.5-fast-high":    "cursor-grok-4.5-high-fast",
	"grok-4.5-xhigh":        "cursor-grok-4.5-xhigh",
	"grok-4.5-fast-xhigh":   "cursor-grok-4.5-xhigh-fast",
}

var cursorEffortSuffixes = []string{"low", "medium", "high", "xhigh", "max"}

// CursorModelParam is a RequestedModel.ModelParameter.
type CursorModelParam struct{ ID, Value string }

func splitCursorEffort(id, prefix, paramID string) (string, []CursorModelParam, bool) {
	if !strings.HasPrefix(id, prefix) {
		return "", nil, false
	}
	for _, suffix := range cursorEffortSuffixes {
		marker := "-" + suffix
		if strings.HasSuffix(id, marker) && len(id) > len(prefix)+len(marker) {
			return strings.TrimSuffix(id, marker), []CursorModelParam{{paramID, suffix}}, true
		}
	}
	return "", nil, false
}

// ResolveCursorModel maps a client model id to Cursor's wire model id plus
// parameters, the way cursor-agent does (auto -> default, -fast / effort suffixes
// -> ModelParameters). A "cursor/" namespace prefix is stripped first.
func ResolveCursorModel(model string) (string, []CursorModelParam) {
	id := strings.TrimSpace(model)
	if strings.HasPrefix(strings.ToLower(id), "cursor/") {
		id = id[len("cursor/"):]
	}
	if alias, ok := cursorModelAliases[strings.ToLower(id)]; ok {
		id = alias
	}
	if id == "auto" {
		return "default", nil
	}
	for _, level := range []string{"cost", "balance", "intelligence"} {
		if id == "auto-"+level {
			return "default", []CursorModelParam{{"optimization", level}}
		}
	}
	if strings.HasPrefix(id, "composer-") && strings.HasSuffix(id, "-fast") {
		return strings.TrimSuffix(id, "-fast"), []CursorModelParam{{"fast", "true"}}
	}
	grokPrefix := ""
	if strings.HasPrefix(id, "cursor-grok-") {
		grokPrefix = "cursor-grok-"
	} else if strings.HasPrefix(id, "grok-") {
		grokPrefix = "grok-"
	}
	if grokPrefix != "" {
		// Models with -fast suffix are standalone IDs on Cursor, not effort + fast param.
		if strings.Contains(id, "-fast") {
			return id, nil
		}
		if m, p, ok := splitCursorEffort(id, grokPrefix, "effort"); ok {
			return m, p
		}
		return id, nil
	}
	if m, p, ok := splitCursorEffort(id, "claude-", "effort"); ok {
		return m, p
	}
	if m, p, ok := splitCursorEffort(id, "gpt-", "reasoning"); ok {
		return m, p
	}
	return id, nil
}

// IsCursorComposerModel reports whether model belongs to the composer family,
// which streams its visible reply inside the thinking channel.
func IsCursorComposerModel(model string) bool {
	id := model
	if i := strings.LastIndex(id, "/"); i >= 0 {
		id = id[i+1:]
	}
	id = strings.ToLower(id)
	return id == "composer" || strings.HasPrefix(id, "composer-")
}

// ---- google.protobuf.Value codec ----

// encodeCursorValue encodes a JSON value as the body of a google.protobuf.Value.
func encodeCursorValue(v ojson.Result) []byte {
	switch {
	case v.Type == ojson.String:
		return pbAppendString(nil, 3, v.String())
	case v.Type == ojson.Number:
		out := pbAppendTag(nil, 2, pbFixed64)
		return binary.LittleEndian.AppendUint64(out, math.Float64bits(v.Float()))
	case v.IsBool():
		return pbAppendUint(nil, 4, boolUint(v.Bool()))
	case v.IsArray():
		var list []byte
		for _, item := range v.Array() {
			list = pbAppendBytes(list, 1, encodeCursorValue(item))
		}
		return pbAppendBytes(nil, 6, list)
	case v.IsObject():
		var fields []byte
		v.ForEach(func(key, value ojson.Result) bool {
			entry := pbAppendString(nil, 1, key.String())
			entry = pbAppendBytes(entry, 2, encodeCursorValue(value))
			fields = pbAppendBytes(fields, 1, entry)
			return true
		})
		return pbAppendBytes(nil, 5, fields)
	default:
		return pbAppendUint(nil, 1, 0)
	}
}

func boolUint(b bool) uint64 {
	if b {
		return 1
	}
	return 0
}

// decodeCursorValue decodes a google.protobuf.Value body into a Go JSON value.
func decodeCursorValue(buf []byte) (any, error) {
	fields, err := pbDecode(buf)
	if err != nil {
		return nil, err
	}
	for _, f := range fields {
		switch f.Num {
		case 1:
			return nil, nil
		case 2:
			if f.Wire == pbFixed64 {
				return math.Float64frombits(f.Varint), nil
			}
			return float64(0), nil
		case 3:
			return string(f.Bytes), nil
		case 4:
			return f.Varint != 0, nil
		case 5:
			return decodeCursorStruct(f.Bytes)
		case 6:
			items, errList := pbDecode(f.Bytes)
			if errList != nil {
				return nil, errList
			}
			list := make([]any, 0, len(items))
			for _, item := range items {
				if item.Num != 1 || item.Wire != pbLen {
					continue
				}
				v, errItem := decodeCursorValue(item.Bytes)
				if errItem != nil {
					return nil, errItem
				}
				list = append(list, v)
			}
			return list, nil
		}
	}
	return nil, nil
}

func decodeCursorStruct(buf []byte) (map[string]any, error) {
	entries, err := pbDecode(buf)
	if err != nil {
		return nil, err
	}
	out := make(map[string]any, len(entries))
	for _, e := range entries {
		if e.Num != 1 || e.Wire != pbLen {
			continue
		}
		key, value, errEntry := decodeCursorMapEntry(e.Bytes)
		if errEntry != nil {
			return nil, errEntry
		}
		if key != "" {
			out[key] = value
		}
	}
	return out, nil
}

func decodeCursorMapEntry(buf []byte) (string, any, error) {
	parts, err := pbDecode(buf)
	if err != nil {
		return "", nil, err
	}
	var key string
	var valueBytes []byte
	for _, p := range parts {
		if p.Num == 1 && p.Wire == pbLen {
			key = string(p.Bytes)
		} else if p.Num == 2 && p.Wire == pbLen {
			valueBytes = p.Bytes
		}
	}
	if valueBytes == nil {
		return key, nil, nil
	}
	value, errValue := decodeCursorValue(valueBytes)
	return key, value, errValue
}

// ---- request encoder ----

// CursorRunInput is everything needed to encode one AgentRunRequest.
type CursorRunInput struct {
	Model          string
	UserText       string
	ConversationID string
	MessageID      string
	// Tools is the OpenAI "tools" array; nil or empty sends the required empty placeholder.
	Tools ojson.Result
	// Images ride in selected_context; their bytes are also stored in Blobs.
	Images []CursorImage
	Blobs  map[string][]byte
}

// EncodeCursorRunRequest builds the framed AgentClientMessage{run_request}.
func EncodeCursorRunRequest(in CursorRunInput) []byte {
	conversationID := in.ConversationID
	if conversationID == "" {
		conversationID = uuid.NewString()
	}
	messageID := in.MessageID
	if messageID == "" {
		messageID = uuid.NewString()
	}
	modelID, params := ResolveCursorModel(in.Model)

	// UserMessage{text, message_id, selected_context (required even when empty), mode=1}.
	var selected []byte
	for _, img := range in.Images {
		selected = pbAppendBytes(selected, 1, encodeCursorSelectedImage(img, in.Blobs))
	}
	userMessage := pbMessage(1,
		pbAppendString(nil, 1, in.UserText),
		pbAppendString(nil, 2, messageID),
		pbAppendBytes(nil, 3, selected),
		pbAppendUint(nil, 4, 1),
	)
	action := pbMessage(2, pbMessage(1, userMessage))
	conversationState := pbMessage(1)

	requested := pbAppendString(nil, 1, modelID)
	for _, p := range params {
		requested = append(requested, pbMessage(3, pbAppendString(nil, 1, p.ID), pbAppendString(nil, 2, p.Value))...)
	}
	modelDetails := pbMessage(3,
		pbAppendString(nil, 1, modelID),
		pbAppendString(nil, 3, modelID),
		pbAppendString(nil, 4, modelID),
	)

	var tools []byte
	if in.Tools.IsArray() {
		for _, tool := range in.Tools.Array() {
			fn := tool.Get("function")
			name := fn.Get("name").String()
			if name == "" {
				continue
			}
			schema := fn.Get("parameters")
			schemaBytes := encodeCursorValue(schema)
			if !schema.Exists() {
				schemaBytes = encodeCursorValue(ojson.Parse(`{"type":"object","properties":{}}`))
			}
			def := pbAppendString(nil, 1, name)
			def = pbAppendString(def, 2, fn.Get("description").String())
			def = pbAppendBytes(def, 3, schemaBytes)
			def = pbAppendString(def, 4, cursorToolProvider)
			def = pbAppendString(def, 5, name)
			tools = pbAppendBytes(tools, 1, def)
		}
	}

	run := bytes.Join([][]byte{
		conversationState,
		action,
		modelDetails,
		pbAppendBytes(nil, 4, tools),
		pbAppendString(nil, 5, conversationID),
		pbAppendBytes(nil, 9, requested),
		pbAppendUint(nil, 12, 0),
		pbAppendString(nil, 16, conversationID),
	}, nil)
	return CursorConnectFrame(pbAppendBytes(nil, 1, run))
}

// ---- server message decoder ----

// CursorDelta kinds.
const (
	CursorDeltaText              = "text"
	CursorDeltaThinking          = "thinking"
	CursorDeltaTokens            = "token_delta"
	CursorDeltaTurnEnded         = "turn_ended"
	CursorDeltaToolCallCompleted = "tool_call_completed"
	CursorDeltaKV                = "kv_server_message"
	CursorDeltaHeartbeat         = "heartbeat"
	CursorDeltaThinkingDone      = "thinking_complete"
	CursorDeltaToolCallStarted   = "tool_call_started"
	CursorDeltaNativeTodoWrite   = "native_todo_write"
	CursorDeltaUnknown           = "unknown"
)

// CursorDelta is one InteractionUpdate entry.
type CursorDelta struct {
	Kind   string
	Text   string
	Tokens int64
	// Field is the InteractionUpdate field number for unknown updates.
	Field int
	// Todo is set for native_todo_write.
	Todo *CursorNativeTodoWrite
}

// CursorNativeTodo is one item of Cursor's native TodoWrite.
type CursorNativeTodo struct {
	Content string
	Status  string
}

// CursorNativeTodoWrite is a decoded native TodoWrite completion.
type CursorNativeTodoWrite struct {
	ToolCallID string
	Merge      bool
	Todos      []CursorNativeTodo
}

// CursorExecEvent is a decoded ExecServerMessage.
type CursorExecEvent struct {
	// Variant is the ExecServerMessage oneof field number (10 = request_context, 11 = mcp).
	Variant    int
	MsgID      uint64
	ExecID     string
	Path       string
	Command    string
	WorkingDir string
	URL        string
	ToolName   string
	ToolCallID string
	AgentID    string
	Args       map[string]any
	// ReadArgs optional range: offset (4, int32), limit (5, uint32).
	Offset *int64
	Limit  *int64
	// GrepArgs: pattern (1), glob (3), output_mode (4); path reuses Path.
	Pattern    string
	Glob       string
	OutputMode string
	// WriteArgs: file_text (2), file_bytes (5), encoding_hint (6).
	FileText     string
	HasFileBytes bool
	EncodingHint string
	// WriteArgs.return_file_content_after_write (4).
	ReturnFileContentAfterWrite bool
	// HookField is the ExecuteHook request sub-variant; 0 when none was recognized.
	HookField int
	// Shell variants: timeout (3), is_background (11), hard_timeout (14).
	Timeout      uint64
	IsBackground bool
	HardTimeout  uint64
}

// CursorKVEvent is a decoded KvServerMessage blob request.
type CursorKVEvent struct {
	ID       uint64
	Get      bool
	BlobID   []byte
	BlobData []byte
	Metadata []byte
}

// CursorServerMessage is one decoded AgentServerMessage.
type CursorServerMessage struct {
	// Unknown lists top-level AgentServerMessage fields the proxy does not handle.
	Unknown []int
	Deltas  []CursorDelta
	Exec    *CursorExecEvent
	KV      *CursorKVEvent
}

// Exec variant field numbers.
const (
	CursorExecShell          = 2
	CursorExecWrite          = 3
	CursorExecDelete         = 4
	CursorExecGrep           = 5
	CursorExecRead           = 7
	CursorExecLs             = 8
	CursorExecDiagnostics    = 9
	CursorExecRequestContext = 10
	CursorExecMCP            = 11
	CursorExecShellStream    = 14
	CursorExecBgShell        = 16
	CursorExecFetch          = 20
	CursorExecShellStdin     = 23
	CursorExecSubagent       = 28
	CursorExecMcpState       = 36

	cursorExecSpanContext = 19
	cursorExecMachineID   = 57
)

// DecodeCursorServerMessage decodes interaction updates, exec requests and KV requests.
func DecodeCursorServerMessage(payload []byte) (CursorServerMessage, error) {
	var msg CursorServerMessage
	top, err := pbDecode(payload)
	if err != nil {
		return msg, err
	}
	for _, f := range top {
		if f.Wire != pbLen {
			continue
		}
		switch f.Num {
		case 1:
			updates, errUpdates := pbDecode(f.Bytes)
			if errUpdates != nil {
				return msg, errUpdates
			}
			for _, u := range updates {
				switch u.Num {
				case 1:
					msg.Deltas = append(msg.Deltas, CursorDelta{Kind: CursorDeltaText, Text: pbString(u.Bytes, 1)})
				case 4:
					msg.Deltas = append(msg.Deltas, CursorDelta{Kind: CursorDeltaThinking, Text: pbString(u.Bytes, 1)})
				case 8:
					inner, _ := pbDecode(u.Bytes)
					for _, x := range inner {
						if x.Num == 1 && x.Wire == pbVarint {
							msg.Deltas = append(msg.Deltas, CursorDelta{Kind: CursorDeltaTokens, Tokens: int64(x.Varint)})
						}
					}
				case 2:
					msg.Deltas = append(msg.Deltas, CursorDelta{Kind: CursorDeltaToolCallStarted})
				case 3:
					if u.Wire == pbLen {
						if todo := decodeCursorNativeTodoWrite(u.Bytes); todo != nil {
							msg.Deltas = append(msg.Deltas, CursorDelta{Kind: CursorDeltaNativeTodoWrite, Todo: todo})
						}
					}
					msg.Deltas = append(msg.Deltas, CursorDelta{Kind: CursorDeltaToolCallCompleted})
				case 5:
					msg.Deltas = append(msg.Deltas, CursorDelta{Kind: CursorDeltaThinkingDone})
				case 13:
					msg.Deltas = append(msg.Deltas, CursorDelta{Kind: CursorDeltaHeartbeat})
				case 14:
					msg.Deltas = append(msg.Deltas, CursorDelta{Kind: CursorDeltaTurnEnded})
				default:
					msg.Deltas = append(msg.Deltas, CursorDelta{Kind: CursorDeltaUnknown, Field: u.Num})
				}
			}
		case 2:
			ev, errExec := decodeCursorExec(f.Bytes)
			if errExec != nil {
				return msg, errExec
			}
			if ev != nil {
				msg.Exec = ev
			}
		case 4:
			msg.Deltas = append(msg.Deltas, CursorDelta{Kind: CursorDeltaKV})
			kv, errKV := decodeCursorKV(f.Bytes)
			if errKV != nil {
				return msg, errKV
			}
			msg.KV = kv
		default:
			msg.Unknown = append(msg.Unknown, f.Num)
		}
	}
	return msg, nil
}

// decodeCursorNativeTodoWrite decodes ToolCallCompletedUpdate{tool_call_id(1),
// tool_call(2){todo_write(9){args(1){todos(1){content(2),status(3)}, merge(2)}}}}.
// Any shape outside that exact subset returns nil (fail closed, as OmniRoute does).
func decodeCursorNativeTodoWrite(payload []byte) *CursorNativeTodoWrite {
	unique := func(fields []pbField, num, wire int) *pbField {
		var found *pbField
		for i := range fields {
			if fields[i].Num == num {
				if found != nil {
					return nil
				}
				found = &fields[i]
			}
		}
		if found == nil || found.Wire != wire {
			return nil
		}
		return found
	}
	validText := func(b []byte) (string, bool) {
		return string(b), len(b) > 0 && utf8.Valid(b)
	}
	completed, err := pbDecode(payload)
	if err != nil {
		return nil
	}
	idField, callField := unique(completed, 1, pbLen), unique(completed, 2, pbLen)
	if idField == nil || callField == nil {
		return nil
	}
	toolCallID, ok := validText(idField.Bytes)
	if !ok {
		return nil
	}
	callFields, err := pbDecode(callField.Bytes)
	if err != nil {
		return nil
	}
	todoWrite := unique(callFields, 9, pbLen)
	if todoWrite == nil {
		return nil
	}
	detailFields, err := pbDecode(todoWrite.Bytes)
	if err != nil {
		return nil
	}
	argsField := unique(detailFields, 1, pbLen)
	if argsField == nil {
		return nil
	}
	args, err := pbDecode(argsField.Bytes)
	if err != nil {
		return nil
	}
	out := &CursorNativeTodoWrite{ToolCallID: toolCallID, Todos: []CursorNativeTodo{}}
	mergeCount := 0
	for _, f := range args {
		if f.Num == 2 {
			mergeCount++
		}
	}
	if mergeCount > 1 {
		return nil
	}
	if mergeCount == 1 {
		merge := unique(args, 2, pbVarint)
		if merge == nil {
			return nil
		}
		out.Merge = merge.Varint != 0
	}
	statuses := map[uint64]string{1: "pending", 2: "in_progress", 3: "completed", 4: "cancelled"}
	for _, f := range args {
		if f.Num != 1 {
			continue
		}
		if f.Wire != pbLen {
			return nil
		}
		item, errItem := pbDecode(f.Bytes)
		if errItem != nil {
			return nil
		}
		contentField, statusField := unique(item, 2, pbLen), unique(item, 3, pbVarint)
		if contentField == nil || statusField == nil {
			return nil
		}
		content, okContent := validText(contentField.Bytes)
		status := statuses[statusField.Varint]
		if !okContent || status == "" {
			return nil
		}
		out.Todos = append(out.Todos, CursorNativeTodo{Content: content, Status: status})
	}
	return out
}

func decodeCursorExec(buf []byte) (*CursorExecEvent, error) {
	fields, err := pbDecode(buf)
	if err != nil {
		return nil, err
	}
	ev := &CursorExecEvent{}
	var variant []byte
	for _, f := range fields {
		switch {
		case f.Num == 1 && f.Wire == pbVarint:
			ev.MsgID = f.Varint
		case f.Num == 15 && f.Wire == pbLen:
			ev.ExecID = string(f.Bytes)
		// span_context (19) and machine_id (57) are metadata that can precede the args oneof.
		case f.Wire == pbLen && ev.Variant == 0 && f.Num != cursorExecSpanContext && f.Num != cursorExecMachineID:
			ev.Variant = f.Num
			variant = f.Bytes
		}
	}
	if ev.Variant == 0 {
		return nil, nil
	}
	switch ev.Variant {
	case CursorExecRead:
		ev.Path = pbString(variant, 1)
		readFields, _ := pbDecode(variant)
		for _, rf := range readFields {
			if rf.Wire != pbVarint {
				continue
			}
			switch rf.Num {
			case 4:
				v := int64(int32(rf.Varint))
				ev.Offset = &v
			case 5:
				v := int64(uint32(rf.Varint))
				ev.Limit = &v
			}
		}
	case CursorExecDelete, CursorExecLs:
		ev.Path = pbString(variant, 1)
	case CursorExecWrite:
		ev.Path = pbString(variant, 1)
		ev.FileText = pbString(variant, 2)
		ev.EncodingHint = pbString(variant, 6)
		writeFields, _ := pbDecode(variant)
		for _, wf := range writeFields {
			if wf.Num == 5 && wf.Wire == pbLen && len(wf.Bytes) > 0 {
				ev.HasFileBytes = true
			}
			if wf.Num == 4 && wf.Wire == pbVarint && wf.Varint != 0 {
				ev.ReturnFileContentAfterWrite = true
			}
		}
	case CursorExecGrep:
		ev.Pattern = pbString(variant, 1)
		ev.Path = pbString(variant, 2)
		ev.Glob = pbString(variant, 3)
		ev.OutputMode = pbString(variant, 4)
	case CursorExecShell, CursorExecShellStream, CursorExecBgShell, CursorExecMiniSweBash:
		ev.Command = pbString(variant, 1)
		ev.WorkingDir = pbString(variant, 2)
		shellFields, _ := pbDecode(variant)
		for _, sf := range shellFields {
			if sf.Wire != pbVarint {
				continue
			}
			switch sf.Num {
			case 3:
				ev.Timeout = sf.Varint
			case 11:
				ev.IsBackground = sf.Varint != 0
			case 14:
				ev.HardTimeout = sf.Varint
			}
		}
	case CursorExecFetch:
		ev.URL = pbString(variant, 1)
	case CursorExecSubagent:
		ev.AgentID = pbString(variant, 6)
	case CursorExecMCP:
		args, errArgs := pbDecode(variant)
		if errArgs != nil {
			return nil, errArgs
		}
		ev.Args = map[string]any{}
		name := ""
		for _, a := range args {
			if a.Wire != pbLen {
				continue
			}
			switch a.Num {
			case 5:
				ev.ToolName = string(a.Bytes)
			case 1:
				name = string(a.Bytes)
			case 3:
				ev.ToolCallID = string(a.Bytes)
			case 2:
				key, value, errEntry := decodeCursorMapEntry(a.Bytes)
				if errEntry != nil {
					return nil, errEntry
				}
				if key != "" {
					ev.Args[key] = value
				}
			}
		}
		if ev.ToolName == "" {
			ev.ToolName = name
		}
	default:
		decodeCursorExtraExec(ev, variant)
	}
	return ev, nil
}

func decodeCursorKV(buf []byte) (*CursorKVEvent, error) {
	fields, err := pbDecode(buf)
	if err != nil {
		return nil, err
	}
	kv := &CursorKVEvent{}
	found := false
	for _, f := range fields {
		switch {
		case f.Num == 1 && f.Wire == pbVarint:
			kv.ID = f.Varint
		case f.Num == 2 && f.Wire == pbLen:
			kv.Get, found = true, true
			kv.BlobID = []byte(pbString(f.Bytes, 1))
		case f.Num == 3 && f.Wire == pbLen:
			found = true
			args, _ := pbDecode(f.Bytes)
			for _, a := range args {
				if a.Num == 1 && a.Wire == pbLen {
					kv.BlobID = a.Bytes
				} else if a.Num == 2 && a.Wire == pbLen {
					kv.BlobData = a.Bytes
				}
			}
		case f.Num == 4 && f.Wire == pbLen:
			kv.Metadata = f.Bytes
		}
	}
	if !found {
		return nil, nil
	}
	return kv, nil
}

// ---- client replies ----

func cursorExecClientMessage(msgID uint64, execID string, resultField int, result []byte) []byte {
	ecm := pbAppendUint(nil, 1, msgID)
	ecm = pbAppendString(ecm, 15, execID)
	ecm = pbAppendBytes(ecm, resultField, result)
	return CursorConnectFrame(pbAppendBytes(nil, 2, ecm))
}

// EncodeCursorRequestContextAck answers request_context_args with an empty RequestContext.
// Tools travel in AgentRunRequest.mcp_tools; repeating them here stalls the server.
func EncodeCursorRequestContextAck(msgID uint64, execID string) []byte {
	return cursorExecClientMessage(msgID, execID, 10, pbMessage(1, pbMessage(1)))
}

// EncodeCursorExecRejection answers a built-in tool request with a typed
// rejection. It returns nil for request_context and mcp, which are handled elsewhere.
func EncodeCursorExecRejection(ev *CursorExecEvent, reason string) []byte {
	if ev == nil {
		return nil
	}
	// Each result oneof numbers its "rejected" case differently (cursor-agent schema:
	// ReadResult 3, WriteResult 6, DeleteResult 6, LsResult 3, ShellResult 4,
	// ShellStream 5, BackgroundShellSpawnResult 3). A wrong number decodes as another
	// case and Cursor ends the run with a 502.
	pathRejected := func(field int) []byte {
		return pbMessage(field, pbAppendString(nil, 1, ev.Path), pbAppendString(nil, 2, reason))
	}
	shellRejected := func(field int) []byte {
		return pbMessage(field, pbAppendString(nil, 1, ev.Command), pbAppendString(nil, 2, ev.WorkingDir), pbAppendString(nil, 3, reason))
	}
	switch ev.Variant {
	case CursorExecRead, CursorExecLs:
		return cursorExecClientMessage(ev.MsgID, ev.ExecID, ev.Variant, pathRejected(3))
	case CursorExecWrite, CursorExecDelete:
		return cursorExecClientMessage(ev.MsgID, ev.ExecID, ev.Variant, pathRejected(6))
	case CursorExecShell:
		return cursorExecClientMessage(ev.MsgID, ev.ExecID, CursorExecShell, shellRejected(4))
	case CursorExecMiniSweBash:
		return cursorExecClientMessage(ev.MsgID, ev.ExecID, cursorECMMiniSweBashResult, shellRejected(4))
	case CursorExecShellStream:
		return cursorExecClientMessage(ev.MsgID, ev.ExecID, CursorExecShellStream, shellRejected(5))
	case CursorExecBgShell:
		return cursorExecClientMessage(ev.MsgID, ev.ExecID, CursorExecBgShell, shellRejected(3))
	case CursorExecGrep, CursorExecShellStdin:
		return cursorExecClientMessage(ev.MsgID, ev.ExecID, ev.Variant, pbMessage(2, pbAppendString(nil, 1, reason)))
	case CursorExecFetch:
		return cursorExecClientMessage(ev.MsgID, ev.ExecID, CursorExecFetch, pbMessage(2, pbAppendString(nil, 1, ev.URL), pbAppendString(nil, 2, reason)))
	case CursorExecDiagnostics:
		return cursorExecClientMessage(ev.MsgID, ev.ExecID, CursorExecDiagnostics, nil)
	case CursorExecSubagent:
		// The proxy cannot launch Cursor-native subagents. Answer the exec with
		// SubagentResult.error so the upstream can continue the parent turn.
		failure := pbMessage(2, pbAppendString(nil, 1, ev.AgentID), pbAppendString(nil, 2, "Subagents are unavailable in this client"))
		return cursorExecClientMessage(ev.MsgID, ev.ExecID, CursorExecSubagent, failure)
	default:
		return encodeCursorExtraExecResult(ev)
	}
}

// EncodeCursorMcpState answers mcp_state_exec_args: the proxy's tool server is
// always connected, and its tools already travel in AgentRunRequest.mcp_tools.
// Leaving this unanswered stalls the run on heartbeats.
func EncodeCursorMcpState(msgID uint64, execID string) []byte {
	server := pbAppendString(nil, 1, cursorToolProvider)
	server = pbAppendString(server, 2, cursorToolProvider)
	server = pbAppendString(server, 7, "connected")
	return cursorExecClientMessage(msgID, execID, CursorExecMcpState, pbMessage(1, pbAppendBytes(nil, 1, server)))
}

// EncodeCursorMcpResult answers an mcp_args request with the tool output as text.
func EncodeCursorMcpResult(msgID uint64, execID, content string, isError bool) []byte {
	// Cursor cuts oversized inline results without saying where, which makes models guess
	// offsets and re-read; fit under its cap and name the line the result stops at.
	text, _ := FitCursorToolOutput(content, CursorMCPTextMaxBytes)
	success := pbAppendBytes(nil, 1, pbMessage(1, pbAppendString(nil, 1, text)))
	if isError {
		success = pbAppendUint(success, 2, 1)
	}
	return cursorExecClientMessage(msgID, execID, CursorExecMCP, pbMessage(1, success))
}

// EncodeCursorKVReply answers a KV get (with data) or set (empty ack), echoing request metadata.
func EncodeCursorKVReply(kv *CursorKVEvent, data []byte) []byte {
	var kcm []byte
	if kv.ID != 0 {
		kcm = pbAppendUint(kcm, 1, kv.ID)
	}
	if kv.Get {
		kcm = pbAppendBytes(kcm, 2, pbAppendBytes(nil, 1, data))
	} else {
		kcm = pbAppendBytes(kcm, 3, nil)
	}
	if len(kv.Metadata) > 0 {
		kcm = pbAppendBytes(kcm, 4, kv.Metadata)
	}
	return CursorConnectFrame(pbAppendBytes(nil, 3, kcm))
}

// ---- prompt assembly ----

const cursorToolCommitDirective = "You are serving an OpenAI-compatible API request and the client has provided executable tools.\n" +
	"When a tool is needed to answer (real-time data, web/search lookups, file or project operations), you MUST issue the actual tool call. Do NOT describe what you are about to do as prose and then stop — call the tool.\n" +
	"Answer directly only when no tool is needed.\n" +
	"Do not emit duplicate tool calls: call each operation once, then continue after the tool result is returned.\n" +
	"Never claim that tools are unavailable."

func cursorContentText(content ojson.Result) string {
	if content.Type == ojson.String {
		return content.String()
	}
	if !content.IsArray() {
		return ""
	}
	var parts []string
	for _, p := range content.Array() {
		if t := p.Get("text"); t.Type == ojson.String && t.String() != "" {
			parts = append(parts, t.String())
		}
	}
	return strings.Join(parts, "\n")
}

// FlattenCursorMessages folds an OpenAI messages array into the single user
// text Cursor's Run accepts: system text first, then labeled turns including
// assistant tool calls and tool results (cold resume of tool loops).
func FlattenCursorMessages(messages ojson.Result) string {
	var systems []string
	var turn []ojson.Result
	for _, m := range messages.Array() {
		if m.Get("role").String() == "system" || m.Get("role").String() == "developer" {
			if t := cursorContentText(m.Get("content")); t != "" {
				systems = append(systems, t)
			}
			continue
		}
		turn = append(turn, m)
	}
	prefix := ""
	if len(systems) > 0 {
		prefix = strings.Join(systems, "\n\n") + "\n\n"
	}
	if len(turn) == 1 && turn[0].Get("role").String() == "user" {
		return prefix + cursorContentText(turn[0].Get("content"))
	}
	var lines []string
	for _, m := range turn {
		text := cursorContentText(m.Get("content"))
		switch role := m.Get("role").String(); role {
		case "user":
			if text != "" {
				lines = append(lines, "User: "+text)
			}
		case "assistant":
			if text != "" {
				lines = append(lines, "Assistant: "+text)
			}
			for _, tc := range m.Get("tool_calls").Array() {
				name := tc.Get("function.name").String()
				if name == "" {
					name = "(unknown)"
				}
				lines = append(lines, fmt.Sprintf("Assistant called tool %s (%s) with arguments: %s", name, tc.Get("id").String(), tc.Get("function.arguments").String()))
			}
		case "tool":
			id := m.Get("tool_call_id").String()
			if id == "" {
				id = "(unknown)"
			}
			lines = append(lines, fmt.Sprintf("Tool result (%s): %s", id, text))
		default:
			if text != "" {
				lines = append(lines, role+": "+text)
			}
		}
	}
	return prefix + strings.Join(lines, "\n\n")
}

// BuildCursorUserText assembles the final user text from an OpenAI chat request:
// flattened history, tool-commit directive when tools are declared, and
// prompt-level constraints for params Cursor ignores natively.
func BuildCursorUserText(req ojson.Result, hasTools bool) string {
	text := FlattenCursorMessages(req.Get("messages"))
	if hasTools {
		choice := req.Get("tool_choice")
		line := ""
		if choice.String() == "required" {
			line = "\nYou MUST call at least one of the available tools now; do not answer without calling a tool."
		} else if name := choice.Get("function.name").String(); choice.IsObject() && name != "" {
			line = fmt.Sprintf("\nYou MUST call the `%s` tool now and not any other tool.", name)
		}
		text = cursorToolCommitDirective + line + "\n\n" + text
	}
	var constraints []string
	maxTokens := req.Get("max_completion_tokens").Int()
	if maxTokens <= 0 {
		maxTokens = req.Get("max_tokens").Int()
	}
	if maxTokens > 0 {
		constraints = append(constraints, fmt.Sprintf("Keep the answer within about %d output tokens.", maxTokens))
	}
	if stop := req.Get("stop"); stop.Type == ojson.String && stop.String() != "" {
		constraints = append(constraints, "Do not include any text at or after this stop sequence: "+stop.String())
	} else if stop.IsArray() && len(stop.Array()) > 0 {
		var seqs []string
		for _, s := range stop.Array() {
			if s.String() != "" {
				seqs = append(seqs, s.String())
			}
		}
		constraints = append(constraints, "Stop before any of these sequences: "+strings.Join(seqs, ", "))
	}
	switch rf := req.Get("response_format"); rf.Get("type").String() {
	case "json_object":
		constraints = append(constraints, "Return a single valid JSON object and no surrounding prose or code fences.")
	case "json_schema":
		schema := rf.Get("json_schema.schema")
		if !schema.Exists() {
			schema = rf
		}
		constraints = append(constraints, "Return only valid JSON (no prose or code fences) matching this schema: "+schema.Raw)
	}
	if len(constraints) > 0 {
		text += "\n\nOUTPUT CONSTRAINTS:\n- " + strings.Join(constraints, "\n- ")
	}
	return text
}

// ---- composer thinking-as-content ----

var (
	composerOpenMarker  = regexp.MustCompile(`(?i)^\s*<[｜|]\s*final\s*[｜|]>\s*`)
	composerCloseMarker = regexp.MustCompile(`(?i)\s*<[｜|]\s*/\s*final\s*[｜|]>\s*$`)
	composerPartialOpen = regexp.MustCompile(`^\s*<([^｜|/]|[｜|][^>]*$)|^\s*<$`)
)

// CursorComposerVisible returns the user-facing reply composer models put after the last </think>.
func CursorComposerVisible(thinking string) string {
	idx := strings.LastIndex(thinking, "</think>")
	if idx < 0 {
		return ""
	}
	visible := strings.TrimLeft(thinking[idx+len("</think>"):], " \t\r\n")
	if composerOpenMarker.MatchString(visible) {
		visible = composerOpenMarker.ReplaceAllString(visible, "")
	} else if composerPartialOpen.MatchString(visible) {
		return ""
	}
	return strings.TrimSpace(composerCloseMarker.ReplaceAllString(visible, ""))
}

// CursorComposerReasoning returns the hidden chain-of-thought before the last </think>.
func CursorComposerReasoning(thinking string) string {
	if idx := strings.LastIndex(thinking, "</think>"); idx >= 0 {
		return thinking[:idx]
	}
	return thinking
}

// ParseCursorAgentOrigin reads the privacy-mode agent origin from a GetServerConfig
// response (field 27 {1: agent_url, 2: agentn_url}). It returns "" unless the
// URL is an https origin on *.api5.cursor.sh.
func ParseCursorAgentOrigin(payload []byte) string {
	fields, err := pbDecode(payload)
	if err != nil {
		return ""
	}
	for _, f := range fields {
		if f.Num != 27 || f.Wire != pbLen {
			continue
		}
		u, errParse := url.Parse(pbString(f.Bytes, 1))
		if errParse != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return ""
		}
		if host := u.Hostname(); host == "api5.cursor.sh" || strings.HasSuffix(host, ".api5.cursor.sh") {
			return u.Scheme + "://" + u.Host
		}
		return ""
	}
	return ""
}
