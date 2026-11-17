package chatgptweb

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/auth/codex"
	"github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	"github.com/MoeForge/moego/ojson"
	log "github.com/sirupsen/logrus"
	"golang.org/x/sync/singleflight"
)

const (
	forceBrowserCookieRecoveryMetadataKey = "chatgpt_web_force_browser"

	refreshClientID    = "pdlLIX2Y72MIl2rhLhTE9VV9bN905kBh"
	refreshRedirectURI = "com.openai.chat://auth.openai.com/ios/com.openai.chat/callback"

	refreshBaseURL = "https://auth.openai.com"
	sessionBaseURL = "https://chatgpt.com"
	sessionCookie  = "__Secure-next-auth.session-token"
)

// ErrBrowserLoginRequired is the automatic-refresh failure when no grant can run and login must be interactive.
var ErrBrowserLoginRequired = errors.New("chatgpt-web browser_login_required")

// RequireBrowserCookieRecovery marks a 403 recovery so a successful grant does
// not bypass the same-auth browser profile and its Cloudflare cookies.
func RequireBrowserCookieRecovery(record *auth.Auth) {
	if record == nil {
		return
	}
	if record.Metadata == nil {
		record.Metadata = make(map[string]any)
	}
	record.Metadata[forceBrowserCookieRecoveryMetadataKey] = true
}

var (
	renewGroup singleflight.Group
	grantHTTP  = &http.Client{}
)

// BrowserCookie is one cookie exported by the browser helper.
type BrowserCookie struct {
	Name     string
	Value    string
	Domain   string
	Path     string
	SameSite string
	Expires  int64
	Secure   bool
	HTTPOnly bool
}

// BrowserResult is the credential material returned by one browser helper run.
type BrowserResult struct {
	AccessToken  string
	SessionToken string
	Email        string
	UserAgent    string
	ExpiresAt    time.Time
	Cookies      []BrowserCookie
}

// BrowserFunc renews one auth through the browser helper. login is true only for an interactive login.
type BrowserFunc func(context.Context, *auth.Auth, bool) (BrowserResult, error)

