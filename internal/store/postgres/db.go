package postgres

import (
	"database/sql"
	"fmt"
	"reflect"
	"strings"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func Open(dsn string) (*sql.DB, error) {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return nil, fmt.Errorf("postgres dsn required")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func IsPostgres(db *sql.DB) bool {
	if db == nil {
		return false
	}
	// pgx/stdlib registers as *stdlib.Driver; %T is "*stdlib.Driver" with no "pgx".
	t := reflect.TypeOf(db.Driver())
	if t == nil {
		return false
	}
	if t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	return strings.Contains(strings.ToLower(t.PkgPath()), "pgx")
}

// Rebind converts ? placeholders to $1,$2,... for pgx/database/sql.
func Rebind(query string) string {
	var b strings.Builder
	b.Grow(len(query) + 8)
	arg := 0
	for i := 0; i < len(query); i++ {
		if query[i] == '?' {
			arg++
			b.WriteByte('$')
			b.WriteString(fmt.Sprintf("%d", arg))
			continue
		}
		b.WriteByte(query[i])
	}
	return b.String()
}

func Q(db *sql.DB, query string) string {
	if IsPostgres(db) {
		return Rebind(query)
	}
	return query
}
