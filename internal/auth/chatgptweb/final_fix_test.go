package chatgptweb

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cliproxyauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	"github.com/MoeForge/moego/ojson"
)

type chatGPTWebRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn chatGPTWebRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestRenewCookieRecoveryUsesBrowserAfterSuccessfulSessionGrant(t *testing.T) {
	oldHTTP := grantHTTP
	grantHTTP = &http.Client{Transport: chatGPTWebRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "chatgpt.com" || req.URL.Path != "/api/auth/session" {
			t.Fatalf("unexpected grant URL: %s", req.URL.String())
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"accessToken":"grant-access","expires":"2026-11-16T02:00:00Z"}`)),
			Request:    req,
		}, nil
	})}
	t.Cleanup(func() { grantHTTP = oldHTTP })

	record, err := CreateAuthRecord(RecordInput{
		AccessToken:  "expired-access",
		SessionToken: "session",
		AuthMethod:   MethodSession,
		ExpiresAt:    time.Date(2026, 11, 15, 23, 0, 0, 0, time.UTC),
		Now:          time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	record.ID = "cookie-recovery-session-grant"
	record.Metadata["chatgpt_web_force_browser"] = true
	browserCalls := 0
	updated, err := Renew(context.Background(), record, func(_ context.Context, _ *cliproxyauth.Auth, login bool) (BrowserResult, error) {
		browserCalls++
		if login {
			t.Fatal("cookie recovery started an interactive login")
		}
		return BrowserResult{UserAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36", Cookies: []BrowserCookie{{Name: "cf_clearance", Value: "browser-cookie", Domain: "chatgpt.com", Path: "/"}}}, nil
	}, time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if browserCalls != 1 {
		t.Fatalf("browser calls=%d, want cookie recovery even after a successful session grant", browserCalls)
	}
	if updated == nil || updated.Metadata["access_token"] != "grant-access" {
		t.Fatalf("grant credential was not preserved through cookie recovery: %#v", updated)
	}
	rt, err := RuntimeFor(updated)
	if err != nil {
		t.Fatal(err)
	}
	cookies := rt.Cookies("https://chatgpt.com")
	if len(cookies) != 1 || cookies[0].Name != "cf_clearance" || cookies[0].Value != "browser-cookie" {
		t.Fatalf("browser cookies were not installed for the retry: %#v", cookies)
	}
}

func TestTokenStorageRejectsEqualTimestampCredentialRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "equal-timestamp.json")
	now := time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)
	older, err := CreateAuthRecord(RecordInput{AccessToken: "old-access", RefreshToken: "old-refresh", AuthMethod: MethodRefresh, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if err := older.Storage.SaveTokenToFile(path); err != nil {
		t.Fatal(err)
	}
	newer := older.Clone()
	cred, err := CredentialFromAuth(newer)
	if err != nil {
		t.Fatal(err)
	}
	cred.AccessToken = "new-access"
	cred.RefreshToken = "new-refresh"
	if err := ApplyCredential(newer, cred, now); err != nil {
		t.Fatal(err)
	}
	if err := newer.Storage.SaveTokenToFile(path); err != nil {
		t.Fatal(err)
	}
	stale, err := CreateAuthRecord(RecordInput{AccessToken: "old-access", RefreshToken: "old-refresh", AuthMethod: MethodRefresh, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if err := stale.Storage.SaveTokenToFile(path); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := ojson.GetBytes(raw, "refresh_token").String(); got != "new-refresh" {
		t.Fatalf("equal-timestamp stale write restored %q: %s", got, raw)
	}
}

func TestTokenStorageSameSecondStaleWriteMergesOnlyCredentials(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "same-second.json")
	now := time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)
	older, err := CreateAuthRecord(RecordInput{AccessToken: "old-access", RefreshToken: "old-refresh", AuthMethod: MethodRefresh, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if err := older.Storage.SaveTokenToFile(path); err != nil {
		t.Fatal(err)
	}
	newer := older.Clone()
	newerCredential, err := CredentialFromAuth(newer)
	if err != nil {
		t.Fatal(err)
	}
	newerCredential.AccessToken = "new-access"
	newerCredential.RefreshToken = "new-refresh"
	if err := ApplyCredential(newer, newerCredential, now); err != nil {
		t.Fatal(err)
	}
	if err := newer.Storage.SaveTokenToFile(path); err != nil {
		t.Fatal(err)
	}
	stale := older.Storage.(*TokenStorage)
	stale.Metadata["status"] = "error"
	stale.Metadata["proxy_url"] = "http://proxy-independent"
	stale.SetMetadata(stale.Metadata)
	// Force the older-time branch as well as covering equal-second rotation.
	stale.LastRefresh = now.Add(-time.Nanosecond).Format(time.RFC3339Nano)
	stale.Metadata["last_refresh"] = stale.LastRefresh
	if err := stale.SaveTokenToFile(path); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	doc := ojson.NewDoc(raw)
	if doc.Get("access_token").String() != "new-access" || doc.Get("refresh_token").String() != "new-refresh" {
		t.Fatalf("stale same-second credential replaced rotation: %s", raw)
	}
	if doc.Get("status").String() != "error" || doc.Get("proxy_url").String() != "http://proxy-independent" {
		t.Fatalf("stale credential merge discarded independent metadata: %s", raw)
	}
}

func TestRuntimeForRebuildsOnAccountOrProxyReplacement(t *testing.T) {
	first := &cliproxyauth.Auth{ID: "same-file", Provider: Provider, ProxyURL: "http://proxy-a", Metadata: map[string]any{"access_token": "token-a", "account_id": "account-a", "device_id": "device-a", "auth_method": MethodAccess}}
	rtA, err := RuntimeFor(first)
	if err != nil {
		t.Fatal(err)
	}
	if err := rtA.ImportBrowserCookies([]BrowserCookie{{Name: "cf_clearance", Value: "account-a-cookie", Domain: "chatgpt.com", Path: "/"}}, "UA-A"); err != nil {
		t.Fatal(err)
	}
	second := first.Clone()
	second.Metadata["access_token"] = "token-b"
	second.Metadata["account_id"] = "account-b"
	rtB, err := RuntimeFor(second)
	if err != nil {
		t.Fatal(err)
	}
	if rtA == rtB || len(rtB.Cookies("https://chatgpt.com")) != 0 {
		t.Fatal("different account inherited the previous account runtime and cookies")
	}
	third := second.Clone()
	third.ProxyURL = "http://proxy-b"
	rtC, err := RuntimeFor(third)
	if err != nil {
		t.Fatal(err)
	}
	if rtC == rtB || rtC.ProxyURL() != "http://proxy-b" {
		t.Fatal("proxy replacement retained incompatible runtime state")
	}
}

func TestRenewSessionUsesAuthProxy(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/auth/session" {
			t.Fatalf("proxied path=%q", r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"accessToken":"proxied-access","expires":"2026-11-16T02:00:00Z"}`)
	}))
	defer proxy.Close()
	record := authWithSession("session-proxy")
	record.ProxyURL = proxy.URL
	updated, err := renewSessionWithBaseURL(context.Background(), record, "http://chatgpt.invalid", time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if updated.Metadata["access_token"] != "proxied-access" {
		t.Fatalf("session grant did not use auth proxy: %#v", updated.Metadata)
	}
}

