package auth

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/combo"
	"github.com/Anony68/PhoenixProxyAPI/internal/registry"
	cliproxyexecutor "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/executor"
)

// registerComboTestAuth registers a codex auth that serves the given models.
func registerComboTestAuth(t *testing.T, manager *Manager, id string, models ...string) {
	t.Helper()
	infos := make([]*registry.ModelInfo, 0, len(models))
	for _, m := range models {
		infos = append(infos, &registry.ModelInfo{ID: m})
	}
	registry.GetGlobalRegistry().RegisterClient(id, "codex", infos)
	t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(id) })
	if _, err := manager.Register(context.Background(), &Auth{
		ID: id, Provider: "codex", Status: StatusActive,
		Attributes: map[string]string{AttributeWeight: "1"},
	}); err != nil {
		t.Fatal(err)
	}
}

func setupComboTestService(t *testing.T, name string, opts combo.Options, members ...combo.Member) {
	t.Helper()
	svc := combo.NewService(combo.NewMemoryStore(), nil)
	enabled := true
	if _, _, err := svc.Create(context.Background(), combo.CreateInput{
		Name: name, Strategy: combo.StrategyFillFirst, Enabled: &enabled, Members: members, Options: opts,
	}); err != nil {
		t.Fatal(err)
	}
	combo.Register(svc)
	t.Cleanup(func() { combo.Register(nil) })
}

func TestComboCooldownMemberFilter(t *testing.T) {
	withQuotaCooldownEnabled(t)
	manager := NewManager(nil, &FillFirstSelector{}, nil)
	manager.SetRetryConfig(0, 0, 0)
	registerComboTestAuth(t, manager, "combo-filter-a", "model-a")
	registerComboTestAuth(t, manager, "combo-filter-b", "model-b")
	manager.RegisterExecutor(&customStreamMockExecutor{identifier: "codex"})
	setupComboTestService(t, "filter-pool", combo.Options{SkipCooldown: true},
		combo.Member{Model: "model-a"}, combo.Member{Model: "model-b"})
	svc := combo.Current()
	svc.Resolver().SetMemberFilter(manager.ComboMemberFilter())

	// Initially both members available: fill-first picks model-a.
	resolved, ok, err := svc.Resolve(context.Background(), "filter-pool")
	if err != nil || !ok {
		t.Fatalf("Resolve: ok=%v err=%v", ok, err)
	}
	if resolved.Model != "model-a" {
		t.Fatalf("model = %s, want model-a", resolved.Model)
	}

	// Cool down model-a's only credential: resolve must skip to model-b.
	retryAfter := time.Hour
	manager.MarkResult(context.Background(), Result{
		AuthID: "combo-filter-a", Provider: "codex", Model: "model-a",
		Error: &Error{HTTPStatus: http.StatusTooManyRequests, Message: "quota"}, RetryAfter: &retryAfter,
	})
	resolved, ok, err = svc.Resolve(context.Background(), "filter-pool")
	if err != nil || !ok {
		t.Fatalf("Resolve after cooldown: ok=%v err=%v", ok, err)
	}
	if resolved.Model != "model-b" {
		t.Fatalf("model after cooldown = %s, want model-b", resolved.Model)
	}

	// All members cooled down: falls back to the full list, no empty-pick error.
	manager.MarkResult(context.Background(), Result{
		AuthID: "combo-filter-b", Provider: "codex", Model: "model-b",
		Error: &Error{HTTPStatus: http.StatusTooManyRequests, Message: "quota"}, RetryAfter: &retryAfter,
	})
	resolved, ok, err = svc.Resolve(context.Background(), "filter-pool")
	if err != nil || !ok {
		t.Fatalf("Resolve all cooled: ok=%v err=%v", ok, err)
	}
	if resolved.Model == "" {
		t.Fatal("expected fallback to full member list when all members are cooled down")
	}
}

