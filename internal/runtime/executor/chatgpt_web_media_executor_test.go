package executor

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	authchatgptweb "github.com/Anony68/PhoenixProxyAPI/internal/auth/chatgptweb"
	clientchatgptweb "github.com/Anony68/PhoenixProxyAPI/internal/client/chatgptweb"
	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	cliproxyauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/executor"
	sdktranslator "github.com/Anony68/PhoenixProxyAPI/sdk/translator"
	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/ojson"
)

type mediaUpstreamCall struct {
	method string
	url    string
	header http.Header
	body   []byte
}

// mediaUpstream is a fake chatgpt.com that answers with the longest matching URL fragment.
type mediaUpstream struct {
	mu     sync.Mutex
	calls  []mediaUpstreamCall
	routes map[string]func(call mediaUpstreamCall) (int, string)
}

func (u *mediaUpstream) Do(_ context.Context, method, rawURL string, header http.Header, body []byte) (*http.Response, error) {
	call := mediaUpstreamCall{method: method, url: rawURL, header: header.Clone(), body: bytes.Clone(body)}
	u.mu.Lock()
	u.calls = append(u.calls, call)
	u.mu.Unlock()
	best := ""
	for key := range u.routes {
		if strings.Contains(method+" "+rawURL, key) && len(key) > len(best) {
			best = key
		}
	}
	status, out := http.StatusOK, `{}`
	if best != "" {
		status, out = u.routes[best](call)
	}
	return chatGPTWebHTTPResponse(status, out), nil
}
func (u *mediaUpstream) Cookies(string) []*http.Cookie     { return nil }
func (u *mediaUpstream) SetCookies(string, []*http.Cookie) {}
func (u *mediaUpstream) SetProxy(string) error             { return nil }

func (u *mediaUpstream) find(fragment string) []mediaUpstreamCall {
	u.mu.Lock()
	defer u.mu.Unlock()
	var out []mediaUpstreamCall
	for _, call := range u.calls {
		if strings.Contains(call.method+" "+call.url, fragment) {
			out = append(out, call)
		}
	}
	return out
}

func newMediaExecutor(t *testing.T, cfg *config.Config, upstream *mediaUpstream) *ChatGPTWebExecutor {
	t.Helper()
	if cfg == nil {
		cfg = &config.Config{}
	}
	e := NewChatGPTWebExecutor(cfg)
	e.newClient = func(*authchatgptweb.Runtime) (clientchatgptweb.Client, error) { return upstream, nil }
	e.prepareConversation = func(_ context.Context, _ clientchatgptweb.Client, req clientchatgptweb.ConversationRequest) (*clientchatgptweb.TurnState, error) {
		return &clientchatgptweb.TurnState{Request: req}, nil
	}
	e.renew = func(_ context.Context, record *cliproxyauth.Auth, _ authchatgptweb.BrowserFunc, _ time.Time) (*cliproxyauth.Auth, error) {
		return record.Clone(), nil
	}
	now := time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC)
	e.now = func() time.Time { return now }
	old := chatGPTWebImagePollDelay
	chatGPTWebImagePollDelay = 0
	t.Cleanup(func() { chatGPTWebImagePollDelay = old })
	return e
}

func mediaOpts(source, path string) cliproxyexecutor.Options {
	return cliproxyexecutor.Options{
		SourceFormat: sdktranslator.FromString(source),
		Metadata:     map[string]any{cliproxyexecutor.RequestPathMetadataKey: path},
		Headers:      make(http.Header),
	}
}

func finalRuleConfig() *config.Config {
	return &config.Config{Payload: config.PayloadConfig{
		Override: []config.PayloadRule{{Models: []config.PayloadModelRule{{Name: "*"}}, Params: map[string]any{"payload-rule": "final"}}},
	}}
}

func uploadRoutes(routes map[string]func(mediaUpstreamCall) (int, string), fileID string) {
	routes["POST https://chatgpt.com/backend-api/files"] = func(mediaUpstreamCall) (int, string) {
		return 200, `{"file_id":"` + fileID + `","upload_url":"https://blob.example/` + fileID + `"}`
	}
	routes["PUT https://blob.example/"] = func(mediaUpstreamCall) (int, string) { return 201, `` }
	routes["POST https://chatgpt.com/backend-api/files/"+fileID+"/uploaded"] = func(mediaUpstreamCall) (int, string) { return 200, `{"library_file_id":"lib-` + fileID + `"}` }
}

