package cliproxy

import (
	"context"
	"net/http"
	"testing"

	cursorauth "github.com/Anony68/PhoenixProxyAPI/internal/auth/cursor"
	coreauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
)

func TestCursorModelsForAuthMergesLiveCatalog(t *testing.T) {
	old := fetchCursorLiveModels
	defer func() { fetchCursorLiveModels = old }()
	done := make(chan struct{})
	tokens := 0
	fetchCursorLiveModels = func(_ context.Context, _ *http.Client, token, _ string) ([]cursorauth.LiveModel, error) {
		tokens++
		defer close(done)
		if token != "tok-1" {
			t.Errorf("token = %q", token)
		}
		return []cursorauth.LiveModel{{ID: "auto", Name: "Auto"}, {ID: "grok-4.7", Name: "Grok 4.7"}}, nil
	}
	s := &Service{}
	a := &coreauth.Auth{ID: "cursor-live-test.json", Provider: "cursor", Metadata: map[string]any{"access_token": "tok-1"}}

	first := s.cursorModelsForAuth(a)
	for _, m := range first {
		if m.ID == "cursor/grok-4.7" {
			t.Fatal("live model present before fetch")
		}
	}
	<-done
	// Wait for the cache write that follows the fetch.
	for {
		cursorLive.mu.Lock()
		_, ok := cursorLive.entries[a.ID]
		cursorLive.mu.Unlock()
		if ok {
			break
		}
	}
	second := s.cursorModelsForAuth(a)
	var foundLive, foundAuto bool
	for _, m := range second {
		foundLive = foundLive || m.ID == "cursor/grok-4.7"
		foundAuto = foundAuto || m.ID == "cursor/auto"
	}
	if !foundLive || !foundAuto || len(second) != len(first)+1 {
		t.Fatalf("merged catalog live=%v auto=%v len=%d static=%d", foundLive, foundAuto, len(second), len(first))
	}
	if tokens != 1 {
		t.Fatalf("fetches = %d, want 1 for an unchanged token", tokens)
	}
}