// Renew refreshes one auth by refresh grant, then session grant, then the browser helper.
// It does not write the auth file.
func Renew(ctx context.Context, record *auth.Auth, browser BrowserFunc, now time.Time) (*auth.Auth, error) {
	if record == nil {
		return nil, fmt.Errorf("chatgpt-web: auth is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	key := strings.TrimSpace(record.ID)
	if key == "" {
		return nil, fmt.Errorf("chatgpt-web: auth id required")
	}
	result, err, _ := renewGroup.Do(key, func() (any, error) {
		var updated *auth.Auth
		err := codex.WithFileLock(renewalLockBase(record), func() error {
			var errRenew error
			updated, errRenew = renewOnce(context.WithValue(ctx, browserProfileLockContextKey{}, true), record, browser, now)
			return errRenew
		})
		return updated, err
	})
	updated, _ := result.(*auth.Auth)
	return updated, err
}

type browserProfileLockContextKey struct{}

func renewalLockBase(record *auth.Auth) string {
	path := ""
	if record != nil {
		if record.Attributes != nil {
			path = strings.TrimSpace(record.Attributes[auth.AttributePath])
		}
		if path == "" {
			path = strings.TrimSpace(record.FileName)
		}
		if path == "" {
			path = strings.TrimSpace(record.ID)
		}
	}
	if absolute, err := filepath.Abs(path); err == nil {
		path = absolute
	}
	return filepath.Join(filepath.Dir(path), "chatgpt-web", "browser-profiles", profileKey(record), "renewal")
}

func renewalLockBaseForAuthDir(authDir string, record *auth.Auth) string {
	return filepath.Join(profileDir(authDir, record), "renewal")
}

func renewOnce(ctx context.Context, record *auth.Auth, browser BrowserFunc, now time.Time) (*auth.Auth, error) {
	cred, err := CredentialFromAuth(record)
	if err != nil {
		return nil, err
	}
	if accessUsable(cred, now.Add(renewBeforeExpiry)) && !sessionRefreshDue(record, cred, now) {
		return record.Clone(), nil
	}
	if cred.RefreshToken != "" {
		updated, errRefresh := renewRefreshWithBaseURL(ctx, record, refreshBaseURL, now)
		if errRefresh == nil {
			if forceBrowserCookieRecovery(record) && updated != nil {
				return renewCookiesAfterGrant(ctx, updated, browser, now)
			}
			return updated, nil
		}
		if updated != nil && updated.RequiresSignIn {
			return updated, errRefresh
		}
	}
	if cred.SessionToken != "" {
		updated, errSession := renewSessionWithBaseURL(ctx, record, sessionBaseURL, now)
		if errSession == nil {
			if forceBrowserCookieRecovery(record) && updated != nil {
				return renewCookiesAfterGrant(ctx, updated, browser, now)
			}
			return updated, nil
		}
		if updated != nil && updated.RequiresSignIn {
			return updated, errSession
		}
	}
	return renewWithBrowser(ctx, record, cred, browser, now)
}

func forceBrowserCookieRecovery(record *auth.Auth) bool {
	if record == nil || record.Metadata == nil {
		return false
	}
	forced, _ := record.Metadata[forceBrowserCookieRecoveryMetadataKey].(bool)
	return forced
}

func renewCookiesAfterGrant(ctx context.Context, record *auth.Auth, browser BrowserFunc, now time.Time) (*auth.Auth, error) {
	cred, err := CredentialFromAuth(record)
	if err != nil {
		return nil, err
	}
	return renewWithBrowser(ctx, record, cred, browser, now)
}

func renewWithBrowser(ctx context.Context, record *auth.Auth, cred Credential, browser BrowserFunc, now time.Time) (*auth.Auth, error) {
	if browser == nil {
		updated := record.Clone()
		updated.RequiresSignIn = true
		return updated, ErrBrowserLoginRequired
	}
	result, err := browser(ctx, record, false)
	if err == nil {
		result, err = completeBrowserResult(ctx, record, result, now)
	}
	if err != nil {
		if errors.Is(err, ErrBrowserLoginRequired) {
			updated := record.Clone()
			updated.RequiresSignIn = true
			return updated, err
		}
		return nil, err
	}
	if result.AccessToken != "" {
		cred.AccessToken = result.AccessToken
	}
	if result.SessionToken != "" {
		cred.SessionToken = result.SessionToken
	}
	if result.Email != "" {
		cred.Email = result.Email
	}
	if !result.ExpiresAt.IsZero() {
		cred.ExpiresAt = result.ExpiresAt.UTC()
	}
	cred.AuthMethod = MethodBrowser
	updated, err := applyRenewed(record, cred, now)
	if err != nil {
		return nil, err
	}
	rt, err := RuntimeFor(updated)
	if err != nil {
		return nil, err
	}
	if err := rt.ImportBrowserCookies(result.Cookies, result.UserAgent); err != nil {
		return nil, err
	}
	updated.Runtime = rt
	return updated, nil
}

// completeBrowserResult fills the access token of a browser result that carries only the
// session cookie. The helper never scripts the page (that re-triggers Cloudflare), so the
// token comes from the same /api/auth/session grant scheduled renewal uses.
func completeBrowserResult(ctx context.Context, owner *auth.Auth, result BrowserResult, now time.Time) (BrowserResult, error) {
	// A cookie-only result (Cloudflare recovery after a grant) has nothing to exchange.
	if result.AccessToken != "" || result.SessionToken == "" {
		return result, nil
	}
	tmp := &auth.Auth{ID: owner.ID, Provider: Provider, ProxyURL: owner.ProxyURL, Metadata: map[string]any{
		"type":          Provider,
		"auth_method":   MethodSession,
		"session_token": result.SessionToken,
		"device_id":     uuid.NewString(),
	}}
	updated, err := sessionGrant(ctx, tmp, sessionBaseURL, now)
	if err != nil {
		return result, err
	}
	cred, err := CredentialFromAuth(updated)
	if err != nil {
		return result, err
	}
	result.AccessToken = cred.AccessToken
	result.ExpiresAt = cred.ExpiresAt
	result.SessionToken = cred.SessionToken
	if result.Email == "" {
		result.Email = cred.Email
	}
	return result, nil
}

// sessionGrant is swapped in tests.
var sessionGrant = renewSessionWithBaseURL

func renewRefreshWithBaseURL(ctx context.Context, record *auth.Auth, baseURL string, now time.Time) (*auth.Auth, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cred, err := CredentialFromAuth(record)
	if err != nil {
		return nil, err
	}
	if cred.RefreshToken == "" {
		return nil, fmt.Errorf("chatgpt-web: refresh token required")
	}
	body, err := refreshBody(cred.RefreshToken)
	if err != nil {
		return nil, err
	}
	header := make(http.Header)
	header.Set("Content-Type", "application/json")
	header.Set("Accept", "application/json")
	resp, payload, err := doGrant(ctx, record, http.MethodPost, grantURL(baseURL, "/oauth/token"), body, header)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return grantFailure(record, resp.StatusCode, payload)
	}
	doc := ojson.NewDoc(payload)
	access := doc.Get("access_token").String()
	if access == "" {
		return nil, fmt.Errorf("chatgpt-web: refresh response missing access token")
	}
	cred.AccessToken = access
	cred.AuthMethod = MethodRefresh
	if next := doc.Get("refresh_token").String(); next != "" {
		cred.RefreshToken = next
	}
	if seconds := doc.Get("expires_in").Int(); seconds > 0 {
		cred.ExpiresAt = now.UTC().Add(time.Duration(seconds) * time.Second)
	}
	return applyRenewed(record, cred, now)
}

func renewSessionWithBaseURL(ctx context.Context, record *auth.Auth, baseURL string, now time.Time) (*auth.Auth, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cred, err := CredentialFromAuth(record)
	if err != nil {
		return nil, err
	}
	if cred.SessionToken == "" {
		return nil, fmt.Errorf("chatgpt-web: session token required")
	}
	header := make(http.Header)
	header.Set("Accept", "*/*")
	header.Set("Cookie", sessionCookie+"="+cred.SessionToken)
	resp, payload, err := doGrant(ctx, record, http.MethodGet, grantURL(baseURL, "/api/auth/session"), nil, header)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return grantFailure(record, resp.StatusCode, payload)
	}
	doc := ojson.NewDoc(payload)
	access := doc.Get("accessToken").String()
	if access == "" {
		return nil, fmt.Errorf("chatgpt-web: session response missing access token")
	}
	cred.AccessToken = access
	cred.AuthMethod = MethodSession
	if email := doc.Get("user.email").String(); email != "" {
		cred.Email = email
	}
	if raw := doc.Get("expires").String(); raw != "" {
		parsed, errParse := time.Parse(time.RFC3339, raw)
		if errParse != nil {
			return nil, fmt.Errorf("chatgpt-web: parse session expiry: %w", errParse)
		}
		cred.ExpiresAt = parsed.UTC()
	}
	for _, cookie := range resp.Cookies() {
		if cookie.Name == sessionCookie && cookie.Value != "" {
			cred.SessionToken = cookie.Value
		}
	}
	return applyRenewed(record, cred, now)
}

