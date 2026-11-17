// Package geminiweb speaks the gemini.google.com web app protocol: the /app page that carries
// the per-session tokens, the StreamGenerate batch RPC, and accounts.google.com RotateCookies.
package geminiweb

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/MoeForge/moego/ojson"
)

const (
	AppURL           = "https://gemini.google.com/app"
	GenerateURL      = "https://gemini.google.com/_/BardChatUi/data/assistant.lamda.BardFrontendService/StreamGenerate"
	DefaultUserAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/149.0.0.0 Safari/537.36"
)

// ErrSignedOut means the /app page carried no session token: the cookies are not signed in.
var ErrSignedOut = errors.New("gemini-web: cookies are not signed in")

var (
	// The xsrf token lives in WIZ_global_data under a build-obfuscated key. It was "SNlM0e" for
	// years; current builds (verified 2026-11 against gemini.google.com) use "thykhd". Both are
	// tried so a rename on either side keeps working; update this list if Gemini changes the key.
	accessTokenPattern = regexp.MustCompile(`"(?:thykhd|SNlM0e)":"([^"]+)"`)
	buildLabelPattern  = regexp.MustCompile(`"cfb2h":"([^"]+)"`)
	sessionIDPattern   = regexp.MustCompile(`"FdrFJe":"([^"]+)"`)
)

// Session holds the per-page tokens StreamGenerate needs.
type Session struct {
	AccessToken string
	BuildLabel  string
	SessionID   string
}

// ParseSession reads the session tokens from the /app page HTML.
func ParseSession(html []byte) (Session, error) {
	match := accessTokenPattern.FindSubmatch(html)
	if match == nil {
		return Session{}, ErrSignedOut
	}
	session := Session{AccessToken: string(match[1])}
	if m := buildLabelPattern.FindSubmatch(html); m != nil {
		session.BuildLabel = string(m[1])
	}
	if m := sessionIDPattern.FindSubmatch(html); m != nil {
		session.SessionID = string(m[1])
	}
	return session, nil
}

// NewAppRequest builds the GET of the /app page.
func NewAppRequest(ctx context.Context, appURL, cookie, userAgent string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, appURL, nil)
	if err != nil {
		return nil, err
	}
	setCommonHeaders(req, cookie, userAgent)
	return req, nil
}

// NewGenerateRequest frames the business payload doc ({"prompt": ...}) as a StreamGenerate form
// post. It only serializes doc; it does not change any business field.
func NewGenerateRequest(ctx context.Context, generateURL string, session Session, doc *ojson.Doc, cookie, userAgent string) (*http.Request, error) {
	inner := ojson.NewDocString(`[[""],null,null]`)
	if err := inner.Set("0.0", doc.Get("prompt").String()); err != nil {
		return nil, fmt.Errorf("gemini-web: build request: %w", err)
	}
	outer := ojson.NewDocString(`[null,""]`)
	if err := outer.Set("1", inner.String()); err != nil {
		return nil, fmt.Errorf("gemini-web: build request: %w", err)
	}
	form := url.Values{"f.req": {outer.String()}, "at": {session.AccessToken}}
	query := url.Values{"hl": {"en"}, "_reqid": {strconv.Itoa(100000 + rand.IntN(900000))}, "rt": {"c"}}
	if session.BuildLabel != "" {
		query.Set("bl", session.BuildLabel)
	}
	if session.SessionID != "" {
		query.Set("f.sid", session.SessionID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, generateURL+"?"+query.Encode(), strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	setCommonHeaders(req, cookie, userAgent)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded;charset=utf-8")
	req.Header.Set("X-Same-Domain", "1")
	return req, nil
}

func setCommonHeaders(req *http.Request, cookie, userAgent string) {
	if userAgent == "" {
		userAgent = DefaultUserAgent
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Origin", "https://gemini.google.com")
	req.Header.Set("Referer", "https://gemini.google.com/")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
}

// Frame is one StreamGenerate snapshot. Text is cumulative: each frame repeats the whole answer
// generated so far.
type Frame struct {
	Text           string
	ConversationID string
	ResponseID     string
}

// ReadFrames calls fn for every frame of a StreamGenerate body that carries answer text.
// Lines are length-prefixed batch responses; anything that is not a "wrb.fr" frame is skipped.
func ReadFrames(body io.Reader, fn func(Frame)) error {
	reader := bufio.NewReader(body)
	for {
		line, err := reader.ReadBytes('\n')
		if frame, ok := ParseFrameLine(line); ok {
			fn(frame)
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// ParseFrameLine parses one response line into the last answer frame it contains.
func ParseFrameLine(line []byte) (Frame, bool) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || line[0] != '[' || !bytes.Contains(line, []byte("wrb.fr")) || !ojson.ValidBytes(line) {
		return Frame{}, false
	}
	var out Frame
	found := false
	for _, entry := range ojson.ParseBytes(line).Array() {
		if entry.Get("0").String() != "wrb.fr" {
			continue
		}
		payload := entry.Get("2")
		if payload.Type != ojson.String || !ojson.Valid(payload.String()) {
			continue
		}
		inner := ojson.Parse(payload.String())
		var text strings.Builder
		for _, part := range inner.Get("4.0.1").Array() {
			if part.Type == ojson.String {
				text.WriteString(part.String())
			}
		}
		if text.Len() == 0 {
			continue
		}
		out = Frame{Text: text.String(), ConversationID: inner.Get("1.0").String(), ResponseID: inner.Get("1.1").String()}
		found = true
	}
	return out, found
}
