package chatgptweb

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cliproxyauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	"github.com/MoeForge/moego/ojson"
)

func TestRenewSessionPersistsRotatedToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "__Secure-next-auth.session-token", Value: "rotated"})
		_, _ = w.Write([]byte(`{"accessToken":"new-access","expires":"2026-11-16T01:00:00Z"}`))
	}))
	defer srv.Close()
	auth := authWithSession("old-session")
	updated, err := renewSessionWithBaseURL(context.Background(), auth, srv.URL, time.Now().UTC())
	if err != nil || updated.Metadata["session_token"] != "rotated" || updated.Metadata["access_token"] != "new-access" {
		t.Fatalf("updated=%#v err=%v", updated, err)
	}
}

func TestRenewRefreshPreservesRotatedToken(t *testing.T) {
	now := time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, errRead := io.ReadAll(r.Body)
		if errRead != nil {
			t.Errorf("read body: %v", errRead)
		}
		doc := ojson.NewDoc(body)
		if doc.Get("refresh_token").String() != "refresh-1" || doc.Get("client_id").String() != refreshClientID || doc.Get("grant_type").String() != "refresh_token" {
			t.Errorf("refresh body = %s", body)
		}
		_, _ = w.Write([]byte(`{"access_token":"access-2","refresh_token":"refresh-2","expires_in":3600}`))
	}))
	defer srv.Close()
	record, err := CreateAuthRecord(RecordInput{RefreshToken: "refresh-1", AuthMethod: MethodRefresh, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	updated, err := renewRefreshWithBaseURL(context.Background(), record, srv.URL, now)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Metadata["refresh_token"] != "refresh-2" || updated.Metadata["access_token"] != "access-2" {
		t.Fatalf("tokens = %#v", updated.Metadata)
	}
	if updated.Metadata["expired"] != now.Add(time.Hour).Format(time.RFC3339) {
		t.Fatalf("expired = %v", updated.Metadata["expired"])
	}
}

func TestRenewConcurrentBrowserCallsOnce(t *testing.T) {
	record := expiredAccessAuth(t, "concurrent")
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	browser := func(ctx context.Context, auth *cliproxyauth.Auth, login bool) (BrowserResult, error) {
		if login {
			t.Errorf("automatic renewal requested interactive login")
		}
		calls.Add(1)
		once.Do(func() { close(started) })
		<-release
		return BrowserResult{
			AccessToken:  "browser-access",
			SessionToken: "browser-session",
			UserAgent:    "UA-test",
			ExpiresAt:    time.Date(2026, 11, 16, 2, 0, 0, 0, time.UTC),
			Cookies:      []BrowserCookie{{Name: "cf_clearance", Value: "secret", Domain: "chatgpt.com", Path: "/"}},
		}, nil
	}

	const goroutines = 8
	var entry sync.WaitGroup
	entry.Add(goroutines)
	ready := make(chan struct{})
	var inFlight sync.WaitGroup
	inFlight.Add(goroutines)
	var done sync.WaitGroup
	errors := make(chan error, goroutines)
	for i := 0; i < goroutines; i++ {
		done.Add(1)
		go func() {
			defer done.Done()
			entry.Done()
			<-ready
			inFlight.Done()
			updated, err := Renew(context.Background(), record, browser, time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC))
			if err != nil {
				errors <- err
				return
			}
			if updated.Metadata["access_token"] != "browser-access" || updated.Metadata["session_token"] != "browser-session" {
				errors <- errString("browser tokens were not stored")
			}
		}()
	}
	entry.Wait()
	close(ready)
	<-started
	inFlight.Wait()
	if got := calls.Load(); got != 1 {
		close(release)
		t.Fatalf("browser calls while blocked = %d", got)
	}
	close(release)
	done.Wait()
	close(errors)
	for err := range errors {
		t.Error(err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("browser calls = %d", got)
	}
	rt, err := RuntimeFor(record)
	if err != nil {
		t.Fatal(err)
	}
	if cookies := rt.Cookies("https://chatgpt.com"); len(cookies) != 1 || cookies[0].Name != "cf_clearance" || cookies[0].Value != "secret" {
		t.Fatalf("cookies = %#v", cookies)
	}
}

func TestRenewInvalidGrantRequiresSignIn(t *testing.T) {
	now := time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
	}))
	defer srv.Close()
	record, err := CreateAuthRecord(RecordInput{RefreshToken: "dead", AuthMethod: MethodRefresh, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	updated, err := renewRefreshWithBaseURL(context.Background(), record, srv.URL, now)
	if err == nil || updated == nil || !updated.RequiresSignIn {
		t.Fatalf("updated=%#v err=%v", updated, err)
	}
}

func authWithSession(token string) *cliproxyauth.Auth {
	record, err := CreateAuthRecord(RecordInput{
		SessionToken: token,
		AuthMethod:   MethodSession,
		DeviceID:     "11111111-1111-1111-1111-111111111111",
		Now:          time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		panic(err)
	}
	return record
}

func mustAuth(t *testing.T, id string) *cliproxyauth.Auth {
	t.Helper()
	record, err := CreateAuthRecord(RecordInput{
		AccessToken: "opaque-" + id,
		AuthMethod:  MethodAccess,
		Now:         time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	record.ID = "chatgpt-web-" + id
	return record
}

func expiredAccessAuth(t *testing.T, id string) *cliproxyauth.Auth {
	t.Helper()
	record, err := CreateAuthRecord(RecordInput{
		AccessToken: "opaque-" + id,
		AuthMethod:  MethodAccess,
		ExpiresAt:   time.Date(2026, 11, 15, 23, 0, 0, 0, time.UTC),
		Now:         time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	record.ID = "chatgpt-web-" + id
	return record
}

type errString string

func (e errString) Error() string { return string(e) }

// A session-token credential is renewed daily even while its access token is still valid,
// so ChatGPT keeps extending the session cookie.
func TestSessionRefreshDue(t *testing.T) {
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	cred := Credential{SessionToken: "s", AccessToken: "a", ExpiresAt: now.Add(60 * 24 * time.Hour)}
	record := func(last time.Time) *cliproxyauth.Auth {
		return &cliproxyauth.Auth{ID: "x", Metadata: map[string]any{"last_refresh": last.Format(time.RFC3339Nano)}}
	}
	if sessionRefreshDue(record(now.Add(-time.Hour)), cred, now) {
		t.Fatal("refreshed an hour ago: not due")
	}
	if !sessionRefreshDue(record(now.Add(-25*time.Hour)), cred, now) {
		t.Fatal("refreshed 25h ago: due")
	}
	if sessionRefreshDue(record(now.Add(-25*time.Hour)), Credential{AccessToken: "a"}, now) {
		t.Fatal("no session token: never due")
	}
	if !accessUsable(cred, now.Add(renewBeforeExpiry)) || accessUsable(Credential{AccessToken: "a", ExpiresAt: now.Add(3 * 24 * time.Hour)}, now.Add(renewBeforeExpiry)) {
		t.Fatal("access tokens renew within renewBeforeExpiry of expiry")
	}
}

// A browser result with only the session cookie gets its access token from the session grant.
func TestCompleteBrowserResultUsesSessionGrant(t *testing.T) {
	prev := sessionGrant
	t.Cleanup(func() { sessionGrant = prev })
	sessionGrant = func(_ context.Context, record *cliproxyauth.Auth, _ string, now time.Time) (*cliproxyauth.Auth, error) {
		if metaString(record.Metadata, "session_token") != "sess" {
			t.Fatalf("grant got session %q", metaString(record.Metadata, "session_token"))
		}
		updated := record.Clone()
		return updated, ApplyCredential(updated, Credential{AccessToken: "acc", SessionToken: "sess2", Email: "a@b.c", AuthMethod: MethodSession, DeviceID: "d", ExpiresAt: now.Add(time.Hour)}, now)
	}
	got, err := completeBrowserResult(context.Background(), &cliproxyauth.Auth{ID: "x"}, BrowserResult{SessionToken: "sess"}, time.Now())
	if err != nil || got.AccessToken != "acc" || got.SessionToken != "sess2" || got.Email != "a@b.c" || got.ExpiresAt.IsZero() {
		t.Fatalf("got %+v err=%v", got, err)
	}
	cookieOnly, err := completeBrowserResult(context.Background(), &cliproxyauth.Auth{ID: "x"}, BrowserResult{UserAgent: "ua"}, time.Now())
	if err != nil || cookieOnly.AccessToken != "" {
		t.Fatalf("cookie-only result must pass through: %+v %v", cookieOnly, err)
	}
}
