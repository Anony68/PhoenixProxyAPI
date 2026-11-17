package helps

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func newTestCursorVersion(t *testing.T, home string, body string) *cursorVersionState {
	t.Helper()
	t.Setenv("CURSOR_AGENT_CLI_VERSION", "")
	t.Setenv("CURSOR_DATA_DIR", "")
	cache := t.TempDir()
	s := newCursorVersionState()
	s.home = func() string { return home }
	s.cacheDir = func() string { return cache }
	s.fetchBody = func(context.Context) (string, error) { return body, nil }
	return s
}

func TestCursorVersionFromInstalledAgent(t *testing.T) {
	home := t.TempDir()
	versions := filepath.Join(home, ".local", "share", "cursor-agent", "versions")
	for _, id := range []string{"2026.01.01-aaaaaaa", "2026.09.01-bbbbbbb"} {
		if err := os.MkdirAll(filepath.Join(versions, id), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(filepath.Join(versions, "2026.01.01-aaaaaaa"), old, old)
	s := newTestCursorVersion(t, home, "")
	if got := s.get(); got != "2026.09.01-bbbbbbb" {
		t.Fatalf("version = %q", got)
	}
	s.refreshWG.Wait()
}

func TestCursorVersionShimSymlink(t *testing.T) {
	home := t.TempDir()
	target := filepath.Join(home, ".local", "share", "cursor-agent", "versions", "2026.05.05-ccccccc", "cursor-agent")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(home, ".local", "bin")
	_ = os.MkdirAll(bin, 0o755)
	if err := os.Symlink(target, filepath.Join(bin, "agent")); err != nil {
		t.Skip("symlinks unavailable")
	}
	if got := newTestCursorVersion(t, home, "").get(); got != "2026.05.05-ccccccc" {
		t.Fatalf("version = %q", got)
	}
}

func TestCursorVersionInstallerScrapeAndCache(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := newTestCursorVersion(t, t.TempDir(), `curl -fsSL "https://downloads.cursor.com/lab/2026.10.10-ddddddd/linux/x64/agent.tar.gz"`)
	s.now = func() time.Time { return now }
	if got := s.get(); got != CursorAgentCLIVersionPin {
		t.Fatalf("first call = %q, want pin", got)
	}
	s.refreshWG.Wait()
	// The in-memory pin is not cached; the next call reads the disk cache.
	if got := s.get(); got != "2026.10.10-ddddddd" {
		t.Fatalf("second call = %q", got)
	}
	s.refreshWG.Wait()
}