func TestRenewSerializesBrowserAcrossProcesses(t *testing.T) {
	if os.Getenv("CHATGPT_RENEW_HELPER") == "1" {
		record := expiredAccessAuth(t, "process-lock")
		record.Attributes = map[string]string{cliproxyauth.AttributePath: os.Getenv("CHATGPT_RENEW_AUTH_PATH")}
		_, err := Renew(context.Background(), record, func(_ context.Context, _ *cliproxyauth.Auth, _ bool) (BrowserResult, error) {
			fmt.Fprintln(os.Stdout, "browser-entered")
			_, _ = io.Copy(io.Discard, os.Stdin)
			return BrowserResult{AccessToken: "process-access", ExpiresAt: time.Date(2026, 11, 16, 2, 0, 0, 0, time.UTC)}, nil
		}, time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	path := filepath.Join(t.TempDir(), "process-auth.json")
	start := func() (*exec.Cmd, io.WriteCloser, chan string, chan error) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestRenewSerializesBrowserAcrossProcesses$")
		cmd.Env = append(os.Environ(), "CHATGPT_RENEW_HELPER=1", "CHATGPT_RENEW_AUTH_PATH="+path)
		stdin, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		entered := make(chan string, 1)
		go func() {
			line, _ := bufio.NewReader(stdout).ReadString('\n')
			entered <- line
		}()
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		return cmd, stdin, entered, done
	}
	_, firstStdin, firstEntered, firstDone := start()
	select {
	case <-firstEntered:
	case <-time.After(2 * time.Second):
		_ = firstStdin.Close()
		t.Fatal("first renewal did not enter browser")
	}
	_, secondStdin, secondEntered, secondDone := start()
	released := false
	defer func() {
		if !released {
			_ = firstStdin.Close()
			_ = secondStdin.Close()
		}
	}()
	select {
	case line := <-secondEntered:
		_ = firstStdin.Close()
		_ = secondStdin.Close()
		released = true
		t.Fatalf("second process entered browser before the first released the profile lock: %q", line)
	case <-time.After(150 * time.Millisecond):
	}
	_ = firstStdin.Close()
	select {
	case err := <-firstDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first renewal did not exit")
	}
	select {
	case <-secondEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("second renewal did not acquire the profile lock")
	}
	_ = secondStdin.Close()
	released = true
	select {
	case err := <-secondDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second renewal did not exit")
	}
}

func TestRenewBrowserLoginRequiredReturnsTerminalAuth(t *testing.T) {
	record := expiredAccessAuth(t, "terminal-browser-login")
	updated, err := renewWithBrowser(context.Background(), record, Credential{DeviceID: record.Metadata["device_id"].(string)}, func(context.Context, *cliproxyauth.Auth, bool) (BrowserResult, error) {
		return BrowserResult{}, ErrBrowserLoginRequired
	}, time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC))
	if !errors.Is(err, ErrBrowserLoginRequired) {
		t.Fatalf("error=%v, want ErrBrowserLoginRequired", err)
	}
	if updated == nil || !updated.RequiresSignIn {
		t.Fatalf("terminal browser state was discarded: %#v", updated)
	}
}
