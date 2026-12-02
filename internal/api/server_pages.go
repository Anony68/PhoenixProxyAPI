package api

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Anony68/PhoenixProxyAPI/internal/util"
	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
)

// Shared pages replace Claude Code artifacts for launcher users: `phoenix page` uploads an HTML
// file with an API key and gets a LAN link that anyone on the network can open.
const maxPageBytes = 16 << 20

var pageID = regexp.MustCompile(`^[0-9a-f]{16}$`)

// pageSandboxCSP gives every page an opaque origin, so its scripts cannot read the management
// panel's storage or call the API with its credentials on this same host.
const pageSandboxCSP = "sandbox allow-scripts allow-forms allow-popups allow-modals allow-downloads"

func (s *Server) pagesDir() (string, error) {
	dir, err := util.ResolveAuthDir(s.cfg.AuthDir)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "pages"), nil
}

// createPage stores the raw HTML request body and returns its shareable URL.
func (s *Server) createPage(c *gin.Context) {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxPageBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "page exceeds 16 MB"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "read body"})
		return
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "empty page"})
		return
	}
	dir, err := s.pagesDir()
	if err == nil {
		err = os.MkdirAll(dir, 0o755)
	}
	raw := make([]byte, 8)
	if err == nil {
		_, err = rand.Read(raw)
	}
	id := hex.EncodeToString(raw)
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, id+".html"), body, 0o644)
	}
	if err != nil {
		log.WithError(err).Error("pages: store page")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "store page"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": id, "url": requestBaseURL(c) + "/p/" + id})
}

// servePage serves a stored page without authentication, inside a CSP sandbox.
func (s *Server) servePage(c *gin.Context) {
	id := strings.TrimSuffix(c.Param("id"), ".html")
	if !pageID.MatchString(id) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	dir, err := s.pagesDir()
	if err != nil {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	data, err := os.ReadFile(filepath.Join(dir, id+".html"))
	if err != nil {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	c.Header("Content-Security-Policy", pageSandboxCSP)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "text/html; charset=utf-8", data)
}

// requestBaseURL is the scheme and host the client used to reach this server.
func requestBaseURL(c *gin.Context) string {
	host := c.Request.Host
	if !launcherHost.MatchString(host) {
		host = "localhost"
	}
	scheme := "http"
	// The mux connection wrapper gives plain HTTP requests an empty TLS state too.
	if (c.Request.TLS != nil && c.Request.TLS.HandshakeComplete) || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + host
}
