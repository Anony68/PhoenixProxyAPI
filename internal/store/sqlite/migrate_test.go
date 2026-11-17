package sqlite

import (
	"context"
	"path/filepath"
	"testing"
)

func TestMigrateCreatesAPIKeysTable(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	var name string
	err = db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='api_keys'`).Scan(&name)
	if err != nil || name != "api_keys" {
		t.Fatalf("api_keys missing: %v", err)
	}
	err = db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='combo_usage_totals'`).Scan(&name)
	if err != nil || name != "combo_usage_totals" {
		t.Fatalf("combo_usage_totals missing: %v", err)
	}
	err = db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='combo_usage_buckets'`).Scan(&name)
	if err != nil || name != "combo_usage_buckets" {
		t.Fatalf("combo_usage_buckets missing: %v", err)
	}
}
