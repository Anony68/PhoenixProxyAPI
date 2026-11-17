package management

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/apimanager"
	"github.com/Anony68/PhoenixProxyAPI/internal/usage"
	"github.com/gin-gonic/gin"
)

func (h *Handler) SetAPIManagerUsage(rec *usage.Recorder) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.apiKeyUsage = rec
	h.mu.Unlock()
}

func (h *Handler) apiManagerUsage() *usage.Recorder {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.apiKeyUsage
}

func (h *Handler) GetAPIManagerKeyUsage(c *gin.Context) {
	svc := h.apiManagerService()
	rec := h.apiManagerUsage()
	if svc == nil || rec == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "api manager usage unavailable"})
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	if _, err := svc.Get(c.Request.Context(), id); err != nil {
		if errors.Is(err, apimanager.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	bucket := strings.TrimSpace(c.Query("bucket"))
	if bucket == "" {
		bucket = usage.BucketDay
	}
	now := time.Now().UTC()
	from := now.AddDate(0, 0, -7)
	to := now
	if v := strings.TrimSpace(c.Query("from")); v != "" {
		if parsed, err := time.Parse(time.RFC3339, v); err == nil {
			from = parsed.UTC()
		}
	}
	if v := strings.TrimSpace(c.Query("to")); v != "" {
		if parsed, err := time.Parse(time.RFC3339, v); err == nil {
			to = parsed.UTC()
		}
	}
	rows, err := rec.Query(c.Request.Context(), id, bucket, from, to)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if rows == nil {
		rows = []usage.BucketStats{}
	}
	deviceCount, err := rec.DeviceCount(c.Request.Context(), id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"key_id":       id,
		"bucket":       bucket,
		"from":         from.Format(time.RFC3339),
		"to":           to.Format(time.RFC3339),
		"buckets":      rows,
		"device_count": deviceCount,
	})
}
