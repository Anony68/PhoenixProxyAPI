package launcher

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateBinaryReplacesOnChecksumMismatch(t *testing.T) {
	newBin := []byte("new launcher build")
	sum := sha256.Sum256(newBin)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/launcher/" + launcherAssetName() + ".sha256":
			_, _ = io.WriteString(w, hex.EncodeToString(sum[:]))
		case "/launcher/" + launcherAssetName():
			_, _ = w.Write(newBin)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	exe := filepath.Join(t.TempDir(), "phoenix")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	updated, err := updateBinary(srv.Client(), srv.URL, exe)
	if err != nil || !updated {
		t.Fatalf("first update = %v, %v", updated, err)
	}
	if got, _ := os.ReadFile(exe); !bytes.Equal(got, newBin) {
		t.Fatalf("binary = %q", got)
	}
	if updated, err = updateBinary(srv.Client(), srv.URL, exe); err != nil || updated {
		t.Fatalf("second update = %v, %v; want no-op", updated, err)
	}
	if updated, err = updateBinary(srv.Client(), srv.URL+"/missing", exe); err != nil || updated {
		t.Fatalf("missing build = %v, %v; want no-op", updated, err)
	}
}

func TestRunPageUploads(t *testing.T) {
	var gotAuth, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/pages" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		gotBody = string(body)
		_, _ = io.WriteString(w, `{"id":"0123456789abcdef","url":"http://lan:1/p/0123456789abcdef"}`)
	}))
	defer srv.Close()

	file := filepath.Join(t.TempDir(), "report.html")
	if err := os.WriteFile(file, []byte("<h1>hi</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := runPage([]string{"--url", srv.URL, "--api-key", "k1", file}, &stdout, &stderr)
	if code != 0 || strings.TrimSpace(stdout.String()) != "http://lan:1/p/0123456789abcdef" {
		t.Fatalf("code = %d stdout = %q stderr = %q", code, stdout.String(), stderr.String())
	}
	if gotAuth != "Bearer k1" || gotBody != "<h1>hi</h1>" {
		t.Fatalf("auth = %q body = %q", gotAuth, gotBody)
	}
}
