package chatgptweb

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"  // register GIF dimensions for uploads
	_ "image/jpeg" // register JPEG dimensions for uploads
	_ "image/png"  // register PNG dimensions for uploads
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/kvstore"
	"github.com/MoeForge/moego/ojson"
)

// UploadedFile is one file in ChatGPT's file service and the auth that uploaded it.
type UploadedFile struct {
	ID            string
	AuthID        string
	Filename      string
	MimeType      string
	Purpose       string
	Bytes         int64
	Width         int
	Height        int
	LibraryFileID string
	CreatedAt     int64
}

// IsImage reports whether ChatGPT treats the file as an image attachment.
func (f UploadedFile) IsImage() bool { return strings.HasPrefix(f.MimeType, "image/") }

// FileNotFoundError reports a referenced file ID without a stored owner.
type FileNotFoundError struct{ ID string }

func (e *FileNotFoundError) Error() string {
	return "chatgpt-web: file " + e.ID + " was not uploaded through this proxy"
}

// APIHeaders returns browser headers for one backend call made with req's identity.
func APIHeaders(req ConversationRequest, accept, contentType, targetPath string) http.Header {
	return BuildHeaders(HeaderState{
		ConversationID: req.ConversationID,
		DeviceID:       req.DeviceID,
		SessionID:      req.SessionID,
		UserAgent:      req.UserAgent,
		BuildID:        req.BuildID,
		AccessToken:    req.AccessToken,
		Anonymous:      req.Anonymous,
		PUID:           req.PUID,
		TeamAccountID:  req.TeamAccountID,
		ContentType:    contentType,
		Accept:         accept,
		TargetPath:     targetPath,
	})
}

// BackendURL returns the absolute URL and target path of a backend-api route.
func BackendURL(req ConversationRequest, path string) (string, string) { return sentinelURL(req, path) }

// DescribeUpload resolves the MIME type, file name and image size for an upload.
func DescribeUpload(filename, mimeHint string, data []byte) UploadedFile {
	mime, ext := resolveMime(data, mimeHint)
	filename = strings.TrimSpace(filename)
	if filename == "" {
		filename = fmt.Sprintf("file-%d%s", len(data), ext)
	}
	f := UploadedFile{Filename: filename, MimeType: mime, Bytes: int64(len(data))}
	if f.IsImage() {
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
			f.Width, f.Height = cfg.Width, cfg.Height
		}
	}
	return f
}

// FileUploadDocument builds the create-upload business payload. The executor applies
// payload rules to it before UploadFile sends it.
func FileUploadDocument(f UploadedFile) *ojson.Doc {
	useCase := "my_files"
	if f.IsImage() {
		useCase = "multimodal"
	}
	doc := ojson.NewDocString(`{}`)
	_ = doc.Set("file_name", f.Filename)
	_ = doc.Set("file_size", f.Bytes)
	_ = doc.Set("use_case", useCase)
	_ = doc.Set("mime_type", f.MimeType)
	_ = doc.Set("store_in_library", true)
	_ = doc.Set("library_persistence_mode", "opportunistic")
	if f.Width > 0 && f.Height > 0 {
		_ = doc.Set("width", f.Width)
		_ = doc.Set("height", f.Height)
	}
	return doc
}

