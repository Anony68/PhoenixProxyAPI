package auth

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	chatgptweb "github.com/Anony68/PhoenixProxyAPI/internal/auth/chatgptweb"
)

func TestFileTokenStoreLoadsChatGPTWebStorage(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "chatgpt-web-manual.json")
	body := []byte(`{"type":"chatgpt-web","auth_method":"session","access_token":"a","session_token":"s","refresh_token":"r"}`)
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewFileTokenStore()
	store.SetBaseDir(dir)
	loaded, err := store.List(context.Background())
	if err != nil || len(loaded) != 1 {
		t.Fatalf("loaded=%#v err=%v", loaded, err)
	}
	storage, ok := loaded[0].Storage.(*chatgptweb.TokenStorage)
	if !ok || storage == nil {
		t.Fatalf("storage = %T", loaded[0].Storage)
	}
	if loaded[0].Provider != chatgptweb.Provider || loaded[0].Metadata["session_token"] != "s" {
		t.Fatalf("auth = %#v", loaded[0])
	}
}

func TestSaveAndReloadPreservesRotatedTokens(t *testing.T) {
	dir := t.TempDir()
	record, err := chatgptweb.CreateAuthRecord(chatgptweb.RecordInput{
		AccessToken: "access-1", RefreshToken: "refresh-1", SessionToken: "session-1",
		AuthMethod: chatgptweb.MethodBrowser, Now: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, record.ID)
	if err = record.Storage.SaveTokenToFile(path); err != nil {
		t.Fatal(err)
	}
	info, errStat := os.Stat(path)
	if errStat != nil {
		t.Fatal(errStat)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}
	store := NewFileTokenStore()
	store.SetBaseDir(dir)
	loaded, err := store.List(context.Background())
	if err != nil || len(loaded) != 1 || loaded[0].Storage == nil || loaded[0].Metadata["session_token"] != "session-1" {
		t.Fatalf("loaded=%#v err=%v", loaded, err)
	}
	if loaded[0].Provider != chatgptweb.Provider || loaded[0].Metadata["refresh_token"] != "refresh-1" || loaded[0].Metadata["access_token"] != "access-1" {
		t.Fatalf("metadata = %#v", loaded[0].Metadata)
	}
	if _, ok := loaded[0].Storage.(*chatgptweb.TokenStorage); !ok {
		t.Fatalf("storage = %T", loaded[0].Storage)
	}
}

func TestSaveDoesNotOverwriteNewerRefreshToken(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)
	record, err := chatgptweb.CreateAuthRecord(chatgptweb.RecordInput{AccessToken: "access-1", RefreshToken: "refresh-old", AuthMethod: chatgptweb.MethodRefresh, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, record.ID)
	if err = record.Storage.SaveTokenToFile(path); err != nil {
		t.Fatal(err)
	}
	newer, err := chatgptweb.CreateAuthRecord(chatgptweb.RecordInput{AccessToken: "access-2", RefreshToken: "refresh-new", AuthMethod: chatgptweb.MethodRefresh, Now: now.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	newer.ID = record.ID
	if err = newer.Storage.SaveTokenToFile(path); err != nil {
		t.Fatal(err)
	}
	stale := record.Storage.(*chatgptweb.TokenStorage)
	stale.LastRefresh = now.Format(time.RFC3339)
	if err = stale.SaveTokenToFile(path); err != nil {
		t.Fatal(err)
	}
	store := NewFileTokenStore()
	store.SetBaseDir(dir)
	loaded, err := store.List(context.Background())
	if err != nil || len(loaded) != 1 {
		t.Fatalf("loaded=%#v err=%v", loaded, err)
	}
	if loaded[0].Metadata["refresh_token"] != "refresh-new" || loaded[0].Metadata["access_token"] != "access-2" {
		t.Fatalf("stale write won: %#v", loaded[0].Metadata)
	}
}