func refreshBody(refreshToken string) ([]byte, error) {
	doc := ojson.NewDocString("{}")
	for _, field := range []struct {
		key   string
		value string
	}{
		{"redirect_uri", refreshRedirectURI},
		{"grant_type", "refresh_token"},
		{"client_id", refreshClientID},
		{"refresh_token", refreshToken},
	} {
		if err := doc.Set(field.key, field.value); err != nil {
			return nil, fmt.Errorf("chatgpt-web: encode refresh body: %w", err)
		}
	}
	return doc.Bytes(), nil
}

func doGrant(ctx context.Context, record *auth.Auth, method, rawURL string, body []byte, header http.Header) (*http.Response, []byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, reader)
	if err != nil {
		return nil, nil, fmt.Errorf("chatgpt-web: create grant request: %w", err)
	}
	for key, values := range header {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	client, err := grantClientForAuth(record)
	if err != nil {
		return nil, nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("chatgpt-web: grant request: %w", err)
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.Errorf("chatgpt-web: close grant response: %v", errClose)
		}
	}()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, fmt.Errorf("chatgpt-web: read grant response: %w", err)
	}
	return resp, payload, nil
}

type runtimeGrantCookieJar struct{ rt *Runtime }

func (j runtimeGrantCookieJar) Cookies(rawURL *url.URL) []*http.Cookie {
	if j.rt == nil || rawURL == nil {
		return nil
	}
	return j.rt.Cookies(rawURL.String())
}

