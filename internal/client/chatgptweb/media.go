package chatgptweb

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"

	"github.com/MoeForge/moego/ojson"
)

// ImageResult is one generated image: a ChatGPT file ID or inline base64 data.
type ImageResult struct {
	FileID  string
	B64JSON string
}

// ImageScan collects image results, the conversation ID and visible text from SSE events
// or a conversation snapshot. Input file IDs are skipped so edits never return their source.
type ImageScan struct {
	Exclude        map[string]bool
	ConversationID string
	Results        []ImageResult
	PolicyError    string
	seen           map[string]bool
}

// ScanSSE reads every SSE data frame of body.
func (s *ImageScan) ScanSSE(body io.Reader) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(nil, 50<<20)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		data := bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
		if bytes.Equal(data, []byte("[DONE]")) {
			break
		}
		if ojson.ValidBytes(data) {
			s.Scan(ojson.ParseBytes(data))
		}
	}
	return scanner.Err()
}

// Scan walks one JSON value.
func (s *ImageScan) Scan(node ojson.Result) {
	if node.IsArray() {
		for _, item := range node.Array() {
			s.Scan(item)
		}
		return
	}
	if !node.IsObject() {
		if node.Type == ojson.String {
			s.addDataImage(node.String())
		}
		return
	}
	if s.ConversationID == "" {
		s.ConversationID = node.Get("conversation_id").String()
	}
	if typ := node.Get("type").String(); typ == "content_policy_violation" || typ == "content_policy_error" || strings.Contains(strings.ToLower(node.Get("code").String()), "content_policy") {
		s.PolicyError = firstNonEmpty(node.Get("message").String(), "Image generation was rejected by the upstream content policy.")
	}
	node.ForEach(func(key, value ojson.Result) bool {
		switch key.String() {
		case "asset_pointer", "assetPointer":
			if _, id, ok := strings.Cut(value.String(), "://"); ok {
				s.add(ImageResult{FileID: id})
			}
		case "file_id", "fileId":
			if id := value.String(); strings.HasPrefix(id, "file") {
				s.add(ImageResult{FileID: id})
			}
		default:
			s.Scan(value)
		}
		return true
	})
}

func (s *ImageScan) addDataImage(value string) {
	if !strings.HasPrefix(value, "data:image/") {
		return
	}
	if _, data, ok := strings.Cut(value, ","); ok && data != "" {
		s.add(ImageResult{B64JSON: data})
	}
}

func (s *ImageScan) add(result ImageResult) {
	key := result.FileID + result.B64JSON
	if key == "" || s.Exclude[result.FileID] {
		return
	}
	if s.seen == nil {
		s.seen = make(map[string]bool)
	}
	if s.seen[key] {
		return
	}
	s.seen[key] = true
	s.Results = append(s.Results, result)
}

// GetConversation fetches one conversation snapshot.
func GetConversation(ctx context.Context, client Client, req ConversationRequest, conversationID string) (ojson.Result, error) {
	apiURL, targetPath := sentinelURL(req, "/conversation/"+conversationID)
	body, status, err := doBackend(ctx, client, http.MethodGet, apiURL, APIHeaders(req, "application/json", "", targetPath), nil)
	if err != nil {
		return ojson.Result{}, err
	}
	if status != http.StatusOK {
		return ojson.Result{}, newStatusError(status, "chatgpt-web: get conversation failed: "+snippet(body, 300))
	}
	if !ojson.ValidBytes(body) {
		return ojson.Result{}, newStatusError(http.StatusBadGateway, "chatgpt-web: get conversation returned invalid JSON")
	}
	return ojson.ParseBytes(body), nil
}

// HideConversation removes a conversation from the account history. Errors are ignored
// because the result was already delivered.
func HideConversation(ctx context.Context, client Client, req ConversationRequest, conversationID string) {
	if conversationID == "" {
		return
	}
	apiURL, targetPath := sentinelURL(req, "/conversation/"+conversationID)
	_, _, _ = doBackend(ctx, client, http.MethodPatch, apiURL, APIHeaders(req, "*/*", "application/json", targetPath), []byte(`{"is_visible":false}`))
}

