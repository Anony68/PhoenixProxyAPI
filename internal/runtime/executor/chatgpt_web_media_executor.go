package executor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	authchatgptweb "github.com/Anony68/PhoenixProxyAPI/internal/auth/chatgptweb"
	clientchatgptweb "github.com/Anony68/PhoenixProxyAPI/internal/client/chatgptweb"
	"github.com/Anony68/PhoenixProxyAPI/internal/runtime/executor/helps"
	"github.com/Anony68/PhoenixProxyAPI/internal/thinking"
	cliproxyauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/executor"
	sdktranslator "github.com/Anony68/PhoenixProxyAPI/sdk/translator"
	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/ojson"
	"github.com/google/uuid"
)

// Source formats the OpenAI media handlers use to reach the ChatGPT Web executor.
const (
	chatGPTWebImageSource         = "openai-image"
	chatGPTWebSpeechSource        = "openai-speech"
	chatGPTWebTranscriptionSource = "openai-transcription"
	chatGPTWebFileSource          = "openai-file"

	chatGPTWebImageHint          = "picture_v2"
	chatGPTWebImagePollAttempts  = 45
	chatGPTWebMaxImagesPerCall   = 4
	chatGPTWebVariationPrompt    = "Create a variation of this image. Keep the subject, composition and style, and change the details."
	chatGPTWebTranslationPrompt  = "Translate the user's text into English. Reply with the translation only, without quotes or notes."
	chatGPTWebDefaultFilePurpose = "user_data"
)

// chatGPTWebImagePollDelay spaces conversation polls while an image is still rendering.
var chatGPTWebImagePollDelay = 2 * time.Second

func chatGPTWebMediaSource(opts cliproxyexecutor.Options) string {
	switch source := opts.SourceFormat.String(); source {
	case chatGPTWebImageSource, chatGPTWebSpeechSource, chatGPTWebTranscriptionSource, chatGPTWebFileSource:
		return source
	default:
		return ""
	}
}

func chatGPTWebInvalidRequest(status int, code, param, message string) statusErr {
	doc := ojson.NewDocString(`{"error":{"message":"","type":"invalid_request_error"}}`)
	_ = doc.Set("error.message", message)
	if code != "" {
		_ = doc.Set("error.code", code)
	}
	if param != "" {
		_ = doc.Set("error.param", param)
	}
	return statusErr{code: status, msg: doc.String()}
}

// chatGPTWebUpstreamError keeps the upstream status so the conductor can cool down or fail over.
func chatGPTWebUpstreamError(err error) error {
	var se statusErr
	if err == nil || errors.As(err, &se) {
		return err
	}
	status := chatGPTWebErrorStatus(err)
	if status == 0 {
		return err
	}
	return statusErr{code: status, msg: err.Error(), credentialScoped: status == http.StatusUnauthorized || status == http.StatusForbidden}
}

func (e *ChatGPTWebExecutor) executeMedia(ctx context.Context, record *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, source string) (resp cliproxyexecutor.Response, err error) {
	reporter := helps.NewExecutorUsageReporter(ctx, e, req.Model, record)
	defer reporter.TrackFailure(ctx, &err)
	if record == nil {
		return resp, statusErr{code: http.StatusUnauthorized, msg: "chatgpt-web auth is required", credentialScoped: true}
	}
	credential, err := authchatgptweb.CredentialFromAuth(record)
	if err != nil {
		return resp, err
	}
	if credential.AuthMethod == authchatgptweb.MethodAnonymous {
		return resp, statusErr{code: http.StatusForbidden, msg: "chatgpt-web media and file endpoints require a logged-in account", credentialScoped: true}
	}
	if !ojson.ValidBytes(req.Payload) {
		return resp, chatGPTWebInvalidRequest(http.StatusBadRequest, "", "", "request body must be valid JSON")
	}
	doc := ojson.ParseBytes(req.Payload)
	switch source {
	case chatGPTWebImageSource:
		resp, err = e.executeImages(ctx, record, req, opts, doc)
	case chatGPTWebSpeechSource:
		resp, err = e.executeSpeech(ctx, record, req, opts, doc)
	case chatGPTWebTranscriptionSource:
		resp, err = e.executeTranscription(ctx, record, req, opts, doc)
	default:
		resp, err = e.executeFileUpload(ctx, record, req, opts, doc)
	}
	if err != nil {
		return resp, chatGPTWebUpstreamError(err)
	}
	reporter.Publish(ctx, helps.ParseOpenAIUsage(resp.Payload))
	return resp, nil
}

