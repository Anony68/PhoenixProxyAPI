package postgres

import (
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

func TestIsPostgresDetectsPgxDriver(t *testing.T) {
	db, err := sql.Open("pgx", "postgres://u:p@127.0.0.1:1/db")
	if err != nil {
		t.Fatalf("open pgx: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if !IsPostgres(db) {
		t.Fatalf("IsPostgres=false for driver %T", db.Driver())
	}
	if got := Q(db, "SELECT ? FROM t WHERE id = ?"); got != "SELECT $1 FROM t WHERE id = $2" {
		t.Fatalf("Q=%q", got)
	}
}

func TestIsPostgresFalseForSQLite(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if IsPostgres(db) {
		t.Fatalf("IsPostgres=true for sqlite driver %T", db.Driver())
	}
	if got := Q(db, "SELECT ?"); got != "SELECT ?" {
		t.Fatalf("Q=%q", got)
	}
}

func TestRebind(t *testing.T) {
	if got := Rebind("INSERT INTO t (a, b) VALUES (?, ?)"); got != "INSERT INTO t (a, b) VALUES ($1, $2)" {
		t.Fatalf("Rebind=%q", got)
	}
}
