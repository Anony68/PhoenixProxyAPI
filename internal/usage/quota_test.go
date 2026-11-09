package usage

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/apimanager"
	sqlitestore "github.com/Anony68/PhoenixProxyAPI/internal/store/sqlite"
)

func openUsageTestDB(t *testing.T) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "usage.db")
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

func TestRPMExceeded(t *testing.T) {
	ctx := context.Background()
	db := openUsageTestDB(t)
	rec, quota := New(db)
	rpm := 1
	key := apimanager.Key{
		ID:                   "key-rpm",
		IsActive:             true,
		MaxRequestsPerMinute: &rpm,
	}
	now := time.Date(2026, 11, 9, 12, 0, 30, 0, time.UTC)
	if err := quota.Allow(ctx, key, now, "127.0.0.1"); err != nil {
		t.Fatalf("first allow: %v", err)
	}
	if err := rec.AddAt(ctx, key.ID, UsageSample{OK: true, TokensIn: 1, TokensOut: 1}, now); err != nil {
		t.Fatal(err)
	}
	err := quota.Allow(ctx, key, now, "127.0.0.1")
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("second allow err=%v want ErrRateLimited", err)
	}
	if CodeOf(err) != CodeRateLimited {
		t.Fatalf("code=%q", CodeOf(err))
	}
}

func TestDailyUSDExceeded(t *testing.T) {
	ctx := context.Background()
	db := openUsageTestDB(t)
	rec, quota := New(db)
	limit := 0.01
	key := apimanager.Key{
		ID:                 "key-usd",
		IsActive:           true,
		UsageLimitEnabled:  true,
		DailyUsageLimitUSD: &limit,
	}
	now := time.Date(2026, 11, 9, 15, 0, 0, 0, time.UTC)
	if err := rec.AddAt(ctx, key.ID, UsageSample{OK: true, CostUSD: 0.02}, now); err != nil {
		t.Fatal(err)
	}
	err := quota.Allow(ctx, key, now, "127.0.0.1")
	if !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("allow err=%v want ErrQuotaExceeded", err)
	}
	if CodeOf(err) != CodeQuotaExceeded {
		t.Fatalf("code=%q", CodeOf(err))
	}
}

func TestExpireAndIPAndSchedule(t *testing.T) {
	ctx := context.Background()
	db := openUsageTestDB(t)
	_, quota := New(db)
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)

	expired := now.Add(-time.Hour)
	err := quota.Allow(ctx, apimanager.Key{ID: "k1", IsActive: true, ExpiresAt: &expired}, now, "127.0.0.1")
	if !errors.Is(err, ErrExpired) || CodeOf(err) != CodeKeyExpired {
		t.Fatalf("expire: err=%v code=%q", err, CodeOf(err))
	}

	err = quota.Allow(ctx, apimanager.Key{
		ID:          "k2",
		IsActive:    true,
		IPAllowlist: []string{"10.0.0.1", "10.0.0.0/24"},
	}, now, "192.168.1.5")
	if !errors.Is(err, ErrIPDenied) || CodeOf(err) != CodeIPDenied {
		t.Fatalf("ip: err=%v code=%q", err, CodeOf(err))
	}
	if err := quota.Allow(ctx, apimanager.Key{
		ID:          "k2b",
		IsActive:    true,
		IPAllowlist: []string{"10.0.0.0/24"},
	}, now, "10.0.0.9"); err != nil {
		t.Fatalf("ip allow cidr: %v", err)
	}

	// Monday 12:00 UTC; schedule only Sundays 09:00-17:00 UTC.
	err = quota.Allow(ctx, apimanager.Key{
		ID:       "k3",
		IsActive: true,
		AccessSchedule: apimanager.AccessSchedule{
			Enabled: true,
			From:    "09:00",
			Until:   "17:00",
			Days:    []int{0},
			TZ:      "UTC",
		},
	}, now, "127.0.0.1")
	if !errors.Is(err, ErrScheduleDenied) || CodeOf(err) != CodeScheduleDenied {
		t.Fatalf("schedule: err=%v code=%q", err, CodeOf(err))
	}

	sunday := time.Date(2026, 11, 8, 10, 0, 0, 0, time.UTC)
	if err := quota.Allow(ctx, apimanager.Key{
		ID:       "k3b",
		IsActive: true,
		AccessSchedule: apimanager.AccessSchedule{
			Enabled: true,
			From:    "09:00",
			Until:   "17:00",
			Days:    []int{0},
			TZ:      "UTC",
		},
	}, sunday, "127.0.0.1"); err != nil {
		t.Fatalf("schedule allow: %v", err)
	}
}