// UploadFile runs ChatGPT's three-step upload: create, blob PUT, confirm.
// It returns f with the upstream file ID and library ID filled in.
func UploadFile(ctx context.Context, client Client, req ConversationRequest, f UploadedFile, createDoc *ojson.Doc, data []byte) (UploadedFile, error) {
	if client == nil {
		return f, errors.New("chatgpt-web: client is nil")
	}
	if len(data) == 0 {
		return f, newStatusError(http.StatusBadRequest, "chatgpt-web: empty file data")
	}
	req = withConversationDefaults(req)
	apiURL, targetPath := sentinelURL(req, "/files")
	body, status, err := doBackend(ctx, client, http.MethodPost, apiURL, APIHeaders(req, "application/json", "application/json", targetPath), createDoc.Bytes())
	if err != nil {
		return f, err
	}
	if status < 200 || status >= 300 {
		return f, newStatusError(status, "chatgpt-web: create file upload failed: "+snippet(body, 300))
	}
	fileID := strings.TrimSpace(ojson.GetBytes(body, "file_id").String())
	uploadURL := strings.TrimSpace(ojson.GetBytes(body, "upload_url").String())
	if fileID == "" || uploadURL == "" {
		return f, newStatusError(http.StatusBadGateway, "chatgpt-web: create file upload returned no file_id or upload_url")
	}

	put := make(http.Header)
	put.Set("Content-Type", f.MimeType)
	put.Set("X-Ms-Blob-Type", "BlockBlob")
	put.Set("X-Ms-Version", "2020-04-08")
	put.Set("Origin", "https://chatgpt.com")
	put.Set("Referer", "https://chatgpt.com/")
	put.Set("Accept", "application/json, text/plain, */*")
	if req.UserAgent != "" {
		put.Set("User-Agent", req.UserAgent)
	}
	body, status, err = doBackend(ctx, client, http.MethodPut, uploadURL, put, data)
	if err != nil {
		return f, err
	}
	if status < 200 || status >= 300 {
		// The blob store is not chatgpt.com; its rejection says nothing about the credential.
		return f, newStatusError(http.StatusBadGateway, fmt.Sprintf("chatgpt-web: upload file data failed with %d: %s", status, snippet(body, 300)))
	}

	confirmURL, confirmPath := sentinelURL(req, "/files/"+fileID+"/uploaded")
	body, status, err = doBackend(ctx, client, http.MethodPost, confirmURL, APIHeaders(req, "application/json", "application/json", confirmPath), []byte(`{}`))
	if err != nil {
		return f, err
	}
	if status < 200 || status >= 300 {
		return f, newStatusError(status, "chatgpt-web: confirm file upload failed: "+snippet(body, 300))
	}
	f.ID = fileID
	f.LibraryFileID = strings.TrimSpace(ojson.GetBytes(body, "library_file_id").String())
	return f, nil
}

// doBackend sends one request and reads the whole response body.
func doBackend(ctx context.Context, client Client, method, rawURL string, header http.Header, body []byte) ([]byte, int, error) {
	response, err := client.Do(ctx, method, rawURL, header, body)
	if err != nil {
		return nil, 0, err
	}
	if response == nil || response.Body == nil {
		return nil, 0, errors.New("chatgpt-web: empty upstream response")
	}
	defer func() { _ = response.Body.Close() }()
	data, err := io.ReadAll(response.Body)
	return data, response.StatusCode, err
}

func resolveMime(data []byte, mimeHint string) (string, string) {
	hint := strings.TrimSpace(mimeHint)
	if i := strings.Index(hint, ";"); i >= 0 {
		hint = strings.TrimSpace(hint[:i])
	}
	if hint != "" && hint != "application/octet-stream" {
		return hint, extFromMime(hint)
	}
	sniffed := http.DetectContentType(data)
	if i := strings.Index(sniffed, ";"); i >= 0 {
		sniffed = strings.TrimSpace(sniffed[:i])
	}
	return sniffed, extFromMime(sniffed)
}

func extFromMime(mime string) string {
	switch strings.ToLower(mime) {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "application/pdf":
		return ".pdf"
	case "text/plain":
		return ".txt"
	case "text/csv":
		return ".csv"
	case "application/json":
		return ".json"
	case "text/markdown":
		return ".md"
	default:
		return ""
	}
}

const (
	fileStoreKeyPrefix = "chatgpt-web:file:"
	// fileStoreTTL bounds the persistent map. ChatGPT keeps library files longer, but a
	// reference after 30 days must be re-uploaded.
	fileStoreTTL = 30 * 24 * time.Hour
)

// DefaultFileStore maps uploaded file IDs to their owning auth for request pinning.
var DefaultFileStore = NewFileStore(kvstore.CurrentKVClient)

// FileStore keeps the file-to-auth map in the active KV store (kv.db or Home KV) and in
// process memory. Without a KV store it is memory-only and does not survive a restart.
type FileStore struct {
	mu  sync.Mutex
	mem map[string]UploadedFile
	kv  func() (kvstore.KVClient, bool, error)
}

// NewFileStore creates a store backed by kv. A nil kv keeps the store in memory.
func NewFileStore(kv func() (kvstore.KVClient, bool, error)) *FileStore {
	return &FileStore{mem: make(map[string]UploadedFile), kv: kv}
}

// Put stores f under f.ID.
func (s *FileStore) Put(ctx context.Context, f UploadedFile) error {
	if s == nil || strings.TrimSpace(f.ID) == "" {
		return errors.New("chatgpt-web: file id is empty")
	}
	s.mu.Lock()
	// shortcut: the in-memory copy is unbounded; it holds a few hundred bytes per upload.
	s.mem[f.ID] = f
	s.mu.Unlock()
	client, ok, err := s.client()
	if err != nil || !ok {
		return err
	}
	doc := ojson.NewDocString(`{}`)
	_ = doc.Set("id", f.ID)
	_ = doc.Set("auth_id", f.AuthID)
	_ = doc.Set("filename", f.Filename)
	_ = doc.Set("mime_type", f.MimeType)
	_ = doc.Set("purpose", f.Purpose)
	_ = doc.Set("bytes", f.Bytes)
	_ = doc.Set("width", f.Width)
	_ = doc.Set("height", f.Height)
	_ = doc.Set("library_file_id", f.LibraryFileID)
	_ = doc.Set("created_at", f.CreatedAt)
	written, err := client.KVSet(ctx, fileStoreKeyPrefix+f.ID, doc.Bytes(), kvstore.KVSetOptions{EX: fileStoreTTL})
	if err != nil {
		return fmt.Errorf("chatgpt-web: store file owner: %w", err)
	}
	if !written {
		return errors.New("chatgpt-web: store file owner: kv store unavailable")
	}
	return nil
}

