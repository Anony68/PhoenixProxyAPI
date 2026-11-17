package management

import (
	"net/http"
	"strings"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/usage"
	"github.com/gin-gonic/gin"
)

// maxQuotaSnapshotBatch bounds one POST so a client cannot queue unbounded writes.
const maxQuotaSnapshotBatch = 1000

// PostQuotaSnapshots stores quota readings the UI just fetched; unchanged readings are skipped.
func (h *Handler) PostQuotaSnapshots(c *gin.Context) {
	history := h.apiManagerUsage().QuotaHistory()
	if history == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "quota history unavailable"})
		return
	}
	var body struct {
		Snapshots []usage.QuotaSnapshot `json:"snapshots"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
		return
	}
	if len(body.Snapshots) > maxQuotaSnapshotBatch {
		c.JSON(http.StatusBadRequest, gin.H{"error": "too many snapshots"})
		return
	}
	written, err := history.Record(c.Request.Context(), body.Snapshots)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"written": written})
}

// GetQuotaHistory returns quota readings since `from` (RFC3339, default 7 days), optionally for `auth_names` (comma list).
func (h *Handler) GetQuotaHistory(c *gin.Context) {
	history := h.apiManagerUsage().QuotaHistory()
	if history == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "quota history unavailable"})
		return
	}
	from := time.Now().AddDate(0, 0, -7)
	if v := strings.TrimSpace(c.Query("from")); v != "" {
		parsed, err := time.Parse(time.RFC3339, v)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid from"})
			return
		}
		from = parsed
	}
	var names []string
	for _, n := range strings.Split(c.Query("auth_names"), ",") {
		if n = strings.TrimSpace(n); n != "" {
			names = append(names, n)
		}
	}
	rows, err := history.List(c.Request.Context(), from, names)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"snapshots": rows})
}
