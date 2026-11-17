package helps

import "testing"

func TestEstimateCursorTokensMatchOmniRoute(t *testing.T) {
	// Expected values computed with OmniRoute's estimateInputTokens.
	plain := []byte(`{"model":"cursor/auto","messages":[{"role":"user","content":"Hello camelCaseWord, 世界! café x_y"}]}`)
	if got := EstimateCursorInputTokens(plain); got != 58 {
		t.Fatalf("plain = %d, want 58", got)
	}
	tools := []byte(`{"model":"auto","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"get_weather","parameters":{"type":"object"}}}]}`)
	if got := EstimateCursorInputTokens(tools); got != 58 {
		t.Fatalf("tools = %d, want 58", got)
	}
	if EstimateCursorOutputTokens(0) != 0 || EstimateCursorOutputTokens(1) != 1 || EstimateCursorOutputTokens(7) != 2 || EstimateCursorOutputTokens(8) != 3 {
		t.Fatal("output estimate mismatch")
	}
}
