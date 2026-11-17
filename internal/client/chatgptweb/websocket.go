package chatgptweb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MoeForge/moego/ojson"
	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/bogdanfinn/websocket"
)

// ConversationWebSocket is the per-turn Conduit socket used for stream handoff.
type ConversationWebSocket interface {
	Stream(context.Context, string) (io.ReadCloser, error)
	Close() error
}

type conversationWebSocket struct {
	conn   *websocket.Conn
	write  sync.Mutex
	nextID atomic.Int64
}

// RequiresConversationWebSocket reports whether this turn may hand off to a
// Conduit topic. Extended and max reasoning can hand off for non-streaming too.
func RequiresConversationWebSocket(stream bool, thinkingEffort string) bool {
	if stream {
		return true
	}
	switch normalizeThinkingEffort(thinkingEffort) {
	case "extended", "max":
		return true
	default:
		return false
	}
}

// DialConversationWebSocket discovers and initializes one socket using the
// same auth runtime, cookies, user agent, and proxy as the HTTP conversation.
func DialConversationWebSocket(ctx context.Context, client Client, req ConversationRequest) (ConversationWebSocket, error) {
	if client == nil {
		return nil, errors.New("chatgpt-web: websocket client is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	req = withConversationDefaults(req)
	apiURL, targetPath := sentinelURL(req, "/celsius/ws/user")
	response, err := client.Do(ctx, http.MethodGet, apiURL, sentinelHeaders(req, targetPath), nil)
	if err != nil {
		return nil, err
	}
	if response == nil {
		return nil, errors.New("chatgpt-web: empty celsius websocket response")
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		return nil, newStatusError(response.StatusCode, "chatgpt-web: celsius websocket discovery failed")
	}
	if !ojson.ValidBytes(body) {
		return nil, errors.New("chatgpt-web: invalid celsius websocket response")
	}
	wsURL := strings.TrimSpace(ojson.GetBytes(body, "websocket_url").String())
	if wsURL == "" {
		return nil, errors.New("chatgpt-web: celsius response missing websocket_url")
	}

	dialer := websocket.Dialer{HandshakeTimeout: 15 * time.Second}
	if proxy := strings.TrimSpace(req.Proxy); proxy != "" {
		proxyURL, errParse := url.Parse(proxy)
		if errParse != nil {
			return nil, fmt.Errorf("chatgpt-web: websocket proxy: %w", errParse)
		}
		dialer.Proxy = fhttp.ProxyURL(proxyURL)
	}
	header := make(fhttp.Header)
	header.Set("User-Agent", req.UserAgent)
	header.Set("Origin", "https://chatgpt.com")
	cookieRequest, _ := http.NewRequest(http.MethodGet, "https://chatgpt.com/", nil)
	for _, cookie := range client.Cookies("https://chatgpt.com") {
		if cookie != nil {
			cookieRequest.AddCookie(cookie)
		}
	}
	if cookie := cookieRequest.Header.Get("Cookie"); cookie != "" {
		header.Set("Cookie", cookie)
	}
	conn, _, err := dialer.DialContext(ctx, wsURL, header)
	if err != nil {
		return nil, err
	}
	out := &conversationWebSocket{conn: conn}
	out.nextID.Store(4)
	initMessage := []map[string]any{
		{"id": 1, "command": map[string]any{"type": "connect", "presence": map[string]string{"type": "presence", "state": "background"}}},
		{"id": 2, "command": map[string]any{"type": "subscribe", "topic_id": "calpico-chatgpt"}},
		{"id": 3, "command": map[string]any{"type": "subscribe", "topic_id": "conversations"}},
		{"id": 4, "command": map[string]any{"type": "subscribe", "topic_id": "app_notifications"}},
	}
	if err := out.writeJSON(initMessage); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return out, nil
}

func (c *conversationWebSocket) writeJSON(value any) error {
	c.write.Lock()
	defer c.write.Unlock()
	return c.conn.WriteJSON(value)
}

func (c *conversationWebSocket) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

func (c *conversationWebSocket) Stream(ctx context.Context, topicID string) (io.ReadCloser, error) {
	if c == nil || c.conn == nil {
		return nil, errors.New("chatgpt-web: websocket is closed")
	}
	if strings.TrimSpace(topicID) == "" {
		return nil, errors.New("chatgpt-web: websocket topic is empty")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	subscribe := []map[string]any{{"id": c.nextID.Add(1), "command": map[string]any{"type": "subscribe", "topic_id": topicID, "offset": "0"}}}
	if err := c.writeJSON(subscribe); err != nil {
		return nil, err
	}
	reader, writer := io.Pipe()
	go func() {
		defer writer.Close()
		stop := make(chan struct{})
		defer close(stop)
		go func() {
			select {
			case <-ctx.Done():
				_ = c.conn.Close()
			case <-stop:
			}
		}()
		for {
			_, raw, err := c.conn.ReadMessage()
			if err != nil {
				_ = writer.CloseWithError(err)
				return
			}
			done, err := writeConversationWebSocketFrames(writer, raw, topicID)
			if err != nil {
				_ = writer.CloseWithError(err)
				return
			}
			if done {
				return
			}
		}
	}()
	return reader, nil
}

func writeConversationWebSocketFrames(writer io.Writer, raw []byte, topicID string) (bool, error) {
	if !ojson.ValidBytes(raw) {
		return false, errors.New("chatgpt-web: malformed websocket JSON")
	}
	root := ojson.ParseBytes(raw)
	frames := []ojson.Result{root}
	if root.IsArray() {
		frames = root.Array()
	}
	for _, frame := range frames {
		items := conversationWebSocketSSEItems(frame, topicID)
		for _, item := range items {
			if !strings.HasSuffix(item, "\n") {
				item += "\n"
			}
			if _, err := io.WriteString(writer, item); err != nil {
				return false, err
			}
			if strings.Contains(item, "data: [DONE]") || strings.Contains(item, "data:[DONE]") {
				return true, nil
			}
		}
	}
	return false, nil
}

func conversationWebSocketSSEItems(frame ojson.Result, topicID string) []string {
	frameType := frame.Get("type").String()
	if frameType == "reply" {
		var out []string
		for _, catchup := range frame.Get("reply.catchups").Array() {
			out = append(out, conversationWebSocketSSEItems(catchup, topicID)...)
		}
		return out
	}
	if frameType != "message" && frameType != "" {
		return nil
	}
	if topic := frame.Get("topic_id").String(); topic != "" && topic != topicID && topic != "conversations" {
		return nil
	}
	if encoded := frame.Get("payload.payload.encoded_item").String(); encoded != "" {
		return []string{encoded}
	}
	payload := frame.Get("payload")
	if payload.Get("type").String() != "conversation-update" && payload.Get("payload.type").String() == "conversation-update" {
		payload = payload.Get("payload")
	}
	if payload.Get("type").String() == "conversation-update" && payload.Raw != "" {
		return []string{"data: " + payload.Raw + "\n"}
	}
	return nil
}