// Get returns the stored file for id.
func (s *FileStore) Get(ctx context.Context, id string) (UploadedFile, bool, error) {
	id = strings.TrimSpace(id)
	if s == nil || id == "" {
		return UploadedFile{}, false, nil
	}
	s.mu.Lock()
	f, ok := s.mem[id]
	s.mu.Unlock()
	if ok {
		return f, true, nil
	}
	client, kvMode, err := s.client()
	if err != nil || !kvMode {
		return UploadedFile{}, false, err
	}
	raw, found, err := client.KVGet(ctx, fileStoreKeyPrefix+id)
	if err != nil || !found || !ojson.ValidBytes(raw) {
		return UploadedFile{}, false, err
	}
	root := ojson.ParseBytes(raw)
	f = UploadedFile{
		ID:            root.Get("id").String(),
		AuthID:        root.Get("auth_id").String(),
		Filename:      root.Get("filename").String(),
		MimeType:      root.Get("mime_type").String(),
		Purpose:       root.Get("purpose").String(),
		Bytes:         root.Get("bytes").Int(),
		Width:         int(root.Get("width").Int()),
		Height:        int(root.Get("height").Int()),
		LibraryFileID: root.Get("library_file_id").String(),
		CreatedAt:     root.Get("created_at").Int(),
	}
	s.mu.Lock()
	s.mem[id] = f
	s.mu.Unlock()
	return f, true, nil
}

func (s *FileStore) client() (kvstore.KVClient, bool, error) {
	if s.kv == nil {
		return nil, false, nil
	}
	client, ok, err := s.kv()
	if ok && err == nil && client == nil {
		return nil, false, nil
	}
	return client, ok, err
}

// FileAttachmentParts builds the message parts and attachment metadata ChatGPT expects
// for files: image pointers first, then the text.
func FileAttachmentParts(text string, files []UploadedFile) ([]any, []any) {
	parts := make([]any, 0, len(files)+1)
	attachments := make([]any, 0, len(files))
	for _, f := range files {
		if f.IsImage() {
			part := map[string]any{"content_type": "image_asset_pointer", "asset_pointer": "file-service://" + f.ID}
			if f.Bytes > 0 {
				part["size_bytes"] = f.Bytes
			}
			if f.Width > 0 && f.Height > 0 {
				part["width"], part["height"] = f.Width, f.Height
			}
			parts = append(parts, part)
		}
		attachment := map[string]any{
			"id": f.ID, "size": f.Bytes, "name": f.Filename,
			"mime_type": f.MimeType, "mimeType": f.MimeType,
			"source": "library", "is_big_paste": false,
		}
		if f.Width > 0 && f.Height > 0 {
			attachment["width"], attachment["height"] = f.Width, f.Height
		}
		if f.LibraryFileID != "" {
			attachment["library_file_id"] = f.LibraryFileID
		}
		attachments = append(attachments, attachment)
	}
	if text != "" || len(parts) == 0 {
		parts = append(parts, text)
	}
	return parts, attachments
}

// NewFileMessage builds one multimodal message that references uploaded files.
func NewFileMessage(role, text string, files []UploadedFile, systemHints []string) ConversationMessage {
	parts, attachments := FileAttachmentParts(text, files)
	msg := newTextMessage(role, "", nil)
	msg.Content.Parts = parts
	if _, onlyText := parts[0].(string); len(parts) > 1 || !onlyText {
		msg.Content.ContentType = "multimodal_text"
	}
	msg.Metadata = map[string]any{
		"attachments":                  attachments,
		"developer_mode_connector_ids": []any{},
		"selected_sources":             []any{},
		"selected_github_repos":        []any{},
		"selected_all_github_repos":    false,
		"serialization_metadata":       map[string]any{"custom_symbol_offsets": []any{}},
	}
	if len(systemHints) > 0 {
		msg.Metadata["system_hints"] = append([]string(nil), systemHints...)
	}
	return msg
}
