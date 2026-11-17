package helps

// Token estimates ported from OmniRoute open-sse/utils/usageTracking.ts
// (estimateTokenCount / estimateInputTokens / estimateOutputTokens).
// Lengths count UTF-16 code units, like JavaScript string length.

import (
	"bytes"
	"encoding/json"
	"math"
	"unicode"
	"unicode/utf16"

	"github.com/MoeForge/moego/ojson"
)

// UTF16Len returns the JavaScript length of s.
func UTF16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

func isCJKCount(r rune) bool {
	return (r >= 0x3000 && r <= 0x9fff) || (r >= 0xf900 && r <= 0xfaff) || (r >= 0x20000 && r <= 0x2fa1f)
}

func isJSWordByte(r rune) bool {
	return r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

// estimateTokenCount: CJK ideographs count 1 each; the rest splits on
// whitespace, each non-word char, and lower->Upper camelCase boundaries,
// then multiplies the piece count by 1.3.
func estimateTokenCount(text string) int {
	if text == "" {
		return 0
	}
	cjk, pieces := 0, 0
	inWord := false
	var prev rune
	for _, r := range text {
		if isCJKCount(r) {
			cjk++
		}
		// OmniRoute only blanks BMP CJK before splitting.
		if (r >= 0x3000 && r <= 0x9fff) || (r >= 0xf900 && r <= 0xfaff) {
			inWord = false
			prev = ' '
			continue
		}
		switch {
		case unicode.IsSpace(r):
			inWord = false
		case isJSWordByte(r):
			if !inWord || (prev >= 'a' && prev <= 'z' && r >= 'A' && r <= 'Z') {
				pieces++
			}
			inWord = true
		default:
			// A JS regex without the u flag sees each UTF-16 unit separately.
			pieces += utf16.RuneLen(r)
			inWord = false
		}
		prev = r
	}
	return cjk + int(math.Ceil(float64(pieces)*1.3))
}

// EstimateCursorInputTokens mirrors estimateInputTokens on an OpenAI body:
// tools count at 6 chars/token, everything else through estimateTokenCount.
func EstimateCursorInputTokens(body []byte) int {
	compact := func(raw []byte) string {
		var buf bytes.Buffer
		if json.Compact(&buf, raw) != nil {
			return string(raw)
		}
		return buf.String()
	}
	tools := ojson.GetBytes(body, "tools")
	if !tools.IsArray() {
		return estimateTokenCount(compact(body))
	}
	doc := ojson.NewDoc(body)
	_ = doc.Delete("tools")
	toolTokens := int(math.Ceil(float64(UTF16Len(compact([]byte(tools.Raw)))) / 6))
	return estimateTokenCount(compact(doc.Bytes())) + toolTokens
}

// EstimateCursorOutputTokens mirrors estimateOutputTokens(contentLength).
func EstimateCursorOutputTokens(length int) int {
	if length <= 0 {
		return 0
	}
	return int(math.Max(1, math.Ceil(float64(length)/3.5)))
}
