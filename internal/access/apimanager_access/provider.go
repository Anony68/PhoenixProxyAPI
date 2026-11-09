package apimanageraccess

import (
	"context"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/apimanager"
	"github.com/Anony68/PhoenixProxyAPI/internal/usage"
	sdkaccess "github.com/Anony68/PhoenixProxyAPI/sdk/access"
)

const ProviderType = "api-manager"

var (
	mu      sync.RWMutex
	current *apimanager.Service
	quota   *usage.Quota
)

func Register(svc *apimanager.Service) {
	mu.Lock()
	current = svc
	mu.Unlock()
	if svc == nil {
		sdkaccess.UnregisterProvider(ProviderType)
		return
	}
	sdkaccess.RegisterProvider(ProviderType, &provider{svc: svc})
}

func SetQuota(q *usage.Quota) {
	mu.Lock()
	quota = q
	mu.Unlock()
}

func Current() *apimanager.Service {
	mu.RLock()
	defer mu.RUnlock()
	return current
}

type provider struct {
	svc *apimanager.Service
}

func (p *provider) Identifier() string {
	return ProviderType
}

func (p *provider) Authenticate(ctx context.Context, r *http.Request) (*sdkaccess.Result, *sdkaccess.AuthError) {
	if p == nil || p.svc == nil {
		return nil, sdkaccess.NewNotHandledError()
	}
	authHeader := r.Header.Get("Authorization")
	authHeaderGoogle := r.Header.Get("X-Goog-Api-Key")
	authHeaderAnthropic := r.Header.Get("X-Api-Key")
	queryKey := ""
	queryAuthToken := ""
	if r.URL != nil {
		queryKey = r.URL.Query().Get("key")
		queryAuthToken = r.URL.Query().Get("auth_token")
	}
	if authHeader == "" && authHeaderGoogle == "" && authHeaderAnthropic == "" && queryKey == "" && queryAuthToken == "" {
		if n, err := p.svc.Count(ctx); err != nil || n == 0 {
			return nil, sdkaccess.NewNotHandledError()
		}
		return nil, sdkaccess.NewNoCredentialsError()
	}

	candidates := []struct {
		value  string
		source string
	}{
		{extractBearerToken(authHeader), "authorization"},
		{authHeaderGoogle, "x-goog-api-key"},
		{authHeaderAnthropic, "x-api-key"},
		{queryKey, "query-key"},
		{queryAuthToken, "query-auth-token"},
	}

	for _, candidate := range candidates {
		if candidate.value == "" {
			continue
		}
		k, err := p.svc.FindBySecret(ctx, candidate.value)
		if err != nil {
			continue
		}
		mu.RLock()
		q := quota
		mu.RUnlock()
		if q != nil {
			if errAllow := q.Allow(ctx, k, time.Now().UTC(), clientIP(r)); errAllow != nil {
				code := usage.CodeOf(errAllow)
				if code == "" {
					code = errAllow.Error()
				}
				return nil, sdkaccess.NewDeniedError(code, http.StatusTooManyRequests)
			}
		}
		return &sdkaccess.Result{
			Provider:  p.Identifier(),
			Principal: k.ID,
			Metadata: map[string]string{
				"source":     candidate.source,
				"key_prefix": k.KeyPrefix,
			},
		}, nil
	}
	return nil, sdkaccess.NewInvalidCredentialError()
}

func extractBearerToken(header string) string {
	if header == "" {
		return ""
	}
	parts := strings.SplitN(header, " ", 2)
	if len(parts) != 2 {
		return header
	}
	if strings.ToLower(parts[0]) != "bearer" {
		return header
	}
	return strings.TrimSpace(parts[1])
}

func clientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		if i := strings.Index(xff, ","); i >= 0 {
			return strings.TrimSpace(xff[:i])
		}
		return xff
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		return xri
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}
