package launcher

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunAgentPicksProxyModel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Anthropic-Version") == "" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"data":[
			{"id":"claude-sonnet-5-5","display_name":"Sonnet 5.5","owned_by":"anthropic"},
			{"id":"claude-fable-5-dd-muidem-gnidoc","display_name":"Coding Medium","owned_by":"combo"}]}`)
	}))
	defer srv.Close()
	t.Chdir(t.TempDir())

	var out, errOut bytes.Buffer
	// The combo sorts first, so "1" picks coding-medium.
	code := runAgent([]string{"--url", srv.URL, "--api-key", "k", "reviewer"}, strings.NewReader("1\n"), &out, &errOut)
	if code != 0 {
		t.Fatalf("code = %d stderr = %s", code, errOut.String())
	}
	data, _ := os.ReadFile(filepath.Join(".claude", "agents", "reviewer.md"))
	if !strings.Contains(string(data), "\nmodel: claude-fable-5-dd-muidem-gnidoc\n") || !strings.Contains(string(data), "name: reviewer") {
		t.Fatalf("stub = %s", data)
	}

	// An existing agent keeps its body; only model changes.
	path := filepath.Join(".claude", "agents", "reviewer.md")
	if err := os.WriteFile(path, []byte("---\nname: reviewer\nmodel: sonnet\n---\nBody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code = runAgent([]string{"--model", "claude-opus-5-5", "reviewer"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("code = %d stderr = %s", code, errOut.String())
	}
	data, _ = os.ReadFile(path)
	if string(data) != "---\nname: reviewer\nmodel: claude-opus-5-5\n---\nBody\n" {
		t.Fatalf("updated = %q", data)
	}
}
