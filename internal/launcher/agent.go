package launcher

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	claudemodels "github.com/Anony68/PhoenixProxyAPI/internal/client/claude/models"
)

var agentName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// runAgent implements `phoenix agent [--user] [--model ID] [--url URL] [--api-key KEY] <name>`:
// it sets the `model:` of .claude/agents/<name>.md (or ~/.claude/agents with --user) to a proxy
// model or combo, picked from the server's list when --model is not given.
func runAgent(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	user := false
	var name, model string
	opts := ClaudeCodeOptions{}
	fields := map[string]*string{"model": &model, "url": &opts.URL, "api-key": &opts.APIKey}
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		flag, value, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if arg == "--user" {
			user = true
			continue
		}
		if dst, ok := fields[flag]; ok && strings.HasPrefix(arg, "--") {
			if !hasValue {
				if len(args) == 0 {
					fmt.Fprintf(stderr, "phoenix agent: flag --%s needs a value\n", flag)
					return 2
				}
				value, args = args[0], args[1:]
			}
			*dst = value
			continue
		}
		if name != "" || strings.HasPrefix(arg, "-") {
			fmt.Fprintf(stderr, "phoenix agent: unexpected argument %q\n", arg)
			return 2
		}
		name = arg
	}
	if !agentName.MatchString(name) {
		fmt.Fprintln(stderr, "usage: phoenix agent [--user] [--model ID] <name>   (name: letters, digits, '-', '_')")
		return 2
	}
	in := bufio.NewReader(stdin)
	if model == "" {
		url, key, err := resolveClaudeCodeTarget(opts)
		if err == nil {
			model, err = pickModel(url, key, in, stdout)
		}
		if err != nil {
			fmt.Fprintf(stderr, "phoenix agent: %v\n", err)
			return 1
		}
	}
	dir := ".claude"
	if user {
		home, err := os.UserHomeDir()
		if err != nil {
			fmt.Fprintf(stderr, "phoenix agent: %v\n", err)
			return 1
		}
		dir = filepath.Join(home, ".claude")
	}
	path := filepath.Join(dir, "agents", name+".md")
	if err := writeAgentModel(path, name, claudemodels.EnsureClaudeModelIDPrefix(model)); err != nil {
		fmt.Fprintf(stderr, "phoenix agent: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "%s: model %s\n", path, model)
	return 0
}

func pickModel(url, key string, in *bufio.Reader, out io.Writer) (string, error) {
	models, err := fetchModels(url, key)
	if err != nil {
		return "", err
	}
	if len(models) == 0 {
		return "", errors.New("the server lists no models for this API key")
	}
	for i, m := range models {
		kind := "model"
		if m.Combo {
			kind = "combo"
		}
		label := m.ID
		if m.Name != "" && m.Name != m.ID {
			label += "  " + m.Name
		}
		fmt.Fprintf(out, "%3d. [%s] %s\n", i+1, kind, label)
	}
	fmt.Fprint(out, "Number or model id: ")
	line, _ := in.ReadString('\n')
	choice := strings.TrimSpace(line)
	if n, errNum := strconv.Atoi(choice); errNum == nil {
		if n < 1 || n > len(models) {
			return "", fmt.Errorf("choice %d out of range", n)
		}
		return models[n-1].ID, nil
	}
	if choice == "" {
		return "", errors.New("no model chosen")
	}
	return choice, nil
}

// writeAgentModel sets `model:` in the agent file's frontmatter, creating a stub agent when the
// file does not exist. The rest of an existing file is kept as is.
func writeAgentModel(path, name, model string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if err = os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		stub := fmt.Sprintf("---\nname: %s\ndescription: TODO describe when Claude should delegate to this agent\nmodel: %s\n---\n\nTODO system prompt for the %s agent.\n", name, model, name)
		return os.WriteFile(path, []byte(stub), 0o644)
	}
	if err != nil {
		return err
	}
	text := string(data)
	rest, ok := strings.CutPrefix(text, "---\n")
	end := strings.Index(rest, "\n---")
	if !ok || end < 0 {
		return fmt.Errorf("%s has no YAML frontmatter", path)
	}
	lines := strings.Split(rest[:end], "\n")
	replaced := false
	for i, l := range lines {
		if strings.HasPrefix(l, "model:") {
			lines[i], replaced = "model: "+model, true
		}
	}
	if !replaced {
		lines = append(lines, "model: "+model)
	}
	return os.WriteFile(path, []byte("---\n"+strings.Join(lines, "\n")+rest[end:]), 0o644)
}