func TestComboSkipsMemberWithDisabledPinnedCredential(t *testing.T) {
	ctx := context.Background()
	manager := NewManager(nil, &FillFirstSelector{}, nil)
	manager.RegisterExecutor(&customStreamMockExecutor{identifier: "codex"})
	registerComboTestAuth(t, manager, "disabled-pinned", "dis-model")
	registerComboTestAuth(t, manager, "disabled-fallback", "dis-fallback")
	setupComboTestService(t, "disabled-pool", combo.Options{SkipCooldown: true},
		combo.Member{Model: "dis-model", Credential: "disabled-pinned"}, combo.Member{Model: "dis-fallback"})
	svc := combo.Current()
	svc.Resolver().SetMemberFilter(manager.ComboMemberFilter())
	auth, ok := manager.GetByID("disabled-pinned")
	if !ok {
		t.Fatal("auth not registered")
	}
	auth.Status = StatusDisabled
	if _, err := manager.Update(ctx, auth); err != nil {
		t.Fatal(err)
	}
	if manager.hasAvailableAuthForMember(ctx, combo.Member{Model: "dis-model", Credential: "disabled-pinned"}) {
		t.Fatal("a member pinned to a disabled credential must count as unavailable")
	}
	selected, ok, err := svc.Resolve(ctx, "disabled-pool")
	if err != nil || !ok || selected.Model != "dis-fallback" {
		t.Fatalf("resolver picked %+v; ok=%v err=%v, want dis-fallback", selected, ok, err)
	}
}

func TestComboSkipsPinnedCredentialAfterSiblingModelExhaustsQuota(t *testing.T) {
	withQuotaCooldownEnabled(t)
	ctx := context.Background()
	manager := NewManager(nil, &FillFirstSelector{}, nil)
	manager.RegisterExecutor(&customStreamMockExecutor{identifier: "codex"})
	registerComboTestAuth(t, manager, "test-pinned", "quota-pro", "quota-code")
	registerComboTestAuth(t, manager, "test-unpinned", "quota-pro")
	registerComboTestAuth(t, manager, "test-fallback", "quota-fallback")
	setupComboTestService(t, "pinned-pool", combo.Options{SkipCooldown: true},
		combo.Member{Model: "quota-pro", Credential: "test-pinned"}, combo.Member{Model: "quota-fallback"})
	svc := combo.Current()
	svc.Resolver().SetMemberFilter(manager.ComboMemberFilter())
	wait := 2 * time.Hour
	manager.MarkResult(ctx, Result{
		AuthID: "test-pinned", Provider: "codex", Model: "quota-code", CredentialScope: true,
		Error: &Error{HTTPStatus: http.StatusTooManyRequests, Message: "usage window exhausted"}, RetryAfter: &wait,
	})
	selected, ok, err := svc.Resolve(ctx, "pinned-pool")
	if err != nil || !ok || selected.Model != "quota-fallback" {
		t.Fatalf("resolver picked %+v; ok=%v err=%v, want fallback", selected, ok, err)
	}
	req := cliproxyexecutor.Request{Model: "quota-primary"}
	opts := cliproxyexecutor.Options{Metadata: map[string]any{
		cliproxyexecutor.ComboFailoverMetadataKey: "pinned-pool", cliproxyexecutor.ComboSkipCooldownMetadataKey: true,
	}}
	if _, ok := manager.withComboFailover(ctx, &req, opts, map[string]struct{}{}); !ok || req.Model != "quota-fallback" {
		t.Fatalf("failover picked %q instead of fallback", req.Model)
	}
	if !manager.hasAvailableAuthForMember(ctx, combo.Member{Model: "quota-pro"}) {
		t.Fatal("unpinned member must still use the other healthy credential")
	}
}

func TestComboFailoverExecute(t *testing.T) {
	withQuotaCooldownEnabled(t)
	manager := NewManager(nil, &FillFirstSelector{}, nil)
	manager.SetRetryConfig(0, 0, 0)
	registerComboTestAuth(t, manager, "combo-fo-a", "model-a")
	registerComboTestAuth(t, manager, "combo-fo-b", "model-b")
	setupComboTestService(t, "fo-pool", combo.Options{},
		combo.Member{Model: "model-a"}, combo.Member{Model: "model-b"})

	var attempts []string
	manager.RegisterExecutor(&customStreamMockExecutor{
		identifier: "codex",
		mockCustomErrorExecutor: mockCustomErrorExecutor{executeFn: func(_ context.Context, selected *Auth, req cliproxyexecutor.Request, _ cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
			attempts = append(attempts, req.Model)
			if req.Model == "model-a" {
				return cliproxyexecutor.Response{}, customStatusError{code: http.StatusServiceUnavailable, msg: "upstream down"}
			}
			return cliproxyexecutor.Response{Payload: []byte("ok:" + req.Model)}, nil
		}},
	})

	req := cliproxyexecutor.Request{Model: "model-a", Payload: []byte(`{"model":"model-a"}`)}
	opts := cliproxyexecutor.Options{Metadata: map[string]any{cliproxyexecutor.ComboFailoverMetadataKey: "fo-pool"}}
	resp, err := manager.Execute(context.Background(), []string{"codex"}, req, opts)
	if err != nil {
		t.Fatal(err)
	}
	if string(resp.Payload) != "ok:model-b" {
		t.Fatalf("payload = %s, want ok:model-b", string(resp.Payload))
	}
	if len(attempts) != 2 || attempts[0] != "model-a" || attempts[1] != "model-b" {
		t.Fatalf("attempts = %v", attempts)
	}
}

