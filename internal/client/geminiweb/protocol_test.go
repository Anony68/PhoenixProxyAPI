package geminiweb

import (
	"context"
	"io"
	"net/url"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
)

// frameLine builds one StreamGenerate response line carrying text.
func frameLine(text string) string {
	inner := ojson.NewDocString(`[null,["c_1","r_1"],null,null,[["rc_1",[""]]]]`)
	_ = inner.Set("4.0.1.0", text)
	outer := ojson.NewDocString(`[["wrb.fr",null,""]]`)
	_ = outer.Set("0.2", inner.String())
	return outer.String()
}

func TestParseSession(t *testing.T) {
	session, err := ParseSession([]byte(`<script>WIZ_global_data = {"SNlM0e":"tok","cfb2h":"boq_label","FdrFJe":"-123"};</script>`))
	if err != nil || session.AccessToken != "tok" || session.BuildLabel != "boq_label" || session.SessionID != "-123" {
		t.Fatalf("session=%#v err=%v", session, err)
	}
	if _, err := ParseSession([]byte("<html>Sign in</html>")); err != ErrSignedOut {
		t.Fatalf("err=%v", err)
	}
}

func TestReadFramesKeepsCumulativeSnapshots(t *testing.T) {
	body := ")]}'\n\n42\n" + frameLine("Hel") + "\n17\n[[\"di\",12]]\n55\n" + frameLine("Hello") + "\n"
	var texts []string
	if err := ReadFrames(strings.NewReader(body), func(f Frame) { texts = append(texts, f.Text) }); err != nil {
		t.Fatal(err)
	}
	if len(texts) != 2 || texts[1] != "Hello" {
		t.Fatalf("texts=%v", texts)
	}
	frame, ok := ParseFrameLine([]byte(frameLine("x")))
	if !ok || frame.ConversationID != "c_1" || frame.ResponseID != "r_1" {
		t.Fatalf("frame=%#v", frame)
	}
}

func TestNewGenerateRequestFramesPrompt(t *testing.T) {
	doc := ojson.NewDocString(`{"model":"m","prompt":"say \"hi\""}`)
	req, err := NewGenerateRequest(context.Background(), "https://example.test/gen", Session{AccessToken: "tok", BuildLabel: "bl", SessionID: "sid"}, doc, "__Secure-1PSID=x", "")
	if err != nil {
		t.Fatal(err)
	}
	if req.URL.Query().Get("bl") != "bl" || req.URL.Query().Get("f.sid") != "sid" || req.URL.Query().Get("rt") != "c" {
		t.Fatalf("query=%s", req.URL.RawQuery)
	}
	if req.Header.Get("Cookie") != "__Secure-1PSID=x" || req.Header.Get("User-Agent") != DefaultUserAgent {
		t.Fatalf("headers=%v", req.Header)
	}
	raw, _ := io.ReadAll(req.Body)
	form, _ := url.ParseQuery(string(raw))
	if form.Get("at") != "tok" {
		t.Fatalf("form=%v", form)
	}
	inner := ojson.Get(form.Get("f.req"), "1").String()
	if got := ojson.Get(inner, "0.0").String(); got != `say "hi"` {
		t.Fatalf("prompt=%q f.req=%s", got, form.Get("f.req"))
	}
}
