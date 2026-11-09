package management

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/apimanager"
	"github.com/gin-gonic/gin"
)

func (h *Handler) SetAPIManagerService(svc *apimanager.Service) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.apiKeys = svc
	h.mu.Unlock()
}

func (h *Handler) apiManagerService() *apimanager.Service {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.apiKeys
}

func (h *Handler) CreateAPIManagerKey(c *gin.Context) {
	svc := h.apiManagerService()
	if svc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "api manager unavailable"})
		return
	}
	var body struct {
		Name                 string                    `json:"name"`
		ModelAccessMode      string                    `json:"model_access_mode"`
		AllowedModels        []string                  `json:"allowed_models"`
		BlockedModels        []string                  `json:"blocked_models"`
		AllowedCombos        []string                  `json:"allowed_combos"`
		CatalogScope         string                    `json:"catalog_scope"`
		AllowedEndpoints     []string                  `json:"allowed_endpoints"`
		Scopes               []string                  `json:"scopes"`
		MaxRequestsPerMinute *int                      `json:"max_requests_per_minute"`
		MaxRequestsPerDay    *int                      `json:"max_requests_per_day"`
		DailyUsageLimitUSD   *float64                  `json:"daily_usage_limit_usd"`
		WeeklyUsageLimitUSD  *float64                  `json:"weekly_usage_limit_usd"`
		UsageLimitEnabled    bool                      `json:"usage_limit_enabled"`
		IPAllowlist          []string                  `json:"ip_allowlist"`
		AccessSchedule       apimanager.AccessSchedule `json:"access_schedule"`
		ExpiresAt            *time.Time                `json:"expires_at"`
	}
	if err := c.ShouldBindJSON(&body); err != nil && !errors.Is(err, http.ErrBodyReadAfterClose) {
		if c.Request.ContentLength > 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
			return
		}
	}
	k, secret, err := svc.Create(c.Request.Context(), apimanager.CreateInput{
		Name:                 body.Name,
		ModelAccessMode:      body.ModelAccessMode,
		AllowedModels:        body.AllowedModels,
		BlockedModels:        body.BlockedModels,
		AllowedCombos:        body.AllowedCombos,
		CatalogScope:         body.CatalogScope,
		AllowedEndpoints:     body.AllowedEndpoints,
		Scopes:               body.Scopes,
		MaxRequestsPerMinute: body.MaxRequestsPerMinute,
		MaxRequestsPerDay:    body.MaxRequestsPerDay,
		DailyUsageLimitUSD:   body.DailyUsageLimitUSD,
		WeeklyUsageLimitUSD:  body.WeeklyUsageLimitUSD,
		UsageLimitEnabled:    body.UsageLimitEnabled,
		IPAllowlist:          body.IPAllowlist,
		AccessSchedule:       body.AccessSchedule,
		ExpiresAt:            body.ExpiresAt,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, apiManagerKeyResponse(k, secret))
}

func (h *Handler) ListAPIManagerKeys(c *gin.Context) {
	svc := h.apiManagerService()
	if svc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "api manager unavailable"})
		return
	}
	keys, err := svc.List(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	out := make([]gin.H, 0, len(keys))
	for _, k := range keys {
		out = append(out, apiManagerKeyResponse(k, ""))
	}
	c.JSON(http.StatusOK, gin.H{"keys": out})
}

func (h *Handler) GetAPIManagerKey(c *gin.Context) {
	svc := h.apiManagerService()
	if svc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "api manager unavailable"})
		return
	}
	k, err := svc.Get(c.Request.Context(), c.Param("id"))
	if errors.Is(err, apimanager.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, apiManagerKeyResponse(k, ""))
}

