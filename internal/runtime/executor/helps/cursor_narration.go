package helps

// History-dialect narration scrubber, ported from OmniRoute kimiToolCallNarration.ts.
//
// Cursor's agent API accepts ONE user message per Run, so FlattenCursorMessages
// serializes prior assistant.tool_calls into plain text for the model to read as
// context. Kimi models imitate that narration when they decide to call a tool:
// instead of a structured tool call the model emits the narration as visible text
// with the complete JSON arguments, then closes with its generation-grammar
// delimiters. The bad turn is re-sent in history, so the leak compounds.
//
// Three layers: batch recovery (RecoverCursorToolCallNarration), an incremental
// holdback state machine (CursorNarrationScrubber) for the live text-delta path,
// and a batch scrub (ScrubCursorNarrationText) for finalization and history.
// All gating is by content shape, never by model name.

import (
	"regexp"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/google/uuid"
)

var cursorNarrationRe = regexp.MustCompile(`Assistant called tool ([\w.\-:]+) \(((?:[^()]|\([^()]*\))*)\) with arguments: `)
var cursorDelimChainRe = regexp.MustCompile(`(?:\s*(?:<\|(?:close|sep)\|>|argument|call|tools|name))+`)

// CursorNarratedToolCall is a structured tool call recovered from narration text.
type CursorNarratedToolCall struct {
	ID        string
	Name      string
	Arguments string
}

func cursorNarrationGenID() string {
	return "call_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
}

type cursorJSONScanState struct {
	depth int
	inStr bool
	esc   bool
}

// step returns true when the outermost object just closed.
func (s *cursorJSONScanState) step(c byte) bool {
	if s.esc {
		s.esc = false
		return false
	}
	if c == '\\' {
		s.esc = true
		return false
	}
	if c == '"' {
		s.inStr = !s.inStr
		return false
	}
	if s.inStr {
		return false
	}
	if c == '{' {
		s.depth++
	} else if c == '}' {
		s.depth--
		return s.depth == 0
	}
	return false
}

func scanCursorJSONObjectEnd(text string, start int) int {
	if start >= len(text) || text[start] != '{' {
		return -1
	}
	var st cursorJSONScanState
	for i := start; i < len(text); i++ {
		if st.step(text[i]) {
			return i + 1
		}
	}
	return -1
}

// RecoverCursorToolCallNarration synthesizes a structured tool call from narration text.
// It returns nil when the text does not match the narration shape.
func RecoverCursorToolCallNarration(text string) (content string, call *CursorNarratedToolCall) {
	if text == "" {
		return "", nil
	}
	m := cursorNarrationRe.FindStringSubmatchIndex(text)
	if m == nil {
		return "", nil
	}
	jsonStart := m[1]
	jsonEnd := scanCursorJSONObjectEnd(text, jsonStart)
	if jsonEnd < 0 {
		return "", nil // truncated arguments: nothing reliable to emit
	}
	argsJSON := text[jsonStart:jsonEnd]
	if !ojson.Valid(argsJSON) {
		return "", nil
	}
	tail := strings.TrimSpace(regexp.MustCompile(`\s+`).ReplaceAllString(cursorDelimChainRe.ReplaceAllString(text[jsonEnd:], " "), " "))
	before := strings.TrimRight(text[:m[0]], " \t\r\n")
	content = before
	if tail != "" {
		if before != "" {
			content = before + "\n" + tail
		} else {
			content = tail
		}
	}
	name := text[m[2]:m[3]]
	rawID := text[m[4]:m[5]]
	id := rawID
	if id == "" || id == "(unknown)" || id == "unknown" {
		id = cursorNarrationGenID()
	}
	return content, &CursorNarratedToolCall{ID: id, Name: name, Arguments: argsJSON}
}

// ---- streaming scrubber ----

const (
	scrubScan = iota
	scrubNarrHead
	scrubNarrJSON
	scrubDelims
	scrubXML
	scrubLineDrop
	scrubUserWait
)

var cursorScrubTriggers = []string{"Assistant called tool", "Tool result (", "<tool_result>", "User:"}

const (
	cursorNarrationMarker = " with arguments: "
	cursorXMLOpen         = "<tool_result>"
	cursorXMLClose        = "</tool_result>"
	cursorMaxTriggerLen   = 20
)

