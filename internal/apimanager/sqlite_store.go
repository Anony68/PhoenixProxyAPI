package apimanager

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/store/postgres"
)

type SQLiteStore struct {
	db *sql.DB
}

func NewSQLiteStore(db *sql.DB) *SQLiteStore {
	return &SQLiteStore{db: db}
}

func (s *SQLiteStore) DB() *sql.DB {
	if s == nil {
		return nil
	}
	return s.db
}

func (s *SQLiteStore) q(query string) string {
	return postgres.Q(s.db, query)
}

func (s *SQLiteStore) Create(ctx context.Context, k Key, keyHash string, secretEnc []byte) error {
	cols, err := encodeKeyCols(k)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, s.q(`
INSERT INTO api_keys (
  id, name, key_prefix, key_hash, secret_enc,
  model_access_mode, allowed_models_json, blocked_models_json, allowed_combos_json,
  catalog_scope, allowed_endpoints_json, scopes_json,
  max_requests_per_minute, max_requests_per_day,
  daily_usage_limit_usd, weekly_usage_limit_usd, usage_limit_enabled, max_devices,
  ip_allowlist_json, access_schedule_json,
  expires_at, is_active, revoked_at, is_banned, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		k.ID, k.Name, k.KeyPrefix, keyHash, secretEnc,
		cols.modelAccessMode, cols.allowedModels, cols.blockedModels, cols.allowedCombos,
		cols.catalogScope, cols.allowedEndpoints, cols.scopes,
		cols.maxRPM, cols.maxRPD,
		cols.dailyUSD, cols.weeklyUSD, cols.usageLimitEnabled, cols.maxDevices,
		cols.ipAllowlist, cols.accessSchedule,
		cols.expiresAt, cols.isActive, cols.revokedAt, cols.isBanned,
		cols.createdAt, cols.updatedAt,
	)
	if err != nil {
		return fmt.Errorf("create api key: %w", err)
	}
	return nil
}

func (s *SQLiteStore) Get(ctx context.Context, id string) (Key, error) {
	row := s.db.QueryRowContext(ctx, s.q(selectKeySQL+` WHERE id = ?`), id)
	k, err := scanKey(row)
	if err == sql.ErrNoRows {
		return Key{}, ErrNotFound
	}
	if err != nil {
		return Key{}, err
	}
	return k, nil
}

func (s *SQLiteStore) List(ctx context.Context) ([]Key, error) {
	rows, err := s.db.QueryContext(ctx, selectKeySQL+` ORDER BY created_at ASC`)
	if err != nil {
		return nil, fmt.Errorf("list api keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Key
	for rows.Next() {
		k, err := scanKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) Update(ctx context.Context, k Key) error {
	cols, err := encodeKeyCols(k)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, s.q(`
UPDATE api_keys SET
  name = ?, model_access_mode = ?, allowed_models_json = ?, blocked_models_json = ?,
  allowed_combos_json = ?, catalog_scope = ?, allowed_endpoints_json = ?, scopes_json = ?,
  max_requests_per_minute = ?, max_requests_per_day = ?,
  daily_usage_limit_usd = ?, weekly_usage_limit_usd = ?, usage_limit_enabled = ?, max_devices = ?,
  ip_allowlist_json = ?, access_schedule_json = ?,
  expires_at = ?, is_active = ?, is_banned = ?, updated_at = ?
WHERE id = ?`),
		k.Name, cols.modelAccessMode, cols.allowedModels, cols.blockedModels,
		cols.allowedCombos, cols.catalogScope, cols.allowedEndpoints, cols.scopes,
		cols.maxRPM, cols.maxRPD,
		cols.dailyUSD, cols.weeklyUSD, cols.usageLimitEnabled, cols.maxDevices,
		cols.ipAllowlist, cols.accessSchedule,
		cols.expiresAt, cols.isActive, cols.isBanned, cols.updatedAt,
		k.ID,
	)
	if err != nil {
		return fmt.Errorf("update api key: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLiteStore) Revoke(ctx context.Context, id string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx, s.q(`
UPDATE api_keys SET revoked_at = ?, is_active = 0, updated_at = ? WHERE id = ?`), now, now, id)
	if err != nil {
		return fmt.Errorf("revoke api key: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLiteStore) Count(ctx context.Context) (int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_keys`).Scan(&n); err != nil {
		return 0, fmt.Errorf("count api keys: %w", err)
	}
	return n, nil
}

