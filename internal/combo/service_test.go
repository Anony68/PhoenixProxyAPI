package combo

import (
	"context"
	"errors"
	"testing"
)

func TestCreateShadowWarning(t *testing.T) {
	svc := NewService(NewMemoryStore(), func(name string) bool { return name == "gpt-5.1" })
	c, warnings, err := svc.Create(context.Background(), CreateInput{
		Name:     "gpt-5.1",
		Strategy: StrategyFillFirst,
		Members:  []Member{{Model: "other"}},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if c.Name != "gpt-5.1" {
		t.Fatalf("name = %q", c.Name)
	}
	if len(warnings) != 1 || warnings[0] != WarningNameShadowsModel {
		t.Fatalf("warnings = %#v", warnings)
	}
}

func TestServiceCRUDAndDryRun(t *testing.T) {
	svc := NewService(NewMemoryStore(), nil)
	enabled := true
	c, _, err := svc.Create(context.Background(), CreateInput{
		Name:     "coding-pool",
		Strategy: "failover",
		Enabled:  &enabled,
		Members:  []Member{{Model: "m1", Weight: 1}, {Model: "m2", Weight: 1}},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if c.Strategy != StrategyFillFirst {
		t.Fatalf("strategy = %q, want fill-first", c.Strategy)
	}
	dry, err := svc.DryRun(context.Background(), c.ID)
	if err != nil {
		t.Fatalf("DryRun: %v", err)
	}
	if dry.Model != "m1" || dry.ComboName != "coding-pool" {
		t.Fatalf("dry = %+v", dry)
	}
	if err := svc.Delete(context.Background(), c.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
}

func TestCreateSlugIDAndLookup(t *testing.T) {
	ctx := context.Background()
	svc := NewService(NewMemoryStore(), nil)
	c, _, err := svc.Create(ctx, CreateInput{
		Name:     "Coding Medium (Cursor Auto, Kimi 2.8)",
		Strategy: StrategyFillFirst,
		Members:  []Member{{Model: "m1"}},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if c.ID != "coding-medium-cursor-auto-kimi-2.8" {
		t.Fatalf("id = %q", c.ID)
	}
	explicit, _, err := svc.Create(ctx, CreateInput{ID: "coding-low", Name: "Coding Low", Strategy: StrategyFillFirst, Members: []Member{{Model: "m2"}}})
	if err != nil || explicit.ID != "coding-low" {
		t.Fatalf("explicit id = %q, err = %v", explicit.ID, err)
	}
	for _, key := range []string{"coding-low", "Coding Low", "combo/coding-low"} {
		got, ok, errResolve := svc.Resolve(ctx, key)
		if errResolve != nil || !ok || got.ComboID != "coding-low" || got.Model != "m2" {
			t.Fatalf("Resolve(%q) = %+v, %v, %v", key, got, ok, errResolve)
		}
	}
	if _, _, err := svc.Create(ctx, CreateInput{ID: "Bad ID", Name: "x", Strategy: StrategyFillFirst, Members: []Member{{Model: "m"}}}); err == nil {
		t.Fatal("want invalid id error")
	}
}

func TestCredentialStrategyValidation(t *testing.T) {
	svc := NewService(NewMemoryStore(), nil)
	ctx := context.Background()
	_, _, err := svc.Create(ctx, CreateInput{Name: "cs", Strategy: StrategyFillFirst, Members: []Member{{Model: "m"}},
		Options: Options{CredentialStrategy: "most-quota"}})
	if err != nil {
		t.Fatalf("most-quota rejected: %v", err)
	}
	_, _, err = svc.Create(ctx, CreateInput{Name: "cs2", Strategy: StrategyFillFirst, Members: []Member{{Model: "m"}},
		Options: Options{CredentialStrategy: "random"}})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unknown credential_strategy: err=%v, want ErrInvalidInput", err)
	}
}
