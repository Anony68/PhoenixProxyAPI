package combo

import (
	"context"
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