// ImageDownloadURL resolves a generated image file ID to its signed download URL.
func ImageDownloadURL(ctx context.Context, client Client, req ConversationRequest, fileID, conversationID string) (string, error) {
	paths := []string{"/files/" + fileID + "/download"}
	if conversationID != "" {
		// Newer image tools store sediment files that resolve through this route.
		paths = append(paths, "/files/download/"+fileID+"?conversation_id="+url.QueryEscape(conversationID)+"&inline=false")
	}
	var lastErr error
	for _, path := range paths {
		apiURL, targetPath := sentinelURL(req, path)
		body, status, err := doBackend(ctx, client, http.MethodGet, apiURL, APIHeaders(req, "*/*", "", targetPath), nil)
		if err != nil {
			lastErr = err
			continue
		}
		if status != http.StatusOK || !ojson.ValidBytes(body) {
			lastErr = newStatusError(status, "chatgpt-web: image download url failed: "+snippet(body, 300))
			continue
		}
		root := ojson.ParseBytes(body)
		if st := root.Get("status").String(); st != "" && st != "success" {
			lastErr = newStatusError(http.StatusBadGateway, "chatgpt-web: image download url is not ready")
			continue
		}
		if link := firstNonEmpty(root.Get("download_url").String(), root.Get("url").String()); link != "" {
			return link, nil
		}
		lastErr = newStatusError(http.StatusBadGateway, "chatgpt-web: image download url is missing")
	}
	return "", lastErr
}

// Download fetches a signed file URL. Credentials are sent only to chatgpt.com.
func Download(ctx context.Context, client Client, req ConversationRequest, rawURL, accept string) ([]byte, string, error) {
	header := make(http.Header)
	if parsed, err := url.Parse(rawURL); err == nil && (parsed.Host == "chatgpt.com" || strings.HasSuffix(parsed.Host, ".chatgpt.com")) {
		header = APIHeaders(req, accept, "", parsed.Path)
	} else {
		header.Set("Accept", accept)
		if req.UserAgent != "" {
			header.Set("User-Agent", req.UserAgent)
		}
	}
	response, err := client.Do(ctx, http.MethodGet, rawURL, header, nil)
	if err != nil {
		return nil, "", err
	}
	if response == nil || response.Body == nil {
		return nil, "", newStatusError(http.StatusBadGateway, "chatgpt-web: empty download response")
	}
	defer func() { _ = response.Body.Close() }()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, "", err
	}
	if response.StatusCode != http.StatusOK {
		return nil, "", newStatusError(response.StatusCode, "chatgpt-web: download failed: "+snippet(data, 300))
	}
	return data, response.Header.Get("Content-Type"), nil
}

// TTS voices and formats follow Aurora's OpenAI-to-ChatGPT mapping.
var (
	ttsVoices = map[string]string{
		"alloy": "cove", "ash": "fathom", "coral": "vale", "echo": "ember", "fable": "breeze",
		"onyx": "orbit", "nova": "maple", "sage": "glimmer", "shimmer": "juniper",
	}
	ttsFormats      = map[string]string{"mp3": "mp3", "opus": "opus", "aac": "aac", "flac": "aac", "wav": "aac", "pcm": "aac"}
	ttsContentTypes = map[string]string{"mp3": "audio/mpeg", "opus": "audio/ogg", "aac": "audio/aac"}
)

// TTSVoice maps an OpenAI voice to a ChatGPT voice. ChatGPT voice names pass through.
func TTSVoice(voice string) string {
	voice = strings.ToLower(strings.TrimSpace(voice))
	if mapped := ttsVoices[voice]; mapped != "" {
		return mapped
	}
	for _, native := range ttsVoices {
		if native == voice {
			return voice
		}
	}
	return "cove"
}

// TTSFormat maps an OpenAI response_format to a ChatGPT format and its content type.
func TTSFormat(format string) (string, string) {
	mapped := ttsFormats[strings.ToLower(strings.TrimSpace(format))]
	if mapped == "" {
		mapped = "aac"
	}
	return mapped, ttsContentTypes[mapped]
}

