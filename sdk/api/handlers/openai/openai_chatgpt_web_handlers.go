package openai

import (
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"

	clientchatgptweb "github.com/Anony68/PhoenixProxyAPI/internal/client/chatgptweb"
	"github.com/Anony68/PhoenixProxyAPI/internal/clienterror"
	internalconfig "github.com/Anony68/PhoenixProxyAPI/internal/config"
	"github.com/Anony68/PhoenixProxyAPI/sdk/api/handlers"
	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
)

// Handler types for the ChatGPT Web media endpoints. The executor dispatches on them.
const (
	chatGPTWebTranscriptionHandlerType = "openai-transcription"
	chatGPTWebFileHandlerType          = "openai-file"

	chatGPTWebPrefix                  = "chatgpt-web/"
	defaultChatGPTWebVariationModel   = chatGPTWebPrefix + "dall-e-2"
	defaultChatGPTWebTranscribeModel  = chatGPTWebPrefix + "whisper-1"
	defaultChatGPTWebFileModel        = chatGPTWebPrefix + "auto"
	maxChatGPTWebMultipartMemoryBytes = 32 << 20
)

func isChatGPTWebModel(model string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), chatGPTWebPrefix)
}

func isChatGPTWebImagesModel(model string) bool {
	if !isChatGPTWebModel(model) {
		return false
	}
	base := imagesModelBase(model)
	return strings.HasPrefix(base, "gpt-image") || strings.HasPrefix(base, "dall-e")
}

func writeChatGPTWebError(c *gin.Context, status int, message string) {
	c.JSON(status, handlers.ErrorResponse{Error: handlers.ErrorDetail{Message: message, Type: "invalid_request_error"}})
}

// readMultipartFile returns the bytes, name and content type of one uploaded form file.
func readMultipartFile(fileHeader *multipart.FileHeader) ([]byte, string, string, error) {
	f, err := fileHeader.Open()
	if err != nil {
		return nil, "", "", err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, "", "", err
	}
	contentType := strings.TrimSpace(fileHeader.Header.Get("Content-Type"))
	if contentType == "" || contentType == "application/octet-stream" {
		contentType = http.DetectContentType(data)
	}
	return data, fileHeader.Filename, contentType, nil
}

// imagesEditsChatGPTWeb converts a multipart edit into the JSON body the executor reads.
func (h *OpenAIAPIHandler) imagesEditsChatGPTWeb(c *gin.Context, imageModel, prompt string, images []string, stream bool) {
	doc := ojson.NewDocString(`{"model":"","prompt":"","images":[]}`)
	_ = doc.Set("model", imageModel)
	_ = doc.Set("prompt", prompt)
	for i, image := range images {
		_ = doc.Set(fmt.Sprintf("images.%d.image_url", i), image)
	}
	setChatGPTWebImageFormFields(c, doc)
	h.handleRoutedImages(c, doc.Bytes(), imageModel, stream)
}

func setChatGPTWebImageFormFields(c *gin.Context, doc *ojson.Doc) {
	if v := strings.TrimSpace(c.PostForm("response_format")); v != "" {
		_ = doc.Set("response_format", v)
	}
	if v := strings.TrimSpace(c.PostForm("size")); v != "" {
		_ = doc.Set("size", v)
	}
	if n := parseIntField(c.PostForm("n"), 0); n > 0 {
		_ = doc.Set("n", n)
	}
}

