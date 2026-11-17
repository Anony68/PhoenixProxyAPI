package chatgptweb

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	cliproxyauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	"github.com/MoeForge/moego/ojson"
)

func TestRunBrowserParsesStdoutAndRejectsArgsSecrets(t *testing.T) {
	cfg := &config.Config{AuthDir: t.TempDir(), ChatGPTWeb: config.ChatGPTWebConfig{Browser: config.ChatGPTWebBrowserConfig{NodeBinary: "node"}}}
	auth := mustBrowserAuth(t)
	result, err := runBrowserCommand(context.Background(), cfg, auth, true, func(name string, args []string, in []byte) ([]byte, error) {
		if name != "node" {
			t.Fatalf("node binary=%q", name)
		}
		if strings.Contains(strings.Join(args, " "), "secret-token") || strings.Contains(string(in), "secret-token") {
			t.Fatal("secret leaked to arguments or stdin")
		}
		stdin := ojson.NewDoc(in)
		if stdin.Get("mode").String() != "login" || stdin.Get("offscreen").Bool() || stdin.Get("version").Int() != 1 {
			t.Fatalf("stdin=%s", in)
		}
		profile := stdin.Get("profile_dir").String()
		info, errStat := os.Stat(profile)
		if errStat != nil {
			t.Fatal(errStat)
		}
		if info.Mode().Perm() != 0o700 {
			t.Fatalf("profile perm=%o", info.Mode().Perm())
		}
		script := filepath.Join(cfg.AuthDir, "chatgpt-web", "runtime", "token_keeper.js")
		if len(args) != 1 || args[0] != script {
			t.Fatalf("args=%v", args)
		}
		if _, errScript := os.Stat(script); errScript != nil {
			t.Fatal(errScript)
		}
		return []byte(`{"version":1,"access_token":"access","session_token":"session","expires":"2026-11-16T01:00:00Z","user_agent":"UA","cookies":[{"name":"cf_clearance","value":"cookie","domain":"chatgpt.com","path":"/"}]}`), nil
	})
	if err != nil || len(result.Cookies) != 1 || result.Cookies[0].Value != "cookie" {
		t.Fatalf("result=%#v err=%v", result, err)
	}
}

func TestRunBrowserRefreshDoesNotWaitForLogin(t *testing.T) {
	cfg := &config.Config{AuthDir: t.TempDir(), ChatGPTWeb: config.ChatGPTWebConfig{Browser: config.ChatGPTWebBrowserConfig{NodeBinary: "node"}}}
	auth := mustBrowserAuth(t)
	_, err := runBrowserCommand(context.Background(), cfg, auth, false, func(name string, args []string, in []byte) ([]byte, error) {
		stdin := ojson.NewDoc(in)
		if stdin.Get("mode").String() != "refresh" || !stdin.Get("offscreen").Bool() {
			t.Fatalf("stdin=%s", in)
		}
		if strings.Contains(strings.Join(args, " "), "secret-token") || strings.Contains(string(in), "secret-token") {
			t.Fatal("secret leaked to arguments or stdin")
		}
		return []byte(`{"version":1,"error":"browser_login_required"}`), nil
	})
	if !errors.Is(err, ErrBrowserLoginRequired) {
		t.Fatalf("err=%v", err)
	}
}

func mustBrowserAuth(t *testing.T) *cliproxyauth.Auth {
	t.Helper()
	record, err := CreateAuthRecord(RecordInput{
		AccessToken:  "secret-token",
		SessionToken: "secret-token",
		AuthMethod:   MethodAccess,
		Now:          time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	record.ID = "chatgpt-web-browser"
	return record
}

// A fresh login profile holds the newest session, so it replaces the account's older profile.
func TestRelocateBrowserProfileReplacesOlderProfile(t *testing.T) {
	dir := t.TempDir()
	from := &cliproxyauth.Auth{ID: "chatgpt-web-login-state"}
	to := &cliproxyauth.Auth{ID: "chatgpt-web-acct.json"}
	src, dst := profileDir(dir, from), profileDir(dir, to)
	for path, content := range map[string]string{src: "new", dst: "old"} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "Cookies"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := RelocateBrowserProfile(dir, from, to); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dst, "Cookies"))
	if err != nil || string(got) != "new" {
		t.Fatalf("profile = %q err=%v, want the new login profile", got, err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("login profile should be moved, stat err=%v", err)
	}
}
