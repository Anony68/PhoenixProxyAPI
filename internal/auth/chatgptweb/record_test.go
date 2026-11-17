package chatgptweb

import (
	"strings"
	"testing"
	"time"
)

func TestCreateAuthRecordExtractsAccountAndExpiry(t *testing.T) {
	now := time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)
	auth, err := CreateAuthRecord(RecordInput{
		AccessToken: validChatGPTJWT(t, now.Add(time.Hour)),
		AuthMethod:  MethodAccess,
		Now:         now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if auth.Provider != Provider || auth.Metadata["account_id"] == "" || auth.Metadata["expired"] != now.Add(time.Hour).Format(time.RFC3339) {
		t.Fatalf("record = %#v", auth.Metadata)
	}
	if auth.Metadata["email"] != "user@example.com" || auth.Metadata["plan_type"] != "plus" {
		t.Fatalf("claims = %#v", auth.Metadata)
	}
}

func TestCreateAuthRecordAccessOnlyExpiresIn24Hours(t *testing.T) {
	now := time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)
	auth, err := CreateAuthRecord(RecordInput{AccessToken: "opaque-access", AuthMethod: MethodAccess, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if auth.Metadata["expired"] != now.Add(24*time.Hour).Format(time.RFC3339) {
		t.Fatalf("expired = %v", auth.Metadata["expired"])
	}
	if auth.Metadata["device_id"] == "" {
		t.Fatal("device id missing")
	}
}

func TestCreateAuthRecordAnonymousRequiresDeviceID(t *testing.T) {
	now := time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)
	if _, err := CreateAuthRecord(RecordInput{AuthMethod: MethodAnonymous, Now: now}); err == nil {
		t.Fatal("anonymous without device id accepted")
	}
	if _, err := CreateAuthRecord(RecordInput{AuthMethod: MethodAnonymous, DeviceID: "not-a-uuid", Now: now}); err == nil {
		t.Fatal("non-uuid device id accepted")
	}
	auth, err := CreateAuthRecord(RecordInput{AuthMethod: MethodAnonymous, DeviceID: "11111111-1111-1111-1111-111111111111", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if auth.Metadata["access_token"] != nil && auth.Metadata["access_token"] != "" {
		t.Fatalf("anonymous stored access token: %#v", auth.Metadata)
	}
}

func TestCreateAuthRecordRejectsAnonymousWithAccessToken(t *testing.T) {
	now := time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)
	_, err := CreateAuthRecord(RecordInput{
		AuthMethod:  MethodAnonymous,
		DeviceID:    "11111111-1111-1111-1111-111111111111",
		AccessToken: "should-not",
		Now:         now,
	})
	if err == nil || !strings.Contains(err.Error(), "access token") {
		t.Fatalf("err = %v", err)
	}
}

func validChatGPTJWT(t *testing.T, exp time.Time) string {
	t.Helper()
	return signTestJWT(t, map[string]any{
		"exp":               exp.Unix(),
		"chatgpt_plan_type": "plus",
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_account_id": "acct-1",
		},
		"https://api.openai.com/profile": map[string]any{
			"email": "user@example.com",
		},
	})
}
