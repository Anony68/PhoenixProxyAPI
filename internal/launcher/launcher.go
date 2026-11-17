package launcher

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	neturl "net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"

	"github.com/MoeForge/moego/ojson"
)

const skipPermissionsFlag = "--dangerously-skip-permissions"

const usage = `phoenix: run Claude Code through PhoenixProxy

Usage:
  phoenix code [--url URL] [--api-key KEY] [--model ID] [--] [claude args...]
      Start Claude Code (with --dangerously-skip-permissions) against PhoenixProxy.
      /model lists every proxy model and combo.
  phoenix key
      Ask for a new API key and save it.
  phoenix help
      Show this help.

Server URL, first match wins:
  --url, $PHOENIX_PROXY_URL, ` + defaultClaudeCodeURL + `

API key, first match wins:
  --api-key, $PHOENIX_PROXY_API_KEY, the saved key (phoenix key),
  the api_key of a Crush provider (crush.json) whose base_url points at the server URL,
  then a prompt that saves the key.

Examples:
  phoenix code
  phoenix code --model gpt-6-mini
  phoenix code -- --resume

Subagents: put <CCR-SUBAGENT-MODEL>model-or-combo</CCR-SUBAGENT-MODEL> in an agent
prompt (.claude/agents/*.md) to run that agent on a proxy model.

Install on another machine:
  macOS/Linux:         curl -fsSL ` + defaultClaudeCodeURL + `/install.sh | sh
  Windows PowerShell:  irm ` + defaultClaudeCodeURL + `/install.ps1 | iex
`

// Main runs the phoenix launcher CLI and returns the process exit code.
func Main(args []string) int {
	command := ""
	if len(args) > 0 {
		command, args = args[0], args[1:]
	}
	switch command {
	case "code":
		opts, err := ParseClaudeCodeArgs(args)
		if err != nil {
			fmt.Fprintf(os.Stderr, "phoenix code: %v\n\n%s", err, usage)
			return 2
		}
		return RunClaudeCode(opts)
	case "key":
		if _, err := promptKey(os.Stdin, os.Stderr); err != nil {
			fmt.Fprintf(os.Stderr, "phoenix key: %v\n", err)
			return 1
		}
		return 0
	case "", "help", "-h", "--help":
		fmt.Fprint(os.Stdout, usage)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "phoenix: unknown command %q\n\n%s", command, usage)
		return 2
	}
}

// ClaudeCodeOptions controls the `code` launcher. Empty fields fall back to
// PHOENIX_PROXY_URL / PHOENIX_PROXY_API_KEY, then to the LAN server and the saved key.
type ClaudeCodeOptions struct {
	URL        string
	APIKey     string
	Model      string
	ClaudeArgs []string
}

// ParseClaudeCodeArgs takes --url, --api-key and --model from the front of args;
// everything after them (or after "--") is passed to claude unchanged.
func ParseClaudeCodeArgs(args []string) (ClaudeCodeOptions, error) {
	opts := ClaudeCodeOptions{}
	fields := map[string]*string{"url": &opts.URL, "api-key": &opts.APIKey, "model": &opts.Model}
	for len(args) > 0 {
		arg := args[0]
		if arg == "--" {
			args = args[1:]
			break
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		dst, ok := fields[name]
		if !ok || !strings.HasPrefix(arg, "-") {
			break
		}
		args = args[1:]
		if !hasValue {
			if len(args) == 0 {
				return opts, fmt.Errorf("flag --%s needs a value", name)
			}
			value, args = args[0], args[1:]
		}
		*dst = value
	}
	// The launcher always skips Claude Code permission prompts.
	if !slices.Contains(args, skipPermissionsFlag) {
		args = append([]string{skipPermissionsFlag}, args...)
	}
	opts.ClaudeArgs = args
	return opts, nil
}

// RunClaudeCode starts the claude CLI against this proxy and returns its exit code.
func RunClaudeCode(opts ClaudeCodeOptions) int {
	url, key, err := resolveClaudeCodeTarget(opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "phoenix code: %v\n", err)
		return 1
	}
	bin, err := exec.LookPath("claude")
	if err != nil {
		fmt.Fprintln(os.Stderr, "phoenix code: claude CLI not found in PATH (npm install -g @anthropic-ai/claude-code)")
		return 1
	}
	fmt.Fprintf(os.Stderr, "Claude Code -> %s\n", url)
	cmd := exec.Command(bin, append([]string{"--settings", claudeCodeSettings(url)}, opts.ClaudeArgs...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = claudeCodeEnv(os.Environ(), url, key, opts.Model)
	// The child shares the terminal and handles Ctrl-C itself.
	signal.Ignore(os.Interrupt)
	if err = cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode()
		}
		fmt.Fprintf(os.Stderr, "phoenix code: %v\n", err)
		return 1
	}
	return 0
}

