package management

import (
	"context"
	"net/http"
	"strings"

	"github.com/Anony68/PhoenixProxyAPI/internal/auth/geminiweb"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
)

// geminiWebBrowserLogin is swapped in tests so no real browser starts.
var geminiWebBrowserLogin = geminiweb.LoginWithBrowser

// RequestGeminiWebToken opens a visible browser on the server host like chatgpt-web. The user
// signs in to Google there; the helper returns the gemini.google.com cookies, which are saved as
// a gemini-web auth. The UI polls /oauth/status. ?name=<auth file> re-logs in that credential on
// its own browser profile.
func (h *Handler) RequestGeminiWebToken(c *gin.Context) {
	state := "gemini-web-" + uuid.NewString()
	sessionProxyURL := oauthSessionProxyURLFromContext(c)
	cfg := h.oauthConfigWithProxy(sessionProxyURL)
	if cfg == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "configuration unavailable"})
		return
	}
	RegisterOAuthSessionWithProxy(state, geminiweb.Provider, sessionProxyURL)
	resp := gin.H{"status": "ok", "url": geminiweb.BrowserSite.StartURL, "state": state, "flow": "device", "expires_in": int(chatgptWebLoginTimeout.Seconds())}
	bindOAuthSessionTarget(c, state, resp)

	profileID, freshProfile := state, true
	if target, ok := oauthSessionTargetFromContext(c); ok && strings.TrimSpace(target.AuthID) != "" {
		profileID, freshProfile = target.AuthID, false
	}

	// Do not inherit the HTTP request cancellation: the browser stays open after the response.
	ctx := PopulateAuthContext(context.Background(), c)
	go func() {
		loginCtx, cancel := context.WithTimeout(ctx, chatgptWebLoginTimeout)
		defer cancel()
		go watchOAuthSessionCancel(loginCtx, cancel, state, geminiweb.Provider)
		record, errLogin := geminiWebBrowserLogin(loginCtx, cfg, profileID, freshProfile)
		if !IsOAuthSessionPending(state, geminiweb.Provider) {
			return
		}
		if errLogin != nil {
			log.Warnf("Gemini Web browser login failed: %v", errLogin)
			SetOAuthSessionError(state, strings.Replace(chatgptWebLoginError(errLogin), "ChatGPT Web", "Gemini Web", 1))
			return
		}
		if _, okSaved := h.commitAndCompleteBuiltinOAuthSession(ctx, state, geminiweb.Provider, sessionProxyURL, record, "Failed to save authentication tokens", true); okSaved {
			log.Info("Gemini Web authentication successful")
		}
	}()
	c.JSON(http.StatusOK, resp)
}

type geminiWebImportRequest struct {
	Cookie string `json:"cookie"`
}

// ImportGeminiWebCookie saves a pasted gemini.google.com Cookie header, a bare __Secure-1PSID
// value, or a browser JSON cookie export as a gemini-web auth. No network call is made; the
// first request validates the session.
func (h *Handler) ImportGeminiWebCookie(c *gin.Context) {
	var body geminiWebImportRequest
	if errBind := c.ShouldBindJSON(&body); errBind != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	record, errRecord := geminiweb.CreateAuthRecord(geminiweb.RecordInput{
		Cookie:     body.Cookie,
		AuthMethod: geminiweb.MethodImport,
		ProxyURL:   oauthSessionProxyURLFromContext(c),
	})
	if errRecord != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": errRecord.Error()})
		return
	}
	savedPath, errSave := h.saveTokenRecord(c.Request.Context(), record)
	if errSave != nil {
		log.Errorf("Failed to save Gemini Web credential: %v", errSave)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "save_failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok", "auth_id": record.ID, "auth-file": savedPath})
}