func (j runtimeGrantCookieJar) SetCookies(rawURL *url.URL, cookies []*http.Cookie) {
	if j.rt != nil && rawURL != nil {
		j.rt.StoreCookies(rawURL.String(), cookies)
	}
}

func grantClientForAuth(record *auth.Auth) (*http.Client, error) {
	base := grantHTTP
	if base == nil {
		base = &http.Client{}
	}
	client := *base
	if rt, err := RuntimeFor(record); err == nil {
		client.Jar = runtimeGrantCookieJar{rt: rt}
	}
	proxy := authProxy(record)
	if proxy == "" {
		return &client, nil
	}
	proxyURL, err := url.Parse(proxy)
	if err != nil {
		return nil, fmt.Errorf("chatgpt-web: grant proxy: %w", err)
	}
	var transport *http.Transport
	if baseTransport, ok := base.Transport.(*http.Transport); ok && baseTransport != nil {
		transport = baseTransport.Clone()
	} else if base.Transport == nil {
		transport = http.DefaultTransport.(*http.Transport).Clone()
	} else {
		// A custom RoundTripper is a deterministic test transport; retain it.
		return &client, nil
	}
	transport.Proxy = http.ProxyURL(proxyURL)
	client.Transport = transport
	return &client, nil
}

func grantFailure(record *auth.Auth, status int, payload []byte) (*auth.Auth, error) {
	if invalidGrant(status, payload) {
		updated := record.Clone()
		updated.RequiresSignIn = true
		return updated, fmt.Errorf("chatgpt-web: invalid_grant")
	}
	return nil, fmt.Errorf("chatgpt-web: grant status %d", status)
}

func invalidGrant(status int, payload []byte) bool {
	if status != http.StatusBadRequest && status != http.StatusUnauthorized && status != 0 {
		return false
	}
	return ojson.NewDoc(payload).Get("error").String() == "invalid_grant"
}

func applyRenewed(record *auth.Auth, cred Credential, now time.Time) (*auth.Auth, error) {
	updated := record.Clone()
	updated.Storage = nil
	delete(updated.Metadata, forceBrowserCookieRecoveryMetadataKey)
	updated.Metadata["requires_sign_in"] = false
	updated.RequiresSignIn = false
	if err := ApplyCredential(updated, cred, now); err != nil {
		return nil, err
	}
	return updated, nil
}

const (
	// renewBeforeExpiry renews an access token this long before it expires.
	renewBeforeExpiry = 7 * 24 * time.Hour
	// sessionRefreshInterval re-reads /api/auth/session this often so ChatGPT keeps extending
	// the session cookie; a session left unused can expire before the access token does.
	sessionRefreshInterval = 24 * time.Hour
)

// sessionRefreshDue reports a session-token credential whose last renewal is older than
// sessionRefreshInterval (or unknown).
func sessionRefreshDue(record *auth.Auth, cred Credential, now time.Time) bool {
	if cred.SessionToken == "" || record == nil {
		return false
	}
	last, err := time.Parse(time.RFC3339Nano, metaString(record.Metadata, "last_refresh"))
	return err != nil || now.Sub(last) >= sessionRefreshInterval
}

func accessUsable(cred Credential, now time.Time) bool {
	if strings.TrimSpace(cred.AccessToken) == "" {
		return false
	}
	if cred.ExpiresAt.IsZero() {
		return true
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return cred.ExpiresAt.After(now)
}

func grantURL(baseURL, path string) string {
	return strings.TrimRight(strings.TrimSpace(baseURL), "/") + path
}
