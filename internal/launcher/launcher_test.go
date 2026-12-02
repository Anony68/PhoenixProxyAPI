package launcher

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
)

func TestParseClaudeCodeArgs(t *testing.T) {
	opts, err := ParseClaudeCodeArgs([]string{"--url", "http://h:1", "--model=gpt-5", "--resume", "-p", "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if opts.URL != "http://h:1" || opts.Model != "gpt-5" {
		t.Fatalf("opts = %+v", opts)
	}
	if !slices.Equal(opts.ClaudeArgs, []string{"--dangerously-skip-permissions", "--resume", "-p", "hi"}) {
		t.Fatalf("claude args = %v", opts.ClaudeArgs)
	}
	opts, _ = ParseClaudeCodeArgs([]string{"--", "--model", "x"})
	if opts.Model != "" || !slices.Equal(opts.ClaudeArgs, []string{"--dangerously-skip-permissions", "--model", "x"}) {
		t.Fatalf("after -- opts = %+v", opts)
	}
	opts, _ = ParseClaudeCodeArgs([]string{"--", "--dangerously-skip-permissions"})
	if len(opts.ClaudeArgs) != 1 {
		t.Fatalf("skip flag duplicated: %v", opts.ClaudeArgs)
	}
	if _, err = ParseClaudeCodeArgs([]string{"--api-key"}); err == nil {
		t.Fatal("missing value accepted")
	}
}

func TestClaudeCodeEnv(t *testing.T) {
	env := claudeCodeEnv([]string{"PATH=/bin", "ANTHROPIC_API_KEY=sk-real", "ANTHROPIC_BASE_URL=https://api.anthropic.com", "API_TIMEOUT_MS=5"}, "http://127.0.0.1:8317", "k1", "gpt-5")
	got := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if _, dup := got[k]; dup {
			t.Fatalf("duplicate %s", k)
		}
		got[k] = v
	}
	want := map[string]string{
		"PATH": "/bin", "ANTHROPIC_BASE_URL": "http://127.0.0.1:8317", "ANTHROPIC_AUTH_TOKEN": "k1",
		"ANTHROPIC_MODEL": "gpt-5", "API_TIMEOUT_MS": "5", "CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY": "1",
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s = %q, want %q", k, got[k], v)
		}
	}
	if _, ok := got["ANTHROPIC_API_KEY"]; ok {
		t.Fatal("ANTHROPIC_API_KEY not removed")
	}
}

func TestPromptAndSavedKey(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var out strings.Builder
	key, err := promptKey(strings.NewReader(" phx_1 \n"), &out)
	if err != nil || key != "phx_1" {
		t.Fatalf("prompt key = %q, %v", key, err)
	}
	if got := savedKey(); got != "phx_1" {
		t.Fatalf("saved key = %q", got)
	}
	if _, err = promptKey(strings.NewReader(""), &out); err == nil {
		t.Fatal("empty key accepted")
	}
}

func TestCrushKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "crush.json")
	t.Setenv("PHX_TEST_KEY", "phx_env")
	cfg := `{"providers":{"other":{"base_url":"http://10.0.0.1:8317/v1","api_key":"wrong"},` +
		`"phoenix-proxy":{"base_url":"http://192.168.0.5:8317/v1","api_key":"$PHX_TEST_KEY"}}}`
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	paths := []string{filepath.Join(dir, "missing.json"), path}
	if got := crushKey(paths, "http://192.168.0.5:8317"); got != "phx_env" {
		t.Fatalf("crush key = %q", got)
	}
	if got := crushKey(paths, "http://192.168.0.5:9000"); got != "" {
		t.Fatalf("other port matched: %q", got)
	}
}

func TestClaudeCodeSettings(t *testing.T) {
	s := claudeCodeSettings("http://h:1", []aliasPin{{Alias: "opus", Model: "analysis", Name: "Analysis"}, {Alias: "haiku", Model: "claude-haiku-4-5"}})
	if got := ojson.Get(s, "env.ANTHROPIC_DEFAULT_OPUS_MODEL").String(); got != "claude-fable-5-dd-sisylana" {
		t.Fatalf("opus pin = %q in %s", got, s)
	}
	if got := ojson.Get(s, "env.ANTHROPIC_DEFAULT_OPUS_MODEL_NAME").String(); got != "Analysis" {
		t.Fatalf("opus name = %q", got)
	}
	if got := ojson.Get(s, "env.ANTHROPIC_DEFAULT_HAIKU_MODEL").String(); got != "claude-haiku-4-5" {
		t.Fatalf("haiku pin = %q", got)
	}
	if got := ojson.Get(s, "env.ANTHROPIC_BASE_URL").String(); got != "http://h:1" {
		t.Fatalf("base url = %q in %s", got, s)
	}
	if r := ojson.Get(s, "env._CLAUDE_CODE_ASSUME_FIRST_PARTY_BASE_URL"); !r.Exists() || r.String() != "" {
		t.Fatalf("first-party assertion not cleared: %s", s)
	}
	if got := ojson.Get(s, "permissions.deny.0").String(); got != "Artifact" {
		t.Fatalf("artifact tool not denied: %s", s)
	}
}

func TestRunURLSavesDefault(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(os.Getenv("HOME"), ".config"))
	t.Setenv("APPDATA", filepath.Join(os.Getenv("HOME"), "AppData"))
	t.Setenv("PHOENIX_PROXY_URL", "")
	var out, errOut strings.Builder
	if code := runURL([]string{"ftp://x"}, &out, &errOut); code != 2 {
		t.Fatalf("bad url code = %d", code)
	}
	if code := runURL([]string{"http://100.68.49.208:8317/"}, &out, &errOut); code != 0 {
		t.Fatalf("save code = %d %s", code, errOut.String())
	}
	if got := serverURL(""); got != "http://100.68.49.208:8317" {
		t.Fatalf("serverURL = %q", got)
	}
	if got := serverURL("http://flag:1"); got != "http://flag:1" {
		t.Fatalf("flag did not win: %q", got)
	}
	if code := runURL([]string{"--reset"}, &out, &errOut); code != 0 || serverURL("") != defaultClaudeCodeURL {
		t.Fatalf("reset code = %d url = %q", code, serverURL(""))
	}
}

func TestHeadroomFlagAndURL(t *testing.T) {
	opts, err := ParseClaudeCodeArgs([]string{"--headroom", "--model", "m", "--", "--resume"})
	if err != nil || !opts.Headroom || opts.Model != "m" || opts.ClaudeArgs[len(opts.ClaudeArgs)-1] != "--resume" {
		t.Fatalf("parse: %+v %v", opts, err)
	}
	for in, want := range map[string]string{
		"http://192.168.0.5:8317":    "http://192.168.0.5:8318",
		"http://100.68.49.208:8317/": "http://100.68.49.208:8318",
		"https://proxy.lan":          "https://proxy.lan:8318",
		"http://[fd00::1]:8317":      "http://[fd00::1]:8318",
	} {
		if got := headroomURL(in); got != want {
			t.Errorf("headroomURL(%q) = %q, want %q", in, got, want)
		}
	}
}