// Synthesize downloads the spoken audio of one conversation message.
func Synthesize(ctx context.Context, client Client, req ConversationRequest, messageID, conversationID, voice, format string) ([]byte, error) {
	params := url.Values{}
	params.Set("message_id", messageID)
	params.Set("conversation_id", conversationID)
	params.Set("voice", voice)
	params.Set("format", format)
	apiURL, _ := sentinelURL(req, "/synthesize?"+params.Encode())
	data, _, err := Download(ctx, client, req, apiURL, "audio/*,*/*")
	if err != nil {
		return nil, err
	}
	// Some upstream variants answer with a signed file URL instead of the audio.
	if ojson.ValidBytes(data) {
		root := ojson.ParseBytes(data)
		if link := firstNonEmpty(root.Get("download_url").String(), root.Get("url").String()); link != "" {
			data, _, err = Download(ctx, client, req, link, "audio/*,*/*")
		}
	}
	return data, err
}

// Transcribe posts audio to ChatGPT's dictation endpoint. fields are extra form values
// (for example language) taken from the payload after payload rules ran.
func Transcribe(ctx context.Context, client Client, req ConversationRequest, audio []byte, filename, mimeType string, fields map[string]string) (string, error) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	header := make(map[string][]string)
	header["Content-Disposition"] = []string{multipart.FileContentDisposition("file", filename)}
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	header["Content-Type"] = []string{mimeType}
	part, err := writer.CreatePart(header)
	if err != nil {
		return "", err
	}
	if _, err = part.Write(audio); err != nil {
		return "", err
	}
	for key, value := range fields {
		if strings.TrimSpace(value) == "" {
			continue
		}
		if err = writer.WriteField(key, value); err != nil {
			return "", err
		}
	}
	if err = writer.Close(); err != nil {
		return "", err
	}
	req = withConversationDefaults(req)
	apiURL, targetPath := sentinelURL(req, "/transcribe")
	body, status, err := doBackend(ctx, client, http.MethodPost, apiURL, APIHeaders(req, "application/json", writer.FormDataContentType(), targetPath), buf.Bytes())
	if err != nil {
		return "", err
	}
	if status < 200 || status >= 300 {
		return "", newStatusError(status, "chatgpt-web: transcribe failed: "+snippet(body, 300))
	}
	text := strings.TrimSpace(string(body))
	if ojson.ValidBytes(body) {
		if value := ojson.GetBytes(body, "text"); value.Exists() {
			return value.String(), nil
		}
	}
	return strings.Trim(text, `"'`), nil
}

// ScanTTS reads a conversation stream and returns the assistant message to synthesize and
// its conversation ID. It prefers the message whose text matches input, then the first
// assistant message.
func ScanTTS(body io.Reader, input string) (string, string, error) {
	var exact, first, conversationID string
	var walk func(node ojson.Result)
	walk = func(node ojson.Result) {
		if node.IsArray() {
			for _, item := range node.Array() {
				walk(item)
			}
			return
		}
		if !node.IsObject() {
			return
		}
		if conversationID == "" {
			conversationID = node.Get("conversation_id").String()
		}
		if id := node.Get("id").String(); id != "" && node.Get("author.role").String() == "assistant" {
			if first == "" {
				first = id
			}
			var text strings.Builder
			for _, part := range node.Get("content.parts").Array() {
				if part.Type == ojson.String {
					text.WriteString(part.String())
				}
			}
			if t := strings.TrimSpace(text.String()); exact == "" && t != "" && (strings.Contains(t, input) || strings.Contains(input, t)) {
				exact = id
			}
		}
		node.ForEach(func(_, value ojson.Result) bool {
			walk(value)
			return true
		})
	}
	scanner := bufio.NewScanner(body)
	scanner.Buffer(nil, 50<<20)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		data := bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
		if bytes.Equal(data, []byte("[DONE]")) {
			break
		}
		if ojson.ValidBytes(data) {
			walk(ojson.ParseBytes(data))
		}
	}
	return firstNonEmpty(exact, first), conversationID, scanner.Err()
}
