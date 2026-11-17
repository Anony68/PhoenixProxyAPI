package chatgptweb

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	_ "embed"
	"github.com/Anony68/PhoenixProxyAPI/internal/auth/codex"
	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	"github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	"github.com/MoeForge/moego/ojson"
)

//go:embed browserhelper/token_keeper.js
var tokenKeeperJS []byte

// RunBrowser materializes the helper and runs one login or refresh.
// Tokens and cookies travel on stdin and stdout, never on the command line.
func RunBrowser(ctx context.Context, cfg *config.Config, record *auth.Auth, login bool) (BrowserResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	run := func() (BrowserResult, error) {
		return runBrowserCommand(ctx, cfg, record, login, func(name string, args []string, in []byte) ([]byte, error) {
			return execBrowser(ctx, name, args, in)
		})
	}
	if held, _ := ctx.Value(browserProfileLockContextKey{}).(bool); held {
		return run()
	}
	if cfg == nil || strings.TrimSpace(cfg.AuthDir) == "" {
		return BrowserResult{}, fmt.Errorf("chatgpt-web: auth dir required")
	}
	var result BrowserResult
	err := codex.WithFileLock(renewalLockBaseForAuthDir(cfg.AuthDir, record), func() error {
		var errRun error
		result, errRun = run()
		return errRun
	})
	return result, err
}

// LoginWithBrowser opens a visible browser on the profile keyed by profileID, waits for the
// user to sign in, and returns the saved-ready auth with the browser cookies already loaded
// into its runtime jar. Re-login passes the existing auth ID so its own profile is reused; a
// new login passes a unique ID, and that fresh profile is removed again if login fails.
func LoginWithBrowser(ctx context.Context, cfg *config.Config, profileID string, freshProfile bool) (record *auth.Auth, err error) {
	if cfg == nil {
		return nil, fmt.Errorf("chatgpt-web: configuration is required")
	}
	placeholder := &auth.Auth{ID: profileID, ProxyURL: cfg.ProxyURL}
	if freshProfile {
		defer func() {
			if err != nil {
				_ = os.RemoveAll(profileDir(cfg.AuthDir, placeholder))
			}
		}()
	}
	result, err := RunBrowser(ctx, cfg, placeholder, true)
	if err == nil {
		result, err = completeBrowserResult(ctx, placeholder, result, time.Now().UTC())
	}
	if err == nil && result.AccessToken == "" {
		err = ErrBrowserLoginRequired
	}
	if err != nil {
		return nil, err
	}
	record, err = CreateAuthRecord(RecordInput{
		AccessToken:  result.AccessToken,
		SessionToken: result.SessionToken,
		Email:        result.Email,
		AuthMethod:   MethodBrowser,
		ProxyURL:     cfg.ProxyURL,
		ExpiresAt:    result.ExpiresAt,
	})
	if err != nil {
		return nil, err
	}
	if err := RelocateBrowserProfile(cfg.AuthDir, placeholder, record); err != nil {
		return nil, err
	}
	rt, err := RuntimeFor(record)
	if err != nil {
		return nil, err
	}
	if err := rt.ImportBrowserCookies(result.Cookies, result.UserAgent); err != nil {
		return nil, err
	}
	return record, nil
}

