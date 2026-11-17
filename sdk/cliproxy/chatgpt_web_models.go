package cliproxy

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	authchatgptweb "github.com/Anony68/PhoenixProxyAPI/internal/auth/chatgptweb"
	clientchatgptweb "github.com/Anony68/PhoenixProxyAPI/internal/client/chatgptweb"
	"github.com/Anony68/PhoenixProxyAPI/internal/registry"
	coreauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	"github.com/Anony68/PhoenixProxyAPI/sdk/config"
	"github.com/MoeForge/moego/ojson"
	log "github.com/sirupsen/logrus"
)

const (
	chatgptWebModelsURL         = "https://chatgpt.com/backend-api/models"
	chatgptWebDiscoveryInterval = time.Hour
	maxChatGPTWebModelsBody     = 4 << 20
)

type chatgptWebLiveCatalog struct {
	mu       sync.Mutex
	entries  map[string]chatgptWebLiveEntry
	inFlight map[string]bool
}

type chatgptWebLiveEntry struct {
	fetchedAt time.Time
	models    []*registry.ModelInfo
}

var chatgptWebLive = &chatgptWebLiveCatalog{
	entries:  map[string]chatgptWebLiveEntry{},
	inFlight: map[string]bool{},
}

// fetchChatGPTWebLiveModels is a test seam for upstream model discovery.
var fetchChatGPTWebLiveModels = defaultFetchChatGPTWebLiveModels

func (s *Service) chatgptWebModelsForAuth(a *coreauth.Auth) []*registry.ModelInfo {
	if a == nil {
		return registry.GetChatGPTWebModels()
	}
	now := time.Now()
	chatgptWebLive.mu.Lock()
	entry, ok := chatgptWebLive.entries[a.ID]
	models := entry.models
	stale := !ok || now.Sub(entry.fetchedAt) >= chatgptWebDiscoveryInterval
	start := stale && !chatgptWebLive.inFlight[a.ID]
	if start {
		chatgptWebLive.inFlight[a.ID] = true
	}
	chatgptWebLive.mu.Unlock()
	if start {
		go s.refreshChatGPTWebLiveModels(a.Clone())
	}
	if len(models) > 0 {
		return cloneChatGPTWebModelCatalog(models)
	}
	return registry.GetChatGPTWebModels()
}

func (s *Service) refreshChatGPTWebLiveModels(a *coreauth.Auth) {
	defer func() {
		chatgptWebLive.mu.Lock()
		delete(chatgptWebLive.inFlight, a.ID)
		chatgptWebLive.mu.Unlock()
	}()

	slugs, err := fetchChatGPTWebLiveModels(context.Background(), s.currentConfig(), a)
	if err != nil {
		log.Debugf("chatgpt-web: model discovery unavailable for %s, keeping current catalog: %v", a.ID, err)
		markChatGPTWebDiscoveryFetched(a.ID)
		return
	}
	if len(slugs) == 0 {
		markChatGPTWebDiscoveryFetched(a.ID)
		return
	}

	models := registry.ChatGPTWebModelsFromUpstream(slugs)
	chatgptWebLive.mu.Lock()
	chatgptWebLive.entries[a.ID] = chatgptWebLiveEntry{fetchedAt: time.Now(), models: cloneChatGPTWebModelCatalog(models)}
	chatgptWebLive.mu.Unlock()

	if s == nil || s.coreManager == nil {
		return
	}
	if current, ok := s.coreManager.GetByID(a.ID); ok && current != nil && !current.Disabled {
		s.refreshModelRegistrationForAuth(current)
	}
}

func markChatGPTWebDiscoveryFetched(authID string) {
	chatgptWebLive.mu.Lock()
	entry := chatgptWebLive.entries[authID]
	entry.fetchedAt = time.Now()
	chatgptWebLive.entries[authID] = entry
	chatgptWebLive.mu.Unlock()
}

func cloneChatGPTWebModelCatalog(models []*registry.ModelInfo) []*registry.ModelInfo {
	out := make([]*registry.ModelInfo, 0, len(models))
	for _, model := range models {
		if model == nil {
			continue
		}
		cloned := *model
		out = append(out, &cloned)
	}
	return out
}

func defaultFetchChatGPTWebLiveModels(ctx context.Context, cfg *config.Config, a *coreauth.Auth) ([]string, error) {
	if a == nil {
		return nil, nil
	}
	cred, err := authchatgptweb.CredentialFromAuth(a)
	if err != nil {
		return nil, err
	}
	if cred.AuthMethod == authchatgptweb.MethodAnonymous || strings.TrimSpace(cred.AccessToken) == "" {
		return nil, nil
	}

	runtimeAuth := a
	if strings.TrimSpace(runtimeAuth.ProxyURL) == "" && cfg != nil && strings.TrimSpace(cfg.ProxyURL) != "" {
		runtimeAuth = a.Clone()
		runtimeAuth.ProxyURL = strings.TrimSpace(cfg.ProxyURL)
	}
	rt, err := authchatgptweb.RuntimeFor(runtimeAuth)
	if err != nil {
		return nil, err
	}
	client, err := clientchatgptweb.NewClientFromRuntime(rt)
	if err != nil {
		return nil, err
	}

	headers := clientchatgptweb.BuildHeaders(clientchatgptweb.HeaderState{
		DeviceID:      cred.DeviceID,
		AccessToken:   cred.AccessToken,
		TeamAccountID: cred.TeamAccountID,
		UserAgent:     rt.UserAgent(),
		Accept:        "application/json",
		TargetPath:    "/backend-api/models",
	})
	resp, err := client.Do(ctx, http.MethodGet, chatgptWebModelsURL, headers, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &httpStatusError{status: resp.StatusCode, msg: "chatgpt-web models request failed"}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxChatGPTWebModelsBody+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxChatGPTWebModelsBody {
		return nil, io.ErrUnexpectedEOF
	}
	return parseChatGPTWebModelSlugs(body), nil
}

func parseChatGPTWebModelSlugs(body []byte) []string {
	doc := ojson.NewDoc(body)
	arr := doc.Get("models").Array()
	if len(arr) == 0 {
		return nil
	}
	out := make([]string, 0, len(arr))
	seen := make(map[string]struct{}, len(arr))
	for _, item := range arr {
		slug := strings.TrimSpace(item.Get("slug").String())
		if slug == "" {
			slug = strings.TrimSpace(item.Get("id").String())
		}
		if slug == "" || len(registry.ChatGPTWebModelsFromUpstream([]string{slug})) == 0 {
			continue
		}
		if _, ok := seen[slug]; ok {
			continue
		}
		seen[slug] = struct{}{}
		out = append(out, slug)
	}
	return out
}

type httpStatusError struct {
	status int
	msg    string
}

func (e *httpStatusError) Error() string {
	if e == nil {
		return ""
	}
	return e.msg
}
