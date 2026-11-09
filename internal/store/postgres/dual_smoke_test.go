package postgres_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/apimanager"
	"github.com/Anony68/PhoenixProxyAPI/internal/combo"
	"github.com/Anony68/PhoenixProxyAPI/internal/store/postgres"
	"github.com/Anony68/PhoenixProxyAPI/internal/usage"
)

func TestDualSmokePostgres(t *testing.T) {
	dsn := os.Getenv("PHOENIX_PROXY_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("PHOENIX_PROXY_PG_TEST_DSN unset")
	}
	ctx := context.Background()
	db, err := postgres.Open(dsn)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := postgres.Migrate(ctx, db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	keySvc := apimanager.NewService(apimanager.NewPostgresStore(db), nil)
	comboSvc := combo.NewService(combo.NewPostgresStore(db), nil)
	k, plain, err := keySvc.Create(ctx, apimanager.CreateInput{Name: "pg-dual-smoke"})
	if err != nil || plain == "" || k.ID == "" {
		t.Fatalf("create key: %#v err=%v", k, err)
	}
	c, _, err := comboSvc.Create(ctx, combo.CreateInput{
		Name:     "pg-dual-combo",
		Strategy: combo.StrategyPriority,
		Members:  []combo.Member{{Model: "gpt-test"}},
	})
	if err != nil || c.ID == "" {
		t.Fatalf("create combo: %#v err=%v", c, err)
	}
	_, _, err = comboSvc.Create(ctx, combo.CreateInput{
		Name:     "pg-dual-combo",
		Strategy: combo.StrategyPriority,
		Members:  []combo.Member{{Model: "gpt-test"}},
	})
	if !errors.Is(err, combo.ErrNameConflict) {
		t.Fatalf("duplicate combo name err=%v want ErrNameConflict", err)
	}
	rec, _ := usage.New(db)
	if err := rec.AddAt(ctx, k.ID, usage.UsageSample{OK: true, TokensIn: 2, TokensOut: 4, CostUSD: 0.02}, time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("usage add: %v", err)
	}
	stats, err := rec.Query(ctx, k.ID, usage.BucketDay, time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 9, 23, 59, 59, 0, time.UTC))
	if err != nil || len(stats) != 1 || stats[0].TokensIn != 2 {
		t.Fatalf("usage query: %#v err=%v", stats, err)
	}
}
