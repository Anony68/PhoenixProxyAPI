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

// migrationV2 adds the per-key device limit column and the device-tracking table.
// Postgres supports IF NOT EXISTS for both, so it is safe to run every boot.
const migrationV2 = `
ALTER TABLE api_keys ADD COLUMN IF NOT EXISTS max_devices INTEGER;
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
  requests_ok BIGINT NOT NULL DEFAULT 0,
  requests_err BIGINT NOT NULL DEFAULT 0,
  tokens_in BIGINT NOT NULL DEFAULT 0,
  tokens_out BIGINT NOT NULL DEFAULT 0,
  cost_usd DOUBLE PRECISION NOT NULL DEFAULT 0
);
`

const migrationV4 = `
CREATE TABLE IF NOT EXISTS combo_usage_buckets (
  combo_id TEXT NOT NULL,
  window_start TEXT NOT NULL,
  requests_ok BIGINT NOT NULL DEFAULT 0,
  requests_err BIGINT NOT NULL DEFAULT 0,
  PRIMARY KEY (combo_id, window_start)
);
`

// migrationV5 adds one row per upstream request attempt for analytics.
const migrationV5 = `
CREATE TABLE IF NOT EXISTS usage_events (
  id BIGSERIAL PRIMARY KEY,
  ts_ms BIGINT NOT NULL,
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
  tokens_in BIGINT NOT NULL DEFAULT 0,
  tokens_out BIGINT NOT NULL DEFAULT 0,
  tokens_reasoning BIGINT NOT NULL DEFAULT 0,
  tokens_cached BIGINT NOT NULL DEFAULT 0,
  cost_usd DOUBLE PRECISION NOT NULL DEFAULT 0,
  latency_ms BIGINT NOT NULL DEFAULT 0,
  ttft_ms BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_usage_events_ts ON usage_events (ts_ms);
CREATE INDEX IF NOT EXISTS idx_usage_events_key_ts ON usage_events (api_key_id, ts_ms);
`

// migrationV6 stores quota readings so the quota page can show history.
const migrationV6 = `
CREATE TABLE IF NOT EXISTS quota_snapshots (
  id BIGSERIAL PRIMARY KEY,
  ts_ms BIGINT NOT NULL,
  auth_name TEXT NOT NULL,
  provider TEXT NOT NULL DEFAULT '',
  label TEXT NOT NULL,
  remaining DOUBLE PRECISION NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_quota_snapshots_auth_ts ON quota_snapshots (auth_name, label, ts_ms);
`

// migrationV7 keeps each quota reading's reset time so the UI can show it from history.
const migrationV7 = `ALTER TABLE quota_snapshots ADD COLUMN IF NOT EXISTS reset_at_ms BIGINT NOT NULL DEFAULT 0;`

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
	if _, err := tx.ExecContext(ctx, migrationV2); err != nil {
		return fmt.Errorf("apply v2 schema: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (2, NOW()::text) ON CONFLICT (version) DO NOTHING`); err != nil {
		return fmt.Errorf("record migration v2: %w", err)
	}
	if _, err := tx.ExecContext(ctx, migrationV3); err != nil {
		return fmt.Errorf("apply v3 schema: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (3, NOW()::text) ON CONFLICT (version) DO NOTHING`); err != nil {
		return fmt.Errorf("record migration v3: %w", err)
	}
	if _, err := tx.ExecContext(ctx, migrationV4); err != nil {
		return fmt.Errorf("apply v4 schema: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (4, NOW()::text) ON CONFLICT (version) DO NOTHING`); err != nil {
		return fmt.Errorf("record migration v4: %w", err)
	}
	if _, err := tx.ExecContext(ctx, migrationV5); err != nil {
		return fmt.Errorf("apply v5 schema: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (5, NOW()::text) ON CONFLICT (version) DO NOTHING`); err != nil {
		return fmt.Errorf("record migration v5: %w", err)
	}
	if _, err := tx.ExecContext(ctx, migrationV6); err != nil {
		return fmt.Errorf("apply v6 schema: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (6, NOW()::text) ON CONFLICT (version) DO NOTHING`); err != nil {
		return fmt.Errorf("record migration v6: %w", err)
	}
	if _, err := tx.ExecContext(ctx, migrationV7); err != nil {
		return fmt.Errorf("apply v7 schema: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (7, NOW()::text) ON CONFLICT (version) DO NOTHING`); err != nil {
		return fmt.Errorf("record migration v7: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migrate: %w", err)
	}
	return nil
}
