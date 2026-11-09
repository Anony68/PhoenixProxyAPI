package postgres

import (
	"context"
	"database/sql"
	"fmt"
)

const migrationV1 = `
CREATE TABLE IF NOT EXISTS schema_migrations (
  version INTEGER PRIMARY KEY,
  applied_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS api_keys (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  key_prefix TEXT NOT NULL,
  key_hash TEXT NOT NULL UNIQUE,
  secret_enc BYTEA,
  model_access_mode TEXT NOT NULL DEFAULT 'all',
  allowed_models_json TEXT NOT NULL DEFAULT '[]',
  blocked_models_json TEXT NOT NULL DEFAULT '[]',
  allowed_combos_json TEXT NOT NULL DEFAULT '[]',
  catalog_scope TEXT NOT NULL DEFAULT 'all',
  allowed_endpoints_json TEXT NOT NULL DEFAULT '[]',
  scopes_json TEXT NOT NULL DEFAULT '[]',
  max_requests_per_minute INTEGER,
  max_requests_per_day INTEGER,
  daily_usage_limit_usd DOUBLE PRECISION,
  weekly_usage_limit_usd DOUBLE PRECISION,
  usage_limit_enabled INTEGER NOT NULL DEFAULT 0,
  ip_allowlist_json TEXT NOT NULL DEFAULT '[]',
  access_schedule_json TEXT NOT NULL DEFAULT '{}',
  expires_at TEXT,
  is_active INTEGER NOT NULL DEFAULT 1,
  revoked_at TEXT,
  is_banned INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS api_key_usage_buckets (
  key_id TEXT NOT NULL,
  bucket TEXT NOT NULL,
  window_start TEXT NOT NULL,
  requests_ok INTEGER NOT NULL DEFAULT 0,
  requests_err INTEGER NOT NULL DEFAULT 0,
  tokens_in BIGINT NOT NULL DEFAULT 0,
  tokens_out BIGINT NOT NULL DEFAULT 0,
  cost_usd DOUBLE PRECISION NOT NULL DEFAULT 0,
  PRIMARY KEY (key_id, bucket, window_start)
);
CREATE TABLE IF NOT EXISTS combos (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  enabled INTEGER NOT NULL DEFAULT 1,
  strategy TEXT NOT NULL,
  members_json TEXT NOT NULL,
  options_json TEXT NOT NULL DEFAULT '{}',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
`

func Migrate(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin migrate: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, migrationV1); err != nil {
		return fmt.Errorf("apply v1 schema: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (1, NOW()::text) ON CONFLICT (version) DO NOTHING`); err != nil {
		return fmt.Errorf("record migration v1: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migrate: %w", err)
	}
	return nil
}
