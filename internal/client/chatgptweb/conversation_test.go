package chatgptweb

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

func TestConversationRebuildsChallengeStatePerAttempt(t *testing.T) {
	var prepareCount, postCount int
	client := fakeClient(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/backend-api/sentinel/chat-requirements/prepare":
			prepareCount++
		case "/backend-api/f/conversation":
			postCount++
		}
		return jsonResponse(http.StatusOK, `{}`)
	})
	_, _ = PrepareConversation(context.Background(), client, testRequest())
	_, _ = PrepareConversation(context.Background(), client, testRequest())
	if prepareCount != 2 || postCount != 0 {
		t.Fatalf("prepare=%d post=%d", prepareCount, postCount)
	}
}

type handlerClient struct {
	fn      func(*http.Request) *http.Response
	mu      sync.Mutex
	cookies []*http.Cookie
}

func fakeClient(fn func(*http.Request) *http.Response) Client {
	return &handlerClient{fn: fn}
}

func (h *handlerClient) Do(ctx context.Context, method, rawURL string, headers http.Header, body []byte) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, reader)
	if err != nil {
		return nil, err
	}
	if headers != nil {
		req.Header = headers.Clone()
	}
	if h.fn == nil {
		return jsonResponse(http.StatusOK, `{}`), nil
	}
	resp := h.fn(req)
	if resp == nil {
		return jsonResponse(http.StatusOK, `{}`), nil
	}
	if cookies := resp.Cookies(); len(cookies) > 0 {
		h.SetCookies(rawURL, cookies)
	}
	return resp, nil
}

func (h *handlerClient) Cookies(string) []*http.Cookie {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]*http.Cookie(nil), h.cookies...)
}

func (h *handlerClient) SetCookies(_ string, cookies []*http.Cookie) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, cookie := range cookies {
		replaced := false
		for i, existing := range h.cookies {
			if existing.Name == cookie.Name {
				h.cookies[i] = cookie
				replaced = true
				break
			}
		}
		if !replaced {
			h.cookies = append(h.cookies, cookie)
		}
	}
}

func (h *handlerClient) SetProxy(string) error { return nil }

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode:    status,
		Status:        http.StatusText(status),
		Header:        make(http.Header),
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
	}
}

func testRequest() ConversationRequest {
	return ConversationRequest{}
}