func TestChatGPTWebImageGenerationAppliesPayloadBarrierAndReturnsBase64(t *testing.T) {
	upstream := &mediaUpstream{routes: map[string]func(mediaUpstreamCall) (int, string){
		"/backend-api/f/conversation": func(mediaUpstreamCall) (int, string) {
			return 200, "data: " + `{"conversation_id":"conv-img","message":{"author":{"role":"tool"},"content":{"parts":[{"asset_pointer":"file-service://file-out"}]}}}` + "\n\ndata: [DONE]\n\n"
		},
		"/files/file-out/download": func(mediaUpstreamCall) (int, string) {
			return 200, `{"status":"success","download_url":"https://files.example/out.png"}`
		},
		"GET https://files.example/out.png": func(mediaUpstreamCall) (int, string) { return 200, "PNGDATA" },
	}}
	e := newMediaExecutor(t, finalRuleConfig(), upstream)
	resp, err := e.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-image-2", []byte(`{"model":"chatgpt-web/gpt-image-2","prompt":"a red cube"}`)), mediaOpts(chatGPTWebImageSource, "/v1/images/generations"))
	if err != nil {
		t.Fatal(err)
	}
	if got := ojson.GetBytes(resp.Payload, "data.0.b64_json").String(); got != base64.StdEncoding.EncodeToString([]byte("PNGDATA")) {
		t.Fatalf("response = %s", resp.Payload)
	}
	conversation := upstream.find("/backend-api/f/conversation")
	if len(conversation) != 1 {
		t.Fatalf("conversation calls = %d", len(conversation))
	}
	body := conversation[0].body
	if ojson.GetBytes(body, "payload-rule").String() != "final" || ojson.GetBytes(body, "system_hints.0").String() != chatGPTWebImageHint || ojson.GetBytes(body, "model").String() != "auto" {
		t.Fatalf("conversation body = %s", body)
	}
	if ojson.GetBytes(body, "messages.0.content.parts.0").String() != "a red cube" {
		t.Fatalf("prompt missing: %s", body)
	}
	if download := upstream.find("files.example"); len(download) != 1 || download[0].header.Get("Authorization") != "" {
		t.Fatal("signed image URL must be fetched once without the account token")
	}
	if hide := upstream.find("PATCH https://chatgpt.com/backend-api/conversation/conv-img"); len(hide) != 1 {
		t.Fatal("image conversation was not hidden")
	}
}