var (
	cursorDelimTokenRe        = regexp.MustCompile(`^\s*<\|(?:close|sep)\|>`)
	cursorDelimPartialRe      = regexp.MustCompile(`^<\|?(?:(?:c|cl|clo|clos|close|s|se|sep)\|?)?$`)
	cursorDelimKeywordRe      = regexp.MustCompile(`^(?:argument|call|tools|name)`)
	cursorDelimKeywordTokenRe = regexp.MustCompile(`^(?:argument|call|tools|name)\s*<\|(?:close|sep)\|>`)
	cursorDelimKeywordPartRe  = regexp.MustCompile(`^(?:(?:a|ar|arg|argu|argum|argume|argumen|argument|c|ca|cal|call|t|to|too|tool|tools|n|na|nam|name)\s*)?(?:<\|?(?:(?:c|cl|clo|clos|close|s|se|sep)\|?)?)?$`)
)

// CursorNarrationScrubber incrementally holds back text that could start a
// history-dialect construct. Valid narrated JSON arguments are surfaced through
// onToolCall so the executor can still emit a structured call.
type CursorNarrationScrubber struct {
	state       int
	buf         string
	out         strings.Builder
	jsonScanned int
	json        cursorJSONScanState
	narrName    string
	narrID      string
	onToolCall  func(CursorNarratedToolCall)
}

func NewCursorNarrationScrubber(onToolCall func(CursorNarratedToolCall)) *CursorNarrationScrubber {
	return &CursorNarrationScrubber{state: scrubScan, onToolCall: onToolCall}
}

func (c *CursorNarrationScrubber) flush(text string) {
	if text != "" {
		c.out.WriteString(text)
	}
}

// Feed returns the safe-to-emit portion of one raw text delta (may be "").
func (c *CursorNarrationScrubber) Feed(delta string) string {
	if delta == "" {
		return ""
	}
	c.buf += delta
	c.out.Reset()
	c.drive()
	return c.out.String()
}

// Finish returns residual clean text at end of stream; truncated dialect is dropped.
func (c *CursorNarrationScrubber) Finish() string {
	c.out.Reset()
	switch c.state {
	case scrubScan, scrubNarrHead:
		c.flush(c.buf)
	case scrubUserWait:
		rest := strings.TrimLeft(c.buf[len("User:"):], " \t\r\n")
		if rest != "" && strings.HasPrefix(cursorXMLOpen, rest) {
			c.flush("User:")
		} else {
			c.flush(c.buf)
		}
	}
	c.buf = ""
	c.state = scrubScan
	return c.out.String()
}

func (c *CursorNarrationScrubber) drive() {
	for guard := 0; guard < 50; guard++ {
		before := c.state
		switch before {
		case scrubScan:
			c.scanStep()
		case scrubNarrHead:
			c.narrHeadStep()
		case scrubNarrJSON:
			c.narrJSONStep()
		case scrubDelims:
			c.delimsStep()
		case scrubXML:
			c.xmlStep()
		case scrubLineDrop:
			c.lineDropStep()
		case scrubUserWait:
			c.userStep()
		}
		if c.state == before {
			return
		}
	}
}

// safeLen is the largest prefix length of b that cannot still extend into a trigger.
func cursorScrubSafeLen(b string) int {
	start := len(b) - cursorMaxTriggerLen
	if start < 0 {
		start = 0
	}
	for i := start; i < len(b); i++ {
		sfx := b[i:]
		for _, t := range cursorScrubTriggers {
			if len(sfx) < len(t) && strings.HasPrefix(t, sfx) {
				return i
			}
		}
	}
	return len(b)
}

func (c *CursorNarrationScrubber) scanStep() {
	best, bestTrig := -1, ""
	for _, t := range cursorScrubTriggers {
		if i := strings.Index(c.buf, t); i >= 0 && (best < 0 || i < best) {
			best, bestTrig = i, t
		}
	}
	if best < 0 {
		n := cursorScrubSafeLen(c.buf)
		c.flush(c.buf[:n])
		c.buf = c.buf[n:]
		return
	}
	c.flush(c.buf[:best])
	c.buf = c.buf[best:]
	c.enterState(bestTrig)
}

func (c *CursorNarrationScrubber) enterState(trig string) {
	switch trig {
	case "Assistant called tool":
		c.state = scrubNarrHead
		c.narrHeadStep()
	case "Tool result (":
		c.state = scrubLineDrop
		c.lineDropStep()
	case cursorXMLOpen:
		c.buf = c.buf[len(trig):]
		c.state = scrubXML
		c.xmlStep()
	default:
		c.state = scrubUserWait
		c.userStep()
	}
}

func (c *CursorNarrationScrubber) xmlStep() {
	if end := strings.Index(c.buf, cursorXMLClose); end >= 0 {
		rest := c.buf[end+len(cursorXMLClose):]
		rest = strings.TrimPrefix(rest, "\n")
		c.buf = rest
		c.state = scrubScan
		c.scanStep()
	}
}

