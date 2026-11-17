package chatgptweb

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

// An unsolvable SO challenge omits the SO header and still sends the request (Aurora parity).
// Live ChatGPT Web accepts turns without it; failing hard blocked every request.
func TestSOFailureOmitsHeader(t *testing.T) {
	t.Run("PostConversation", func(t *testing.T) {
		state := newFailingSOTurnState(t)
		calls := 0
		client := fakeClient(func(r *http.Request) *http.Response {
			calls++
			if got := r.Header.Get("Openai-Sentinel-So-Token"); got != "" {
				t.Fatalf("SO header = %q, want omitted", got)
			}
			return jsonResponse(http.StatusOK, `{}`)
		})

		response, err := PostConversation(context.Background(), client, state.Request, state)
		if err != nil || response == nil || calls != 1 {
			t.Fatalf("PostConversation() response=%v err=%v calls=%d, want one request", response, err, calls)
		}
	})

	t.Run("PostSentinelPing", func(t *testing.T) {
		state := newFailingSOTurnState(t)
		calls := 0
		client := fakeClient(func(r *http.Request) *http.Response {
			calls++
			return jsonResponse(http.StatusOK, `{}`)
		})

		if err := PostSentinelPing(context.Background(), client, state); err != nil || calls != 1 {
			t.Fatalf("PostSentinelPing() err=%v calls=%d, want one ping", err, calls)
		}
	})
}

func TestTurnstileFirstFailureSecondSuccess(t *testing.T) {
	firstErr := errors.New("first turnstile failure")
	calls := 0
	token, err := solveTurnstileWithRetry("requirements-token", "dx", func(string, string) (string, error) {
		calls++
		if calls == 1 {
			return "", firstErr
		}
		return "turnstile-token", nil
	})
	if err != nil {
		t.Fatalf("solveTurnstileWithRetry() error = %v, want second-attempt success", err)
	}
	if token != "turnstile-token" {
		t.Fatalf("solveTurnstileWithRetry() token = %q, want turnstile-token", token)
	}
	if calls != 2 {
		t.Fatalf("solver calls = %d, want 2", calls)
	}
}

func TestTurnstileTwoFailuresReturnSecondError(t *testing.T) {
	firstErr := errors.New("first turnstile failure")
	secondErr := errors.New("second turnstile failure")
	calls := 0
	token, err := solveTurnstileWithRetry("requirements-token", "dx", func(string, string) (string, error) {
		calls++
		if calls == 1 {
			return "", firstErr
		}
		return "", secondErr
	})
	if token != "" {
		t.Fatalf("solveTurnstileWithRetry() token = %q, want empty", token)
	}
	if !errors.Is(err, secondErr) {
		t.Fatalf("solveTurnstileWithRetry() error = %v, want second error %v", err, secondErr)
	}
	if errors.Is(err, firstErr) {
		t.Fatalf("solveTurnstileWithRetry() error = %v, unexpectedly returned first error", err)
	}
	if calls != 2 {
		t.Fatalf("solver calls = %d, want 2", calls)
	}
}

func newFailingSOTurnState(t *testing.T) *TurnState {
	t.Helper()
	requirementsToken := "requirements-token"
	state := &TurnState{
		ChatRequirementsPrepareToken: "prepare-token",
		ChatRequirementsToken:        "finalize-token",
		RequirementsToken:            requirementsToken,
		ConduitToken:                 "conduit-token",
		TurnTraceID:                  "turn-trace-id",
		Request:                      withConversationDefaults(ConversationRequest{}),
		soSnapshotDX:                 "not-base64!",
		soChatToken:                  "chat-token",
		soFlow:                       "chatgpt",
	}
	state.soSession = newSOSession(requirementsToken, soTestDX(t, requirementsToken, []any{}))
	state.soSession.Start()
	return state
}