// ImagesVariations serves /v1/images/variations. Only ChatGPT Web image models support it.
func (h *OpenAIAPIHandler) ImagesVariations(c *gin.Context) {
	if cfg := h.CurrentConfig(); cfg != nil && cfg.DisableImageGeneration == internalconfig.DisableImageGenerationAll {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	contentType := strings.ToLower(strings.TrimSpace(c.GetHeader("Content-Type")))
	if strings.HasPrefix(contentType, "application/json") {
		raw, err := handlers.ReadRequestBody(c)
		if err != nil || !ojson.ValidBytes(raw) {
			writeChatGPTWebError(c, http.StatusBadRequest, "Invalid request: body must be valid JSON")
			return
		}
		model := strings.TrimSpace(ojson.GetBytes(raw, "model").String())
		if model == "" {
			model = defaultChatGPTWebVariationModel
		}
		if !isChatGPTWebImagesModel(model) {
			writeChatGPTWebError(c, http.StatusBadRequest, fmt.Sprintf("Model %s is not supported on /v1/images/variations. Use a chatgpt-web image model such as %s.", model, defaultChatGPTWebVariationModel))
			return
		}
		h.handleRoutedImages(c, buildOpenAICompatImagesJSONRequest(raw, model, false), model, ojson.GetBytes(raw, "stream").Bool())
		return
	}
	if _, err := c.MultipartForm(); err != nil {
		writeChatGPTWebError(c, clienterror.HTTPStatusFromErrorOr(err, http.StatusBadRequest), fmt.Sprintf("Invalid request: %v", err))
		return
	}
	model := strings.TrimSpace(c.PostForm("model"))
	if model == "" {
		model = defaultChatGPTWebVariationModel
	}
	if !isChatGPTWebImagesModel(model) {
		writeChatGPTWebError(c, http.StatusBadRequest, fmt.Sprintf("Model %s is not supported on /v1/images/variations. Use a chatgpt-web image model such as %s.", model, defaultChatGPTWebVariationModel))
		return
	}
	fileHeader, err := c.FormFile("image")
	if err != nil {
		writeChatGPTWebError(c, http.StatusBadRequest, "Invalid request: image is required")
		return
	}
	dataURL, err := multipartFileToDataURL(fileHeader)
	if err != nil {
		writeChatGPTWebError(c, http.StatusBadRequest, fmt.Sprintf("Invalid request: %v", err))
		return
	}
	doc := ojson.NewDocString(`{"model":"","images":[{"image_url":""}]}`)
	_ = doc.Set("model", model)
	_ = doc.Set("images.0.image_url", dataURL)
	setChatGPTWebImageFormFields(c, doc)
	h.handleRoutedImages(c, doc.Bytes(), model, parseBoolField(c.PostForm("stream"), false))
}

// handleChatGPTWebSpeech forwards an OpenAI speech body to the ChatGPT Web executor.
func (h *OpenAIAPIHandler) handleChatGPTWebSpeech(c *gin.Context, model string, raw []byte) {
	if !ojson.ValidBytes(raw) {
		writeSpeechError(c, http.StatusBadRequest, "body must be valid JSON")
		return
	}
	_, contentType := clientchatgptweb.TTSFormat(ojson.GetBytes(raw, "response_format").String())
	h.writeChatGPTWebMedia(c, xaiSpeechHandlerType, model, raw, contentType)
}

// AudioTranscriptions serves /v1/audio/transcriptions through ChatGPT Web dictation.
func (h *OpenAIAPIHandler) AudioTranscriptions(c *gin.Context) { h.handleChatGPTWebAudio(c) }

// AudioTranslations serves /v1/audio/translations: dictation followed by an English translation turn.
func (h *OpenAIAPIHandler) AudioTranslations(c *gin.Context) { h.handleChatGPTWebAudio(c) }

func (h *OpenAIAPIHandler) handleChatGPTWebAudio(c *gin.Context) {
	if err := c.Request.ParseMultipartForm(maxChatGPTWebMultipartMemoryBytes); err != nil {
		writeChatGPTWebError(c, clienterror.HTTPStatusFromErrorOr(err, http.StatusBadRequest), "Request must be multipart/form-data with a file field")
		return
	}
	model := strings.TrimSpace(c.PostForm("model"))
	if model == "" {
		model = defaultChatGPTWebTranscribeModel
	}
	if !isChatGPTWebModel(model) {
		writeChatGPTWebError(c, http.StatusBadRequest, fmt.Sprintf("Model %s is not supported on %s. Use %s.", model, c.FullPath(), defaultChatGPTWebTranscribeModel))
		return
	}
	fileHeader, err := c.FormFile("file")
	if err != nil {
		writeChatGPTWebError(c, http.StatusBadRequest, "Missing required multipart field: file")
		return
	}
	data, filename, mimeType, err := readMultipartFile(fileHeader)
	if err != nil || len(data) == 0 {
		writeChatGPTWebError(c, http.StatusBadRequest, "Uploaded audio file is empty or unreadable")
		return
	}
	doc := ojson.NewDocString(`{"model":"","file":{"data":"","filename":"","mime_type":""}}`)
	_ = doc.Set("model", model)
	_ = doc.Set("file.data", base64.StdEncoding.EncodeToString(data))
	_ = doc.Set("file.filename", filename)
	_ = doc.Set("file.mime_type", mimeType)
	for _, field := range []string{"language", "prompt", "response_format"} {
		if v := strings.TrimSpace(c.PostForm(field)); v != "" {
			_ = doc.Set(field, v)
		}
	}
	contentType := "application/json"
	if strings.EqualFold(strings.TrimSpace(c.PostForm("response_format")), "text") {
		contentType = "text/plain; charset=utf-8"
	}
	h.writeChatGPTWebMedia(c, chatGPTWebTranscriptionHandlerType, model, doc.Bytes(), contentType)
}

// Files serves POST /v1/files by uploading to the selected ChatGPT Web account. The file
// ID stays bound to that account: later requests that reference it are routed there.
func (h *OpenAIAPIHandler) Files(c *gin.Context) {
	if err := c.Request.ParseMultipartForm(maxChatGPTWebMultipartMemoryBytes); err != nil {
		writeChatGPTWebError(c, clienterror.HTTPStatusFromErrorOr(err, http.StatusBadRequest), "Request must be multipart/form-data with a file field")
		return
	}
	model := strings.TrimSpace(c.PostForm("model"))
	if model == "" {
		model = defaultChatGPTWebFileModel
	}
	if !isChatGPTWebModel(model) {
		writeChatGPTWebError(c, http.StatusBadRequest, fmt.Sprintf("Model %s is not supported on /v1/files. Only chatgpt-web models store files; default is %s.", model, defaultChatGPTWebFileModel))
		return
	}
	fileHeader, err := c.FormFile("file")
	if err != nil {
		writeChatGPTWebError(c, http.StatusBadRequest, "Missing required multipart field: file")
		return
	}
	data, filename, mimeType, err := readMultipartFile(fileHeader)
	if err != nil || len(data) == 0 {
		writeChatGPTWebError(c, http.StatusBadRequest, "Uploaded file is empty or unreadable")
		return
	}
	doc := ojson.NewDocString(`{"model":"","filename":"","purpose":"","mime_type":"","data":""}`)
	_ = doc.Set("model", model)
	_ = doc.Set("filename", filename)
	_ = doc.Set("purpose", strings.TrimSpace(c.PostForm("purpose")))
	_ = doc.Set("mime_type", mimeType)
	_ = doc.Set("data", base64.StdEncoding.EncodeToString(data))
	h.writeChatGPTWebMedia(c, chatGPTWebFileHandlerType, model, doc.Bytes(), "application/json")
}

// writeChatGPTWebMedia runs one non-streaming media request. Binary bodies get no keep-alive
// bytes because those would corrupt the audio.
func (h *OpenAIAPIHandler) writeChatGPTWebMedia(c *gin.Context, handlerType, model string, payload []byte, contentType string) {
	cliCtx, cliCancel := h.GetContextWithCancel(h, c, context.Background())
	resp, upstreamHeaders, errMsg := h.ExecuteWithAuthManager(cliCtx, handlerType, model, payload, "")
	if errMsg != nil {
		h.WriteErrorResponse(c, errMsg)
		cliCancel(errMsg.Error)
		return
	}
	c.Header("Content-Type", contentType)
	handlers.WriteUpstreamHeaders(c.Writer.Header(), upstreamHeaders)
	c.Writer.Header().Del("Content-Length")
	c.Status(http.StatusOK)
	_, _ = c.Writer.Write(resp)
	cliCancel(nil)
}