func (c *CursorNarrationScrubber) userCompatible(post string) bool {
	rest := strings.TrimLeft(post, " \t\r\n")
	if strings.HasPrefix(rest, cursorXMLOpen) {
		c.buf = rest[len(cursorXMLOpen):]
		c.state = scrubXML
		c.xmlStep()
		return true
	}
	return rest == "" || strings.HasPrefix(cursorXMLOpen, rest)
}

func (c *CursorNarrationScrubber) userStep() {
	post := c.buf[len("User:"):]
	if c.userCompatible(post) {
		return
	}
	c.flush("User:")
	c.buf = post
	c.state = scrubScan
	c.scanStep()
}

func (c *CursorNarrationScrubber) narrHeadStep() {
	nl := strings.Index(c.buf, "\n")
	marker := strings.Index(c.buf, cursorNarrationMarker)
	if marker >= 0 && (nl < 0 || marker < nl) {
		head := c.buf[:marker+len(cursorNarrationMarker)]
		m := cursorNarrationRe.FindStringSubmatch(head)
		c.narrName, c.narrID = "", ""
		if m != nil {
			c.narrName = m[1]
			if m[2] != "" && m[2] != "(unknown)" && m[2] != "unknown" {
				c.narrID = m[2]
			}
		}
		c.buf = c.buf[marker+len(cursorNarrationMarker):]
		c.jsonScanned = 0
		c.json = cursorJSONScanState{}
		c.state = scrubNarrJSON
		c.narrJSONStep()
		return
	}
	if nl >= 0 {
		c.flush(c.buf[:nl+1])
		c.buf = c.buf[nl+1:]
		c.state = scrubScan
		c.scanStep()
	}
}

func (c *CursorNarrationScrubber) narrJSONStep() {
	for i := c.jsonScanned; i < len(c.buf); i++ {
		c.jsonScanned = i + 1
		if c.json.step(c.buf[i]) {
			argsJSON := c.buf[:i+1]
			if c.narrName != "" && c.onToolCall != nil && ojson.Valid(argsJSON) {
				id := c.narrID
				if id == "" {
					id = cursorNarrationGenID()
				}
				c.onToolCall(CursorNarratedToolCall{ID: id, Name: c.narrName, Arguments: argsJSON})
			}
			c.buf = c.buf[i+1:]
			c.state = scrubDelims
			c.delimsStep()
			return
		}
	}
}

func cursorDelimPartial(buf string) bool {
	trimmed := strings.TrimLeft(buf, " \t\r\n")
	if trimmed == "" {
		return true
	}
	if cursorDelimPartialRe.MatchString(trimmed) || cursorDelimKeywordPartRe.MatchString(trimmed) {
		return true
	}
	// A grammar keyword is only part of the chain when another delimiter follows it.
	if m := cursorDelimKeywordRe.FindString(trimmed); m != "" {
		rest := strings.TrimLeft(trimmed[len(m):], " \t\r\n")
		if strings.HasPrefix(rest, "<|") || rest == "" || cursorDelimPartialRe.MatchString(rest) {
			return true
		}
	}
	return false
}

func (c *CursorNarrationScrubber) delimsStep() {
	for {
		if m := cursorDelimTokenRe.FindString(c.buf); m != "" {
			c.buf = c.buf[len(m):]
			if kw := cursorDelimKeywordRe.FindString(c.buf); kw != "" {
				rest := strings.TrimLeft(c.buf[len(kw):], " \t\r\n")
				if strings.HasPrefix(rest, "<|") {
					c.buf = c.buf[len(kw):]
				}
			}
			continue
		}
		if m := cursorDelimKeywordTokenRe.FindString(c.buf); m != "" {
			c.buf = c.buf[len(m):]
			continue
		}
		if cursorDelimPartial(c.buf) {
			return
		}
		c.buf = strings.TrimLeft(c.buf, " \t\r\n")
		c.state = scrubScan
		c.scanStep()
		return
	}
}

func (c *CursorNarrationScrubber) lineDropStep() {
	if nl := strings.Index(c.buf, "\n"); nl >= 0 {
		c.buf = c.buf[nl+1:]
		c.state = scrubScan
		c.scanStep()
	}
}

// ScrubCursorNarrationText batch-removes every history-dialect construct from text.
func ScrubCursorNarrationText(text string) (string, bool) {
	if text == "" {
		return text, false
	}
	s := NewCursorNarrationScrubber(nil)
	content := s.Feed(text) + s.Finish()
	return content, content != text
}
