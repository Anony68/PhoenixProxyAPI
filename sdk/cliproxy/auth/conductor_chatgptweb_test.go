package auth

import (
	"errors"
	"testing"
)

func TestChatGPTWebInvalidGrantIsTerminalRefresh(t *testing.T) {
	record := &Auth{Provider: "chatgpt-web"}
	if !isTerminalRefreshError(record, errors.New(`{"error":"invalid_grant","error_description":"revoked"}`)) {
		t.Fatal("chatgpt-web invalid_grant must be terminal")
	}
}
