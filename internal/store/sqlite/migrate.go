package sqlite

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
  secret_enc BLOB,
  model_access_mode TEXT NOT NULL DEFAULT 'all',
  allowed_models_json TEXT NOT NULL DEFAULT '[]',
  blocked_models_json TEXT NOT NULL DEFAULT '[]',
  allowed_combos_json TEXT NOT NULL DEFAULT '[]',
  catalog_scope TEXT NOT NULL DEFAULT 'all',
  allowed_endpoints_json TEXT NOT NULL DEFAULT '[]',
  scopes_json TEXT NOT NULL DEFAULT '[]',
  max_requests_per_minute INTEGER,
  max_requests_per_day INTEGER,
  daily_usage_limit_usd REAL,
  weekly_usage_limit_usd REAL,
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
  tokens_in INTEGER NOT NULL DEFAULT 0,
  tokens_out INTEGER NOT NULL DEFAULT 0,
  cost_usd REAL NOT NULL DEFAULT 0,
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

// migrationV2 adds the per-key device limit column and the device-tracking table.
// ALTER TABLE ADD COLUMN is not idempotent on SQLite, so this runs only once,
// gated by schema_migrations version 2.
const migrationV2 = `
ALTER TABLE api_keys ADD COLUMN max_devices INTEGER;
CREATE TABLE IF NOT EXISTS api_key_devices (
  key_id TEXT NOT NULL,
  ip TEXT NOT NULL,
  first_seen TEXT NOT NULL,
  last_seen TEXT NOT NULL,
  PRIMARY KEY (key_id, ip)
);
`

const migrationV3 = `
CREATE TABLE IF NOT EXISTS combo_usage_totals (
  combo_id TEXT PRIMARY KEY,
  requests_ok INTEGER NOT NULL DEFAULT 0,
  requests_err INTEGER NOT NULL DEFAULT 0,
  tokens_in INTEGER NOT NULL DEFAULT 0,
  tokens_out INTEGER NOT NULL DEFAULT 0,
  cost_usd REAL NOT NULL DEFAULT 0
);
`

const migrationV4 = `
CREATE TABLE IF NOT EXISTS combo_usage_buckets (
  combo_id TEXT NOT NULL,
  window_start TEXT NOT NULL,
  requests_ok INTEGER NOT NULL DEFAULT 0,
  requests_err INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (combo_id, window_start)
);
`

// migrationV5 adds one row per upstream request attempt for analytics.
// ts_ms is unix milliseconds so day grouping stays portable across SQLite and Postgres.
const migrationV5 = `
CREATE TABLE IF NOT EXISTS usage_events (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  ts_ms INTEGER NOT NULL,
  request_id TEXT NOT NULL DEFAULT '',
  trace_id TEXT NOT NULL DEFAULT '',
  api_key_id TEXT NOT NULL DEFAULT '',
  provider TEXT NOT NULL DEFAULT '',
  model TEXT NOT NULL DEFAULT '',
  alias TEXT NOT NULL DEFAULT '',
  auth_id TEXT NOT NULL DEFAULT '',
  service_tier TEXT NOT NULL DEFAULT '',
  ok INTEGER NOT NULL DEFAULT 1,
  status_code INTEGER NOT NULL DEFAULT 0,
  stream INTEGER NOT NULL DEFAULT 0,
  tokens_in INTEGER NOT NULL DEFAULT 0,
  tokens_out INTEGER NOT NULL DEFAULT 0,
  tokens_reasoning INTEGER NOT NULL DEFAULT 0,
  tokens_cached INTEGER NOT NULL DEFAULT 0,
  cost_usd REAL NOT NULL DEFAULT 0,
  latency_ms INTEGER NOT NULL DEFAULT 0,
  ttft_ms INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_usage_events_ts ON usage_events (ts_ms);
CREATE INDEX IF NOT EXISTS idx_usage_events_key_ts ON usage_events (api_key_id, ts_ms);
`

// migrationV6 stores quota readings so the quota page can show history.
const migrationV6 = `
CREATE TABLE IF NOT EXISTS quota_snapshots (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  ts_ms INTEGER NOT NULL,
  auth_name TEXT NOT NULL,
  provider TEXT NOT NULL DEFAULT '',
  label TEXT NOT NULL,
  remaining REAL NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_quota_snapshots_auth_ts ON quota_snapshots (auth_name, label, ts_ms);
`

// migrationV7 keeps each quota reading's reset time so the UI can show it from history.
const migrationV7 = `ALTER TABLE quota_snapshots ADD COLUMN reset_at_ms INTEGER NOT NULL DEFAULT 0;`

func Migrate(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin migrate: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, migrationV1); err != nil {
		return fmt.Errorf("apply v1 schema: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO schema_migrations (version, applied_at) VALUES (1, datetime('now'))`); err != nil {
		return fmt.Errorf("record migration v1: %w", err)
	}

	var hasV2 int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM schema_migrations WHERE version = 2`).Scan(&hasV2); err != nil {
		return fmt.Errorf("check migration v2: %w", err)
	}
	if hasV2 == 0 {
		if _, err := tx.ExecContext(ctx, migrationV2); err != nil {
			return fmt.Errorf("apply v2 schema: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO schema_migrations (version, applied_at) VALUES (2, datetime('now'))`); err != nil {
			return fmt.Errorf("record migration v2: %w", err)
		}
	}

	var hasV3 int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM schema_migrations WHERE version = 3`).Scan(&hasV3); err != nil {
		return fmt.Errorf("check migration v3: %w", err)
	}
	if hasV3 == 0 {
		if _, err := tx.ExecContext(ctx, migrationV3); err != nil {
			return fmt.Errorf("apply v3 schema: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO schema_migrations (version, applied_at) VALUES (3, datetime('now'))`); err != nil {
			return fmt.Errorf("record migration v3: %w", err)
		}
	}

	var hasV4 int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM schema_migrations WHERE version = 4`).Scan(&hasV4); err != nil {
		return fmt.Errorf("check migration v4: %w", err)
	}
	if hasV4 == 0 {
		if _, err := tx.ExecContext(ctx, migrationV4); err != nil {
			return fmt.Errorf("apply v4 schema: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO schema_migrations (version, applied_at) VALUES (4, datetime('now'))`); err != nil {
			return fmt.Errorf("record migration v4: %w", err)
		}
	}

	if _, err := tx.ExecContext(ctx, migrationV5); err != nil {
		return fmt.Errorf("apply v5 schema: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO schema_migrations (version, applied_at) VALUES (5, datetime('now'))`); err != nil {
		return fmt.Errorf("record migration v5: %w", err)
	}
	if _, err := tx.ExecContext(ctx, migrationV6); err != nil {
		return fmt.Errorf("apply v6 schema: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO schema_migrations (version, applied_at) VALUES (6, datetime('now'))`); err != nil {
		return fmt.Errorf("record migration v6: %w", err)
	}
	var hasV7 int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM schema_migrations WHERE version = 7`).Scan(&hasV7); err != nil {
		return fmt.Errorf("check migration v7: %w", err)
	}
	if hasV7 == 0 {
		if _, err := tx.ExecContext(ctx, migrationV7); err != nil {
			return fmt.Errorf("apply v7 schema: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO schema_migrations (version, applied_at) VALUES (7, datetime('now'))`); err != nil {
			return fmt.Errorf("record migration v7: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migrate: %w", err)
	}
	return nil
}
