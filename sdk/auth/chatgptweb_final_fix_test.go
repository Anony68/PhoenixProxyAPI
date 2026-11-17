package auth

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	chatgptweb "github.com/Anony68/PhoenixProxyAPI/internal/auth/chatgptweb"
	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	"github.com/MoeForge/moego/ojson"
)

func TestFileTokenStoreNormalizesAndPersistsMissingDeviceID(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "chatgpt-web-import.json")
	body := []byte(`{"type":"chatgpt-web","auth_method":"access","access_token":"imported-access","account_id":"import-account"}`)
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewFileTokenStore()
	store.SetBaseDir(dir)
	loaded, err := store.List(context.Background())
	if err != nil || len(loaded) != 1 {
		t.Fatalf("loaded=%#v err=%v", loaded, err)
	}
	deviceID, _ := loaded[0].Metadata["device_id"].(string)
	if deviceID == "" {
		t.Fatal("import did not assign a stable device ID")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := ojson.GetBytes(raw, "device_id").String(); got != deviceID {
		t.Fatalf("normalized device ID was not persisted: memory=%q disk=%q", deviceID, got)
	}
	reloaded, err := store.List(context.Background())
	if err != nil || len(reloaded) != 1 || reloaded[0].Metadata["device_id"] != deviceID {
		t.Fatalf("device ID changed after restart: %#v err=%v", reloaded, err)
	}
}

func TestChatGPTWebTerminalStateSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	record, err := chatgptweb.CreateAuthRecord(chatgptweb.RecordInput{AccessToken: "dead-access", RefreshToken: "dead-refresh", AuthMethod: chatgptweb.MethodRefresh})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, record.ID)
	record.Attributes = map[string]string{"path": path}
	record.RequiresSignIn = true
	record.Status = "error"
	store := NewFileTokenStore()
	store.SetBaseDir(dir)
	if _, err := store.Save(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.List(context.Background())
	if err != nil || len(loaded) != 1 {
		t.Fatalf("loaded=%#v err=%v", loaded, err)
	}
	if !loaded[0].RequiresSignIn || loaded[0].Metadata["requires_sign_in"] != true {
		t.Fatalf("terminal reauthentication state was lost on restart: %#v", loaded[0])
	}
}

func TestChatGPTWebLoginUsesAndSavesGlobalProxy(t *testing.T) {
	dir := t.TempDir()
	capture := filepath.Join(dir, "browser-stdin.json")
	fakeNode := filepath.Join(dir, "fake-node")
	script := "#!/bin/sh\ncat > \"$CHATGPT_TEST_STDIN\"\nprintf '%s' '{\"version\":1,\"access_token\":\"browser-access\",\"session_token\":\"browser-session\",\"expires\":\"2026-11-16T02:00:00Z\",\"user_agent\":\"UA\",\"cookies\":[]}'\n"
	if err := os.WriteFile(fakeNode, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CHATGPT_TEST_STDIN", capture)
	cfg := &config.Config{AuthDir: dir}
	cfg.ProxyURL = "http://global-proxy:8080"
	cfg.ChatGPTWeb.Browser.NodeBinary = fakeNode
	record, err := NewChatGPTWebAuthenticator().Login(context.Background(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	stdin, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	if got := ojson.GetBytes(stdin, "proxy_url").String(); got != cfg.ProxyURL {
		t.Fatalf("browser proxy_url=%q, want configured global proxy", got)
	}
	if record.ProxyURL != cfg.ProxyURL {
		t.Fatalf("saved proxy=%q, want %q", record.ProxyURL, cfg.ProxyURL)
	}
	if _, err := chatgptweb.CredentialFromAuth(record); err != nil {
		t.Fatal(err)
	}
}
