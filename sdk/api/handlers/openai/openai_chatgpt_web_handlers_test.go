package openai

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	clientchatgptweb "github.com/Anony68/PhoenixProxyAPI/internal/client/chatgptweb"
	"github.com/Anony68/PhoenixProxyAPI/internal/registry"
	apihandlers "github.com/Anony68/PhoenixProxyAPI/sdk/api/handlers"
	coreauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	coreexecutor "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/executor"
	sdkconfig "github.com/Anony68/PhoenixProxyAPI/sdk/config"
	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
)

type chatGPTWebCall struct {
	auth, model, source, path string
	payload                   []byte
}

type chatGPTWebCaptureExecutor struct {
	mu    sync.Mutex
	calls []chatGPTWebCall
}

func (e *chatGPTWebCaptureExecutor) Identifier() string { return "chatgpt-web" }

func (e *chatGPTWebCaptureExecutor) Execute(_ context.Context, auth *coreauth.Auth, req coreexecutor.Request, opts coreexecutor.Options) (coreexecutor.Response, error) {
	path, _ := opts.Metadata[coreexecutor.RequestPathMetadataKey].(string)
	e.mu.Lock()
	e.calls = append(e.calls, chatGPTWebCall{auth: auth.ID, model: req.Model, source: opts.SourceFormat.String(), path: path, payload: bytes.Clone(req.Payload)})
	e.mu.Unlock()
	if opts.SourceFormat.String() == "openai-speech" {
		return coreexecutor.Response{Payload: []byte("audio")}, nil
	}
	return coreexecutor.Response{Payload: []byte(`{"ok":true}`)}, nil
}

func (e *chatGPTWebCaptureExecutor) ExecuteStream(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (*coreexecutor.StreamResult, error) {
	return nil, &coreauth.Error{Code: "not_implemented", Message: "stream"}
}
func (e *chatGPTWebCaptureExecutor) Refresh(_ context.Context, auth *coreauth.Auth) (*coreauth.Auth, error) {
	return auth, nil
}
func (e *chatGPTWebCaptureExecutor) CountTokens(context.Context, *coreauth.Auth, coreexecutor.Request, coreexecutor.Options) (coreexecutor.Response, error) {
	return coreexecutor.Response{}, nil
}
func (e *chatGPTWebCaptureExecutor) HttpRequest(context.Context, *coreauth.Auth, *http.Request) (*http.Response, error) {
	return nil, nil
}

func (e *chatGPTWebCaptureExecutor) last(t *testing.T) chatGPTWebCall {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.calls) == 0 {
		t.Fatal("executor was not called")
	}
	return e.calls[len(e.calls)-1]
}

func newChatGPTWebHandlerFixture(t *testing.T, authIDs ...string) (*OpenAIAPIHandler, *chatGPTWebCaptureExecutor, *coreauth.Manager) {
	t.Helper()
	executor := &chatGPTWebCaptureExecutor{}
	manager := coreauth.NewManager(nil, &coreauth.RoundRobinSelector{}, nil)
	manager.RegisterExecutor(executor)
	models := append(registry.GetChatGPTWebMediaModels(), &registry.ModelInfo{ID: "chatgpt-web/auto"}, &registry.ModelInfo{ID: "chatgpt-web/gpt-5"})
	for _, id := range authIDs {
		if _, err := manager.Register(context.Background(), &coreauth.Auth{ID: id, Provider: "chatgpt-web", Status: coreauth.StatusActive}); err != nil {
			t.Fatal(err)
		}
		registry.GetGlobalRegistry().RegisterClient(id, "chatgpt-web", models)
		manager.RefreshSchedulerEntry(id)
	}
	t.Cleanup(func() {
		for _, id := range authIDs {
			registry.GetGlobalRegistry().UnregisterClient(id)
		}
	})
	return NewOpenAIAPIHandler(apihandlers.NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, manager)), executor, manager
}

func serveChatGPTWeb(path string, handler gin.HandlerFunc, contentType string, body []byte) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST(path, handler)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)
	return resp
}

func multipartBody(t *testing.T, fields map[string]string, fileField, filename, fileType string, data []byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	for key, value := range fields {
		_ = writer.WriteField(key, value)
	}
	if fileField != "" {
		header := make(map[string][]string)
		header["Content-Disposition"] = []string{multipart.FileContentDisposition(fileField, filename)}
		header["Content-Type"] = []string{fileType}
		part, err := writer.CreatePart(header)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write(data)
	}
	_ = writer.Close()
	return buf.Bytes(), writer.FormDataContentType()
}

