package chatgptweb

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
)

var (
	runtimeMu sync.Mutex
	runtimes  = map[string]*Runtime{}
)

// Runtime holds the process-local proxy, user agent, and cookie jar for one auth.
type Runtime struct {
	mu          sync.Mutex
	cacheKey    string
	identityKey string
	proxyURL    string
	userAgent   string
	jar         http.CookieJar
	knownURLs   map[string]struct{}
}

// RuntimeFor returns the runtime shared by every clone of this auth ID.
func RuntimeFor(record *auth.Auth) (*Runtime, error) {
	if record == nil {
		return nil, fmt.Errorf("chatgpt-web: auth is nil")
	}
	id := strings.TrimSpace(record.ID)
	if id == "" {
		return nil, fmt.Errorf("chatgpt-web: auth id required")
	}
	runtimeMu.Lock()
	defer runtimeMu.Unlock()
	key := runtimeCredentialKey(record)
	identityKey := runtimeIdentityKey(record)
	rt := runtimes[id]
	if rt == nil || rt.cacheKey != key {
		var previousCookies map[string][]*http.Cookie
		previousAgent := ""
		if rt != nil && rt.identityKey == identityKey {
			// Compatible token rotation gets a fresh runtime but deliberately
			// carries the same account's cookies and browser fingerprint forward.
			previousCookies = rt.CookieSnapshot()
			previousAgent = rt.UserAgent()
		}
		if rt != nil {
			rt.Close()
		}
		jar, err := cookiejar.New(nil)
		if err != nil {
			return nil, fmt.Errorf("chatgpt-web: cookie jar: %w", err)
		}
		rt = &Runtime{jar: jar, proxyURL: runtimeProxy(record), cacheKey: key, identityKey: identityKey, knownURLs: make(map[string]struct{}), userAgent: previousAgent}
		for rawURL, cookies := range previousCookies {
			rt.StoreCookies(rawURL, cookies)
		}
		runtimes[id] = rt
	}
	record.Runtime = rt
	return rt, nil
}

func runtimeProxy(record *auth.Auth) string {
	if record == nil {
		return ""
	}
	if proxy := strings.TrimSpace(record.ProxyURL); proxy != "" {
		return proxy
	}
	return metaString(record.Metadata, "proxy_url")
}

func runtimeIdentityKey(record *auth.Auth) string {
	parts := []string{runtimeProxy(record), metaString(record.Metadata, "account_id"), metaString(record.Metadata, "email"), metaString(record.Metadata, "device_id")}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return fmt.Sprintf("%x", sum[:])
}

func runtimeCredentialKey(record *auth.Auth) string {
	// Hash the generation so incompatible credentials never share jars or proxy
	// state, without retaining a second plaintext credential copy in the cache.
	parts := []string{
		runtimeProxy(record),
		metaString(record.Metadata, "account_id"), metaString(record.Metadata, "email"),
		metaString(record.Metadata, "device_id"), metaString(record.Metadata, "auth_method"),
		metaString(record.Metadata, "access_token"), metaString(record.Metadata, "refresh_token"),
		metaString(record.Metadata, "session_token"), metaString(record.Metadata, "last_refresh"),
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return fmt.Sprintf("%x", sum[:])
}

// Close releases runtime resources.
func (r *Runtime) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.jar = nil
	r.knownURLs = nil
	r.mu.Unlock()
}

// ImportBrowserCookies replaces this runtime's jar and records the browser user agent.
func (r *Runtime) ImportBrowserCookies(cookies []BrowserCookie, userAgent string) error {
	if r == nil {
		return fmt.Errorf("chatgpt-web: runtime is nil")
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return fmt.Errorf("chatgpt-web: cookie jar: %w", err)
	}
	grouped := map[string][]*http.Cookie{}
	for _, cookie := range cookies {
		if strings.TrimSpace(cookie.Name) == "" {
			continue
		}
		rawURL := cookieRequestURL(cookie.Domain)
		grouped[rawURL] = append(grouped[rawURL], toHTTPCookie(cookie))
	}
	for rawURL, list := range grouped {
		target, errParse := url.Parse(rawURL)
		if errParse != nil {
			return fmt.Errorf("chatgpt-web: cookie url: %w", errParse)
		}
		jar.SetCookies(target, list)
	}
	r.mu.Lock()
	r.jar = jar
	r.knownURLs = make(map[string]struct{})
	for rawURL := range grouped {
		r.knownURLs[rawURL] = struct{}{}
	}
	if agent := strings.TrimSpace(userAgent); agent != "" {
		r.userAgent = agent
	}
	r.mu.Unlock()
	return nil
}

// Cookies returns the jar cookies that would be sent to rawURL.
func (r *Runtime) Cookies(rawURL string) []*http.Cookie {
	if r == nil {
		return nil
	}
	target, err := url.Parse(rawURL)
	if err != nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.jar == nil {
		return nil
	}
	return append([]*http.Cookie(nil), r.jar.Cookies(target)...)
}

// StoreCookies merges response cookies into the durable per-auth runtime jar.
func (r *Runtime) StoreCookies(rawURL string, cookies []*http.Cookie) {
	if r == nil || len(cookies) == 0 {
		return
	}
	target, err := url.Parse(rawURL)
	if err != nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.jar == nil {
		return
	}
	r.jar.SetCookies(target, cookies)
	if r.knownURLs == nil {
		r.knownURLs = make(map[string]struct{})
	}
	r.knownURLs[rawURL] = struct{}{}
}

// CookieSnapshot returns all known cookie origins for rebuilding a TLS client.
func (r *Runtime) CookieSnapshot() map[string][]*http.Cookie {
	out := make(map[string][]*http.Cookie)
	if r == nil {
		return out
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.jar == nil {
		return out
	}
	for rawURL := range r.knownURLs {
		target, err := url.Parse(rawURL)
		if err != nil {
			continue
		}
		out[rawURL] = append([]*http.Cookie(nil), r.jar.Cookies(target)...)
	}
	return out
}

// ProxyURL returns the proxy stored for this auth.
func (r *Runtime) ProxyURL() string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.proxyURL
}

// UserAgent returns the browser user agent stored for this auth.
func (r *Runtime) UserAgent() string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.userAgent
}

func cookieRequestURL(domain string) string {
	host := strings.TrimPrefix(strings.TrimSpace(domain), ".")
	if host == "" {
		host = "chatgpt.com"
	}
	return "https://" + host + "/"
}

func toHTTPCookie(cookie BrowserCookie) *http.Cookie {
	path := cookie.Path
	if path == "" {
		path = "/"
	}
	out := &http.Cookie{
		Name:     cookie.Name,
		Value:    cookie.Value,
		Domain:   strings.TrimPrefix(strings.TrimSpace(cookie.Domain), "."),
		Path:     path,
		Secure:   cookie.Secure,
		HttpOnly: cookie.HTTPOnly,
	}
	if cookie.Expires > 0 {
		out.Expires = time.Unix(cookie.Expires, 0).UTC()
	}
	switch strings.ToLower(cookie.SameSite) {
	case "lax":
		out.SameSite = http.SameSiteLaxMode
	case "strict":
		out.SameSite = http.SameSiteStrictMode
	case "none":
		out.SameSite = http.SameSiteNoneMode
	}
	return out
}