// mediaPlan carries the fields openTurn and the payload barrier need for a media turn.
func chatGPTWebMediaPlan(req cliproxyexecutor.Request, opts cliproxyexecutor.Options, source string) *chatGPTWebRequestPlan {
	original := req.Payload
	if len(opts.OriginalRequest) > 0 {
		original = opts.OriginalRequest
	}
	upstreamModel := strings.TrimPrefix(thinking.ParseSuffix(req.Model).ModelName, authchatgptweb.Provider+"/")
	return &chatGPTWebRequestPlan{
		original:       bytes.Clone(original),
		upstreamModel:  upstreamModel,
		publicModel:    req.Model,
		protocol:       sdktranslator.FromString(source),
		responseFormat: sdktranslator.FromString(source),
	}
}

// applyMediaPayloadConfig runs the payload rules as the final barrier on a media business payload.
func (e *ChatGPTWebExecutor) applyMediaPayloadConfig(plan *chatGPTWebRequestPlan, opts cliproxyexecutor.Options, doc *ojson.Doc) {
	helps.ApplyPayloadConfigWithRequestForExecutorDoc(e.cfg, e.Identifier(), plan.upstreamModel, plan.protocol.String(), opts.SourceFormat.String(), "", doc, plan.original, helps.PayloadRequestedModel(opts, plan.publicModel), helps.PayloadRequestPath(opts), opts.Headers)
}

// withRenewal runs call with the auth's client and identity. After a 401 or 403 from
// chatgpt.com it renews the credential once and runs call again on a fresh client.
func (e *ChatGPTWebExecutor) withRenewal(ctx context.Context, record *cliproxyauth.Auth, opts cliproxyexecutor.Options, call func(clientchatgptweb.Client, clientchatgptweb.ConversationRequest) error) (*cliproxyauth.Auth, error) {
	current := record
	for attempt := 0; attempt < 2; attempt++ {
		rt, err := authchatgptweb.RuntimeFor(current)
		if err != nil {
			return current, err
		}
		identity, err := e.requestWithRuntime(current, clientchatgptweb.ConversationRequest{}, opts, rt)
		if err != nil {
			return current, err
		}
		client, err := e.newClient(rt)
		if err != nil {
			return current, err
		}
		err = call(client, identity)
		status := chatGPTWebErrorStatus(err)
		if err != nil && attempt == 0 && (status == http.StatusUnauthorized || status == http.StatusForbidden) {
			updated, errRenew := e.renewRejected(ctx, current, opts, status)
			if errRenew != nil {
				return current, errRenew
			}
			current = updated
			continue
		}
		return current, chatGPTWebUpstreamError(err)
	}
	return current, fmt.Errorf("chatgpt-web: unreachable renewal state")
}

// chatGPTWebImageInput is one input image: an uploaded file ID or inline bytes.
type chatGPTWebImageInput struct {
	fileID   string
	data     []byte
	mimeType string
}

