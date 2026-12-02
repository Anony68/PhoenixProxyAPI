package auth

import (
	"context"
	"testing"

	cliproxyexecutor "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/executor"
)

// A combo's credential_strategy overrides routing.strategy (fill-first here) for unpinned members.
func TestComboCredentialStrategyOverride(t *testing.T) {
	manager := NewManager(nil, &FillFirstSelector{}, nil)
	manager.RegisterExecutor(&customStreamMockExecutor{identifier: "codex"})
	registerComboTestAuth(t, manager, "cs-a", "cs-model")
	registerComboTestAuth(t, manager, "cs-b", "cs-model")
	pick := func(strategy string) string {
		opts := cliproxyexecutor.Options{Metadata: map[string]any{}}
		if strategy != "" {
			opts.Metadata[cliproxyexecutor.ComboCredentialStrategyMetadataKey] = strategy
		}
		auth, err := manager.scheduler.pickSingle(context.Background(), "codex", "cs-model", opts, map[string]struct{}{})
		if err != nil {
			t.Fatalf("pick %q: %v", strategy, err)
		}
		return auth.ID
	}
	if a, b := pick(""), pick(""); a != "cs-a" || b != "cs-a" {
		t.Fatalf("default fill-first picked %s, %s; want cs-a twice", a, b)
	}
	if a, b := pick("round-robin"), pick("round-robin"); a == b {
		t.Fatalf("round-robin picked %s twice", a)
	}
	RecordQuotaRemaining("cs-a", 10)
	RecordQuotaRemaining("cs-b", 80)
	t.Cleanup(func() { quotaRemaining.Delete("cs-a"); quotaRemaining.Delete("cs-b") })
	for i := 0; i < 3; i++ {
		if got := pick("most-quota"); got != "cs-b" {
			t.Fatalf("most-quota picked %s, want cs-b (80%% left)", got)
		}
	}
	RecordQuotaRemaining("cs-a", 95)
	if got := pick("most-quota"); got != "cs-a" {
		t.Fatalf("most-quota picked %s after cs-a refilled, want cs-a", got)
	}
}
