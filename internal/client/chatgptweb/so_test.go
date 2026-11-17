package chatgptweb

import (
	"encoding/json"
	"testing"
)

func TestSOCollectorStateSurvivesSnapshot(t *testing.T) {
	requirementsToken := "requirements-token"
	collectorDX := soTestDX(t, requirementsToken, []any{
		[]any{2, 42, "collector-value"},
	})
	snapshotDX := soTestDX(t, requirementsToken, []any{
		[]any{8, 41, 42},
		[]any{7, 3, 41},
	})

	session := newSOSession(requirementsToken, collectorDX)
	collectorDone := session.Start()
	<-collectorDone

	got, err := session.Snapshot(snapshotDX)
	if err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	want := soLatin1Base64Encode("collector-value")
	if got != want {
		t.Fatalf("Snapshot() = %q, want %q (collector register was not preserved)", got, want)
	}
}

func soTestDX(t *testing.T, requirementsToken string, queue []any) string {
	t.Helper()
	body, err := json.Marshal(queue)
	if err != nil {
		t.Fatalf("marshal SO fixture: %v", err)
	}
	return soLatin1Base64Encode(soXorString(string(body), requirementsToken))
}
