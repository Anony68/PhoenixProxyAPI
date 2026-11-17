package management

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	coreauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	"github.com/gin-gonic/gin"
)

// Re-login (?name=) must open the target credential's own browser profile; a new login a fresh one.
func TestChatGPTWebLoginProfileSelection(t *testing.T) {
	gin.SetMode(gin.TestMode)
	profiles := make(chan string, 2)
	prev := chatgptWebBrowserLogin
	chatgptWebBrowserLogin = func(_ context.Context, _ *config.Config, profileID string, fresh bool) (*coreauth.Auth, error) {
		if fresh == (profileID == "chatgpt-web-acct.json") {
			t.Errorf("profile %q fresh=%v", profileID, fresh)
		}
		profiles <- profileID
		return nil, context.Canceled
	}
	t.Cleanup(func() { chatgptWebBrowserLogin = prev })

	authDir := t.TempDir()
	name := "chatgpt-web-acct.json"
	meta := map[string]any{"type": "chatgpt-web", "account_id": "acct"}
	raw, _ := json.Marshal(meta)
	path := filepath.Join(authDir, name)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	manager := coreauth.NewManager(nil, nil, nil)
	_, _ = manager.Register(context.Background(), &coreauth.Auth{ID: name, FileName: name, Provider: "chatgpt-web", Metadata: meta, Attributes: map[string]string{coreauth.AttributePath: path}})
	h := NewHandlerWithoutConfigFilePath(&config.Config{AuthDir: authDir, Port: 8317}, manager)
	router := gin.New()
	router.GET("/v8/management/oauth/auth-url", h.StartOAuthV8)

	for _, query := range []string{"provider=chatgpt-web&name=" + name, "provider=chatgpt-web"} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v8/management/oauth/auth-url?"+query, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d %s", query, rec.Code, rec.Body.String())
		}
		select {
		case got := <-profiles:
			if strings.Contains(query, "name=") != (got == name) {
				t.Fatalf("%s: profile = %q", query, got)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: login not started", query)
		}
	}
}
