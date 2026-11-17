package chatgptweb

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Anony68/PhoenixProxyAPI/internal/kvstore"
	"github.com/MoeForge/moego/ojson"
)

type mediaFakeCall struct {
	method string
	url    string
	header http.Header
	body   []byte
}

// mediaFakeClient answers with the longest matching URL substring; unmatched URLs return 404.
type mediaFakeClient struct {
	mu     sync.Mutex
	calls  []mediaFakeCall
	routes map[string]func(body []byte) (int, string)
}

func (c *mediaFakeClient) Do(_ context.Context, method, rawURL string, header http.Header, body []byte) (*http.Response, error) {
	c.mu.Lock()
	c.calls = append(c.calls, mediaFakeCall{method: method, url: rawURL, header: header.Clone(), body: append([]byte(nil), body...)})
	c.mu.Unlock()
	best := ""
	for key := range c.routes {
		if strings.Contains(rawURL, key) && len(key) > len(best) {
			best = key
		}
	}
	if best != "" {
		status, out := c.routes[best](body)
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(out))}, nil
	}
	return &http.Response{StatusCode: http.StatusNotFound, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
}
func (c *mediaFakeClient) Cookies(string) []*http.Cookie     { return nil }
func (c *mediaFakeClient) SetCookies(string, []*http.Cookie) {}
func (c *mediaFakeClient) SetProxy(string) error             { return nil }

