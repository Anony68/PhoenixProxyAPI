package helps

import "testing"

// Claude Code 2.1 declares Read/Write/Edit/Bash and no Grep/Glob/LS/TodoWrite.
var claudeCodeSchemas = map[string]string{
	"Read":  `{"type":"object","properties":{"file_path":{"type":"string"},"offset":{"type":"integer"},"limit":{"type":"integer"}},"required":["file_path"]}`,
	"Write": `{"type":"object","properties":{"file_path":{"type":"string"},"content":{"type":"string"}},"required":["file_path","content"]}`,
	"Edit":  `{"type":"object","properties":{"file_path":{"type":"string"},"old_string":{"type":"string"},"new_string":{"type":"string"},"replace_all":{"type":"boolean"}},"required":["file_path","old_string","new_string"]}`,
	"Bash":  `{"type":"object","properties":{"command":{"type":"string"},"description":{"type":"string"}},"required":["command"]}`,
}

func TestNormalizeWebToolCallMapsToClaudeCodeTools(t *testing.T) {
	cases := []struct{ name, args, wantName, wantArgs string }{
		{"Read", `{"file_path":"a.go"}`, "Read", `{"file_path":"a.go"}`},
		{"read_file", `{"path":"a.go"}`, "Read", `{"file_path":"a.go"}`},
		{"functions.write_file", `{"path":"a.txt","contents":"hi"}`, "Write", `{"file_path":"a.txt","content":"hi"}`},
		{"str_replace", `{"path":"a.txt","old_str":"x","new_str":"y"}`, "Edit", `{"file_path":"a.txt","old_string":"x","new_string":"y"}`},
		{"run_shell_command", `{"cmd":"ls"}`, "Bash", `{"command":"ls"}`},
		{"bash", `{"command":"ls"}`, "Bash", `{"command":"ls"}`},
		{"Grep", `{"pattern":"gamma","path":".","-i":true}`, "Bash", `{"command":"grep -rnEi -e 'gamma' '.'"}`},
		{"Grep", `{"pattern":"a'b","glob":"**/*.go","output_mode":"files_with_matches"}`, "Bash", `{"command":"grep -rlE --include='*.go' -e 'a'\\''b' '.'"}`},
		{"Glob", `{"pattern":"src/**/*.ts"}`, "Bash", `{"command":"find '.' -type f -name '*.ts' -not -path '*/.git/*' | head -200"}`},
		{"list_dir", `{"path":"src"}`, "Bash", `{"command":"ls -la 'src'"}`},
	}
	for _, c := range cases {
		name, args, ok := NormalizeWebToolCall(c.name, c.args, claudeCodeSchemas)
		if !ok || name != c.wantName || args != c.wantArgs {
			t.Errorf("%s %s => %s %s %v; want %s %s", c.name, c.args, name, args, ok, c.wantName, c.wantArgs)
		}
	}
	if _, _, ok := NormalizeWebToolCall("TodoWrite", `{"todos":[]}`, claudeCodeSchemas); ok {
		t.Error("TodoWrite has no Claude Code 2.1 equivalent and must not map")
	}
	if _, _, ok := NormalizeWebToolCall("Read", `not json`, claudeCodeSchemas); ok {
		t.Error("invalid arguments must not map")
	}
}

func TestNormalizeWebToolCallKeepsRealProperties(t *testing.T) {
	// A client whose read tool really takes "path" keeps it.
	schemas := map[string]string{"read_file": `{"type":"object","properties":{"path":{"type":"string"}}}`}
	name, args, ok := NormalizeWebToolCall("Read", `{"path":"a"}`, schemas)
	if !ok || name != "read_file" || args != `{"path":"a"}` {
		t.Fatalf("got %s %s %v", name, args, ok)
	}
}
