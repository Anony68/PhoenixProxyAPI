package cliproxy

import (
	"context"
	"errors"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	authchatgptweb "github.com/Anony68/PhoenixProxyAPI/internal/auth/chatgptweb"
	"github.com/Anony68/PhoenixProxyAPI/internal/registry"
	coreauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	"github.com/Anony68/PhoenixProxyAPI/sdk/config"
)

func resetChatGPTWebDiscoveryTest(t *testing.T) {
	t.Helper()
	oldLive := chatgptWebLive
	oldFetch := fetchChatGPTWebLiveModels
	chatgptWebLive = &chatgptWebLiveCatalog{entries: map[string]chatgptWebLiveEntry{}, inFlight: map[string]bool{}}
	t.Cleanup(func() {
		chatgptWebLive = oldLive
		fetchChatGPTWebLiveModels = oldFetch
	})
}

func TestChatGPTWebDiscoveryKeepsCatalogsPerAuth(t *testing.T) {
	resetChatGPTWebDiscoveryTest(t)
	fetchChatGPTWebLiveModels = func(_ context.Context, _ *config.Config, a *coreauth.Auth) ([]string, error) {
		return []string{"model-" + a.ID}, nil
	}
	service := &Service{}
	a := &coreauth.Auth{ID: "a", Provider: authchatgptweb.Provider}
	b := &coreauth.Auth{ID: "b", Provider: authchatgptweb.Provider}
	service.refreshChatGPTWebLiveModels(a)
	service.refreshChatGPTWebLiveModels(b)
	modelsA := service.chatgptWebModelsForAuth(a)
	modelsB := service.chatgptWebModelsForAuth(b)
	// Discovery always keeps chatgpt-web/auto routable after the account's models.
	if len(modelsA) != 2 || modelsA[0].ID != "chatgpt-web/model-a" || modelsA[1].ID != "chatgpt-web/auto" {
		t.Fatalf("auth A received another account's catalog: %#v", modelsA)
	}
	if len(modelsB) != 2 || modelsB[0].ID != "chatgpt-web/model-b" {
		t.Fatalf("auth B catalog=%#v", modelsB)
	}
}

func TestChatGPTWebDiscoveryHourlyNonblockingFailureAndReplacement(t *testing.T) {
	resetChatGPTWebDiscoveryTest(t)
	service := &Service{}
	record := &coreauth.Auth{ID: "hourly", Provider: authchatgptweb.Provider}
	started := make(chan struct{}, 3)
	release := make(chan struct{})
	var calls atomic.Int32
	fetchChatGPTWebLiveModels = func(context.Context, *config.Config, *coreauth.Auth) ([]string, error) {
		calls.Add(1)
		started <- struct{}{}
		<-release
		return []string{"replacement"}, nil
	}
	fallback := service.chatgptWebModelsForAuth(record)
	if len(fallback) == 0 || len(fallback) != len(registry.GetChatGPTWebModels()) {
		t.Fatal("discovery blocked or removed the static fallback")
	}
	<-started
	_ = service.chatgptWebModelsForAuth(record)
	if calls.Load() != 1 {
		t.Fatalf("in-flight discovery started %d duplicate fetches", calls.Load())
	}
	close(release)
	deadline := time.After(2 * time.Second)
	for {
		chatgptWebLive.mu.Lock()
		inFlight := chatgptWebLive.inFlight[record.ID]
		chatgptWebLive.mu.Unlock()
		if !inFlight {
			break
		}
		select {
		case <-deadline:
			t.Fatal("discovery did not finish")
		default:
			runtime.Gosched()
		}
	}
	chatgptWebLive.mu.Lock()
	staleEntry := chatgptWebLive.entries[record.ID]
	staleEntry.fetchedAt = time.Now().Add(-2 * time.Hour)
	chatgptWebLive.entries[record.ID] = staleEntry
	chatgptWebLive.mu.Unlock()
	fetchChatGPTWebLiveModels = func(context.Context, *config.Config, *coreauth.Auth) ([]string, error) {
		return nil, errors.New("discovery unavailable")
	}
	service.refreshChatGPTWebLiveModels(record)
	chatgptWebLive.mu.Lock()
	fetchedAt := chatgptWebLive.entries[record.ID].fetchedAt
	chatgptWebLive.mu.Unlock()
	if fetchedAt.IsZero() || time.Since(fetchedAt) >= time.Hour {
		t.Fatal("failed discovery did not record its hourly retry boundary")
	}
	models := service.chatgptWebModelsForAuth(record)
	if len(models) != 2 || models[0].ID != "chatgpt-web/replacement" {
		t.Fatalf("failed discovery discarded the previous auth catalog: %#v", models)
	}
}

func TestChatGPTWebDiscoveryFiltersMediaForAnonymousCatalog(t *testing.T) {
	resetChatGPTWebDiscoveryTest(t)
	fetchChatGPTWebLiveModels = func(context.Context, *config.Config, *coreauth.Auth) ([]string, error) {
		return []string{"gpt-5", "gpt-image-2", "tts-1", "whisper-1"}, nil
	}
	service := &Service{}
	record := &coreauth.Auth{ID: "anonymous", Provider: authchatgptweb.Provider, Metadata: map[string]any{"auth_method": authchatgptweb.MethodAnonymous, "device_id": "device"}}
	service.refreshChatGPTWebLiveModels(record)
	models := service.chatgptWebModelsForAuth(record)
	if len(models) != 2 || models[0].ID != "chatgpt-web/gpt-5" || models[1].ID != "chatgpt-web/auto" {
		t.Fatalf("anonymous catalog includes unsupported capabilities: %#v", models)
	}
}
