package helps

import (
	"net/http"
	"testing"

	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/ojson"
)

func TestCursorErrorDetailTextDecodesProtobufValue(t *testing.T) {
	custom := pbAppendString(pbAppendString(nil, 1, "Fable 5 is not included in your weekly usage"), 2, "Buy credits.")
	value := base64.StdEncoding.EncodeToString(pbAppendBytes(nil, 2, custom))
	detail := ojson.Parse(`{"type":"aiserver.v1.ErrorDetails","value":"` + value + `"}`)
	if got := CursorErrorDetailText(detail); got != "Fable 5 is not included in your weekly usage Buy credits." {
		t.Fatalf("detail = %q", got)
	}
}

func TestClassifyCursorError(t *testing.T) {
	cases := []struct {
		code, msg string
		want      int
	}{
		{"unknown", "Fable 5 is not included in your weekly usage", http.StatusNotFound},
		{"not_found", "AI Model Not Found", http.StatusNotFound},
		{"not_found", "AI Model Not Found (reset after 109h)", http.StatusTooManyRequests},
		{"resource_exhausted", "You are out of usage", http.StatusTooManyRequests},
		{"resource_exhausted", "tool catalog too large", http.StatusBadRequest},
		{"unknown", "Rate limit exceeded", http.StatusTooManyRequests},
		{"unauthenticated", "bad token", 0},
	}
	for _, c := range cases {
		if got := ClassifyCursorError(c.code, c.msg); got != c.want {
			t.Errorf("ClassifyCursorError(%q, %q) = %d, want %d", c.code, c.msg, got, c.want)
		}
	}
}

func TestCursorResetHintReadsResetAfter(t *testing.T) {
	hint := CursorResetHint("AI Model Not Found (reset after 109h)")
	if hint == nil || hint.Hours() != 109 {
		t.Fatalf("hint = %v, want 109h", hint)
	}
}