func chatGPTWebImageInputs(doc ojson.Result) ([]chatGPTWebImageInput, error) {
	var out []chatGPTWebImageInput
	var add func(value ojson.Result) error
	add = func(value ojson.Result) error {
		switch {
		case value.IsArray():
			for _, item := range value.Array() {
				if err := add(item); err != nil {
					return err
				}
			}
		case value.IsObject():
			if id := value.Get("file_id").String(); id != "" {
				out = append(out, chatGPTWebImageInput{fileID: id})
				return nil
			}
			for _, key := range []string{"image_url.url", "image_url", "url", "b64_json", "base64"} {
				if v := value.Get(key); v.Type == ojson.String && v.String() != "" {
					return add(v)
				}
			}
		case value.Type == ojson.String:
			raw := strings.TrimSpace(value.String())
			if raw == "" {
				return nil
			}
			if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
				return errors.New("image URLs are not fetched; send a data URL, base64 data or an uploaded file_id")
			}
			mimeType := ""
			if strings.HasPrefix(raw, "data:") {
				header, payload, ok := strings.Cut(raw, ",")
				if !ok {
					return errors.New("invalid image data URL")
				}
				mimeType, _, _ = strings.Cut(strings.TrimPrefix(header, "data:"), ";")
				raw = payload
			}
			data, err := base64.StdEncoding.DecodeString(raw)
			if err != nil {
				if data, err = base64.RawStdEncoding.DecodeString(raw); err != nil {
					return errors.New("invalid base64 image data")
				}
			}
			out = append(out, chatGPTWebImageInput{data: data, mimeType: mimeType})
		}
		return nil
	}
	for _, key := range []string{"images", "image", "image_url"} {
		if err := add(doc.Get(key)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (e *ChatGPTWebExecutor) executeImages(ctx context.Context, record *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, doc ojson.Result) (cliproxyexecutor.Response, error) {
	path := helps.PayloadRequestPath(opts)
	variation := strings.HasSuffix(path, "/images/variations")
	edit := variation || strings.HasSuffix(path, "/images/edits")
	prompt := strings.TrimSpace(doc.Get("prompt").String())
	if prompt == "" && variation {
		prompt = chatGPTWebVariationPrompt
	}
	if prompt == "" {
		return cliproxyexecutor.Response{}, chatGPTWebInvalidRequest(http.StatusBadRequest, "missing_required_parameter", "prompt", "prompt is required")
	}
	n := int(doc.Get("n").Int())
	if n <= 0 {
		n = 1
	}
	if n > chatGPTWebMaxImagesPerCall {
		return cliproxyexecutor.Response{}, chatGPTWebInvalidRequest(http.StatusBadRequest, "invalid_value", "n", fmt.Sprintf("chatgpt-web generates at most %d images per request", chatGPTWebMaxImagesPerCall))
	}
	urlFormat := strings.EqualFold(strings.TrimSpace(doc.Get("response_format").String()), "url")
	inputs, err := chatGPTWebImageInputs(doc)
	if err != nil {
		return cliproxyexecutor.Response{}, chatGPTWebInvalidRequest(http.StatusBadRequest, "invalid_image", "image", err.Error())
	}
	if edit && len(inputs) == 0 {
		return cliproxyexecutor.Response{}, chatGPTWebInvalidRequest(http.StatusBadRequest, "missing_required_parameter", "image", "image is required")
	}
	plan := chatGPTWebMediaPlan(req, opts, chatGPTWebImageSource)

	current := record
	references := make([]clientchatgptweb.UploadedFile, 0, len(inputs))
	exclude := make(map[string]bool, len(inputs))
	for i, input := range inputs {
		if input.fileID != "" {
			f, errOwner := chatGPTWebOwnedFile(ctx, current, input.fileID)
			if errOwner != nil {
				return cliproxyexecutor.Response{}, errOwner
			}
			references = append(references, f)
			exclude[f.ID] = true
			continue
		}
		f := clientchatgptweb.DescribeUpload(fmt.Sprintf("image-%d", i+1), input.mimeType, input.data)
		if !f.IsImage() {
			return cliproxyexecutor.Response{}, chatGPTWebInvalidRequest(http.StatusBadRequest, "invalid_image", "image", "input is not an image")
		}
		createDoc := clientchatgptweb.FileUploadDocument(f)
		e.applyMediaPayloadConfig(plan, opts, createDoc)
		current, err = e.withRenewal(ctx, current, opts, func(client clientchatgptweb.Client, identity clientchatgptweb.ConversationRequest) error {
			uploaded, errUpload := clientchatgptweb.UploadFile(ctx, client, identity, f, createDoc, input.data)
			f = uploaded
			return errUpload
		})
		if err != nil {
			return cliproxyexecutor.Response{}, err
		}
		references = append(references, f)
		exclude[f.ID] = true
	}

	out := ojson.NewDocString(`{"created":0,"data":[]}`)
	_ = out.Set("created", e.now().Unix())
	count := 0
	for attempt := 0; attempt < n && count < n; attempt++ {
		var results []string
		results, current, err = e.generateImages(ctx, current, plan, opts, prompt, references, exclude, urlFormat)
		if err != nil {
			return cliproxyexecutor.Response{}, err
		}
		for _, item := range results {
			if count >= n {
				break
			}
			key := "b64_json"
			if urlFormat {
				key = "url"
			}
			_ = out.Set(fmt.Sprintf("data.%d.%s", count, key), item)
			count++
		}
	}
	if count == 0 {
		return cliproxyexecutor.Response{}, statusErr{code: http.StatusBadGateway, msg: "chatgpt-web upstream returned no image"}
	}
	header := make(http.Header)
	header.Set("Content-Type", "application/json")
	return cliproxyexecutor.Response{Payload: out.Bytes(), Headers: header}, nil
}

// chatGPTWebOwnedFile returns the stored file when record owns it.
func chatGPTWebOwnedFile(ctx context.Context, record *cliproxyauth.Auth, id string) (clientchatgptweb.UploadedFile, error) {
	f, ok, err := clientchatgptweb.DefaultFileStore.Get(ctx, id)
	if err != nil {
		return f, err
	}
	if !ok {
		return f, chatGPTWebInvalidRequest(http.StatusNotFound, "file_not_found", "file_id", "No such file: "+id)
	}
	if f.AuthID != record.ID {
		return f, chatGPTWebFileOwnerError(id)
	}
	return f, nil
}

func chatGPTWebFileOwnerError(id string) statusErr {
	return chatGPTWebInvalidRequest(http.StatusConflict, "file_owner_mismatch", "file_id", "File "+id+" belongs to a different chatgpt-web credential; the request was not routed to it")
}

// generateImages runs one image conversation and returns base64 data or URLs.
func (e *ChatGPTWebExecutor) generateImages(ctx context.Context, record *cliproxyauth.Auth, plan *chatGPTWebRequestPlan, opts cliproxyexecutor.Options, prompt string, references []clientchatgptweb.UploadedFile, exclude map[string]bool, urlFormat bool) ([]string, *cliproxyauth.Auth, error) {
	hints := []string{chatGPTWebImageHint}
	conversation := clientchatgptweb.ConversationRequest{
		Model:       "auto",
		SystemHints: hints,
		Messages:    []clientchatgptweb.ConversationMessage{clientchatgptweb.NewFileMessage("user", prompt, references, hints)},
	}
	turn, current, err := e.openTurn(ctx, record, plan, conversation, opts)
	if err != nil {
		return nil, current, err
	}
	scan := clientchatgptweb.ImageScan{Exclude: exclude}
	errScan := scan.ScanSSE(turn.response.Body)
	turn.close()
	identity := turn.state.Request
	// Not a temporary chat: images arrive asynchronously and are read back with
	// GET /conversation/{id}, which a temporary chat does not serve (live-tested: no image).
	// The conversation is deleted from the account's history instead, as the web UI does.
	defer func() {
		clientchatgptweb.HideConversation(context.WithoutCancel(ctx), turn.client, identity, scan.ConversationID)
	}()
	if errScan != nil {
		return nil, current, errScan
	}
	for attempt := 0; len(scan.Results) == 0 && scan.PolicyError == "" && scan.ConversationID != "" && attempt < chatGPTWebImagePollAttempts; attempt++ {
		select {
		case <-ctx.Done():
			return nil, current, ctx.Err()
		case <-time.After(chatGPTWebImagePollDelay):
		}
		snapshot, errGet := clientchatgptweb.GetConversation(ctx, turn.client, identity, scan.ConversationID)
		if errGet != nil {
			continue
		}
		scan.Scan(snapshot)
	}
	if scan.PolicyError != "" {
		return nil, current, chatGPTWebInvalidRequest(http.StatusBadRequest, "content_policy_violation", "prompt", scan.PolicyError)
	}
	out := make([]string, 0, len(scan.Results))
	for _, result := range scan.Results {
		if result.B64JSON != "" {
			if urlFormat {
				out = append(out, "data:image/png;base64,"+result.B64JSON)
			} else {
				out = append(out, result.B64JSON)
			}
			continue
		}
		link, errLink := clientchatgptweb.ImageDownloadURL(ctx, turn.client, identity, result.FileID, scan.ConversationID)
		if errLink != nil {
			return nil, current, errLink
		}
		if urlFormat {
			out = append(out, link)
			continue
		}
		data, _, errDownload := clientchatgptweb.Download(ctx, turn.client, identity, link, "image/*,*/*;q=0.8")
		if errDownload != nil {
			return nil, current, errDownload
		}
		out = append(out, base64.StdEncoding.EncodeToString(data))
	}
	return out, current, nil
}

func (e *ChatGPTWebExecutor) executeSpeech(ctx context.Context, record *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, doc ojson.Result) (cliproxyexecutor.Response, error) {
	input := strings.TrimSpace(doc.Get("input").String())
	if input == "" {
		return cliproxyexecutor.Response{}, chatGPTWebInvalidRequest(http.StatusBadRequest, "missing_required_parameter", "input", "input is required")
	}
	voice := clientchatgptweb.TTSVoice(doc.Get("voice").String())
	format, contentType := clientchatgptweb.TTSFormat(doc.Get("response_format").String())
	plan := chatGPTWebMediaPlan(req, opts, chatGPTWebSpeechSource)
	// ChatGPT reads aloud an existing assistant message, so the input is posted as one.
	message := clientchatgptweb.ConversationMessage{
		ID:         uuid.NewString(),
		Author:     clientchatgptweb.ConversationAuthor{Role: "assistant"},
		CreateTime: float64(e.now().UnixMilli()) / 1000.0,
		Content:    clientchatgptweb.ConversationContent{ContentType: "text", Parts: []any{input}},
	}
	conversation := clientchatgptweb.ConversationRequest{Model: "auto", Messages: []clientchatgptweb.ConversationMessage{message}}
	turn, _, err := e.openTurn(ctx, record, plan, conversation, opts)
	if err != nil {
		return cliproxyexecutor.Response{}, err
	}
	messageID, conversationID, errScan := clientchatgptweb.ScanTTS(turn.response.Body, input)
	turn.close()
	identity := turn.state.Request
	defer clientchatgptweb.HideConversation(context.WithoutCancel(ctx), turn.client, identity, conversationID)
	if errScan != nil {
		return cliproxyexecutor.Response{}, errScan
	}
	if messageID == "" {
		messageID = message.ID
	}
	if conversationID == "" {
		return cliproxyexecutor.Response{}, statusErr{code: http.StatusBadGateway, msg: "chatgpt-web speech conversation returned no conversation id"}
	}
	audio, err := clientchatgptweb.Synthesize(ctx, turn.client, identity, messageID, conversationID, voice, format)
	if err != nil {
		return cliproxyexecutor.Response{}, err
	}
	header := make(http.Header)
	header.Set("Content-Type", contentType)
	return cliproxyexecutor.Response{Payload: audio, Headers: header}, nil
}

func (e *ChatGPTWebExecutor) executeTranscription(ctx context.Context, record *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, doc ojson.Result) (cliproxyexecutor.Response, error) {
	responseFormat := strings.ToLower(strings.TrimSpace(doc.Get("response_format").String()))
	if responseFormat == "" {
		responseFormat = "json"
	}
	if responseFormat != "json" && responseFormat != "text" && responseFormat != "verbose_json" {
		return cliproxyexecutor.Response{}, chatGPTWebInvalidRequest(http.StatusBadRequest, "invalid_response_format", "response_format", "response_format must be json, text or verbose_json")
	}
	audio, err := base64.StdEncoding.DecodeString(doc.Get("file.data").String())
	if err != nil || len(audio) == 0 {
		return cliproxyexecutor.Response{}, chatGPTWebInvalidRequest(http.StatusBadRequest, "missing_required_parameter", "file", "file is required")
	}
	translate := strings.HasSuffix(helps.PayloadRequestPath(opts), "/audio/translations")
	plan := chatGPTWebMediaPlan(req, opts, chatGPTWebTranscriptionSource)
	// The dictation form fields cross the payload barrier as a JSON document.
	fields := ojson.NewDocString(`{}`)
	if language := strings.TrimSpace(doc.Get("language").String()); language != "" && !translate {
		_ = fields.Set("language", language)
	}
	e.applyMediaPayloadConfig(plan, opts, fields)
	form := make(map[string]string)
	ojson.ParseBytes(fields.Bytes()).ForEach(func(key, value ojson.Result) bool {
		if value.Type == ojson.String || value.Type == ojson.Number {
			form[key.String()] = value.String()
		}
		return true
	})
	var text string
	current, err := e.withRenewal(ctx, record, opts, func(client clientchatgptweb.Client, identity clientchatgptweb.ConversationRequest) error {
		var errTranscribe error
		text, errTranscribe = clientchatgptweb.Transcribe(ctx, client, identity, audio, doc.Get("file.filename").String(), doc.Get("file.mime_type").String(), form)
		return errTranscribe
	})
	if err != nil {
		return cliproxyexecutor.Response{}, err
	}
	task := "transcribe"
	if translate && strings.TrimSpace(text) != "" {
		task = "translate"
		if text, err = e.translateText(ctx, current, req, opts, text); err != nil {
			return cliproxyexecutor.Response{}, err
		}
	}
	header := make(http.Header)
	if responseFormat == "text" {
		header.Set("Content-Type", "text/plain; charset=utf-8")
		return cliproxyexecutor.Response{Payload: []byte(text), Headers: header}, nil
	}
	out := ojson.NewDocString(`{"text":""}`)
	if responseFormat == "verbose_json" {
		out = ojson.NewDocString(`{"task":"","language":"","duration":0,"text":"","segments":[],"words":[]}`)
		_ = out.Set("task", task)
		_ = out.Set("language", doc.Get("language").String())
		if translate {
			_ = out.Set("language", "english")
		}
	}
	_ = out.Set("text", text)
	header.Set("Content-Type", "application/json")
	return cliproxyexecutor.Response{Payload: out.Bytes(), Headers: header}, nil
}

// translateText turns a transcript into English with one chat turn on the same auth.
func (e *ChatGPTWebExecutor) translateText(ctx context.Context, record *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, text string) (string, error) {
	chat := ojson.NewDocString(`{"model":"","messages":[{"role":"system","content":""},{"role":"user","content":""}]}`)
	_ = chat.Set("model", authchatgptweb.Provider+"/auto")
	_ = chat.Set("messages.0.content", chatGPTWebTranslationPrompt)
	_ = chat.Set("messages.1.content", text)
	chatOpts := opts
	chatOpts.SourceFormat = sdktranslator.FormatOpenAI
	chatOpts.ResponseFormat = sdktranslator.FormatOpenAI
	chatOpts.OriginalRequest = chat.Bytes()
	resp, err := e.Execute(ctx, record, cliproxyexecutor.Request{Model: authchatgptweb.Provider + "/auto", Payload: chat.Bytes(), Format: sdktranslator.FormatOpenAI}, chatOpts)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(ojson.GetBytes(resp.Payload, "choices.0.message.content").String()), nil
}

func (e *ChatGPTWebExecutor) executeFileUpload(ctx context.Context, record *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options, doc ojson.Result) (cliproxyexecutor.Response, error) {
	data, err := base64.StdEncoding.DecodeString(doc.Get("data").String())
	if err != nil || len(data) == 0 {
		return cliproxyexecutor.Response{}, chatGPTWebInvalidRequest(http.StatusBadRequest, "missing_required_parameter", "file", "file is required")
	}
	f := clientchatgptweb.DescribeUpload(doc.Get("filename").String(), doc.Get("mime_type").String(), data)
	f.Purpose = strings.TrimSpace(doc.Get("purpose").String())
	if f.Purpose == "" {
		f.Purpose = chatGPTWebDefaultFilePurpose
	}
	plan := chatGPTWebMediaPlan(req, opts, chatGPTWebFileSource)
	createDoc := clientchatgptweb.FileUploadDocument(f)
	e.applyMediaPayloadConfig(plan, opts, createDoc)
	current, err := e.withRenewal(ctx, record, opts, func(client clientchatgptweb.Client, identity clientchatgptweb.ConversationRequest) error {
		uploaded, errUpload := clientchatgptweb.UploadFile(ctx, client, identity, f, createDoc, data)
		f = uploaded
		return errUpload
	})
	if err != nil {
		return cliproxyexecutor.Response{}, err
	}
	f.AuthID = current.ID
	f.CreatedAt = e.now().Unix()
	if err = clientchatgptweb.DefaultFileStore.Put(ctx, f); err != nil {
		return cliproxyexecutor.Response{}, statusErr{code: http.StatusInternalServerError, msg: err.Error()}
	}
	out := ojson.NewDocString(`{"id":"","object":"file","bytes":0,"created_at":0,"filename":"","purpose":"","status":"processed","status_details":null}`)
	_ = out.Set("id", f.ID)
	_ = out.Set("bytes", f.Bytes)
	_ = out.Set("created_at", f.CreatedAt)
	_ = out.Set("filename", f.Filename)
	_ = out.Set("purpose", f.Purpose)
	header := make(http.Header)
	header.Set("Content-Type", "application/json")
	return cliproxyexecutor.Response{Payload: out.Bytes(), Headers: header}, nil
}