func TestUploadFileRunsThreeStepsAndKeepsTokenOffBlobStore(t *testing.T) {
	client := &mediaFakeClient{routes: map[string]func([]byte) (int, string){
		"/backend-api/files/file-1/uploaded": func([]byte) (int, string) { return 200, `{"library_file_id":"lib-1"}` },
		"/backend-api/files": func([]byte) (int, string) {
			return 200, `{"file_id":"file-1","upload_url":"https://blob.example/upload?sig=1"}`
		},
		"blob.example": func([]byte) (int, string) { return 201, `` },
	}}
	f := DescribeUpload("notes.txt", "text/plain", []byte("hello"))
	doc := FileUploadDocument(f)
	_ = doc.Set("payload-rule", "final")
	got, err := UploadFile(context.Background(), client, ConversationRequest{AccessToken: "token-a", DeviceID: "device-a"}, f, doc, []byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "file-1" || got.LibraryFileID != "lib-1" || got.MimeType != "text/plain" || got.Bytes != 5 {
		t.Fatalf("uploaded = %+v", got)
	}
	if len(client.calls) != 3 {
		t.Fatalf("calls = %d, want create, put, confirm", len(client.calls))
	}
	create, put := client.calls[0], client.calls[1]
	if ojson.GetBytes(create.body, "payload-rule").String() != "final" || ojson.GetBytes(create.body, "use_case").String() != "my_files" {
		t.Fatalf("create body ignored the final document: %s", create.body)
	}
	if create.header.Get("Authorization") != "Bearer token-a" {
		t.Fatal("create call lacks the account token")
	}
	if put.method != http.MethodPut || put.header.Get("Authorization") != "" || string(put.body) != "hello" {
		t.Fatalf("blob PUT = %s auth=%q body=%q", put.method, put.header.Get("Authorization"), put.body)
	}
}

func TestUploadFileBlobRejectionIsNotCredentialStatus(t *testing.T) {
	client := &mediaFakeClient{routes: map[string]func([]byte) (int, string){
		"/backend-api/files": func([]byte) (int, string) {
			return 200, `{"file_id":"file-1","upload_url":"https://blob.example/upload"}`
		},
		"blob.example": func([]byte) (int, string) { return 403, `denied` },
	}}
	f := DescribeUpload("a.txt", "text/plain", []byte("x"))
	_, err := UploadFile(context.Background(), client, ConversationRequest{AccessToken: "t"}, f, FileUploadDocument(f), []byte("x"))
	var status interface{ StatusCode() int }
	if !errors.As(err, &status) || status.StatusCode() != http.StatusBadGateway {
		t.Fatalf("err = %v, want 502 so the credential is not renewed", err)
	}
}

func TestFileStorePersistsOwnerInKV(t *testing.T) {
	bolt, err := kvstore.OpenBoltStore(filepath.Join(t.TempDir(), "kv.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bolt.Close() })
	kv := func() (kvstore.KVClient, bool, error) { return bolt, true, nil }
	if err = NewFileStore(kv).Put(context.Background(), UploadedFile{ID: "file-kv", AuthID: "auth-b", Filename: "a.png", MimeType: "image/png", Width: 4, Height: 3}); err != nil {
		t.Fatal(err)
	}
	// A new store instance models a restart: only kv.db holds the mapping.
	got, ok, err := NewFileStore(kv).Get(context.Background(), "file-kv")
	if err != nil || !ok {
		t.Fatalf("get after restart ok=%v err=%v", ok, err)
	}
	if got.AuthID != "auth-b" || got.Width != 4 || !got.IsImage() {
		t.Fatalf("restored = %+v", got)
	}
}

func TestImageScanSkipsInputFilesAndReadsPolicyErrors(t *testing.T) {
	sse := "data: " + `{"conversation_id":"conv-1","message":{"author":{"role":"user"},"content":{"parts":[{"content_type":"image_asset_pointer","asset_pointer":"file-service://file-input"}]}}}` + "\n\n" +
		"data: " + `{"v":{"message":{"author":{"role":"tool"},"content":{"content_type":"multimodal_text","parts":[{"asset_pointer":"sediment://file_out"}]}}}}` + "\n\n" +
		"data: [DONE]\n\n"
	scan := ImageScan{Exclude: map[string]bool{"file-input": true}}
	if err := scan.ScanSSE(strings.NewReader(sse)); err != nil {
		t.Fatal(err)
	}
	if scan.ConversationID != "conv-1" || len(scan.Results) != 1 || scan.Results[0].FileID != "file_out" {
		t.Fatalf("scan = %+v", scan)
	}
	policy := ImageScan{}
	policy.Scan(ojson.Parse(`{"mapping":{"x":{"message":{"content":{"type":"content_policy_violation","message":"blocked"}}}}}`))
	if policy.PolicyError != "blocked" {
		t.Fatalf("policy = %q", policy.PolicyError)
	}
}

func TestScanTTSPrefersMatchingAssistantMessage(t *testing.T) {
	sse := "data: " + `{"conversation_id":"conv-t","message":{"id":"m-other","author":{"role":"assistant"},"content":{"parts":["unrelated"]}}}` + "\n\n" +
		"data: " + `{"message":{"id":"m-echo","author":{"role":"assistant"},"content":{"parts":["read this aloud"]}}}` + "\n\n"
	id, conversation, err := ScanTTS(strings.NewReader(sse), "read this aloud")
	if err != nil || id != "m-echo" || conversation != "conv-t" {
		t.Fatalf("id=%q conversation=%q err=%v", id, conversation, err)
	}
}

func TestConvertChatAttachesUploadedFiles(t *testing.T) {
	if err := DefaultFileStore.Put(context.Background(), UploadedFile{ID: "file-conv-img", AuthID: "auth-a", Filename: "a.png", MimeType: "image/png", Bytes: 10, Width: 2, Height: 2}); err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"model":"gpt-5","messages":[{"role":"user","content":[{"type":"text","text":"describe"},{"type":"file","file":{"file_id":"file-conv-img"}}]}]}`)
	req, err := ConvertOpenAIChat(body, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Files) != 1 || req.Files[0].AuthID != "auth-a" {
		t.Fatalf("files = %+v", req.Files)
	}
	msg := req.Messages[len(req.Messages)-1]
	if msg.Content.ContentType != "multimodal_text" || len(msg.Content.Parts) != 2 || msg.Content.Parts[1] != "describe" {
		t.Fatalf("message = %+v", msg.Content)
	}
	attachments, _ := msg.Metadata["attachments"].([]any)
	if len(attachments) != 1 {
		t.Fatalf("attachments = %#v", msg.Metadata["attachments"])
	}

	responses := []byte(`{"model":"gpt-5","input":[{"role":"user","content":[{"type":"input_file","file_id":"file-missing"}]}]}`)
	_, err = ConvertOpenAIResponses(responses, false)
	var notFound *FileNotFoundError
	if !errors.As(err, &notFound) || notFound.ID != "file-missing" {
		t.Fatalf("err = %v, want FileNotFoundError", err)
	}
}
