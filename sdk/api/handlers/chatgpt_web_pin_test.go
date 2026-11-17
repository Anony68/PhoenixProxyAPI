package handlers

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	clientchatgptweb "github.com/Anony68/PhoenixProxyAPI/internal/client/chatgptweb"
	coreexecutor "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/executor"
	"github.com/gin-gonic/gin"
)

func chatGPTWebPinContext(raw []byte) context.Context {
	ginCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ginCtx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	ctx := WithOriginalRequest(context.Background(), raw)
	return context.WithValue(ctx, "gin", ginCtx)
}

func putChatGPTWebPin(t *testing.T, responseID, authID string) {
	t.Helper()
	previous := clientchatgptweb.DefaultContinuationStore
	fixed := time.Date(2000, 1, 2, 0, 0, 0, 0, time.UTC)
	store := clientchatgptweb.NewContinuationStore(func() time.Time { return fixed })
	clientchatgptweb.DefaultContinuationStore = store
	t.Cleanup(func() { clientchatgptweb.DefaultContinuationStore = previous })
	store.Put(responseID, clientchatgptweb.Continuation{AuthID: authID}, fixed)
}

func TestResponsesPreviousResponsePinUsesStoreClock(t *testing.T) {
	previous := clientchatgptweb.DefaultContinuationStore
	fixed := time.Date(2000, 1, 2, 0, 0, 0, 0, time.UTC)
	store := clientchatgptweb.NewContinuationStore(func() time.Time { return fixed })
	clientchatgptweb.DefaultContinuationStore = store
	t.Cleanup(func() { clientchatgptweb.DefaultContinuationStore = previous })
	store.Put("resp_task7_clock", clientchatgptweb.Continuation{AuthID: "auth-clock"}, fixed)
	raw := []byte(`{"model":"chatgpt-web/gpt-5","previous_response_id":"resp_task7_clock"}`)
	meta := requestExecutionMetadata(chatGPTWebPinContext(raw))
	if meta[coreexecutor.PinnedAuthMetadataKey] != "auth-clock" {
		t.Fatalf("pin=%v; lookup must use the store clock, not wall time", meta[coreexecutor.PinnedAuthMetadataKey])
	}
}

func TestResponsesPreviousResponsePinsOriginalAuth(t *testing.T) {
	raw := []byte(`{"model":"chatgpt-web/gpt-5","previous_response_id":"resp_task7_pin"}`)
	putChatGPTWebPin(t, "resp_task7_pin", "auth-a")
	meta := requestExecutionMetadata(chatGPTWebPinContext(raw))
	if meta[coreexecutor.PinnedAuthMetadataKey] != "auth-a" {
		t.Fatalf("pin=%v", meta[coreexecutor.PinnedAuthMetadataKey])
	}
}

func TestResponsesPreviousResponsePinsFromRequestBodyWithoutConsumingIt(t *testing.T) {
	raw := []byte(`{"model":"chatgpt-web/gpt-5","previous_response_id":"resp_task7_body"}`)
	putChatGPTWebPin(t, "resp_task7_body", "auth-body")
	ginCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ginCtx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(raw))
	ctx := context.WithValue(context.Background(), "gin", ginCtx)
	meta := requestExecutionMetadata(ctx)
	if meta[coreexecutor.PinnedAuthMetadataKey] != "auth-body" {
		t.Fatalf("pin=%v", meta[coreexecutor.PinnedAuthMetadataKey])
	}
	body, err := io.ReadAll(ginCtx.Request.Body)
	if err != nil || !bytes.Equal(body, raw) {
		t.Fatalf("request body was not restored: %q, %v", body, err)
	}
}

func TestResponsesPreviousResponseDoesNotOverrideComboPin(t *testing.T) {
	raw := []byte(`{"model":"chatgpt-web/gpt-5","previous_response_id":"resp_task7_combo"}`)
	putChatGPTWebPin(t, "resp_task7_combo", "auth-a")
	ctx := WithPinnedAuthID(chatGPTWebPinContext(raw), "combo-auth")
	meta := requestExecutionMetadata(ctx)
	if meta[coreexecutor.PinnedAuthMetadataKey] != "combo-auth" {
		t.Fatalf("pin=%v, want existing Combo pin", meta[coreexecutor.PinnedAuthMetadataKey])
	}
}

func TestResponsesPreviousResponseUnknownDoesNotPin(t *testing.T) {
	raw := []byte(`{"model":"chatgpt-web/gpt-5","previous_response_id":"resp_task7_unknown"}`)
	meta := requestExecutionMetadata(chatGPTWebPinContext(raw))
	if _, exists := meta[coreexecutor.PinnedAuthMetadataKey]; exists {
		t.Fatalf("unknown continuation produced pin=%v", meta[coreexecutor.PinnedAuthMetadataKey])
	}
}
