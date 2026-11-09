package home

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMigrateAuthDirCopiesLegacyOnce(t *testing.T) {
	home := t.TempDir()
	legacy := filepath.Join(home, ".cli-proxy-api")
	modern := filepath.Join(home, ".phoenix-proxy")
	if err := os.MkdirAll(filepath.Join(legacy, "auths"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "auths", "a.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	copied, err := MigrateAuthDirIfNeeded(home)
	if err != nil {
		t.Fatal(err)
	}
	if !copied {
		t.Fatal("expected first migration to copy")
	}
	if _, err := os.Stat(filepath.Join(modern, "auths", "a.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modern, "auths", "a.json"), []byte(`{"v":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	copied, err = MigrateAuthDirIfNeeded(home)
	if err != nil {
		t.Fatal(err)
	}
	if copied {
		t.Fatal("expected second call to skip")
	}
	data, err := os.ReadFile(filepath.Join(modern, "auths", "a.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"v":1}` {
		t.Fatalf("modern file overwritten: %s", data)
	}
}
