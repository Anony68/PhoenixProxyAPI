package apimanager_test

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Anony68/PhoenixProxyAPI/internal/apimanager"
	"github.com/Anony68/PhoenixProxyAPI/internal/combo"
	sqlitestore "github.com/Anony68/PhoenixProxyAPI/internal/store/sqlite"
	"github.com/Anony68/PhoenixProxyAPI/internal/usage"
)

func TestComboRenameMovesKeyACLAndUsage(t *testing.T) {
	ctx := context.Background()
	db, err := sqlitestore.Open(filepath.Join(t.TempDir(), "rename.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err = sqlitestore.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	keys := apimanager.NewService(apimanager.NewSQLiteStore(db), nil)
	combos := combo.NewService(combo.NewSQLiteStore(db), nil)

	c, _, err := combos.Create(ctx, combo.CreateInput{ID: "coding", Name: "Coding", Strategy: combo.StrategyPriority, Members: []combo.Member{{Model: "m"}}})
	if err != nil {
		t.Fatal(err)
	}
	k, _, err := keys.Create(ctx, apimanager.CreateInput{Name: "k", AllowedCombos: []string{"other", "coding"}})
	if err != nil {
		t.Fatal(err)
	}
	rec, _ := usage.New(db)
	if err = rec.AddCombo(ctx, c.ID, usage.UsageSample{OK: true, TokensIn: 7}); err != nil {
		t.Fatal(err)
	}

	newID := "coding-medium"
	bad := "nope"
	if _, _, err = combos.Update(ctx, c.ID, combo.UpdateInput{ID: &newID, Strategy: &bad}); err == nil {
		t.Fatal("invalid strategy accepted")
	}
	if _, err = combos.Get(ctx, "coding"); err != nil {
		t.Fatalf("rejected update renamed the combo: %v", err)
	}

	if _, _, err = combos.Update(ctx, c.ID, combo.UpdateInput{ID: &newID}); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if _, err = combos.Get(ctx, newID); err != nil {
		t.Fatalf("get renamed: %v", err)
	}
	got, err := keys.Get(ctx, k.ID)
	if err != nil || !slices.Equal(got.AllowedCombos, []string{"other", newID}) {
		t.Fatalf("acl = %v err=%v", got.AllowedCombos, err)
	}
	totals, err := rec.ComboTotals(ctx)
	if err != nil || totals[newID].TokensIn != 7 {
		t.Fatalf("usage = %#v err=%v", totals, err)
	}

	clash := newID
	other, _, _ := combos.Create(ctx, combo.CreateInput{ID: "x", Name: "X", Strategy: combo.StrategyPriority, Members: []combo.Member{{Model: "m"}}})
	if _, _, err = combos.Update(ctx, other.ID, combo.UpdateInput{ID: &clash}); err == nil {
		t.Fatal("duplicate id accepted")
	}
}
