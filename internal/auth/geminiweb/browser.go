package geminiweb

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/Anony68/PhoenixProxyAPI/internal/auth/chatgptweb"
	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	"github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
)

// BrowserSite is the chatgpt-web browser helper pointed at gemini.google.com. Sign-in is done
// once __Secure-1PSID exists and a gemini.google.com tab has settled.
var BrowserSite = chatgptweb.BrowserSite{
	Provider:      Provider,
	StartURL:      "https://gemini.google.com/app",
	LoginCookie:   CookiePSID,
	CookieDomains: []string{"google.com"},
	PageURLPrefix: "https://gemini.google.com/",
}

// runSiteBrowser is swapped in tests so no real browser starts.
var runSiteBrowser = chatgptweb.RunSiteBrowser

// LoginWithBrowser opens a visible browser on the profile keyed by profileID, waits for the user
// to sign in to Google, and returns a saved-ready auth built from the Gemini cookies. Re-login
// passes the existing auth ID so its profile is reused; a new login passes a unique ID, and that
// fresh profile is removed again if login fails.
func LoginWithBrowser(ctx context.Context, cfg *config.Config, profileID string, freshProfile bool) (record *auth.Auth, err error) {
	if cfg == nil {
		return nil, fmt.Errorf("gemini-web: configuration is required")
	}
	loginProfile := chatgptweb.SiteProfileDir(cfg.AuthDir, BrowserSite, profileID)
	if freshProfile {
		defer func() {
			if err != nil {
				_ = os.RemoveAll(loginProfile)
			}
		}()
	}
	result, err := runSiteBrowser(ctx, cfg, BrowserSite, profileID, cfg.ProxyURL)
	if err != nil {
		return nil, err
	}
	record, err = CreateAuthRecord(RecordInput{
		Cookie:     cookieHeaderFromBrowser(result.Cookies),
		UserAgent:  result.UserAgent,
		AuthMethod: MethodBrowser,
		ProxyURL:   cfg.ProxyURL,
	})
	if err != nil {
		return nil, chatgptweb.ErrBrowserLoginRequired
	}
	// A re-login keeps the target's profile in place; the saved auth keeps the target ID.
	if freshProfile {
		savedProfile := chatgptweb.SiteProfileDir(cfg.AuthDir, BrowserSite, record.ID)
		if err := chatgptweb.RelocateProfileDir(loginProfile, savedProfile); err != nil {
			return nil, err
		}
	}
	return record, nil
}

// cookieHeaderFromBrowser keeps the cookies a request to gemini.google.com would carry.
func cookieHeaderFromBrowser(cookies []chatgptweb.BrowserCookie) string {
	parts := make([]string, 0, len(cookies))
	for _, cookie := range cookies {
		domain := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(cookie.Domain)), ".")
		if cookie.Name == "" || cookie.Value == "" || (domain != "google.com" && domain != "gemini.google.com") {
			continue
		}
		parts = append(parts, cookie.Name+"="+cookie.Value)
	}
	return strings.Join(parts, "; ")
}
