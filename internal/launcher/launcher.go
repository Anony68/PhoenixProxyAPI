package launcher

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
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
  phoenix code [--url URL] [--api-key KEY] [--model ID] [--headroom] [--] [claude args...]
      Start Claude Code (with --dangerously-skip-permissions) against PhoenixProxy.
      /model lists every proxy model and combo. --headroom sends model traffic through
      the server's Headroom compressor on port 8318 (fewer tokens for large tool output).
  phoenix page [--open] <file.html>
      Upload an HTML page to the server and print a link anyone on the LAN can open.
      Claude Code sessions started by phoenix use this in place of claude.ai artifacts.
  phoenix agent [--user] [--model ID] <name>
      Set the model of .claude/agents/<name>.md (~/.claude/agents with --user) to a
      proxy model or combo, picked from the server's list. Creates a stub agent if missing.
  phoenix update
      Update this launcher from the server now (phoenix code also checks on every run;
      set PHOENIX_NO_UPDATE=1 to skip).
  phoenix url [URL | --reset]
      Show the server URL, save URL as the default, or forget the saved one.
  phoenix key
      Ask for a new API key and save it.
  phoenix help
      Show this help.

Server URL, first match wins:
  --url, $PHOENIX_PROXY_URL, the saved URL (phoenix url), ` + defaultClaudeCodeURL + `

API key, first match wins:
  --api-key, $PHOENIX_PROXY_API_KEY, the saved key (phoenix key),
  the api_key of a Crush provider (crush.json) whose base_url points at the server URL,
  then a prompt that saves the key.

Examples:
  phoenix code
  phoenix code --model gpt-6-mini
  phoenix code --headroom
  phoenix code -- --resume

Subagents: the server's claude-code-router.model-aliases pins Opus, Sonnet, Haiku and
Fable to proxy models or combos, so those choices in /agents run on the proxy. Use
phoenix agent <name> to pick any proxy model for one agent.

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
		if code, updated := autoUpdate(serverURL(opts.URL)); updated {
			return code
		}
		return RunClaudeCode(opts)
	case "page":
		return runPage(args, os.Stdout, os.Stderr)
	case "url":
		return runURL(args, os.Stdout, os.Stderr)
	case "agent":
		return runAgent(args, os.Stdin, os.Stdout, os.Stderr)
	case "update":
		os.Unsetenv(noUpdateEnv)
		if _, updated := autoUpdate(serverURL("")); !updated {
			fmt.Fprintln(os.Stderr, "phoenix: launcher is up to date")
		}
		return 0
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
	Headroom   bool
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
		if arg == "--headroom" {
			opts.Headroom, args = true, args[1:]
			continue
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
	pins, errPins := fetchAliasPins(url, key)
	if errPins != nil {
		fmt.Fprintf(os.Stderr, "phoenix code: model aliases not loaded: %v\n", errPins)
	}
	for _, p := range pins {
		fmt.Fprintf(os.Stderr, "  %s -> %s\n", p.Alias, p.Model)
	}
	// Pins and pages keep the PhoenixProxy URL; only Claude Code's model traffic goes via Headroom.
	if opts.Headroom {
		url = headroomURL(url)
		fmt.Fprintf(os.Stderr, "  via Headroom %s\n", url)
	}
	args := append([]string{"--settings", claudeCodeSettings(url, pins), "--append-system-prompt", pageSystemPrompt()}, opts.ClaudeArgs...)
	cmd := exec.Command(bin, args...)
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

// headroomPort is where the server runs Headroom in front of PhoenixProxy.
const headroomPort = "8318"

// headroomURL swaps the port of the PhoenixProxy URL for the Headroom port on the same host.
func headroomURL(raw string) string {
	u, err := neturl.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return raw
	}
	u.Host = net.JoinHostPort(u.Hostname(), headroomPort)
	return strings.TrimRight(u.String(), "/")
}

// defaultClaudeCodeURL is the LAN PhoenixProxy server.
const defaultClaudeCodeURL = "http://192.168.0.5:8317"

func serverURL(flag string) string {
	return strings.TrimRight(firstNonEmpty(flag, os.Getenv("PHOENIX_PROXY_URL"), readConfigFile("url"), defaultClaudeCodeURL), "/")
}

// runURL implements `phoenix url [URL | --reset]`.
func runURL(args []string, stdout, stderr io.Writer) int {
	path, err := configFile("url")
	if err != nil {
		fmt.Fprintf(stderr, "phoenix url: %v\n", err)
		return 1
	}
	switch {
	case len(args) == 0:
		fmt.Fprintln(stdout, serverURL(""))
		if os.Getenv("PHOENIX_PROXY_URL") != "" {
			fmt.Fprintln(stderr, "(from $PHOENIX_PROXY_URL, which overrides the saved URL)")
		}
		return 0
	case len(args) == 1 && args[0] == "--reset":
		if err = os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(stderr, "phoenix url: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "default URL:", defaultClaudeCodeURL)
		return 0
	case len(args) == 1:
		u, errParse := neturl.Parse(strings.TrimSpace(args[0]))
		if errParse != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			fmt.Fprintf(stderr, "phoenix url: %q is not an http(s) URL such as http://100.68.49.208:8317\n", args[0])
			return 2
		}
		value := strings.TrimRight(u.String(), "/")
		if err = os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
			err = os.WriteFile(path, []byte(value+"\n"), 0o600)
		}
		if err != nil {
			fmt.Fprintf(stderr, "phoenix url: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "saved %s to %s\n", value, path)
		return 0
	default:
		fmt.Fprintln(stderr, "usage: phoenix url [URL | --reset]")
		return 2
	}
}

func resolveClaudeCodeTarget(opts ClaudeCodeOptions) (url, key string, err error) {
	url = serverURL(opts.URL)
	key = firstNonEmpty(opts.APIKey, os.Getenv("PHOENIX_PROXY_API_KEY"), savedKey(), crushKey(crushConfigPaths(), url))
	if key == "" {
		key, err = promptKey(os.Stdin, os.Stderr)
	}
	return url, key, err
}

// configFile is a file under <user config dir>/phoenix (api-key, url).
func configFile(name string) (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "phoenix", name), nil
}

func readConfigFile(name string) string {
	path, err := configFile(name)
	if err != nil {
		return ""
	}
	data, _ := os.ReadFile(path)
	return strings.TrimSpace(string(data))
}

func keyFile() (string, error) { return configFile("api-key") }

func savedKey() string { return readConfigFile("api-key") }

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
func claudeCodeSettings(url string, pins []aliasPin) string {
	doc := ojson.NewDocString("{}")
	_ = doc.Set("env.ANTHROPIC_BASE_URL", url)
	_ = doc.Set("env._CLAUDE_CODE_ASSUME_FIRST_PARTY_BASE_URL", "")
	_ = doc.Set("env.ANTHROPIC_CUSTOM_MODEL_OPTION", "")
	_ = doc.Set("env.CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY", "1")
	for name, value := range pinEnv(pins) {
		_ = doc.Set("env."+name, value)
	}
	// Artifacts publish to the user's claude.ai account; pagePrompt routes them to the proxy.
	_ = doc.Set("permissions.deny", []string{"Artifact"})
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
