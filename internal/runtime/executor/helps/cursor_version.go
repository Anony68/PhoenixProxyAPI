package helps

// Cursor Agent CLI build id for x-cursor-client-version, ported from OmniRoute
// open-sse/utils/cursorAgentCliVersion.ts.
// Resolution: CURSOR_AGENT_CLI_VERSION env -> installed cursor-agent -> disk
// cache of the installer scrape (stale-while-revalidate) -> pinned constant.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// CursorAgentCLIVersionPin is used when nothing better is known.
const CursorAgentCLIVersionPin = "2026.07.08-0c04a8a"

const (
	cursorVersionCacheTTL    = time.Hour
	cursorInstallURL         = "https://cursor.com/install"
	cursorVersionFetchTimout = 5 * time.Second
	cursorVersionCacheFile   = "cursor-agent-cli-version.json"
)

var (
	cursorVersionIDRe        = regexp.MustCompile(`^\d{4}\.\d{2}\.\d{2}-[0-9a-f]+$`)
	cursorInstallerVersionRe = regexp.MustCompile(`downloads\.cursor\.com/lab/([^/"'\s]+)/`)
)

// cursorVersionState holds the in-memory cache and test seams.
type cursorVersionState struct {
	mu        sync.Mutex
	cached    string
	cachedAt  time.Time
	inFlight  bool
	now       func() time.Time
	home      func() string
	cacheDir  func() string
	fetchBody func(ctx context.Context) (string, error)
	// refreshWG lets tests wait for the background installer scrape.
	refreshWG sync.WaitGroup
}

var cursorVersion = newCursorVersionState()

func newCursorVersionState() *cursorVersionState {
	return &cursorVersionState{
		now: time.Now,
		home: func() string {
			if h := os.Getenv("HOME"); h != "" {
				return h
			}
			if h := os.Getenv("USERPROFILE"); h != "" {
				return h
			}
			h, _ := os.UserHomeDir()
			return h
		},
		cacheDir: func() string {
			if d := strings.TrimSpace(os.Getenv("DATA_DIR")); d != "" {
				return filepath.Join(d, "cache")
			}
			h, _ := os.UserHomeDir()
			return filepath.Join(h, ".phoenix-proxy", "cache")
		},
		fetchBody: fetchCursorInstaller,
	}
}

// IsCursorAgentCLIVersionID reports whether id looks like "2026.07.08-0c04a8a".
func IsCursorAgentCLIVersionID(id string) bool { return cursorVersionIDRe.MatchString(id) }

// extractCursorVersionFromPath returns the id after the last "versions" path element.
func extractCursorVersionFromPath(resolved string) string {
	parts := strings.FieldsFunc(resolved, func(r rune) bool { return r == '/' || r == '\\' })
	for i := len(parts) - 1; i >= 0; i-- {
		if parts[i] == "versions" {
			if i+1 < len(parts) && IsCursorAgentCLIVersionID(parts[i+1]) {
				return parts[i+1]
			}
			return ""
		}
	}
	return ""
}

// newestCursorVersionInDir picks the newest-mtime version dir, ties broken by name.
func newestCursorVersionInDir(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	best, bestTime := "", time.Time{}
	for _, e := range entries {
		if !IsCursorAgentCLIVersionID(e.Name()) {
			continue
		}
		info, errInfo := os.Lstat(filepath.Join(dir, e.Name()))
		if errInfo != nil || !info.IsDir() {
			continue
		}
		mt := info.ModTime()
		if best == "" || mt.After(bestTime) || (mt.Equal(bestTime) && e.Name() > best) {
			best, bestTime = e.Name(), mt
		}
	}
	return best
}

// detectCursorVersionFromFS reads the installed cursor-agent build id.
func detectCursorVersionFromFS(home string) string {
	for _, name := range []string{"agent", "cursor-agent"} {
		if resolved, err := filepath.EvalSymlinks(filepath.Join(home, ".local", "bin", name)); err == nil {
			if id := extractCursorVersionFromPath(resolved); id != "" {
				return id
			}
		}
	}
	versionsDir := filepath.Join(home, ".local", "share", "cursor-agent", "versions")
	if d := os.Getenv("CURSOR_DATA_DIR"); d != "" {
		versionsDir = filepath.Join(d, "versions")
	} else if runtime.GOOS == "windows" {
		local := os.Getenv("LOCALAPPDATA")
		if local == "" {
			local = filepath.Join(home, "AppData", "Local")
		}
		versionsDir = filepath.Join(local, "cursor-agent", "versions")
	}
	return newestCursorVersionInDir(versionsDir)
}

// extractCursorVersionFromInstaller finds the build id in the install script.
func extractCursorVersionFromInstaller(script string) string {
	m := cursorInstallerVersionRe.FindStringSubmatch(script)
	if m == nil || !IsCursorAgentCLIVersionID(m[1]) {
		return ""
	}
	return m[1]
}

type cursorVersionDiskCache struct {
	Version   string `json:"version"`
	FetchedAt int64  `json:"fetchedAt"`
}

func (s *cursorVersionState) readDisk() string {
	data, err := os.ReadFile(filepath.Join(s.cacheDir(), cursorVersionCacheFile))
	if err != nil {
		return ""
	}
	var c cursorVersionDiskCache
	if json.Unmarshal(data, &c) != nil || !IsCursorAgentCLIVersionID(c.Version) || c.FetchedAt == 0 {
		return ""
	}
	return c.Version
}

func (s *cursorVersionState) writeDisk(id string) {
	dir := s.cacheDir()
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	data, _ := json.MarshalIndent(cursorVersionDiskCache{Version: id, FetchedAt: s.now().UnixMilli()}, "", "  ")
	_ = os.WriteFile(filepath.Join(dir, cursorVersionCacheFile), data, 0o600)
}

// fetchCursorInstaller downloads the installer script. The timeout is the
// version-acquisition exception to the no-timeout rule; no upstream request depends on it.
func fetchCursorInstaller(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, cursorVersionFetchTimout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cursorInstallURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return string(body), err
}

// scheduleRefresh scrapes the installer once in the background; caller holds s.mu.
func (s *cursorVersionState) scheduleRefresh() {
	if s.inFlight {
		return
	}
	s.inFlight = true
	s.refreshWG.Add(1)
	go func() {
		defer s.refreshWG.Done()
		body, err := s.fetchBody(context.Background())
		if err == nil {
			if id := extractCursorVersionFromInstaller(body); id != "" {
				s.writeDisk(id)
			}
		}
		s.mu.Lock()
		s.inFlight = false
		s.mu.Unlock()
	}()
}

func (s *cursorVersionState) get() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.cached != "" && now.Sub(s.cachedAt) < cursorVersionCacheTTL {
		return s.cached
	}
	if env := strings.TrimSpace(os.Getenv("CURSOR_AGENT_CLI_VERSION")); IsCursorAgentCLIVersionID(env) {
		s.cached, s.cachedAt = env, now
		return env
	}
	if id := detectCursorVersionFromFS(s.home()); id != "" {
		s.cached, s.cachedAt = id, now
		return id
	}
	if id := s.readDisk(); id != "" {
		s.cached, s.cachedAt = id, now
		s.scheduleRefresh()
		return id
	}
	s.scheduleRefresh()
	return CursorAgentCLIVersionPin
}

// CursorAgentClientVersion returns the x-cursor-client-version header value ("cli-<id>").
func CursorAgentClientVersion() string { return "cli-" + cursorVersion.get() }
