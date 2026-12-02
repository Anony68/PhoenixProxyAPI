package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
)

func TestPagesUploadAndServe(t *testing.T) {
	server := newTestServer(t)
	do := func(method, path, body string, auth bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "10.0.0.7:8317"
		if auth {
			req.Header.Set("Authorization", "Bearer test-key")
		}
		rr := httptest.NewRecorder()
		server.engine.ServeHTTP(rr, req)
		return rr
	}

	if rr := do(http.MethodPost, "/v1/pages", "<p>x</p>", false); rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated upload = %d", rr.Code)
	}
	if rr := do(http.MethodPost, "/v1/pages", "  ", true); rr.Code != http.StatusBadRequest {
		t.Fatalf("empty upload = %d", rr.Code)
	}
	rr := do(http.MethodPost, "/v1/pages", "<p>hello</p>", true)
	if rr.Code != http.StatusOK {
		t.Fatalf("upload = %d %s", rr.Code, rr.Body.String())
	}
	id := ojson.Get(rr.Body.String(), "id").String()
	if url := ojson.Get(rr.Body.String(), "url").String(); url != "http://10.0.0.7:8317/p/"+id {
		t.Fatalf("url = %q", url)
	}

	rr = do(http.MethodGet, "/p/"+id, "", false)
	if rr.Code != http.StatusOK || rr.Body.String() != "<p>hello</p>" {
		t.Fatalf("serve = %d %q", rr.Code, rr.Body.String())
	}
	if csp := rr.Header().Get("Content-Security-Policy"); !strings.HasPrefix(csp, "sandbox allow-scripts") {
		t.Fatalf("csp = %q", csp)
	}
	for _, path := range []string{"/p/../config", "/p/0123456789abcdef", "/p/XYZ"} {
		if rr = do(http.MethodGet, path, "", false); rr.Code != http.StatusNotFound {
			t.Fatalf("%s = %d", path, rr.Code)
		}
	}
}

func TestLauncherConfigAliases(t *testing.T) {
	server := newTestServer(t)
	cfg := server.getConfig()
	cfg.ClaudeCodeRouter.ModelAliases = map[string]string{"opus": "gpt-6", "bogus": "x"}
	req := httptest.NewRequest(http.MethodGet, "/v1/launcher/config", nil)
	req.Header.Set("Authorization", "Bearer test-key")
	rr := httptest.NewRecorder()
	server.engine.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d %s", rr.Code, rr.Body.String())
	}
	body := rr.Body.String()
	if got := ojson.Get(body, "model_aliases.opus.model").String(); got != "gpt-6" {
		t.Fatalf("opus = %q in %s", got, body)
	}
	if ojson.Get(body, "model_aliases.bogus").Exists() {
		t.Fatalf("unknown alias leaked: %s", body)
	}
}

func TestGuidePage(t *testing.T) {
	server := newTestServer(t)
	server.getConfig().ClaudeCodeRouter.ModelAliases = map[string]string{"opus": "gpt-6"}
	get := func(path, accept string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "10.0.0.7:8317"
		req.Header.Set("Accept", accept)
		rr := httptest.NewRecorder()
		server.engine.ServeHTTP(rr, req)
		return rr
	}
	rr := get("/", "text/html,application/xhtml+xml")
	body := rr.Body.String()
	if rr.Code != http.StatusOK || !strings.Contains(body, "curl -fsSL http://10.0.0.7:8317/install.sh | sh") || !strings.Contains(body, "phoenix url http://10.0.0.7:8317") || !strings.Contains(body, "<code>gpt-6</code>") {
		t.Fatalf("guide = %d %s", rr.Code, body)
	}
	if rr = get("/", "application/json"); !strings.Contains(rr.Body.String(), "PhoenixProxy Server") {
		t.Fatalf("api root = %s", rr.Body.String())
	}
	if rr = get("/guide", "*/*"); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "<title>PhoenixProxy</title>") {
		t.Fatalf("/guide = %d", rr.Code)
	}
}