func TestChatGPTWebImageEditUploadsSourcePollsAndSkipsInput(t *testing.T) {
	routes := map[string]func(mediaUpstreamCall) (int, string){
		"/backend-api/f/conversation": func(mediaUpstreamCall) (int, string) {
			// The stream only echoes the source image; the result appears in the conversation later.
			return 200, "data: " + `{"conversation_id":"conv-edit","message":{"author":{"role":"user"},"content":{"parts":[{"asset_pointer":"file-service://file-src"}]}}}` + "\n\ndata: [DONE]\n\n"
		},
		"GET https://chatgpt.com/backend-api/conversation/conv-edit": func(mediaUpstreamCall) (int, string) {
			return 200, `{"mapping":{"a":{"message":{"author":{"role":"user"},"content":{"parts":[{"asset_pointer":"file-service://file-src"}]}}},"b":{"message":{"author":{"role":"tool"},"content":{"parts":[{"asset_pointer":"sediment://file_new"}]}}}}}`
		},
		"/files/file_new/download": func(mediaUpstreamCall) (int, string) {
			return 200, `{"status":"success","download_url":"https://files.example/new.png"}`
		},
	}
	uploadRoutes(routes, "file-src")
	upstream := &mediaUpstream{routes: routes}
	e := newMediaExecutor(t, nil, upstream)
	payload := `{"model":"chatgpt-web/gpt-image-2","prompt":"make it blue","response_format":"url","images":[{"image_url":"data:image/png;base64,` + base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nfake")) + `"}]}`
	resp, err := e.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-image-2", []byte(payload)), mediaOpts(chatGPTWebImageSource, "/v1/images/edits"))
	if err != nil {
		t.Fatal(err)
	}
	if got := ojson.GetBytes(resp.Payload, "data.0.url").String(); got != "https://files.example/new.png" || ojson.GetBytes(resp.Payload, "data.1").Exists() {
		t.Fatalf("response = %s", resp.Payload)
	}
	body := upstream.find("/backend-api/f/conversation")[0].body
	if ojson.GetBytes(body, "messages.0.content.content_type").String() != "multimodal_text" || ojson.GetBytes(body, "messages.0.content.parts.0.asset_pointer").String() != "file-service://file-src" {
		t.Fatalf("edit message lacks the uploaded source: %s", body)
	}
	if ojson.GetBytes(body, "messages.0.metadata.attachments.0.id").String() != "file-src" {
		t.Fatalf("edit message lacks the attachment: %s", body)
	}
}

func TestChatGPTWebImageVariationNeedsImageAndRejectsURLs(t *testing.T) {
	e := newMediaExecutor(t, nil, &mediaUpstream{})
	for _, payload := range []string{`{"model":"chatgpt-web/dall-e-2"}`, `{"model":"chatgpt-web/dall-e-2","image":"https://example.com/a.png"}`} {
		_, err := e.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/dall-e-2", []byte(payload)), mediaOpts(chatGPTWebImageSource, "/v1/images/variations"))
		if chatGPTWebErrorStatus(err) != http.StatusBadRequest {
			t.Fatalf("payload %s: err = %v, want 400", payload, err)
		}
	}
}

func TestChatGPTWebSpeechSynthesizesEchoedMessage(t *testing.T) {
	upstream := &mediaUpstream{routes: map[string]func(mediaUpstreamCall) (int, string){
		"/backend-api/f/conversation": func(mediaUpstreamCall) (int, string) {
			return 200, "data: " + `{"conversation_id":"conv-tts","message":{"id":"msg-tts","author":{"role":"assistant"},"content":{"parts":["hello there"]}}}` + "\n\ndata: [DONE]\n\n"
		},
		"/backend-api/synthesize": func(mediaUpstreamCall) (int, string) { return 200, "ID3audio" },
	}}
	e := newMediaExecutor(t, finalRuleConfig(), upstream)
	resp, err := e.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/tts-1", []byte(`{"model":"chatgpt-web/tts-1","input":"hello there","voice":"alloy","response_format":"mp3"}`)), mediaOpts(chatGPTWebSpeechSource, "/v1/audio/speech"))
	if err != nil {
		t.Fatal(err)
	}
	if string(resp.Payload) != "ID3audio" || resp.Headers.Get("Content-Type") != "audio/mpeg" {
		t.Fatalf("audio = %q type=%q", resp.Payload, resp.Headers.Get("Content-Type"))
	}
	body := upstream.find("/backend-api/f/conversation")[0].body
	if ojson.GetBytes(body, "payload-rule").String() != "final" || ojson.GetBytes(body, "messages.0.author.role").String() != "assistant" {
		t.Fatalf("speech conversation body = %s", body)
	}
	synth := upstream.find("/backend-api/synthesize")[0]
	query, _ := url.Parse(synth.url)
	if q := query.Query(); q.Get("message_id") != "msg-tts" || q.Get("conversation_id") != "conv-tts" || q.Get("voice") != "cove" || q.Get("format") != "mp3" {
		t.Fatalf("synthesize query = %s", synth.url)
	}
}

func multipartFields(t *testing.T, call mediaUpstreamCall) map[string]string {
	t.Helper()
	_, params, err := mime.ParseMediaType(call.header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	reader := multipart.NewReader(bytes.NewReader(call.body), params["boundary"])
	out := map[string]string{}
	for {
		part, errPart := reader.NextPart()
		if errors.Is(errPart, io.EOF) {
			return out
		}
		if errPart != nil {
			t.Fatal(errPart)
		}
		data, _ := io.ReadAll(part)
		out[part.FormName()] = string(data)
	}
}

func TestChatGPTWebTranscriptionAppliesPayloadRulesToFormFields(t *testing.T) {
	upstream := &mediaUpstream{routes: map[string]func(mediaUpstreamCall) (int, string){
		"/backend-api/transcribe": func(mediaUpstreamCall) (int, string) { return 200, `{"text":"bonjour"}` },
	}}
	cfg := &config.Config{Payload: config.PayloadConfig{
		Override: []config.PayloadRule{{Models: []config.PayloadModelRule{{Name: "*"}}, Params: map[string]any{"language": "fr"}}},
	}}
	e := newMediaExecutor(t, cfg, upstream)
	payload := `{"model":"chatgpt-web/whisper-1","language":"en","response_format":"verbose_json","file":{"data":"` + base64.StdEncoding.EncodeToString([]byte("RIFFaudio")) + `","filename":"a.wav","mime_type":"audio/wav"}}`
	resp, err := e.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/whisper-1", []byte(payload)), mediaOpts(chatGPTWebTranscriptionSource, "/v1/audio/transcriptions"))
	if err != nil {
		t.Fatal(err)
	}
	if ojson.GetBytes(resp.Payload, "text").String() != "bonjour" || ojson.GetBytes(resp.Payload, "task").String() != "transcribe" {
		t.Fatalf("response = %s", resp.Payload)
	}
	fields := multipartFields(t, upstream.find("/backend-api/transcribe")[0])
	if fields["language"] != "fr" || fields["file"] != "RIFFaudio" {
		t.Fatalf("form fields = %v, want payload rule language=fr and the audio", fields)
	}
}

func TestChatGPTWebTranslationTranscribesThenTranslates(t *testing.T) {
	upstream := &mediaUpstream{routes: map[string]func(mediaUpstreamCall) (int, string){
		"/backend-api/transcribe":     func(mediaUpstreamCall) (int, string) { return 200, `"bonjour"` },
		"/backend-api/f/conversation": func(mediaUpstreamCall) (int, string) { return 200, chatGPTWebTextSSE("hello", "m-1", "c-1") },
	}}
	e := newMediaExecutor(t, nil, upstream)
	payload := `{"model":"chatgpt-web/whisper-1","response_format":"text","file":{"data":"` + base64.StdEncoding.EncodeToString([]byte("audio")) + `","filename":"a.mp3"}}`
	resp, err := e.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/whisper-1", []byte(payload)), mediaOpts(chatGPTWebTranscriptionSource, "/v1/audio/translations"))
	if err != nil {
		t.Fatal(err)
	}
	if string(resp.Payload) != "hello" {
		t.Fatalf("translation = %q", resp.Payload)
	}
	body := upstream.find("/backend-api/f/conversation")[0].body
	if !strings.Contains(string(body), "bonjour") || !strings.Contains(string(body), "English") {
		t.Fatalf("translation turn = %s", body)
	}
}

func TestChatGPTWebFileUploadPinsOwnerAndAttachesToChat(t *testing.T) {
	routes := map[string]func(mediaUpstreamCall) (int, string){
		"/backend-api/f/conversation": func(mediaUpstreamCall) (int, string) { return 200, chatGPTWebTextSSE("it says hi", "m-1", "c-1") },
	}
	uploadRoutes(routes, "file-qa-1")
	upstream := &mediaUpstream{routes: routes}
	e := newMediaExecutor(t, finalRuleConfig(), upstream)
	payload := `{"model":"chatgpt-web/auto","filename":"notes.txt","purpose":"user_data","mime_type":"text/plain","data":"` + base64.StdEncoding.EncodeToString([]byte("hi")) + `"}`
	resp, err := e.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/auto", []byte(payload)), mediaOpts(chatGPTWebFileSource, "/v1/files"))
	if err != nil {
		t.Fatal(err)
	}
	if ojson.GetBytes(resp.Payload, "id").String() != "file-qa-1" || ojson.GetBytes(resp.Payload, "object").String() != "file" || ojson.GetBytes(resp.Payload, "bytes").Int() != 2 {
		t.Fatalf("file object = %s", resp.Payload)
	}
	if ojson.GetBytes(upstream.find("POST https://chatgpt.com/backend-api/files")[0].body, "payload-rule").String() != "final" {
		t.Fatal("upload create payload skipped the payload barrier")
	}
	stored, ok, _ := clientchatgptweb.DefaultFileStore.Get(context.Background(), "file-qa-1")
	if !ok || stored.AuthID != "auth-a" {
		t.Fatalf("stored owner = %+v ok=%v", stored, ok)
	}

	chat := []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":[{"type":"text","text":"what does it say?"},{"type":"file","file":{"file_id":"file-qa-1"}}]}]}`)
	chatOpts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI}
	resp, err = e.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", chat), chatOpts)
	if err != nil {
		t.Fatal(err)
	}
	if ojson.GetBytes(resp.Payload, "choices.0.message.content").String() != "it says hi" {
		t.Fatalf("chat = %s", resp.Payload)
	}
	body := upstream.find("/backend-api/f/conversation")[0].body
	if ojson.GetBytes(body, "messages.0.metadata.attachments.0.id").String() != "file-qa-1" || ojson.GetBytes(body, "messages.0.metadata.attachments.0.library_file_id").String() != "lib-file-qa-1" {
		t.Fatalf("chat message lacks the attachment: %s", body)
	}

	other := chatGPTWebTestAuth()
	other.ID = "auth-b"
	_, err = e.Execute(context.Background(), other, chatGPTWebExecutorRequest("chatgpt-web/gpt-5", chat), chatOpts)
	if chatGPTWebErrorStatus(err) != http.StatusConflict || !strings.Contains(err.Error(), "file_owner_mismatch") {
		t.Fatalf("other auth err = %v, want 409 file_owner_mismatch", err)
	}
	missing := []byte(`{"model":"chatgpt-web/gpt-5","input":[{"role":"user","content":[{"type":"input_file","file_id":"file-unknown"}]}]}`)
	_, err = e.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", missing), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse})
	if chatGPTWebErrorStatus(err) != http.StatusNotFound || !strings.Contains(err.Error(), "file_not_found") {
		t.Fatalf("unknown file err = %v, want 404 file_not_found", err)
	}
}

