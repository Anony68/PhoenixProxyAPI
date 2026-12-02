package helps

import (
	"path"
	"strings"

	"github.com/MoeForge/moego/ojson"
)

// Web models (gemini-web, chatgpt-web) answer with tool names and argument keys learned from other
// agents (read_file, run_shell_command, Grep, path, cmd, ...). These tables map them onto the tools
// the client actually declared, Claude Code's Read/Write/Edit/Bash in particular.

// webToolKinds lists, per kind of tool, the names (lower-case, no "_" or "-") that mean it.
var webToolKinds = map[string][]string{
	"read":  {"read", "readfile", "view", "viewfile", "cat", "openfile", "getfile", "readtextfile"},
	"write": {"write", "writefile", "createfile", "writetofile", "savefile", "newfile"},
	"edit":  {"edit", "editfile", "strreplace", "strreplaceeditor", "replace", "replaceinfile", "searchreplace", "applyedit", "multiedit"},
	"shell": {"bash", "shell", "runshellcommand", "exec", "execcommand", "runterminalcmd", "terminal", "executecommand", "runcommand", "command", "sh", "localshell"},
	"grep":  {"grep", "grepsearch", "search", "searchfiles", "ripgrep", "rg", "codesearch", "searchfilecontent", "findinfiles"},
	"glob":  {"glob", "findfiles", "filesearch", "globsearch", "find"},
	"ls":    {"ls", "listdir", "listdirectory", "listfiles", "readdir", "dir"},
	"fetch": {"webfetch", "fetch", "fetchurl", "readurl", "browse"},
	"todo":  {"todowrite", "todo", "todos", "updatetodos", "writetodos", "todolist"},
}

// webArgAliases lists other keys models use for a client schema property.
var webArgAliases = map[string][]string{
	"file_path":  {"path", "file", "filepath", "filename", "file_name", "target_file", "absolute_path", "target"},
	"content":    {"contents", "text", "file_text", "data", "body", "code"},
	"old_string": {"old_str", "old_text", "old", "search", "find", "original"},
	"new_string": {"new_str", "new_text", "new", "replace", "replacement", "updated"},
	"command":    {"cmd", "script", "shell_command", "commandline", "command_line"},
	"cmd":        {"command", "script"},
	"path":       {"file_path", "dir", "directory", "dir_path", "folder", "cwd"},
	"pattern":    {"query", "regex", "search", "glob_pattern", "search_pattern"},
	"url":        {"uri", "link", "href"},
	"offset":     {"start_line", "line_start", "from_line"},
	"limit":      {"max_lines", "line_count", "lines"},
}

func normToolName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if i := strings.LastIndex(name, "."); i >= 0 { // functions.read_file, default_api.Read
		name = name[i+1:]
	}
	return strings.NewReplacer("_", "", "-", "", " ", "").Replace(name)
}

func webToolKind(name string) string {
	n := normToolName(name)
	for kind, names := range webToolKinds {
		for _, alias := range names {
			if n == alias {
				return kind
			}
		}
	}
	return ""
}

// clientToolOfKind returns the declared tool whose name means kind.
func clientToolOfKind(kind string, schemas map[string]string) string {
	if kind == "" {
		return ""
	}
	for name := range schemas {
		if webToolKind(name) == kind {
			return name
		}
	}
	return ""
}

// NormalizeWebToolCall maps a web model's tool call onto the client's declared tools. It returns
// the client tool name and arguments, or ok=false when no declared tool fits.
func NormalizeWebToolCall(name, args string, schemas map[string]string) (string, string, bool) {
	if strings.TrimSpace(args) == "" {
		args = "{}"
	}
	if !ojson.Valid(args) || !ojson.Parse(args).IsObject() {
		return name, args, false
	}
	target := ""
	if _, ok := schemas[name]; ok {
		target = name
	} else {
		n := normToolName(name)
		for declared := range schemas {
			if normToolName(declared) == n {
				target = declared
				break
			}
		}
		if target == "" {
			target = clientToolOfKind(webToolKind(name), schemas)
		}
	}
	if target != "" {
		return target, renameWebArgs(args, schemas[target]), true
	}
	// No such tool: Claude Code 2.1+ has no Grep/Glob/LS, so run the search through its shell tool.
	if shell := clientToolOfKind("shell", schemas); shell != "" {
		if command := webShellFallback(webToolKind(name), ojson.Parse(args)); command != "" {
			return shell, shellArgs(command, schemas[shell]), true
		}
	}
	return name, args, false
}

// renameWebArgs moves alias keys onto the schema property names the client expects.
func renameWebArgs(args, rawSchema string) string {
	props := ojson.Parse(rawSchema).Get("properties")
	if !props.IsObject() {
		return args
	}
	in := ojson.Parse(args)
	doc := ojson.NewDocString(args)
	changed := false
	props.ForEach(func(key, _ ojson.Result) bool {
		prop := key.String()
		if in.Get(ojson.Escape(prop)).Exists() {
			return true
		}
		for _, alias := range webArgAliases[prop] {
			if props.Get(ojson.Escape(alias)).Exists() {
				continue // the alias is a real property of its own
			}
			if v := in.Get(ojson.Escape(alias)); v.Exists() {
				_ = doc.SetRaw(ojson.Escape(prop), v.Raw)
				_ = doc.Delete(ojson.Escape(alias))
				changed = true
				break
			}
		}
		return true
	})
	if !changed {
		return args
	}
	return doc.String()
}

func shellArgs(command, rawSchema string) string {
	props := ojson.Parse(rawSchema).Get("properties")
	key := "command"
	if !props.Get("command").Exists() && props.Get("cmd").Exists() {
		key = "cmd"
	}
	doc := ojson.NewDocString("{}")
	_ = doc.Set(key, command)
	return doc.String()
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func firstString(args ojson.Result, keys ...string) string {
	for _, k := range keys {
		if v := args.Get(ojson.Escape(k)); v.Exists() && v.String() != "" {
			return v.String()
		}
	}
	return ""
}

// webShellFallback turns a search/list call into a POSIX shell command.
func webShellFallback(kind string, args ojson.Result) string {
	dir := firstString(args, "path", "dir", "directory", "cwd", "file_path")
	if dir == "" {
		dir = "."
	}
	switch kind {
	case "grep":
		pattern := firstString(args, "pattern", "query", "regex", "search")
		if pattern == "" {
			return ""
		}
		flags := "-rnE"
		if args.Get("output_mode").String() == "files_with_matches" {
			flags = "-rlE"
		}
		if args.Get("-i").Bool() || args.Get("case_insensitive").Bool() || args.Get("ignore_case").Bool() {
			flags += "i"
		}
		cmd := "grep " + flags
		if include := firstString(args, "glob", "include", "file_pattern", "includes"); include != "" {
			cmd += " --include=" + shQuote(path.Base(include))
		}
		return cmd + " -e " + shQuote(pattern) + " " + shQuote(dir)
	case "glob":
		pattern := firstString(args, "pattern", "glob", "query", "name")
		if pattern == "" {
			return ""
		}
		// shortcut: matches the last path segment only ("src/**/*.go" -> -name '*.go'); enough for agent file discovery.
		return "find " + shQuote(dir) + " -type f -name " + shQuote(path.Base(pattern)) + " -not -path '*/.git/*' | head -200"
	case "ls":
		return "ls -la " + shQuote(dir)
	}
	return ""
}
