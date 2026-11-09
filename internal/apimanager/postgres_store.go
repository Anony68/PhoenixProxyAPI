package apimanager

import "database/sql"

// NewPostgresStore returns a Store backed by database/sql using pgx placeholders.
// The same SQL store adapts placeholders via driver detection.
func NewPostgresStore(db *sql.DB) *SQLiteStore {
	return NewSQLiteStore(db)
}

func NewStore(db *sql.DB) *SQLiteStore {
	return NewSQLiteStore(db)
}
