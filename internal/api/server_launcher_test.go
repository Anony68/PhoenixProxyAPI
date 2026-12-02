package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLauncherRoutes(t *testing.T) {
	staticDir := t.TempDir()
	t.Setenv("MANAGEMENT_STATIC_PATH", staticDir)
	if err := os.MkdirAll(filepath.Join(staticDir, "launcher"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staticDir, "launcher", "phoenix-linux-amd64"), []byte("bin"), 0o600); err != nil {
		t.Fatal(err)
	}
	server := newTestServer(t)
	get := func(path, host string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = host
		rr := httptest.NewRecorder()
		server.engine.ServeHTTP(rr, req)
		return rr
	}

	rr := get("/install.sh", "10.0.0.7:8317")
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "BASE='http://10.0.0.7:8317'") {
		t.Fatalf("install.sh = %d %s", rr.Code, rr.Body.String())
	}
	rr = get("/install.ps1", "10.0.0.7:8317")
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "$Base = 'http://10.0.0.7:8317'") {
		t.Fatalf("install.ps1 = %d %s", rr.Code, rr.Body.String())
	}
	if rr = get("/install.ps1", "evil';rm -rf ~;'"); rr.Code != http.StatusBadRequest {
		t.Fatalf("hostile host ps1 status = %d", rr.Code)
	}
	if rr = get("/install.sh", "evil';rm -rf ~;'"); rr.Code != http.StatusBadRequest {
		t.Fatalf("hostile host status = %d", rr.Code)
	}
	if rr = get("/launcher/phoenix-linux-amd64", "x"); rr.Code != http.StatusOK || rr.Body.String() != "bin" {
		t.Fatalf("binary = %d %q", rr.Code, rr.Body.String())
	}
	// sha256("bin")
	if rr = get("/launcher/phoenix-linux-amd64.sha256", "x"); rr.Code != http.StatusOK || rr.Body.String() != "51a1f05af85e342e3c849b47d387086476282d5f50dc240c19216d6edfb1eb5a" {
		t.Fatalf("checksum = %d %q", rr.Code, rr.Body.String())
	}
	for _, path := range []string{"/launcher/phoenix-darwin-arm64", "/launcher/phoenix-darwin-arm64.sha256", "/launcher/..%2Fmanagement.html", "/launcher/phoenix-windows-amd64", "/launcher/phoenix-linux-amd64.exe"} {
		if rr = get(path, "x"); rr.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d", path, rr.Code)
		}
	}
}