func (s *SQLiteStore) FindByHash(ctx context.Context, keyHash string) (Key, error) {
	row := s.db.QueryRowContext(ctx, s.q(selectKeySQL+` WHERE key_hash = ?`), keyHash)
	k, err := scanKey(row)
	if err == sql.ErrNoRows {
		return Key{}, ErrNotFound
	}
	if err != nil {
		return Key{}, err
	}
	return k, nil
}

func (s *SQLiteStore) GetSecret(ctx context.Context, id string) ([]byte, error) {
	var enc []byte
	err := s.db.QueryRowContext(ctx, s.q(`SELECT secret_enc FROM api_keys WHERE id = ?`), id).Scan(&enc)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get api key secret: %w", err)
	}
	return enc, nil
}

func (s *SQLiteStore) SetSecret(ctx context.Context, id, keyHash, keyPrefix string, secretEnc []byte) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx, s.q(`
UPDATE api_keys SET key_hash = ?, key_prefix = ?, secret_enc = ?, updated_at = ? WHERE id = ?`),
		keyHash, keyPrefix, secretEnc, now, id)
	if err != nil {
		return fmt.Errorf("set api key secret: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

const selectKeySQL = `
SELECT id, name, key_prefix,
  model_access_mode, allowed_models_json, blocked_models_json, allowed_combos_json,
  catalog_scope, allowed_endpoints_json, scopes_json,
  max_requests_per_minute, max_requests_per_day,
  daily_usage_limit_usd, weekly_usage_limit_usd, usage_limit_enabled, max_devices,
  ip_allowlist_json, access_schedule_json,
  expires_at, is_active, revoked_at, is_banned, created_at, updated_at
FROM api_keys`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanKey(row rowScanner) (Key, error) {
	var (
		k                                                  Key
		allowedModels, blockedModels, allowedCombos        string
		allowedEndpoints, scopes, ipAllowlist, accessSched string
		maxRPM, maxRPD, maxDevices                         sql.NullInt64
		dailyUSD, weeklyUSD                                sql.NullFloat64
		usageEnabled, isActive, isBanned                   int
		expiresAt, revokedAt                               sql.NullString
		createdAt, updatedAt                               string
	)
	err := row.Scan(
		&k.ID, &k.Name, &k.KeyPrefix,
		&k.ModelAccessMode, &allowedModels, &blockedModels, &allowedCombos,
		&k.CatalogScope, &allowedEndpoints, &scopes,
		&maxRPM, &maxRPD,
		&dailyUSD, &weeklyUSD, &usageEnabled, &maxDevices,
		&ipAllowlist, &accessSched,
		&expiresAt, &isActive, &revokedAt, &isBanned, &createdAt, &updatedAt,
	)
	if err != nil {
		return Key{}, err
	}
	k.AllowedModels, err = decodeStringSlice(allowedModels)
	if err != nil {
		return Key{}, err
	}
	k.BlockedModels, err = decodeStringSlice(blockedModels)
	if err != nil {
		return Key{}, err
	}
	k.AllowedCombos, err = decodeStringSlice(allowedCombos)
	if err != nil {
		return Key{}, err
	}
	k.AllowedEndpoints, err = decodeStringSlice(allowedEndpoints)
	if err != nil {
		return Key{}, err
	}
	k.Scopes, err = decodeStringSlice(scopes)
	if err != nil {
		return Key{}, err
	}
	k.IPAllowlist, err = decodeStringSlice(ipAllowlist)
	if err != nil {
		return Key{}, err
	}
	if err := json.Unmarshal([]byte(accessSched), &k.AccessSchedule); err != nil {
		return Key{}, fmt.Errorf("decode access_schedule: %w", err)
	}
	if maxRPM.Valid {
		v := int(maxRPM.Int64)
		k.MaxRequestsPerMinute = &v
	}
	if maxRPD.Valid {
		v := int(maxRPD.Int64)
		k.MaxRequestsPerDay = &v
	}
	if dailyUSD.Valid {
		v := dailyUSD.Float64
		k.DailyUsageLimitUSD = &v
	}
	if weeklyUSD.Valid {
		v := weeklyUSD.Float64
		k.WeeklyUsageLimitUSD = &v
	}
	if maxDevices.Valid {
		v := int(maxDevices.Int64)
		k.MaxDevices = &v
	}
	k.UsageLimitEnabled = usageEnabled != 0
	k.IsActive = isActive != 0
	k.IsBanned = isBanned != 0
	if expiresAt.Valid && expiresAt.String != "" {
		tm, err := time.Parse(time.RFC3339Nano, expiresAt.String)
		if err != nil {
			tm, err = time.Parse(time.RFC3339, expiresAt.String)
		}
		if err != nil {
			return Key{}, fmt.Errorf("parse expires_at: %w", err)
		}
		k.ExpiresAt = &tm
	}
	if revokedAt.Valid && revokedAt.String != "" {
		tm, err := time.Parse(time.RFC3339Nano, revokedAt.String)
		if err != nil {
			tm, err = time.Parse(time.RFC3339, revokedAt.String)
		}
		if err != nil {
			return Key{}, fmt.Errorf("parse revoked_at: %w", err)
		}
		k.RevokedAt = &tm
	}
	k.CreatedAt, err = parseTime(createdAt)
	if err != nil {
		return Key{}, err
	}
	k.UpdatedAt, err = parseTime(updatedAt)
	if err != nil {
		return Key{}, err
	}
	return k, nil
}

type encodedCols struct {
	modelAccessMode, catalogScope               string
	allowedModels, blockedModels, allowedCombos []byte
	allowedEndpoints, scopes, ipAllowlist       []byte
	accessSchedule                              []byte
	maxRPM, maxRPD                              any
	dailyUSD, weeklyUSD                         any
	maxDevices                                  any
	usageLimitEnabled, isActive, isBanned       int
	expiresAt, revokedAt                        any
	createdAt, updatedAt                        string
}

func encodeKeyCols(k Key) (encodedCols, error) {
	var c encodedCols
	var err error
	c.modelAccessMode = k.ModelAccessMode
	if c.modelAccessMode == "" {
		c.modelAccessMode = "all"
	}
	c.catalogScope = k.CatalogScope
	if c.catalogScope == "" {
		c.catalogScope = "all"
	}
	if c.allowedModels, err = json.Marshal(nilToEmpty(k.AllowedModels)); err != nil {
		return c, err
	}
	if c.blockedModels, err = json.Marshal(nilToEmpty(k.BlockedModels)); err != nil {
		return c, err
	}
	if c.allowedCombos, err = json.Marshal(nilToEmpty(k.AllowedCombos)); err != nil {
		return c, err
	}
	if c.allowedEndpoints, err = json.Marshal(nilToEmpty(k.AllowedEndpoints)); err != nil {
		return c, err
	}
	if c.scopes, err = json.Marshal(nilToEmpty(k.Scopes)); err != nil {
		return c, err
	}
	if c.ipAllowlist, err = json.Marshal(nilToEmpty(k.IPAllowlist)); err != nil {
		return c, err
	}
	if c.accessSchedule, err = json.Marshal(k.AccessSchedule); err != nil {
		return c, err
	}
	if k.MaxRequestsPerMinute != nil {
		c.maxRPM = *k.MaxRequestsPerMinute
	}
	if k.MaxRequestsPerDay != nil {
		c.maxRPD = *k.MaxRequestsPerDay
	}
	if k.DailyUsageLimitUSD != nil {
		c.dailyUSD = *k.DailyUsageLimitUSD
	}
	if k.WeeklyUsageLimitUSD != nil {
		c.weeklyUSD = *k.WeeklyUsageLimitUSD
	}
	if k.MaxDevices != nil {
		c.maxDevices = *k.MaxDevices
	}
	if k.UsageLimitEnabled {
		c.usageLimitEnabled = 1
	}
	if k.IsActive {
		c.isActive = 1
	}
	if k.IsBanned {
		c.isBanned = 1
	}
	if k.ExpiresAt != nil {
		c.expiresAt = k.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	if k.RevokedAt != nil {
		c.revokedAt = k.RevokedAt.UTC().Format(time.RFC3339Nano)
	}
	c.createdAt = k.CreatedAt.UTC().Format(time.RFC3339Nano)
	c.updatedAt = k.UpdatedAt.UTC().Format(time.RFC3339Nano)
	return c, nil
}

func nilToEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func decodeStringSlice(raw string) ([]string, error) {
	if raw == "" {
		return []string{}, nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}

func parseTime(raw string) (time.Time, error) {
	tm, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		tm, err = time.Parse(time.RFC3339, raw)
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("parse time %q: %w", raw, err)
	}
	return tm, nil
}
