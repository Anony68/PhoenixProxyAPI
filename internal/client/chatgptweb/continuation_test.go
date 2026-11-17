package chatgptweb

import (
	"strconv"
	"testing"
	"time"
)

func TestContinuationStoreEvictsOldestAtCapacity(t *testing.T) {
	now := time.Now().UTC()
	store := NewContinuationStore(func() time.Time { return now })
	for i := 0; i < 10001; i++ {
		store.Put(strconv.Itoa(i), Continuation{AuthID: "a"}, now)
	}
	if _, ok := store.Get("0", now); ok {
		t.Fatal("oldest entry survived")
	}
	if _, ok := store.Get("10000", now); !ok {
		t.Fatal("newest entry missing")
	}
}

func TestContinuationStoreRejectsExpiredEntries(t *testing.T) {
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	store := NewContinuationStore(func() time.Time { return now })
	store.Put("resp_1", Continuation{
		AuthID:          "auth-a",
		ConversationID:  "conv-1",
		ParentMessageID: "msg-1",
		ClientState: ClientState{
			DeviceID:  "device-1",
			SessionID: "session-1",
		},
	}, now)

	later := now.Add(24*time.Hour + time.Second)
	if got, ok := store.Get("resp_1", later); ok {
		t.Fatalf("expired entry returned: %#v", got)
	}
}

func TestContinuationStoreGetRefreshesLRURecency(t *testing.T) {
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	store := NewContinuationStore(func() time.Time { return now })

	// Fill to capacity with ids 0..9999.
	for i := 0; i < continuationStoreCapacity; i++ {
		store.Put(strconv.Itoa(i), Continuation{AuthID: "a"}, now)
	}
	// Touch "0" so it becomes most recently used.
	if _, ok := store.Get("0", now); !ok {
		t.Fatal("expected id 0 before eviction")
	}
	// Insert one more; the least-recent unused entry ("1") should leave, not "0".
	store.Put("10000", Continuation{AuthID: "a"}, now)
	if _, ok := store.Get("0", now); !ok {
		t.Fatal("recency-refreshed entry was evicted")
	}
	if _, ok := store.Get("1", now); ok {
		t.Fatal("expected least-recent entry to be evicted")
	}
	if _, ok := store.Get("10000", now); !ok {
		t.Fatal("newest entry missing")
	}
}

func TestContinuationStorePutSetsTwentyFourHourExpiry(t *testing.T) {
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	store := NewContinuationStore(func() time.Time { return now })
	store.Put("resp_2", Continuation{AuthID: "auth-b"}, now)

	got, ok := store.Get("resp_2", now.Add(23*time.Hour))
	if !ok {
		t.Fatal("entry missing before TTL")
	}
	if !got.ExpiresAt.Equal(now.Add(24 * time.Hour)) {
		t.Fatalf("ExpiresAt = %v, want %v", got.ExpiresAt, now.Add(24*time.Hour))
	}
	if got.AuthID != "auth-b" {
		t.Fatalf("AuthID = %q", got.AuthID)
	}
}
