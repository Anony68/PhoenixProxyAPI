package geminiweb

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Anony68/PhoenixProxyAPI/internal/auth/chatgptweb"
	"github.com/Anony68/PhoenixProxyAPI/internal/config"
)

func TestNormalizeCookieInput(t *testing.T) {
	cases := map[string]string{
		"":                 "",
		"  psid-value ":    "__Secure-1PSID=psid-value",
		"Cookie: a=1; b=2": "a=1; b=2",
		"__Secure-1PSID=x; Path=/; Domain=.google.com; Secure; HttpOnly; __Secure-1PSIDTS=y": "__Secure-1PSID=x; __Secure-1PSIDTS=y",
		"a=1; empty=; a=3": "a=3",
		`{"__Secure-1PSID":"x","__Secure-1PSIDTS":"y","n":1}`:                                      "__Secure-1PSID=x; __Secure-1PSIDTS=y",
		`{"cookies":{"__Secure-1PSID":" x "}}`:                                                     "__Secure-1PSID=x",
		`[{"name":"__Secure-1PSID","value":"x","domain":".google.com"},{"name":"NID","value":""}]`: "__Secure-1PSID=x",
		`{"cookies":[{"name":"__Secure-1PSIDCC","value":"c"}]}`:                                    "__Secure-1PSIDCC=c",
		`{not json`: "",
	}
	for in, want := range cases {
		if got := NormalizeCookieInput(in); got != want {
			t.Errorf("NormalizeCookieInput(%q) = %q, want %q", in, got, want)
		}
	}
}

// A stale __Secure-1PSIDTS triggers CookieMismatch, so the rotating cookies are dropped before a
// request while __Secure-1PSID and the stable cookies stay, in order.
func TestStripRotatingCookies(t *testing.T) {
	got := StripRotatingCookies("__Secure-1PSID=a; __Secure-1PSIDTS=old; SID=s; __Secure-1PSIDCC=cc; SIDCC=x; HSID=h")
	if want := "__Secure-1PSID=a; SID=s; HSID=h"; got != want {
		t.Fatalf("stripped = %q, want %q", got, want)
	}
}

func TestCreateAuthRecordRequiresPSIDAndIsStable(t *testing.T) {
	if _, err := CreateAuthRecord(RecordInput{Cookie: "NID=1"}); err == nil {
		t.Fatal("expected missing __Secure-1PSID error")
	}
	a, err := CreateAuthRecord(RecordInput{Cookie: "__Secure-1PSID=same; __Secure-1PSIDTS=1"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := CreateAuthRecord(RecordInput{Cookie: "same"})
	if a.ID != b.ID || a.Provider != Provider || a.Metadata["type"] != Provider || a.Metadata["auth_method"] != MethodImport {
		t.Fatalf("a=%s b=%s meta=%v", a.ID, b.ID, a.Metadata["auth_method"])
	}
	// gemini-web does not rotate on a schedule, so it carries no refresh interval.
	if _, ok := a.Metadata["refresh_interval_seconds"]; ok {
		t.Fatal("gemini-web must not set a refresh interval")
	}
}

func TestLoginWithBrowserProfiles(t *testing.T) {
	cfg := &config.Config{AuthDir: t.TempDir()}
	prev := runSiteBrowser
	t.Cleanup(func() { runSiteBrowser = prev })
	result := chatgptweb.BrowserResult{UserAgent: "UA", Cookies: []chatgptweb.BrowserCookie{
		{Name: CookiePSID, Value: "psid", Domain: ".google.com"},
		{Name: CookiePSIDTS, Value: "ts", Domain: ".google.com"},
		{Name: "LSID", Value: "accounts-only", Domain: "accounts.google.com"},
		{Name: "OTZ", Value: "gem", Domain: "gemini.google.com"},
	}}
	runSiteBrowser = func(_ context.Context, _ *config.Config, site chatgptweb.BrowserSite, profileID, _ string) (chatgptweb.BrowserResult, error) {
		if site.Provider != Provider || site.LoginCookie != CookiePSID {
			t.Fatalf("site = %#v", site)
		}
		if err := os.MkdirAll(chatgptweb.SiteProfileDir(cfg.AuthDir, site, profileID), 0o700); err != nil {
			t.Fatal(err)
		}
		return result, nil
	}

	record, err := LoginWithBrowser(context.Background(), cfg, "gemini-web-login-state", true)
	if err != nil {
		t.Fatal(err)
	}
	if got := CookieFromAuth(record); got != "__Secure-1PSID=psid; __Secure-1PSIDTS=ts; OTZ=gem" {
		t.Fatalf("cookie = %q", got)
	}
	if UserAgentFromAuth(record) != "UA" || record.Metadata["auth_method"] != MethodBrowser {
		t.Fatalf("metadata = %v", record.Metadata["auth_method"])
	}
	base := filepath.Join(cfg.AuthDir, Provider, "browser-profiles")
	if _, err := os.Stat(filepath.Join(base, "gemini-web-login-state")); !os.IsNotExist(err) {
		t.Fatal("fresh login profile must move to the saved auth")
	}
	if _, err := os.Stat(chatgptweb.SiteProfileDir(cfg.AuthDir, BrowserSite, record.ID)); err != nil {
		t.Fatal(err)
	}

	// Re-login keeps the target profile in place.
	if _, err := LoginWithBrowser(context.Background(), cfg, "gemini-web-target.json", false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(base, "gemini-web-target")); err != nil {
		t.Fatal(err)
	}

	// A browser without the session cookie is a failed login, and the fresh profile is removed.
	result.Cookies = result.Cookies[2:]
	if _, err := LoginWithBrowser(context.Background(), cfg, "gemini-web-login-2", true); !errors.Is(err, chatgptweb.ErrBrowserLoginRequired) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(base, "gemini-web-login-2")); !os.IsNotExist(err) {
		t.Fatal("failed fresh profile must be removed")
	}
}