func runBrowserCommand(ctx context.Context, cfg *config.Config, record *auth.Auth, login bool, run func(name string, args []string, in []byte) ([]byte, error)) (BrowserResult, error) {
	if cfg == nil || strings.TrimSpace(cfg.AuthDir) == "" {
		return BrowserResult{}, fmt.Errorf("chatgpt-web: auth dir required")
	}
	if run == nil {
		return BrowserResult{}, fmt.Errorf("chatgpt-web: browser command required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	script, err := materializeHelper(cfg.AuthDir)
	if err != nil {
		return BrowserResult{}, err
	}
	profile, err := prepareProfile(cfg.AuthDir, record)
	if err != nil {
		return BrowserResult{}, err
	}
	stdin, err := browserStdin(cfg, record, profile, login)
	if err != nil {
		return BrowserResult{}, err
	}
	node := strings.TrimSpace(cfg.ChatGPTWeb.Browser.NodeBinary)
	if node == "" {
		node = "node"
	}
	out, errRun := run(node, []string{script}, stdin)
	return finishBrowser(out, errRun)
}

func execBrowser(ctx context.Context, name string, args []string, in []byte) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = bytes.NewReader(in)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = os.Stderr
	// On cancel send SIGTERM first: the helper then closes the browser it launched.
	// SIGKILL follows only if the helper has not exited after WaitDelay.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second
	if err := cmd.Run(); err != nil {
		return stdout.Bytes(), fmt.Errorf("chatgpt-web: browser helper exited: %w", err)
	}
	return stdout.Bytes(), nil
}

func materializeHelper(authDir string) (string, error) {
	dir := filepath.Join(authDir, "chatgpt-web", "runtime")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("chatgpt-web: helper runtime: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", fmt.Errorf("chatgpt-web: helper runtime: %w", err)
	}
	script := filepath.Join(dir, "token_keeper.js")
	if err := os.WriteFile(script, tokenKeeperJS, 0o600); err != nil {
		return "", fmt.Errorf("chatgpt-web: helper script: %w", err)
	}
	return script, nil
}

func prepareProfile(authDir string, record *auth.Auth) (string, error) {
	dir := profileDir(authDir, record)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("chatgpt-web: browser profile: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", fmt.Errorf("chatgpt-web: browser profile: %w", err)
	}
	return dir, nil
}

func profileDir(authDir string, record *auth.Auth) string {
	return filepath.Join(authDir, "chatgpt-web", "browser-profiles", profileKey(record))
}

func profileKey(record *auth.Auth) string {
	key := "login"
	if record != nil {
		key = strings.TrimSpace(record.ID)
	}
	key = strings.TrimSuffix(key, ".json")
	key = strings.NewReplacer("/", "_", "\\", "_").Replace(key)
	if key == "" || key == "." || key == ".." {
		return "login"
	}
	return key
}

// RelocateBrowserProfile moves the profile used for a login onto the saved auth key. The login
// profile holds the newest session, so it replaces an older profile of the same account.
func RelocateBrowserProfile(authDir string, from, to *auth.Auth) error {
	return RelocateProfileDir(profileDir(authDir, from), profileDir(authDir, to))
}

// RelocateProfileDir moves a login profile directory onto dst, replacing an older profile there.
func RelocateProfileDir(src, dst string) error {
	if src == dst {
		return nil
	}
	if _, err := os.Stat(src); err != nil {
		return nil
	}
	if err := os.RemoveAll(dst); err != nil {
		return fmt.Errorf("chatgpt-web: browser profile: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return fmt.Errorf("chatgpt-web: browser profile: %w", err)
	}
	if err := os.Rename(src, dst); err != nil {
		return fmt.Errorf("chatgpt-web: browser profile: %w", err)
	}
	return nil
}

func browserStdin(cfg *config.Config, record *auth.Auth, profile string, login bool) ([]byte, error) {
	mode := "refresh"
	if login {
		mode = "login"
	}
	doc := ojson.NewDocString("{}")
	sets := []struct {
		path  string
		value any
	}{
		{"version", 1},
		{"mode", mode},
		{"profile_dir", profile},
		{"proxy_url", authProxy(record)},
		{"offscreen", !login},
		{"login_timeout_seconds", 600},
		{"browser_executable", strings.TrimSpace(cfg.ChatGPTWeb.Browser.BrowserExecutable)},
	}
	for _, set := range sets {
		if err := doc.Set(set.path, set.value); err != nil {
			return nil, fmt.Errorf("chatgpt-web: browser input: %w", err)
		}
	}
	return doc.Bytes(), nil
}

func authProxy(record *auth.Auth) string {
	if record == nil {
		return ""
	}
	if proxy := strings.TrimSpace(record.ProxyURL); proxy != "" {
		return proxy
	}
	if record.Metadata == nil {
		return ""
	}
	switch proxy := record.Metadata["proxy_url"].(type) {
	case string:
		return strings.TrimSpace(proxy)
	default:
		return ""
	}
}

func finishBrowser(out []byte, errRun error) (BrowserResult, error) {
	if len(bytes.TrimSpace(out)) == 0 {
		if errRun != nil {
			return BrowserResult{}, errRun
		}
		return BrowserResult{}, fmt.Errorf("chatgpt-web: browser helper returned empty output")
	}
	result, errParse := parseBrowserStdout(out)
	if errParse != nil {
		return BrowserResult{}, errParse
	}
	if errRun != nil {
		return BrowserResult{}, errRun
	}
	return result, nil
}

func parseBrowserStdout(out []byte) (BrowserResult, error) {
	doc := ojson.NewDoc(bytes.TrimSpace(out))
	if code := doc.Get("error").String(); code != "" {
		if code == "browser_login_required" {
			return BrowserResult{}, ErrBrowserLoginRequired
		}
		return BrowserResult{}, fmt.Errorf("chatgpt-web: browser helper %s", code)
	}
	var result BrowserResult
	result.AccessToken = doc.Get("access_token").String()
	result.SessionToken = doc.Get("session_token").String()
	result.Email = doc.Get("email").String()
	result.UserAgent = doc.Get("user_agent").String()
	if expires := doc.Get("expires").String(); expires != "" {
		parsed, err := time.Parse(time.RFC3339, expires)
		if err != nil {
			return BrowserResult{}, fmt.Errorf("chatgpt-web: browser expiry: %w", err)
		}
		result.ExpiresAt = parsed.UTC()
	}
	for _, item := range doc.Get("cookies").Array() {
		name := item.Get("name").String()
		if name == "" {
			continue
		}
		result.Cookies = append(result.Cookies, BrowserCookie{
			Name:     name,
			Value:    item.Get("value").String(),
			Domain:   item.Get("domain").String(),
			Path:     item.Get("path").String(),
			SameSite: item.Get("same_site").String(),
			Expires:  item.Get("expires").Int(),
			Secure:   item.Get("secure").Bool(),
			HTTPOnly: item.Get("http_only").Bool(),
		})
	}
	if result.AccessToken == "" && result.SessionToken == "" && len(result.Cookies) == 0 {
		return BrowserResult{}, fmt.Errorf("chatgpt-web: browser helper returned no credential")
	}
	return result, nil
}

// BrowserSite points the browser helper at another cookie-signed-in site. Provider names the
// auth-dir folder that holds that site's browser profiles; the other fields go to the helper on
// stdin. chatgpt-web itself uses the helper defaults and never builds a BrowserSite.
type BrowserSite struct {
	Provider      string
	StartURL      string
	LoginCookie   string
	CookieDomains []string
	PageURLPrefix string
}

// SiteProfileDir returns the browser profile directory of one auth (or login state) of site.
func SiteProfileDir(authDir string, site BrowserSite, id string) string {
	return filepath.Join(authDir, site.Provider, "browser-profiles", profileKey(&auth.Auth{ID: id}))
}

// RunSiteBrowser opens a visible browser on the site's profile for profileID, waits for the user
// to sign in, and returns the site's cookies. It reuses the chatgpt-web helper and browser settings.
func RunSiteBrowser(ctx context.Context, cfg *config.Config, site BrowserSite, profileID, proxyURL string) (BrowserResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return runSiteBrowserCommand(cfg, site, profileID, proxyURL, func(name string, args []string, in []byte) ([]byte, error) {
		return execBrowser(ctx, name, args, in)
	})
}

func runSiteBrowserCommand(cfg *config.Config, site BrowserSite, profileID, proxyURL string, run func(name string, args []string, in []byte) ([]byte, error)) (BrowserResult, error) {
	if cfg == nil || strings.TrimSpace(cfg.AuthDir) == "" {
		return BrowserResult{}, fmt.Errorf("browser login: auth dir required")
	}
	if strings.TrimSpace(site.Provider) == "" || site.StartURL == "" || site.LoginCookie == "" {
		return BrowserResult{}, fmt.Errorf("browser login: site is incomplete")
	}
	script, err := materializeHelper(cfg.AuthDir)
	if err != nil {
		return BrowserResult{}, err
	}
	profile := SiteProfileDir(cfg.AuthDir, site, profileID)
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return BrowserResult{}, fmt.Errorf("browser login: profile: %w", err)
	}
	if err := os.Chmod(profile, 0o700); err != nil {
		return BrowserResult{}, fmt.Errorf("browser login: profile: %w", err)
	}
	stdin, err := browserStdin(cfg, &auth.Auth{ID: profileID, ProxyURL: proxyURL}, profile, true)
	if err != nil {
		return BrowserResult{}, err
	}
	doc := ojson.NewDoc(stdin)
	for path, value := range map[string]any{
		"start_url":       site.StartURL,
		"login_cookie":    site.LoginCookie,
		"cookie_domains":  site.CookieDomains,
		"page_url_prefix": site.PageURLPrefix,
	} {
		if err := doc.Set(path, value); err != nil {
			return BrowserResult{}, fmt.Errorf("browser login: input: %w", err)
		}
	}
	node := strings.TrimSpace(cfg.ChatGPTWeb.Browser.NodeBinary)
	if node == "" {
		node = "node"
	}
	var result BrowserResult
	err = codex.WithFileLock(filepath.Join(profile, "renewal"), func() error {
		var errRun error
		result, errRun = finishBrowser(run(node, []string{script}, doc.Bytes()))
		return errRun
	})
	return result, err
}
