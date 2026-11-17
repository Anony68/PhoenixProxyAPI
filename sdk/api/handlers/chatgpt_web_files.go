package handlers

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	clientchatgptweb "github.com/Anony68/PhoenixProxyAPI/internal/client/chatgptweb"
	"github.com/Anony68/PhoenixProxyAPI/internal/interfaces"
	coreexecutor "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/executor"
	"github.com/MoeForge/moego/ojson"
)

// pinChatGPTWebFileOwner pins execution to the auth that uploaded the ChatGPT Web files the
// request references. A file lives in one ChatGPT account, so the request never moves to
// another credential: an unavailable owner is reported instead.
func (h *BaseAPIHandler) pinChatGPTWebFileOwner(ctx context.Context, reqMeta map[string]any, providers []string, rawJSON []byte) *interfaces.ErrorMessage {
	if !slices.Contains(providers, "chatgpt-web") {
		return nil
	}
	owner, fileID, errMsg := chatGPTWebFileOwner(ctx, rawJSON)
	if errMsg != nil || owner == "" {
		return errMsg
	}
	if h != nil && h.AuthManager != nil {
		if record, ok := h.AuthManager.GetByID(owner); !ok || record == nil || record.Disabled {
			return &interfaces.ErrorMessage{
				StatusCode: http.StatusServiceUnavailable,
				Error:      fmt.Errorf("file %s belongs to chatgpt-web credential %s, which is unavailable", fileID, owner),
			}
		}
	}
	if existing, _ := reqMeta[coreexecutor.PinnedAuthMetadataKey].(string); strings.TrimSpace(existing) == "" {
		reqMeta[coreexecutor.PinnedAuthMetadataKey] = owner
	}
	return nil
}

// chatGPTWebFileOwner returns the single auth that owns every known file_id in rawJSON.
func chatGPTWebFileOwner(ctx context.Context, rawJSON []byte) (string, string, *interfaces.ErrorMessage) {
	if !bytes.Contains(rawJSON, []byte(`"file_id"`)) || !ojson.ValidBytes(rawJSON) {
		return "", "", nil
	}
	var ids []string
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
		node.ForEach(func(key, value ojson.Result) bool {
			if key.String() == "file_id" && value.Type == ojson.String {
				ids = append(ids, value.String())
			} else {
				walk(value)
			}
			return true
		})
	}
	walk(ojson.ParseBytes(rawJSON))
	owner, ownerFile := "", ""
	for _, id := range ids {
		f, ok, err := clientchatgptweb.DefaultFileStore.Get(ctx, id)
		if err != nil {
			return "", "", &interfaces.ErrorMessage{StatusCode: http.StatusInternalServerError, Error: fmt.Errorf("look up file %s: %w", id, err)}
		}
		if !ok || f.AuthID == "" {
			continue
		}
		if owner != "" && owner != f.AuthID {
			return "", "", &interfaces.ErrorMessage{
				StatusCode: http.StatusBadRequest,
				Error:      fmt.Errorf("files %s and %s belong to different chatgpt-web credentials and cannot be used in one request", ownerFile, id),
			}
		}
		owner, ownerFile = f.AuthID, id
	}
	return owner, ownerFile, nil
}