func TestComboFailoverStream(t *testing.T) {
	withQuotaCooldownEnabled(t)
	manager := NewManager(nil, &FillFirstSelector{}, nil)
	manager.SetRetryConfig(0, 0, 0)
	registerComboTestAuth(t, manager, "combo-fo-sa", "model-a")
	registerComboTestAuth(t, manager, "combo-fo-sb", "model-b")
	setupComboTestService(t, "fo-stream-pool", combo.Options{},
		combo.Member{Model: "model-a"}, combo.Member{Model: "model-b"})

	var attempts []string
	manager.RegisterExecutor(&customStreamMockExecutor{
		identifier: "codex",
		mockCustomErrorExecutor: mockCustomErrorExecutor{executeFn: func(_ context.Context, selected *Auth, req cliproxyexecutor.Request, _ cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
			return cliproxyexecutor.Response{}, nil
		}},
		streamFn: func(_ context.Context, _ *Auth, req cliproxyexecutor.Request, _ cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
			attempts = append(attempts, req.Model)
			if req.Model == "model-a" {
				return nil, customStatusError{code: http.StatusBadGateway, msg: "stream bootstrap failed"}
			}
			chunks := make(chan cliproxyexecutor.StreamChunk, 1)
			chunks <- cliproxyexecutor.StreamChunk{Payload: []byte("chunk:" + req.Model)}
			close(chunks)
			return &cliproxyexecutor.StreamResult{Chunks: chunks}, nil
		},
	})

	req := cliproxyexecutor.Request{Model: "model-a", Payload: []byte(`{"model":"model-a"}`)}
	opts := cliproxyexecutor.Options{Stream: true, Metadata: map[string]any{cliproxyexecutor.ComboFailoverMetadataKey: "fo-stream-pool"}}
	result, err := manager.ExecuteStream(context.Background(), []string{"codex"}, req, opts)
	if err != nil {
		t.Fatal(err)
	}
	var got []byte
	for chunk := range result.Chunks {
		got = append(got, chunk.Payload...)
	}
	if string(got) != "chunk:model-b" {
		t.Fatalf("stream = %s, want chunk:model-b", got)
	}
	if len(attempts) != 2 || attempts[0] != "model-a" || attempts[1] != "model-b" {
		t.Fatalf("attempts = %v", attempts)
	}
}

func TestComboFailoverNotTriggeredOnClientError(t *testing.T) {
	withQuotaCooldownEnabled(t)
	manager := NewManager(nil, &FillFirstSelector{}, nil)
	manager.SetRetryConfig(0, 0, 0)
	registerComboTestAuth(t, manager, "combo-fo-ca", "model-a")
	registerComboTestAuth(t, manager, "combo-fo-cb", "model-b")
	setupComboTestService(t, "fo-client-pool", combo.Options{},
		combo.Member{Model: "model-a"}, combo.Member{Model: "model-b"})

	var attempts int
	manager.RegisterExecutor(&customStreamMockExecutor{
		identifier: "codex",
		mockCustomErrorExecutor: mockCustomErrorExecutor{executeFn: func(_ context.Context, _ *Auth, req cliproxyexecutor.Request, _ cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
			attempts++
			return cliproxyexecutor.Response{}, customStatusError{code: http.StatusBadRequest, msg: "bad request"}
		}},
	})
	req := cliproxyexecutor.Request{Model: "model-a", Payload: []byte(`{"model":"model-a"}`)}
	opts := cliproxyexecutor.Options{Metadata: map[string]any{cliproxyexecutor.ComboFailoverMetadataKey: "fo-client-pool"}}
	if _, err := manager.Execute(context.Background(), []string{"codex"}, req, opts); err == nil {
		t.Fatal("expected error")
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1 (no failover on 400)", attempts)
	}
}
