package apimanager

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	sqlitestore "github.com/Anony68/PhoenixProxyAPI/internal/store/sqlite"
)

func TestHashKeyStableAndNotPlaintext(t *testing.T) {
	h1 := HashKey("sk-test-secret")
	h2 := HashKey("sk-test-secret")
	if h1 != h2 || h1 == "sk-test-secret" || len(h1) != 64 {
		t.Fatalf("bad hash %q", h1)
	}
}

func TestMaskKey(t *testing.T) {
	got := MaskKey("phx_1234567890abcdef")
	if !strings.HasPrefix(got, "phx_") || !strings.HasSuffix(got, "cdef") || !strings.Contains(got, "•") {
		t.Fatalf("mask = %q", got)
	}
}

func TestCreateListRevokeRoundTrip(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	svc := NewService(NewSQLiteStore(db), nopEncryptor{})
	k, plain, err := svc.Create(ctx, CreateInput{Name: "dev"})
	if err != nil || plain == "" || k.KeyPrefix == "" {
		t.Fatalf("create: %v plain=%q", err, plain)
	}
	if !strings.HasPrefix(plain, "phx_") {
		t.Fatalf("plain secret prefix: %q", plain)
	}
	list, err := svc.List(ctx)
	if err != nil || len(list) != 1 || list[0].ID != k.ID {
		t.Fatalf("list: %v len=%d", err, len(list))
	}
	found, err := svc.FindBySecret(ctx, plain)
	if err != nil || found.ID != k.ID {
		t.Fatal(err)
	}
	if err := svc.Revoke(ctx, k.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.FindBySecret(ctx, plain); err == nil {
		t.Fatal("expected revoke deny")
	}
}

func TestImportIdempotentAndBootstrap(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	svc := NewService(NewSQLiteStore(db), nopEncryptor{})
	k1, err := svc.Import(ctx, "yaml-bootstrap-1", "phx_import_secret_aaaaaaaa")
	if err != nil || k1.ID == "" {
		t.Fatalf("import: %v", err)
	}
	k2, err := svc.Import(ctx, "other", "phx_import_secret_aaaaaaaa")
	if err != nil || k2.ID != k1.ID {
		t.Fatalf("idempotent import: %v id=%q want %q", err, k2.ID, k1.ID)
	}
	n, err := svc.Count(ctx)
	if err != nil || n != 1 {
		t.Fatalf("count=%d err=%v", n, err)
	}
	imported, err := BootstrapFromYAML(ctx, svc, []string{"phx_should_skip"})
	if err != nil || imported != 0 {
		t.Fatalf("bootstrap when non-empty: imported=%d err=%v", imported, err)
	}
	authDir := t.TempDir()
	svc2, err := OpenDefault(ctx, authDir, []string{"phx_boot_a", "phx_boot_b"})
	if err != nil {
		t.Fatal(err)
	}
	n2, err := svc2.Count(ctx)
	if err != nil || n2 != 2 {
		t.Fatalf("OpenDefault count=%d err=%v", n2, err)
	}
	found, err := svc2.FindBySecret(ctx, "phx_boot_a")
	if err != nil || found.Name != "yaml-bootstrap-1" {
		t.Fatalf("boot key: %#v err=%v", found, err)
	}
}

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.db")
	db, err := sqlitestore.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlitestore.Migrate(context.Background(), db); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}
