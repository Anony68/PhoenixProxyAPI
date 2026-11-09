package apimanager_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/apimanager"
	"github.com/Anony68/PhoenixProxyAPI/internal/combo"
	sqlitestore "github.com/Anony68/PhoenixProxyAPI/internal/store/sqlite"
	"github.com/Anony68/PhoenixProxyAPI/internal/usage"
)

func TestDualSmokeSQLite(t *testing.T) {
	ctx := context.Background()
	db, err := sqlitestore.Open(filepath.Join(t.TempDir(), "dual.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := sqlitestore.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	runDualSmoke(t, ctx, apimanager.NewService(apimanager.NewSQLiteStore(db), nil), combo.NewService(combo.NewSQLiteStore(db), nil), db)
}

func runDualSmoke(t *testing.T, ctx context.Context, keySvc *apimanager.Service, comboSvc *combo.Service, db *sql.DB) {
	t.Helper()
	k, plain, err := keySvc.Create(ctx, apimanager.CreateInput{Name: "dual-smoke"})
	if err != nil || plain == "" || k.ID == "" {
		t.Fatalf("create key: %#v err=%v", k, err)
	}
	c, _, err := comboSvc.Create(ctx, combo.CreateInput{
		Name:     "dual-combo",
		Strategy: combo.StrategyPriority,
		Members:  []combo.Member{{Model: "gpt-test"}},
	})
	if err != nil || c.ID == "" {
		t.Fatalf("create combo: %#v err=%v", c, err)
	}
	_, _, err = comboSvc.Create(ctx, combo.CreateInput{
		Name:     "dual-combo",
		Strategy: combo.StrategyPriority,
		Members:  []combo.Member{{Model: "gpt-test"}},
	})
	if !errors.Is(err, combo.ErrNameConflict) {
		t.Fatalf("duplicate combo name err=%v want ErrNameConflict", err)
	}
	rec, _ := usage.New(db)
	if err := rec.AddAt(ctx, k.ID, usage.UsageSample{OK: true, TokensIn: 3, TokensOut: 5, CostUSD: 0.01}, time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("usage add: %v", err)
	}
	stats, err := rec.Query(ctx, k.ID, usage.BucketDay, time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 9, 23, 59, 59, 0, time.UTC))
	if err != nil || len(stats) != 1 || stats[0].TokensIn != 3 || stats[0].TokensOut != 5 {
		t.Fatalf("usage query: %#v err=%v", stats, err)
	}
}
