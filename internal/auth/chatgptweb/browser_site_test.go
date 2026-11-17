package chatgptweb

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	"github.com/MoeForge/moego/ojson"
)

// Another site gets its own profile folder and passes its URL and login cookie to the helper.
func TestRunSiteBrowserSendsSiteToHelper(t *testing.T) {
	cfg := &config.Config{AuthDir: t.TempDir()}
	site := BrowserSite{Provider: "gemini-web", StartURL: "https://gemini.google.com/app", LoginCookie: "__Secure-1PSID", CookieDomains: []string{"google.com"}, PageURLPrefix: "https://gemini.google.com/"}
	result, err := runSiteBrowserCommand(cfg, site, "gemini-web-state", "socks5://proxy:1", func(name string, args []string, in []byte) ([]byte, error) {
		stdin := ojson.NewDoc(in)
		if stdin.Get("start_url").String() != site.StartURL || stdin.Get("login_cookie").String() != site.LoginCookie ||
			stdin.Get("cookie_domains.0").String() != "google.com" || stdin.Get("page_url_prefix").String() != site.PageURLPrefix ||
			stdin.Get("mode").String() != "login" || stdin.Get("proxy_url").String() != "socks5://proxy:1" {
			t.Fatalf("stdin=%s", in)
		}
		if got, want := stdin.Get("profile_dir").String(), filepath.Join(cfg.AuthDir, "gemini-web", "browser-profiles", "gemini-web-state"); got != want {
			t.Fatalf("profile=%q want %q", got, want)
		}
		return []byte(`{"version":1,"session_token":"s","cookies":[{"name":"__Secure-1PSID","value":"v","domain":".google.com"}]}`), nil
	})
	if err != nil || len(result.Cookies) != 1 {
		t.Fatalf("result=%#v err=%v", result, err)
	}
	if _, err := runSiteBrowserCommand(cfg, BrowserSite{}, "x", "", nil); err == nil {
		t.Fatal("incomplete site must fail")
	}
}

// chatgpt-web keeps the helper defaults: no site fields on stdin.
func TestChatGPTBrowserStdinHasNoSiteFields(t *testing.T) {
	cfg := &config.Config{AuthDir: t.TempDir()}
	_, _ = runBrowserCommand(context.Background(), cfg, mustBrowserAuth(t), true, func(_ string, _ []string, in []byte) ([]byte, error) {
		if ojson.GetBytes(in, "start_url").Exists() || ojson.GetBytes(in, "login_cookie").Exists() {
			t.Fatalf("stdin=%s", in)
		}
		return []byte(`{"version":1,"error":"browser_login_required"}`), nil
	})
}
