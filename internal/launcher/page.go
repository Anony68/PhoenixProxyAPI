package launcher

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/MoeForge/moego/ojson"
)

// pagePrompt replaces Claude Code artifacts (published to the user's claude.ai account) with
// pages hosted by the proxy. The Artifact tool itself is denied in claudeCodeSettings.
const pagePrompt = `PhoenixProxy session: the Artifact tool is disabled. When you would publish an artifact or the user asks for a page, report, dashboard or anything viewed in a browser, write one self-contained .html file (inline CSS and JS, or CDN scripts) and run:
  %s page <file.html>
It uploads the page and prints a link that anyone on the LAN can open. Give the user that link. Add --open to also open it in the local browser. If the upload fails, give the user the local file path instead.`

func pageSystemPrompt() string {
	exe, err := os.Executable()
	if err != nil {
		exe = "phoenix"
	}
	if strings.ContainsAny(exe, " \t") {
		exe = `"` + exe + `"`
	}
	return fmt.Sprintf(pagePrompt, exe)
}

// runPage implements `phoenix page [--open] [--url URL] [--api-key KEY] <file.html>`.
func runPage(args []string, stdout, stderr io.Writer) int {
	open := false
	var file string
	opts := ClaudeCodeOptions{}
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		name, value, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		switch {
		case arg == "--open":
			open = true
		case strings.HasPrefix(arg, "--") && (name == "url" || name == "api-key"):
			if !hasValue {
				if len(args) == 0 {
					fmt.Fprintf(stderr, "phoenix page: flag --%s needs a value\n", name)
					return 2
				}
				value, args = args[0], args[1:]
			}
			if name == "url" {
				opts.URL = value
			} else {
				opts.APIKey = value
			}
		case file == "":
			file = arg
		default:
			fmt.Fprintf(stderr, "phoenix page: unexpected argument %q\n", arg)
			return 2
		}
	}
	if file == "" {
		fmt.Fprintln(stderr, "usage: phoenix page [--open] <file.html>")
		return 2
	}
	data, err := os.ReadFile(file)
	if err != nil {
		fmt.Fprintf(stderr, "phoenix page: %v\n", err)
		return 1
	}
	url, key, err := resolveClaudeCodeTarget(opts)
	if err != nil {
		fmt.Fprintf(stderr, "phoenix page: %v\n", err)
		return 1
	}
	link, err := uploadPage(url, key, data)
	if err != nil {
		fmt.Fprintf(stderr, "phoenix page: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, link)
	if open {
		if errOpen := openBrowser(link); errOpen != nil {
			fmt.Fprintf(stderr, "phoenix page: open browser: %v\n", errOpen)
		}
	}
	return 0
}

func uploadPage(baseURL, key string, html []byte) (string, error) {
	req, err := http.NewRequest(http.MethodPost, baseURL+"/v1/pages", bytes.NewReader(html))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "text/html; charset=utf-8")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("upload: %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	link := ojson.GetBytes(body, "url").String()
	if link == "" {
		return "", fmt.Errorf("upload: response has no url")
	}
	return link, nil
}

func openBrowser(target string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", target).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", target).Start()
	default:
		return exec.Command("xdg-open", target).Start()
	}
}
