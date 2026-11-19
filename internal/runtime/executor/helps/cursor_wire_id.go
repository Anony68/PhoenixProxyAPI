package helps

// Session-stable wire conversation id, ported from OmniRoute cursor/conversationId.ts.
// Cursor routes a run to the backend that holds that conversation's prompt cache;
// a fresh random id per request lands each agentic turn on a random backend, so the
// cache hits only by luck. Every turn of one client session must carry the same id.
// Only the wire id changes: CursorSessions keeps its per-request key so parallel
// requests of one session never share a tool-resume stream.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/MoeForge/moego/ojson"
)

func cursorUUIDFromHash(input string) string {
	sum := sha256.Sum256([]byte(input))
	h := hex.EncodeToString(sum[:])
	// RFC 4122 layout with version 4 / variant bits so Cursor sees a normal UUID.
	variant := ((h[16] & 0x3) | 0x8)
	return fmt.Sprintf("%s-%s-4%s-%c%s-%s", h[:8], h[8:12], h[13:16], variant, h[17:20], h[20:32])
}

// CursorWireConversationID derives the id Cursor sees: an explicit body conversation_id wins
// unchanged, otherwise the session identity (client headers/metadata via sessionID), then a
// conversation fingerprint (system prompt, first user message, tools). Nothing to go on means "".
func CursorWireConversationID(parsed ojson.Result, sessionID string) string {
	if id := parsed.Get("conversation_id").String(); id != "" {
		return id
	}
	if sessionID != "" {
		return cursorUUIDFromHash("cursor-conversation:session:" + sessionID)
	}
	var parts []string
	for _, m := range parsed.Get("messages").Array() {
		if role := m.Get("role").String(); role == "system" || role == "developer" {
			if text := cursorContentText(m.Get("content")); text != "" {
				sum := sha256.Sum256([]byte(text))
				parts = append(parts, "sys:"+hex.EncodeToString(sum[:])[:16])
			}
			break
		}
	}
	for _, m := range parsed.Get("messages").Array() {
		if m.Get("role").String() == "user" {
			if text := cursorContentText(m.Get("content")); text != "" {
				sum := sha256.Sum256([]byte(text))
				parts = append(parts, "user0:"+hex.EncodeToString(sum[:])[:16])
			}
			break
		}
	}
	var names []string
	for _, t := range parsed.Get("tools").Array() {
		name := t.Get("function.name").String()
		if name == "" {
			name = t.Get("name").String()
		}
		if name != "" {
			names = append(names, name)
		}
	}
	if len(names) > 0 {
		sort.Strings(names)
		sum := sha256.Sum256([]byte(strings.Join(names, ",")))
		parts = append(parts, "tools:"+hex.EncodeToString(sum[:])[:16])
	}
	if len(parts) == 0 {
		return ""
	}
	return cursorUUIDFromHash("cursor-conversation:fingerprint:" + strings.Join(parts, "|"))
}

// ExtractEmbeddedCursorToolResults finds tool results the translator flattens into user-message
// XML (role:"tool" messages are skipped: the resume loop already sends those).
func ExtractEmbeddedCursorToolResults(messages ojson.Result) []CursorEmbeddedToolResult {
	var found []CursorEmbeddedToolResult
	for _, m := range messages.Array() {
		if m.Get("role").String() == "tool" {
			continue
		}
		text := cursorContentText(m.Get("content"))
		for from := 0; from < len(text); {
			openAt := strings.Index(text[from:], "<tool_result>")
			if openAt < 0 {
				break
			}
			openAt += from
			closeAt := strings.Index(text[openAt:], "</tool_result>")
			if closeAt < 0 {
				break
			}
			closeAt += openAt
			block := text[openAt : closeAt+len("</tool_result>")]
			id := cursorUnescapeXML(cursorXMLTagValue(block, "<tool_call_id>", "</tool_call_id>"))
			if strings.TrimSpace(id) != "" {
				result := cursorUnescapeXML(cursorXMLTagValue(block, "<result>", "</result>"))
				found = append(found, CursorEmbeddedToolResult{ToolCallID: strings.TrimSpace(id), Result: result})
			}
			from = closeAt + len("</tool_result>")
		}
	}
	return found
}

// CursorEmbeddedToolResult is one flattened <tool_result> block.
type CursorEmbeddedToolResult struct {
	ToolCallID string
	Result     string
}

func cursorXMLTagValue(block, open, close string) string {
	start := strings.Index(block, open)
	if start < 0 {
		return ""
	}
	from := start + len(open)
	end := strings.Index(block[from:], close)
	if end < 0 {
		return ""
	}
	return block[from : from+end]
}

func cursorUnescapeXML(text string) string {
	text = strings.ReplaceAll(text, "&lt;", "<")
	text = strings.ReplaceAll(text, "&gt;", ">")
	return strings.ReplaceAll(text, "&amp;", "&")
}

// DecodeCursorInteractionQuery decodes AgentServerMessage.interaction_query (field 7):
// {id(1), variant oneof(2..9)}.
func DecodeCursorInteractionQuery(payload []byte) (id uint64, variant int, ok bool) {
	fields, err := pbDecode(payload)
	if err != nil {
		return 0, 0, false
	}
	for _, f := range fields {
		if f.Num != 7 || f.Wire != pbLen {
			continue
		}
		inner, errInner := pbDecode(f.Bytes)
		if errInner != nil {
			return 0, 0, false
		}
		variant = 0
		for _, q := range inner {
			if q.Num == 1 && q.Wire == pbVarint {
				id = q.Varint
			}
			if q.Wire == pbLen && q.Num >= 2 && q.Num <= 9 {
				variant = q.Num
			}
		}
		if variant == 0 {
			return 0, 0, false
		}
		return id, variant, true
	}
	return 0, 0, false
}

// EncodeCursorInteractionResponse auto-replies to hosted tool queries (webSearch, askQuestion,
// switchMode, exaSearch, exaFetch, createPlan, webFetch) so turns don't stall. Searches and
// fetches are approved; questions, mode switches and plans are rejected as not implemented.
// Variant 8 (setupVm) and unknown variants stay unanswered.
func EncodeCursorInteractionResponse(id uint64, variant int) []byte {
	const reason = "not implemented by this client"
	var responseMsg []byte
	switch variant {
	case 2, 5, 6, 9:
		responseMsg = pbMessage(1)
	case 3:
		responseMsg = pbMessage(1, pbMessage(3, pbAppendString(nil, 1, reason)))
	case 4:
		responseMsg = pbMessage(2, pbAppendString(nil, 1, reason))
	case 7:
		responseMsg = pbMessage(1, pbMessage(2, pbAppendString(nil, 1, reason)))
	default:
		return nil
	}
	var body []byte
	body = pbAppendUint(body, 1, id)
	body = append(body, pbMessage(variant, responseMsg)...)
	return CursorConnectFrame(pbMessage(6, body))
}