func (h *Handler) PatchAPIManagerKey(c *gin.Context) {
	svc := h.apiManagerService()
	if svc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "api manager unavailable"})
		return
	}
	k, err := svc.Get(c.Request.Context(), c.Param("id"))
	if errors.Is(err, apimanager.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	var body map[string]any
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
		return
	}
	if v, ok := body["name"].(string); ok {
		k.Name = v
	}
	if v, ok := body["model_access_mode"].(string); ok {
		k.ModelAccessMode = v
	}
	if v, ok := body["catalog_scope"].(string); ok {
		k.CatalogScope = v
	}
	if v, ok := body["is_active"].(bool); ok {
		k.IsActive = v
	}
	if v, ok := body["is_banned"].(bool); ok {
		k.IsBanned = v
	}
	if v, ok := body["usage_limit_enabled"].(bool); ok {
		k.UsageLimitEnabled = v
	}
	if v, ok := asStringSlice(body["allowed_models"]); ok {
		k.AllowedModels = v
	}
	if v, ok := asStringSlice(body["blocked_models"]); ok {
		k.BlockedModels = v
	}
	if v, ok := asStringSlice(body["allowed_combos"]); ok {
		k.AllowedCombos = v
	}
	if v, ok := asStringSlice(body["allowed_endpoints"]); ok {
		k.AllowedEndpoints = v
	}
	if v, ok := asStringSlice(body["scopes"]); ok {
		k.Scopes = v
	}
	if v, ok := asStringSlice(body["ip_allowlist"]); ok {
		k.IPAllowlist = v
	}
	if err := svc.Update(c.Request.Context(), k); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	updated, err := svc.Get(c.Request.Context(), k.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, apiManagerKeyResponse(updated, ""))
}

func (h *Handler) RevokeAPIManagerKey(c *gin.Context) {
	svc := h.apiManagerService()
	if svc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "api manager unavailable"})
		return
	}
	if err := svc.Revoke(c.Request.Context(), c.Param("id")); errors.Is(err, apimanager.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	} else if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *Handler) RegenerateAPIManagerKey(c *gin.Context) {
	svc := h.apiManagerService()
	if svc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "api manager unavailable"})
		return
	}
	k, secret, err := svc.Regenerate(c.Request.Context(), c.Param("id"))
	if errors.Is(err, apimanager.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, apiManagerKeyResponse(k, secret))
}

func apiManagerKeyResponse(k apimanager.Key, secret string) gin.H {
	out := gin.H{
		"id":                      k.ID,
		"name":                    k.Name,
		"key_prefix":              k.KeyPrefix,
		"masked":                  apimanager.MaskKey(k.KeyPrefix),
		"model_access_mode":       k.ModelAccessMode,
		"allowed_models":          k.AllowedModels,
		"blocked_models":          k.BlockedModels,
		"allowed_combos":          k.AllowedCombos,
		"catalog_scope":           k.CatalogScope,
		"allowed_endpoints":       k.AllowedEndpoints,
		"scopes":                  k.Scopes,
		"max_requests_per_minute": k.MaxRequestsPerMinute,
		"max_requests_per_day":    k.MaxRequestsPerDay,
		"daily_usage_limit_usd":   k.DailyUsageLimitUSD,
		"weekly_usage_limit_usd":  k.WeeklyUsageLimitUSD,
		"usage_limit_enabled":     k.UsageLimitEnabled,
		"ip_allowlist":            k.IPAllowlist,
		"access_schedule":         k.AccessSchedule,
		"expires_at":              k.ExpiresAt,
		"is_active":               k.IsActive,
		"revoked_at":              k.RevokedAt,
		"is_banned":               k.IsBanned,
		"created_at":              k.CreatedAt,
		"updated_at":              k.UpdatedAt,
	}
	if secret != "" {
		out["secret"] = secret
	}
	return out
}

func asStringSlice(v any) ([]string, bool) {
	if v == nil {
		return nil, true
	}
	raw, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		s, ok := item.(string)
		if !ok {
			return nil, false
		}
		out = append(out, strings.TrimSpace(s))
	}
	return out, true
}
