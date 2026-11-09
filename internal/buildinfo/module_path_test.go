package buildinfo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoModModulePathIsPhoenixProxyAPI(t *testing.T) {
	root := findModuleRoot(t)
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	first := strings.SplitN(string(data), "\n", 2)[0]
	if first != "module github.com/Anony68/PhoenixProxyAPI" {
		t.Fatalf("go.mod module = %q, want github.com/Anony68/PhoenixProxyAPI", first)
	}
}

func findModuleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}