func TestChatGPTWebMediaRoutesReachExecutor(t *testing.T) {
	handler, executor, _ := newChatGPTWebHandlerFixture(t, "media-a")
	png := []byte("\x89PNG\r\n\x1a\nimage")

	resp := serveChatGPTWeb("/v1/images/generations", handler.ImagesGenerations, "application/json", []byte(`{"model":"chatgpt-web/dall-e-3","prompt":"cat"}`))
	if resp.Code != http.StatusOK || executor.last(t).source != "openai-image" || executor.last(t).model != "chatgpt-web/dall-e-3" {
		t.Fatalf("generations: %d %s %+v", resp.Code, resp.Body, executor.last(t))
	}

	body, contentType := multipartBody(t, map[string]string{"model": "chatgpt-web/gpt-image-2", "prompt": "blue", "n": "2"}, "image", "a.png", "image/png", png)
	resp = serveChatGPTWeb("/v1/images/edits", handler.ImagesEdits, contentType, body)
	call := executor.last(t)
	if resp.Code != http.StatusOK || call.path != "/v1/images/edits" || ojson.GetBytes(call.payload, "n").Int() != 2 || !strings.HasPrefix(ojson.GetBytes(call.payload, "images.0.image_url").String(), "data:image/png;base64,") {
		t.Fatalf("edits: %d %s payload=%s", resp.Code, resp.Body, call.payload)
	}

	body, contentType = multipartBody(t, map[string]string{"model": "chatgpt-web/dall-e-2"}, "image", "a.png", "image/png", png)
	resp = serveChatGPTWeb("/v1/images/variations", handler.ImagesVariations, contentType, body)
	if call = executor.last(t); resp.Code != http.StatusOK || call.path != "/v1/images/variations" || !ojson.GetBytes(call.payload, "images.0.image_url").Exists() {
		t.Fatalf("variations: %d %s payload=%s", resp.Code, resp.Body, call.payload)
	}
	body, contentType = multipartBody(t, map[string]string{"model": "gpt-image-2"}, "image", "a.png", "image/png", png)
	if resp = serveChatGPTWeb("/v1/images/variations", handler.ImagesVariations, contentType, body); resp.Code != http.StatusBadRequest {
		t.Fatalf("variations accepted a non chatgpt-web model: %d", resp.Code)
	}

	resp = serveChatGPTWeb("/v1/audio/speech", handler.AudioSpeech, "application/json", []byte(`{"model":"chatgpt-web/tts-1","input":"hi","response_format":"opus"}`))
	if resp.Code != http.StatusOK || resp.Body.String() != "audio" || resp.Header().Get("Content-Type") != "audio/ogg" || executor.last(t).source != "openai-speech" {
		t.Fatalf("speech: %d %q type=%q", resp.Code, resp.Body, resp.Header().Get("Content-Type"))
	}

	body, contentType = multipartBody(t, map[string]string{"model": "chatgpt-web/whisper-1", "language": "de"}, "file", "a.mp3", "audio/mpeg", []byte("ID3"))
	resp = serveChatGPTWeb("/v1/audio/transcriptions", handler.AudioTranscriptions, contentType, body)
	call = executor.last(t)
	if resp.Code != http.StatusOK || call.source != "openai-transcription" || ojson.GetBytes(call.payload, "language").String() != "de" || ojson.GetBytes(call.payload, "file.data").String() != base64.StdEncoding.EncodeToString([]byte("ID3")) {
		t.Fatalf("transcriptions: %d %s payload=%s", resp.Code, resp.Body, call.payload)
	}

	body, contentType = multipartBody(t, map[string]string{"purpose": "assistants"}, "file", "notes.txt", "text/plain", []byte("hello"))
	resp = serveChatGPTWeb("/v1/files", handler.Files, contentType, body)
	call = executor.last(t)
	if resp.Code != http.StatusOK || call.source != "openai-file" || call.model != "chatgpt-web/auto" || ojson.GetBytes(call.payload, "filename").String() != "notes.txt" || ojson.GetBytes(call.payload, "purpose").String() != "assistants" {
		t.Fatalf("files: %d %s payload=%s", resp.Code, resp.Body, call.payload)
	}
	body, contentType = multipartBody(t, map[string]string{"model": "gpt-4o"}, "file", "notes.txt", "text/plain", []byte("hello"))
	if resp = serveChatGPTWeb("/v1/files", handler.Files, contentType, body); resp.Code != http.StatusBadRequest {
		t.Fatalf("files accepted a non chatgpt-web model: %d", resp.Code)
	}
}

func TestChatGPTWebFileReferencePinsOwningAuth(t *testing.T) {
	handler, executor, manager := newChatGPTWebHandlerFixture(t, "pin-a", "pin-b")
	if err := clientchatgptweb.DefaultFileStore.Put(context.Background(), clientchatgptweb.UploadedFile{ID: "file-pin-b", AuthID: "pin-b"}); err != nil {
		t.Fatal(err)
	}
	chat := []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":[{"type":"text","text":"read"},{"type":"file","file":{"file_id":"file-pin-b"}}]}]}`)
	for i := 0; i < 4; i++ {
		resp := serveChatGPTWeb("/v1/chat/completions", handler.ChatCompletions, "application/json", chat)
		if resp.Code != http.StatusOK {
			t.Fatalf("chat: %d %s", resp.Code, resp.Body)
		}
		if got := executor.last(t).auth; got != "pin-b" {
			t.Fatalf("request %d ran on %s, want file owner pin-b", i, got)
		}
	}

	if err := clientchatgptweb.DefaultFileStore.Put(context.Background(), clientchatgptweb.UploadedFile{ID: "file-pin-a", AuthID: "pin-a"}); err != nil {
		t.Fatal(err)
	}
	mixed := []byte(`{"model":"chatgpt-web/gpt-5","messages":[{"role":"user","content":[{"type":"file","file":{"file_id":"file-pin-a"}},{"type":"file","file":{"file_id":"file-pin-b"}}]}]}`)
	if resp := serveChatGPTWeb("/v1/chat/completions", handler.ChatCompletions, "application/json", mixed); resp.Code != http.StatusBadRequest {
		t.Fatalf("mixed owners: %d %s", resp.Code, resp.Body)
	}

	record, _ := manager.GetByID("pin-b")
	record.Disabled = true
	if _, err := manager.Update(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	resp := serveChatGPTWeb("/v1/chat/completions", handler.ChatCompletions, "application/json", chat)
	if resp.Code != http.StatusServiceUnavailable || !strings.Contains(resp.Body.String(), "file-pin-b") {
		t.Fatalf("unavailable owner: %d %s", resp.Code, resp.Body)
	}
	if executor.last(t).auth == "pin-a" {
		t.Fatal("request moved to another credential after its file owner became unavailable")
	}
}