func TestChatGPTWebMediaErrorMapping(t *testing.T) {
	create := 0
	routes := map[string]func(mediaUpstreamCall) (int, string){
		"POST https://chatgpt.com/backend-api/files": func(mediaUpstreamCall) (int, string) {
			create++
			if create == 1 {
				return 401, `{"detail":"expired"}`
			}
			return 429, `{"detail":"slow down"}`
		},
	}
	upstream := &mediaUpstream{routes: routes}
	e := newMediaExecutor(t, nil, upstream)
	renewals := 0
	e.renew = func(_ context.Context, record *cliproxyauth.Auth, _ authchatgptweb.BrowserFunc, _ time.Time) (*cliproxyauth.Auth, error) {
		renewals++
		return record.Clone(), nil
	}
	payload := `{"filename":"a.txt","data":"` + base64.StdEncoding.EncodeToString([]byte("x")) + `"}`
	_, err := e.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/auto", []byte(payload)), mediaOpts(chatGPTWebFileSource, "/v1/files"))
	if renewals != 1 || create != 2 {
		t.Fatalf("renewals=%d creates=%d, want one renewal then one retry", renewals, create)
	}
	if chatGPTWebErrorStatus(err) != http.StatusTooManyRequests {
		t.Fatalf("err = %v, want upstream 429 kept for cooldown", err)
	}

	anonymous := &cliproxyauth.Auth{ID: "anon", Provider: authchatgptweb.Provider, Metadata: map[string]any{"auth_method": authchatgptweb.MethodAnonymous, "device_id": "d"}}
	_, err = e.Execute(context.Background(), anonymous, chatGPTWebExecutorRequest("chatgpt-web/auto", []byte(payload)), mediaOpts(chatGPTWebFileSource, "/v1/files"))
	if chatGPTWebErrorStatus(err) != http.StatusForbidden {
		t.Fatalf("anonymous err = %v, want 403", err)
	}
	_, err = e.ExecuteStream(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-image-2", []byte(`{"prompt":"x"}`)), mediaOpts(chatGPTWebImageSource, "/v1/images/generations"))
	if chatGPTWebErrorStatus(err) != http.StatusBadRequest {
		t.Fatalf("stream err = %v, want 400", err)
	}
}

func TestChatGPTWebAnswerSkipsToolMessages(t *testing.T) {
	sse := "data: " + `{"conversation_id":"c-1","message":{"id":"m-tool","author":{"role":"tool"},"recipient":"all","content":{"content_type":"text","parts":["[L1] file contents"]}}}` + "\n\n" +
		"data: " + `{"conversation_id":"c-1","message":{"id":"m-answer","author":{"role":"assistant"},"recipient":"all","content":{"content_type":"text","parts":["BLUE HERON"]},"end_turn":true}}` + "\n\ndata: [DONE]\n\n"
	upstream := &mediaUpstream{routes: map[string]func(mediaUpstreamCall) (int, string){
		"/backend-api/f/conversation": func(mediaUpstreamCall) (int, string) { return 200, sse },
	}}
	e := newMediaExecutor(t, nil, upstream)
	resp, err := e.Execute(context.Background(), chatGPTWebTestAuth(), chatGPTWebExecutorRequest("chatgpt-web/gpt-5", []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":"codename?"}]}`)), cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if err != nil {
		t.Fatal(err)
	}
	if got := ojson.GetBytes(resp.Payload, "choices.0.message.content").String(); got != "BLUE HERON" {
		t.Fatalf("answer = %q, want only the assistant text", got)
	}
}
