package cliproxy

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	cursorauth "github.com/Anony68/PhoenixProxyAPI/internal/auth/cursor"
	"github.com/Anony68/PhoenixProxyAPI/internal/registry"
	"github.com/Anony68/PhoenixProxyAPI/internal/runtime/executor/helps"
	"github.com/Anony68/PhoenixProxyAPI/internal/util"
	coreauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	"github.com/Anony68/PhoenixProxyAPI/sdk/config"
	log "github.com/sirupsen/logrus"
)

// cursorLiveFetchTimeout bounds the catalog fetch, part of credential acquisition.
const cursorLiveFetchTimeout = 15 * time.Second

// cursorLiveCatalog caches AvailableModels per auth, keyed by an access-token
// fingerprint so a token refresh triggers a new fetch.
type cursorLiveCatalog struct {
	mu       sync.Mutex
	entries  map[string]cursorLiveEntry
	inFlight map[string]bool
}

type cursorLiveEntry struct {
	tokenHash string
	models    [][2]string
}

var cursorLive = &cursorLiveCatalog{entries: map[string]cursorLiveEntry{}, inFlight: map[string]bool{}}

// fetchCursorLiveModels is a test seam.
var fetchCursorLiveModels = func(ctx context.Context, client *http.Client, token, machineID string) ([]cursorauth.LiveModel, error) {
	return cursorauth.FetchAvailableModels(ctx, client, token, machineID, helps.CursorAgentCLIVersionPin)
}

func cursorTokenHash(a *coreauth.Auth) string {
	token, _ := a.Metadata["access_token"].(string)
	token = cursorauth.StripTokenPrefix(strings.TrimSpace(token))
	if token == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(token))
	return fmt.Sprintf("%x", sum[:12])
}

// cursorModelsForAuth returns the static catalog merged with the auth's live
// catalog. A missing or stale live catalog starts one background fetch, which
// re-registers the auth's models when it completes.
func (s *Service) cursorModelsForAuth(a *coreauth.Auth) []*registry.ModelInfo {
	hash := cursorTokenHash(a)
	cursorLive.mu.Lock()
	entry, ok := cursorLive.entries[a.ID]
	start := hash != "" && (!ok || entry.tokenHash != hash) && !cursorLive.inFlight[a.ID]
	if start {
		cursorLive.inFlight[a.ID] = true
	}
	cursorLive.mu.Unlock()
	if start {
		go s.refreshCursorLiveModels(a.Clone(), hash)
	}
	return registry.MergeCursorModels(entry.models)
}

func (s *Service) refreshCursorLiveModels(a *coreauth.Auth, hash string) {
	ctx, cancel := context.WithTimeout(context.Background(), cursorLiveFetchTimeout)
	defer cancel()
	cfg := s.currentConfig()
	client := &http.Client{}
	if cfg != nil {
		client = util.SetProxy(&cfg.SDKConfig, client)
	}
	if proxy := strings.TrimSpace(a.ProxyURL); proxy != "" {
		client = util.SetProxy(&config.SDKConfig{ProxyURL: proxy}, &http.Client{})
	}
	token, _ := a.Metadata["access_token"].(string)
	machineID, _ := a.Metadata["machine_id"].(string)
	live, err := fetchCursorLiveModels(ctx, client, cursorauth.StripTokenPrefix(strings.TrimSpace(token)), machineID)
	var models [][2]string
	if err != nil {
		log.Debugf("cursor: AvailableModels unavailable for %s, keeping static catalog: %v", a.ID, err)
	} else {
		for _, m := range live {
			models = append(models, [2]string{m.ID, m.Name})
		}
	}
	cursorLive.mu.Lock()
	// A failed fetch is cached too, so registration does not retry until the token changes.
	cursorLive.entries[a.ID] = cursorLiveEntry{tokenHash: hash, models: models}
	delete(cursorLive.inFlight, a.ID)
	cursorLive.mu.Unlock()
	if err != nil || s.coreManager == nil {
		return
	}
	if current, ok := s.coreManager.GetByID(a.ID); ok && current != nil && !current.Disabled && cursorTokenHash(current) == hash {
		s.refreshModelRegistrationForAuth(current)
	}
}
