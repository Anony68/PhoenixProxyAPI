package management

import (
	"errors"
	"net/http"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/combo"
	"github.com/Anony68/PhoenixProxyAPI/internal/usage"
	"github.com/gin-gonic/gin"
)

func (h *Handler) SetComboService(svc *combo.Service) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.combos = svc
	h.mu.Unlock()
}

func (h *Handler) comboService() *combo.Service {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.combos
}

func (h *Handler) ListCombos(c *gin.Context) {
	svc := h.comboService()
	if svc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "combo service unavailable"})
		return
	}
	list, err := svc.List(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	var usageTotals map[string]usage.ComboUsageStats
	var recentRequests map[string][]usage.ComboRecentRequest
	if recorder := h.apiManagerUsage(); recorder != nil {
		var errUsage error
		usageTotals, errUsage = recorder.ComboTotals(c.Request.Context())
		if errUsage != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": errUsage.Error()})
			return
		}
		since := time.Now().UTC().Add(-200 * time.Minute)
		recentRequests, errUsage = recorder.ComboRecentRequests(c.Request.Context(), since)
		if errUsage != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": errUsage.Error()})
			return
		}
	}
	out := make([]gin.H, 0, len(list))
	for _, item := range list {
		response := comboResponse(item, nil)
		if stats, ok := usageTotals[item.ID]; ok {
			recent := recentRequests[item.ID]
			if len(recent) > 20 {
				recent = recent[len(recent)-20:]
			}
			stats.RecentRequests = recent
			response["usage"] = stats
		}
		out = append(out, response)
	}
	c.JSON(http.StatusOK, gin.H{"combos": out})
}

func (h *Handler) CreateCombo(c *gin.Context) {
	svc := h.comboService()
	if svc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "combo service unavailable"})
		return
	}
	var body struct {
		ID       string         `json:"id"`
		Name     string         `json:"name"`
		Strategy string         `json:"strategy"`
		Enabled  *bool          `json:"enabled"`
		Members  []combo.Member `json:"members"`
		Options  combo.Options  `json:"options"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
		return
	}
	created, warnings, err := svc.Create(c.Request.Context(), combo.CreateInput{
		ID:       body.ID,
		Name:     body.Name,
		Strategy: body.Strategy,
		Enabled:  body.Enabled,
		Members:  body.Members,
		Options:  body.Options,
	})
	if errors.Is(err, combo.ErrInvalidInput) || errors.Is(err, combo.ErrNameConflict) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, comboResponse(created, warnings))
}

func (h *Handler) GetCombo(c *gin.Context) {
	svc := h.comboService()
	if svc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "combo service unavailable"})
		return
	}
	item, err := svc.Get(c.Request.Context(), c.Param("id"))
	if errors.Is(err, combo.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, comboResponse(item, nil))
}

func (h *Handler) UpdateCombo(c *gin.Context) {
	svc := h.comboService()
	if svc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "combo service unavailable"})
		return
	}
	var body struct {
		ID       *string         `json:"id"`
		Name     *string         `json:"name"`
		Strategy *string         `json:"strategy"`
		Enabled  *bool           `json:"enabled"`
		Members  *[]combo.Member `json:"members"`
		Options  *combo.Options  `json:"options"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
		return
	}
	updated, warnings, err := svc.Update(c.Request.Context(), c.Param("id"), combo.UpdateInput{
		ID:       body.ID,
		Name:     body.Name,
		Strategy: body.Strategy,
		Enabled:  body.Enabled,
		Members:  body.Members,
		Options:  body.Options,
	})
	if errors.Is(err, combo.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	if errors.Is(err, combo.ErrInvalidInput) || errors.Is(err, combo.ErrNameConflict) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, comboResponse(updated, warnings))
}

func (h *Handler) DeleteCombo(c *gin.Context) {
	svc := h.comboService()
	if svc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "combo service unavailable"})
		return
	}
	err := svc.Delete(c.Request.Context(), c.Param("id"))
	if errors.Is(err, combo.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *Handler) DryRunCombo(c *gin.Context) {
	svc := h.comboService()
	if svc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "combo service unavailable"})
		return
	}
	resolved, err := svc.DryRun(c.Request.Context(), c.Param("id"))
	if errors.Is(err, combo.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"model":      resolved.Model,
		"credential": resolved.Credential,
		"combo_id":   resolved.ComboID,
		"combo_name": resolved.ComboName,
	})
}

func comboResponse(c combo.Combo, warnings []string) gin.H {
	out := gin.H{
		"id":         c.ID,
		"name":       c.Name,
		"strategy":   c.Strategy,
		"enabled":    c.Enabled,
		"members":    c.Members,
		"options":    c.Options,
		"created_at": c.CreatedAt,
		"updated_at": c.UpdatedAt,
	}
	if len(warnings) > 0 {
		out["warnings"] = warnings
	}
	return out
}
