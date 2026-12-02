package auth

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	internalconfig "github.com/Anony68/PhoenixProxyAPI/internal/config"
	"github.com/Anony68/PhoenixProxyAPI/internal/registry"
	cliproxyexecutor "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/executor"
	"github.com/google/uuid"
)

func TestIssue7740_ExecuteStream_BootstrapStopPreservesUpstreamHeaders(t *testing.T) {
	previous := quotaCooldownDisabled.Load()
	quotaCooldownDisabled.Store(false)
	t.Cleanup(func() { quotaCooldownDisabled.Store(previous) })

	t.Run("rule_matched_stop_preserves_headers_without_bootstrap_downgrade", func(t *testing.T) {
		model := "claude-sonnet-4-6-7740-a-" + uuid.NewString()
		m := NewManager(nil, &FillFirstSelector{}, nil)
		m.SetRetryConfig(2, 5*time.Second, 2)
		m.SetConfig(&internalconfig.Config{
			OAuthRequestScopedErrors: map[string][]internalconfig.RequestScopedErrorRule{
				"antigravity": {
					{
						Status: http.StatusTooManyRequests,
						Match:  []string{"quota_stop_7740"},
						Action: "stop",
					},
				},
			},
		})

		auth1 := &Auth{
			ID:         "ag-7740-a1-" + uuid.NewString(),
			Provider:   "antigravity",
			Status:     StatusActive,
			Attributes: map[string]string{AttributeAuthKind: AuthKindOAuth},
		}
		auth2 := &Auth{
			ID:         "ag-7740-a2-" + uuid.NewString(),
			Provider:   "antigravity",
			Status:     StatusActive,
			Attributes: map[string]string{AttributeAuthKind: AuthKindOAuth},
		}
		reg := registry.GetGlobalRegistry()
		reg.RegisterClient(auth1.ID, "antigravity", []*registry.ModelInfo{{ID: model}})
		reg.RegisterClient(auth2.ID, "antigravity", []*registry.ModelInfo{{ID: model}})
		t.Cleanup(func() {
			reg.UnregisterClient(auth1.ID)
			reg.UnregisterClient(auth2.ID)
		})
		if _, errReg1 := m.Register(context.Background(), auth1); errReg1 != nil {
			t.Fatalf("Register(auth1): %v", errReg1)
		}
		if _, errReg2 := m.Register(context.Background(), auth2); errReg2 != nil {
			t.Fatalf("Register(auth2): %v", errReg2)
		}

		var calls atomic.Int32
		retryHint := 17 * time.Second
		m.RegisterExecutor(&customStreamMockExecutor{
			identifier: "antigravity",
			streamFn: func(ctx context.Context, _ *Auth, _ cliproxyexecutor.Request, _ cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
				calls.Add(1)
				cliproxyexecutor.MarkUpstreamAttempt(ctx)
				ch := make(chan cliproxyexecutor.StreamChunk, 1)
				ch <- cliproxyexecutor.StreamChunk{
					Err: customStatusError{
						code:       http.StatusTooManyRequests,
						msg:        "quota_stop_7740",
						retryAfter: &retryHint,
					},
				}
				close(ch)
				return &cliproxyexecutor.StreamResult{
					Headers: http.Header{
						"Retry-After": []string{"17"},
						"X-Trace-Id":  []string{"trace-stop-7740"},
					},
					Chunks: ch,
				}, nil
			},
		})

		res, errStream := m.ExecuteStream(context.Background(), []string{"antigravity"}, cliproxyexecutor.Request{Model: model}, cliproxyexecutor.Options{Stream: true})
		if res != nil {
			t.Fatalf("ExecuteStream() result = %+v, want nil direct error so outer bootstrap retries cannot replay", res)
		}
		if errStream == nil {
			t.Fatal("ExecuteStream() error = nil, want non-nil")
		}
		if got := calls.Load(); got != 1 {
			t.Fatalf("executor calls = %d, want 1 (must stop after first credential)", got)
		}
		if isRequestStopError(errStream) {
			t.Fatalf("ExecuteStream() leaked internal requestStopError marker: %T", errStream)
		}
		var marked *upstreamExecutionAttemptError
		if errors.As(errStream, &marked) && marked != nil {
			t.Fatalf("ExecuteStream() leaked internal upstreamExecutionAttemptError marker: %#v", errStream)
		}
		var bootstrap *streamBootstrapError
		if errors.As(errStream, &bootstrap) && bootstrap != nil {
			t.Fatalf("ExecuteStream() error must not be *streamBootstrapError (would downgrade to streamErrorResult): %T", errStream)
		}
		var headerCarrier interface{ Headers() http.Header }
		if !errors.As(errStream, &headerCarrier) || headerCarrier == nil {
			t.Fatalf("ExecuteStream() error %T (%v) does not expose Headers()", errStream, errStream)
		}
		if got := headerCarrier.Headers().Get("Retry-After"); got != "17" {
			t.Fatalf("Headers().Get(Retry-After) = %q, want %q", got, "17")
		}
		if got := headerCarrier.Headers().Get("X-Trace-Id"); got != "trace-stop-7740" {
			t.Fatalf("Headers().Get(X-Trace-Id) = %q, want %q", got, "trace-stop-7740")
		}
		if got := SafeResponseHeaders(errStream).Get("Retry-After"); got == "" {
			t.Fatal("SafeResponseHeaders(errStream).Get(Retry-After) = empty, want trusted Retry-After preserved")
		}
	})

	t.Run("pre_wrapped_stop_bootstrap_preserves_headers", func(t *testing.T) {
		model := "claude-sonnet-4-6-7740-b-" + uuid.NewString()
		m := NewManager(nil, &FillFirstSelector{}, nil)
		m.SetRetryConfig(2, 5*time.Second, 2)

		auth1 := &Auth{ID: "ag-7740-b1-" + uuid.NewString(), Provider: "antigravity", Status: StatusActive}
		auth2 := &Auth{ID: "ag-7740-b2-" + uuid.NewString(), Provider: "antigravity", Status: StatusActive}
		reg := registry.GetGlobalRegistry()
		reg.RegisterClient(auth1.ID, "antigravity", []*registry.ModelInfo{{ID: model}})
		reg.RegisterClient(auth2.ID, "antigravity", []*registry.ModelInfo{{ID: model}})
		t.Cleanup(func() {
			reg.UnregisterClient(auth1.ID)
			reg.UnregisterClient(auth2.ID)
		})
		if _, errReg1 := m.Register(context.Background(), auth1); errReg1 != nil {
			t.Fatalf("Register(auth1): %v", errReg1)
		}
		if _, errReg2 := m.Register(context.Background(), auth2); errReg2 != nil {
			t.Fatalf("Register(auth2): %v", errReg2)
		}

		var calls atomic.Int32
		m.RegisterExecutor(&customStreamMockExecutor{
			identifier: "antigravity",
			streamFn: func(ctx context.Context, _ *Auth, _ cliproxyexecutor.Request, _ cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
				calls.Add(1)
				cliproxyexecutor.MarkUpstreamAttempt(ctx)
				ch := make(chan cliproxyexecutor.StreamChunk, 1)
				ch <- cliproxyexecutor.StreamChunk{
					Err: wrapRequestStopError(&Error{HTTPStatus: http.StatusForbidden, Message: "permission denied"}),
				}
				close(ch)
				return &cliproxyexecutor.StreamResult{
					Headers: http.Header{
						"Retry-After": []string{"23"},
						"X-Trace-Id":  []string{"trace-prestop-7740"},
					},
					Chunks: ch,
				}, nil
			},
		})

		res, errStream := m.ExecuteStream(context.Background(), []string{"antigravity"}, cliproxyexecutor.Request{Model: model}, cliproxyexecutor.Options{Stream: true})
		if res != nil {
			t.Fatalf("ExecuteStream() result = %+v, want nil", res)
		}
		if errStream == nil {
			t.Fatal("ExecuteStream() error = nil, want non-nil")
		}
		if got := calls.Load(); got != 1 {
			t.Fatalf("executor calls = %d, want 1", got)
		}
		if isRequestStopError(errStream) {
			t.Fatalf("ExecuteStream() leaked internal requestStopError marker: %T", errStream)
		}
		var marked *upstreamExecutionAttemptError
		if errors.As(errStream, &marked) && marked != nil {
			t.Fatalf("ExecuteStream() leaked internal upstreamExecutionAttemptError marker: %#v", errStream)
		}
		var headerCarrier interface{ Headers() http.Header }
		if !errors.As(errStream, &headerCarrier) || headerCarrier == nil {
			t.Fatalf("ExecuteStream() error %T (%v) dropped upstream Headers()", errStream, errStream)
		}
		if got := headerCarrier.Headers().Get("Retry-After"); got != "23" {
			t.Fatalf("Headers().Get(Retry-After) = %q, want %q", got, "23")
		}
		if got := headerCarrier.Headers().Get("X-Trace-Id"); got != "trace-prestop-7740" {
			t.Fatalf("Headers().Get(X-Trace-Id) = %q, want %q", got, "trace-prestop-7740")
		}
	})

	t.Run("terminated_bootstrap_unwraps_internal_attempt_marker_and_preserves_headers", func(t *testing.T) {
		model := "claude-sonnet-4-6-7740-c-" + uuid.NewString()
		m := NewManager(nil, &FillFirstSelector{}, nil)
		m.SetRetryConfig(2, 5*time.Second, 2)

		auth1 := &Auth{ID: "ag-7740-c1-" + uuid.NewString(), Provider: "antigravity", Status: StatusActive}
		reg := registry.GetGlobalRegistry()
		reg.RegisterClient(auth1.ID, "antigravity", []*registry.ModelInfo{{ID: model}})
		t.Cleanup(func() { reg.UnregisterClient(auth1.ID) })
		if _, errReg := m.Register(context.Background(), auth1); errReg != nil {
			t.Fatalf("Register(auth1): %v", errReg)
		}

		m.RegisterExecutor(&customStreamMockExecutor{
			identifier: "antigravity",
			streamFn: func(ctx context.Context, _ *Auth, _ cliproxyexecutor.Request, _ cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
				cliproxyexecutor.MarkUpstreamAttempt(ctx)
				ch := make(chan cliproxyexecutor.StreamChunk, 1)
				ch <- cliproxyexecutor.StreamChunk{
					Err: &cliproxyexecutor.RequestTerminatedError{
						HTTPStatus: http.StatusForbidden,
						Header:     http.Header{"X-Term": []string{"yes"}},
						Body:       []byte("blocked"),
					},
				}
				close(ch)
				return &cliproxyexecutor.StreamResult{
					Headers: http.Header{"X-Upstream-Trace": []string{"trace-term-7740"}},
					Chunks:  ch,
				}, nil
			},
		})

		res, errStream := m.ExecuteStream(context.Background(), []string{"antigravity"}, cliproxyexecutor.Request{Model: model}, cliproxyexecutor.Options{Stream: true})
		if res != nil {
			t.Fatalf("ExecuteStream() result = %+v, want nil", res)
		}
		var marked *upstreamExecutionAttemptError
		if errors.As(errStream, &marked) && marked != nil {
			t.Fatalf("ExecuteStream() leaked internal upstreamExecutionAttemptError inside header wrapper: %#v", errStream)
		}
		var terminated *cliproxyexecutor.RequestTerminatedError
		if !errors.As(errStream, &terminated) || terminated == nil || terminated.ResponseHeaders().Get("X-Term") != "yes" {
			t.Fatalf("ExecuteStream() lost RequestTerminatedError: %#v", errStream)
		}
		var headerCarrier interface{ Headers() http.Header }
		if !errors.As(errStream, &headerCarrier) || headerCarrier.Headers().Get("X-Upstream-Trace") != "trace-term-7740" {
			t.Fatalf("ExecuteStream() lost upstream Headers() on terminated bootstrap error: %#v", errStream)
		}
	})
}
