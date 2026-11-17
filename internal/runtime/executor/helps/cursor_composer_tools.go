package helps

// Parser for Cursor Composer's DeepSeek-style inline tool calls, ported from
// OmniRoute open-sse/utils/composerToolCalls.ts. Composer writes tool calls into
// its visible text between <｜tool▁calls▁begin｜> ... <｜tool▁calls▁end｜>
// markers (ASCII "<|tool_calls_begin|>" accepted too).

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/google/uuid"
)

const (
	composerFW  = `[｜|]`
	composerSEP = `[▁_]`
)

var (
	composerOuterRe  = regexp.MustCompile(`(?is)<` + composerFW + `tool` + composerSEP + `calls` + composerSEP + `begin` + composerFW + `>(.*?)<` + composerFW + `tool` + composerSEP + `calls` + composerSEP + `end` + composerFW + `>`)
	composerInnerRe  = regexp.MustCompile(`(?is)<` + composerFW + `tool` + composerSEP + `call` + composerSEP + `begin` + composerFW + `>(.*?)<` + composerFW + `tool` + composerSEP + `call` + composerSEP + `end` + composerFW + `>`)
	composerArgSepRe = regexp.MustCompile(`(?i)<` + composerFW + `tool` + composerSEP + `sep` + composerFW + `>`)
	composerOpenRe   = regexp.MustCompile(`(?i)<` + composerFW + `tool` + composerSEP + `calls` + composerSEP + `begin` + composerFW + `>`)
	composerPartial  = regexp.MustCompile(`(?i)<` + composerFW + `?(?:t(?:o(?:o(?:l(?:` + composerSEP + `(?:c(?:a(?:l(?:l(?:s)?(?:` + composerSEP + `(?:b(?:e(?:g(?:i(?:n` + composerFW + `?>?)?)?)?)?)?)?)?)?)?)?)?)?)?)?)?$`)
	composerIntRe    = regexp.MustCompile(`^-?\d+$`)
	composerFloatRe  = regexp.MustCompile(`^-?\d*\.\d+$`)
)

// CursorComposerToolCall is one parsed OpenAI-shaped tool call.
type CursorComposerToolCall struct {
	ID        string
	Name      string
	Arguments string
}

func composerToolCallID(index int) string {
	return "call_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10] + strconv.Itoa(index)
}

func coerceComposerArg(raw string) any {
	if raw == "" {
		return ""
	}
	stripped := strings.TrimSpace(raw)
	if (strings.HasPrefix(stripped, "{") && strings.HasSuffix(stripped, "}")) || (strings.HasPrefix(stripped, "[") && strings.HasSuffix(stripped, "]")) {
		var v any
		if json.Unmarshal([]byte(stripped), &v) == nil {
			return json.RawMessage(stripped)
		}
	}
	switch stripped {
	case "true":
		return true
	case "false":
		return false
	case "null":
		return nil
	}
	if composerIntRe.MatchString(stripped) {
		if n, err := strconv.ParseInt(stripped, 10, 64); err == nil && n <= 1<<53-1 && n >= -(1<<53-1) {
			return n
		}
	}
	if composerFloatRe.MatchString(stripped) {
		if f, err := strconv.ParseFloat(stripped, 64); err == nil && !math.IsInf(f, 0) {
			return f
		}
	}
	return raw
}

// orderedArgs keeps argument insertion order when marshalled, like JS objects.
type orderedArgs struct {
	keys   []string
	values map[string]any
}

func (o *orderedArgs) set(k string, v any) {
	if _, ok := o.values[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.values[k] = v
}

// MarshalJSON keeps insertion order when nested inside other values.
func (o *orderedArgs) MarshalJSON() ([]byte, error) { return []byte(o.json()), nil }

func (o *orderedArgs) json() string {
	var b strings.Builder
	b.WriteByte('{')
	for i, k := range o.keys {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, _ := json.Marshal(k)
		vb, _ := json.Marshal(o.values[k])
		b.Write(kb)
		b.WriteByte(':')
		b.Write(vb)
	}
	b.WriteByte('}')
	return b.String()
}

func parseComposerInnerCall(body string) (string, string, bool) {
	segments := composerArgSepRe.Split(strings.TrimSpace(body), -1)
	name := strings.TrimSpace(segments[0])
	if name == "" {
		return "", "", false
	}
	args := &orderedArgs{values: map[string]any{}}
	for _, seg := range segments[1:] {
		if seg == "" {
			continue
		}
		var argName, argValue string
		if idx := strings.Index(seg, "\n"); idx >= 0 {
			argName = strings.TrimSpace(seg[:idx])
			argValue = seg[idx+1:]
		} else if sp := strings.IndexFunc(seg, unicode.IsSpace); sp >= 0 {
			argName = strings.TrimSpace(seg[:sp])
			argValue = strings.TrimSpace(seg[sp:])
		} else {
			argName = strings.TrimSpace(seg)
		}
		if argName == "" {
			continue
		}
		args.set(argName, coerceComposerArg(strings.TrimRight(argValue, "\n")))
	}
	return name, args.json(), true
}

func parseComposerBlock(block string) []CursorComposerToolCall {
	var calls []CursorComposerToolCall
	for _, m := range composerInnerRe.FindAllStringSubmatch(block, -1) {
		name, args, ok := parseComposerInnerCall(m[1])
		if !ok {
			continue
		}
		calls = append(calls, CursorComposerToolCall{ID: composerToolCallID(len(calls)), Name: name, Arguments: args})
	}
	return calls
}

// ParseCursorComposerToolCalls parses a complete text; content is the residual
// preamble + trailing text, trimmed.
func ParseCursorComposerToolCalls(text string) (string, []CursorComposerToolCall) {
	loc := composerOuterRe.FindStringSubmatchIndex(text)
	if loc == nil {
		return text, nil
	}
	calls := parseComposerBlock(text[loc[2]:loc[3]])
	return strings.TrimSpace(text[:loc[0]] + text[loc[1]:]), calls
}

// CursorComposerStream tracks how much accumulated visible text was emitted.
type CursorComposerStream struct {
	Emitted int
	Done    bool
}

// Feed takes the accumulated visible text and returns the newly safe text,
// plus the tool calls once the closing marker arrives.
func (s *CursorComposerStream) Feed(accumulated string) (safeDelta string, ready bool, calls []CursorComposerToolCall) {
	if s.Done || accumulated == "" {
		return "", false, nil
	}
	emit := func(safe string) string {
		delta := ""
		if len(safe) > s.Emitted {
			delta = safe[s.Emitted:]
		}
		s.Emitted = len(safe)
		return delta
	}
	if loc := composerOuterRe.FindStringSubmatchIndex(accumulated); loc != nil {
		calls = parseComposerBlock(accumulated[loc[2]:loc[3]])
		delta := emit(accumulated[:loc[0]])
		s.Done = true
		return delta, true, calls
	}
	if loc := composerOpenRe.FindStringIndex(accumulated); loc != nil {
		return emit(accumulated[:loc[0]]), false, nil
	}
	if loc := composerPartial.FindStringIndex(accumulated); loc != nil {
		return emit(accumulated[:loc[0]]), false, nil
	}
	return emit(accumulated), false, nil
}
