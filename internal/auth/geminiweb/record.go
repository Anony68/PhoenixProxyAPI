// Package geminiweb stores and loads gemini.google.com cookie credentials.
package geminiweb

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
)

const (
	Provider = "gemini-web"

	MethodBrowser = "browser"
	MethodImport  = "import"
)

// RecordInput is the cookie material used to build one auth record.
type RecordInput struct {
	Cookie     string
	UserAgent  string
	AuthMethod string
	ProxyURL   string
	Now        time.Time
}

// CreateAuthRecord builds a gemini-web auth from a cookie header. The file name derives from a
// hash of __Secure-1PSID, so the same session imported twice replaces one file.
func CreateAuthRecord(in RecordInput) (*auth.Auth, error) {
	cookie := NormalizeCookieInput(in.Cookie)
	psid := CookieValue(cookie, CookiePSID)
	if psid == "" {
		return nil, fmt.Errorf("gemini-web: %s cookie is required", CookiePSID)
	}
	method := strings.TrimSpace(in.AuthMethod)
	if method == "" {
		method = MethodImport
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	sum := sha256.Sum256([]byte(psid))
	id := fmt.Sprintf("%s-%x.json", Provider, sum[:6])
	metadata := map[string]any{
		"type":         Provider,
		"cookie":       cookie,
		"auth_method":  method,
		"last_refresh": now.UTC().Format(time.RFC3339),
	}
	if agent := strings.TrimSpace(in.UserAgent); agent != "" {
		metadata["user_agent"] = agent
	}
	record := &auth.Auth{
		ID:       id,
		Provider: Provider,
		FileName: id,
		Label:    "Gemini Web",
		Status:   auth.StatusActive,
		Metadata: metadata,
	}
	if proxy := strings.TrimSpace(in.ProxyURL); proxy != "" {
		metadata["proxy_url"] = proxy
		record.ProxyURL = proxy
	}
	return record, nil
}

// CookieFromAuth returns the stored cookie header.
func CookieFromAuth(record *auth.Auth) string {
	if record == nil {
		return ""
	}
	return metaString(record.Metadata, "cookie")
}

// UserAgentFromAuth returns the browser user agent stored at login, if any.
func UserAgentFromAuth(record *auth.Auth) string {
	if record == nil {
		return ""
	}
	return metaString(record.Metadata, "user_agent")
}

func metaString(meta map[string]any, key string) string {
	value, _ := meta[key].(string)
	return strings.TrimSpace(value)
}
