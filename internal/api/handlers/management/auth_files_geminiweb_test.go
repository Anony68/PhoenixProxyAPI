package management

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/auth/geminiweb"
	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	coreauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
)

// Re-login (?name=) must open the target credential's own browser profile; a new login a fresh one.
func TestGeminiWebLoginProfileSelection(t *testing.T) {
	gin.SetMode(gin.TestMode)
	profiles := make(chan string, 2)
	prev := geminiWebBrowserLogin
	geminiWebBrowserLogin = func(_ context.Context, _ *config.Config, profileID string, fresh bool) (*coreauth.Auth, error) {
		if fresh == (profileID == "gemini-web-acct.json") {
			t.Errorf("profile %q fresh=%v", profileID, fresh)
		}
		profiles <- profileID
		return nil, context.Canceled
	}
	t.Cleanup(func() { geminiWebBrowserLogin = prev })

	authDir := t.TempDir()
	name := "gemini-web-acct.json"
	meta := map[string]any{"type": "gemini-web", "cookie": "__Secure-1PSID=x"}
	path := filepath.Join(authDir, name)
	if err := os.WriteFile(path, []byte(`{"type":"gemini-web","cookie":"__Secure-1PSID=x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	manager := coreauth.NewManager(nil, nil, nil)
	_, _ = manager.Register(context.Background(), &coreauth.Auth{ID: name, FileName: name, Provider: "gemini-web", Metadata: meta, Attributes: map[string]string{coreauth.AttributePath: path}})
	h := NewHandlerWithoutConfigFilePath(&config.Config{AuthDir: authDir, Port: 8317}, manager)
	router := gin.New()
	router.GET("/v8/management/oauth/auth-url", h.StartOAuthV8)

	for _, query := range []string{"provider=gemini-web&name=" + name, "provider=gemini-web"} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v8/management/oauth/auth-url?"+query, nil))
		if rec.Code != http.StatusOK || ojson.Get(rec.Body.String(), "flow").String() != "device" {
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

func TestGeminiWebCookieImport(t *testing.T) {
	gin.SetMode(gin.TestMode)
	authDir := t.TempDir()
	h := NewHandlerWithoutConfigFilePath(&config.Config{AuthDir: authDir}, coreauth.NewManager(nil, nil, nil))
	router := gin.New()
	router.POST("/v8/management/oauth/import", h.ImportOAuthV8)
	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v8/management/oauth/import?provider=gemini-web", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		return rec
	}

	if rec := post(`{"cookie":"NID=only"}`); rec.Code != http.StatusBadRequest || strings.Contains(rec.Body.String(), "only") {
		t.Fatalf("missing PSID: %d %s", rec.Code, rec.Body.String())
	}
	if rec := post(`{"cookie":"psid-secret"}`); rec.Code != http.StatusOK {
		t.Fatalf("bare value: %d %s", rec.Code, rec.Body.String())
	}
	// The same session pasted again as a JSON export replaces the same file.
	rec := post(`{"cookie":"{\"__Secure-1PSID\":\"psid-secret\",\"__Secure-1PSIDTS\":\"ts\"}"}`)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "psid-secret") {
		t.Fatalf("json export: %d %s", rec.Code, rec.Body.String())
	}
	file := ojson.Get(rec.Body.String(), "auth-file").String()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if ojson.GetBytes(raw, "type").String() != geminiweb.Provider || ojson.GetBytes(raw, "cookie").String() != "__Secure-1PSID=psid-secret; __Secure-1PSIDTS=ts" {
		t.Fatalf("auth file = %s", raw)
	}
	entries, _ := filepath.Glob(filepath.Join(authDir, "gemini-web-*.json"))
	if len(entries) != 1 {
		t.Fatalf("auth files = %v", entries)
	}
}