// defaultClaudeCodeURL is the LAN PhoenixProxy server.
const defaultClaudeCodeURL = "http://192.168.0.5:8317"

func resolveClaudeCodeTarget(opts ClaudeCodeOptions) (url, key string, err error) {
	url = strings.TrimRight(firstNonEmpty(opts.URL, os.Getenv("PHOENIX_PROXY_URL"), defaultClaudeCodeURL), "/")
	key = firstNonEmpty(opts.APIKey, os.Getenv("PHOENIX_PROXY_API_KEY"), savedKey(), crushKey(crushConfigPaths(), url))
	if key == "" {
		key, err = promptKey(os.Stdin, os.Stderr)
	}
	return url, key, err
}

func keyFile() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "phoenix", "api-key"), nil
}

func savedKey() string {
	path, err := keyFile()
	if err != nil {
		return ""
	}
	data, _ := os.ReadFile(path)
	return strings.TrimSpace(string(data))
}

// promptKey asks for an API key and saves it (0600) for later runs.
func promptKey(in io.Reader, out io.Writer) (string, error) {
	path, err := keyFile()
	if err != nil {
		return "", err
	}
	fmt.Fprintf(out, "PhoenixProxy API key (saved to %s): ", path)
	line, _ := bufio.NewReader(in).ReadString('\n')
	key := strings.TrimSpace(line)
	if key == "" {
		return "", errors.New("no API key: run `phoenix key`, pass --api-key or set PHOENIX_PROXY_API_KEY")
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
		err = os.WriteFile(path, []byte(key+"\n"), 0o600)
	}
	if err != nil {
		fmt.Fprintf(out, "warning: key not saved: %v\n", err)
	}
	return key, nil
}

// crushConfigPaths lists Crush's global config files.
func crushConfigPaths() []string {
	var paths []string
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		paths = append(paths, filepath.Join(dir, "crush", "crush.json"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		paths = append(paths, filepath.Join(home, ".config", "crush", "crush.json"))
	}
	if dir := os.Getenv("LOCALAPPDATA"); dir != "" {
		paths = append(paths, filepath.Join(dir, "crush", "crush.json"))
	}
	return paths
}

// crushKey returns the api_key of the first Crush provider whose base_url has the same
// host and port as target. A "$VAR" key is read from the environment, as Crush does.
func crushKey(paths []string, target string) string {
	want := urlHost(target)
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		key := ""
		ojson.GetBytes(data, "providers").ForEach(func(_, p ojson.Result) bool {
			if urlHost(p.Get("base_url").String()) == want {
				key = strings.TrimSpace(os.ExpandEnv(p.Get("api_key").String()))
			}
			return key == ""
		})
		if key != "" {
			return key
		}
	}
	return ""
}

func urlHost(raw string) string {
	u, err := neturl.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return ""
	}
	if u.Port() == "" {
		if u.Scheme == "https" {
			return u.Host + ":443"
		}
		return u.Host + ":80"
	}
	return u.Host
}

// claudeCodeEnv points Claude Code at the proxy. Gateway model discovery fills the /model
// picker from the proxy's /v1/models (models and combos).
func claudeCodeEnv(base []string, url, key, model string) []string {
	set := map[string]string{
		"ANTHROPIC_BASE_URL":   url,
		"ANTHROPIC_AUTH_TOKEN": key,
	}
	if model != "" {
		set["ANTHROPIC_MODEL"] = model
	}
	defaults := map[string]string{
		"CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY": "1",
		"API_TIMEOUT_MS": "600000",
	}
	env := make([]string, 0, len(base)+len(set)+len(defaults))
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		// A real Anthropic key would override the bearer token and leak to the proxy.
		if _, override := set[name]; override || name == "ANTHROPIC_API_KEY" {
			continue
		}
		delete(defaults, name)
		env = append(env, kv)
	}
	for k, v := range set {
		env = append(env, k+"="+v)
	}
	for k, v := range defaults {
		env = append(env, k+"="+v)
	}
	return env
}

// claudeCodeSettings returns inline --settings JSON. Flag settings outrank ~/.claude/settings.json,
// whose env block would otherwise override the process env (another base URL, a first-party
// assertion that disables gateway model discovery, a custom model only that gateway serves).
// The token stays in the process env so it does not show in the process list.
func claudeCodeSettings(url string) string {
	doc := ojson.NewDocString("{}")
	_ = doc.Set("env.ANTHROPIC_BASE_URL", url)
	_ = doc.Set("env._CLAUDE_CODE_ASSUME_FIRST_PARTY_BASE_URL", "")
	_ = doc.Set("env.ANTHROPIC_CUSTOM_MODEL_OPTION", "")
	_ = doc.Set("env.CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY", "1")
	return doc.String()
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}
