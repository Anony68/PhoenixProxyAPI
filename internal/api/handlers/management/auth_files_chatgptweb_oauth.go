package management

import (
	"context"
	"errors"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/auth/chatgptweb"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
)

// chatgptWebLoginTimeout bounds how long the visible login browser waits; it matches the helper's
// default login_timeout_seconds plus time to start the browser and install the helper dependency.
const chatgptWebLoginTimeout = 15 * time.Minute

// chatgptWebBrowserLogin is swapped in tests so no real browser starts.
var chatgptWebBrowserLogin = chatgptweb.LoginWithBrowser

// RequestChatGPTWebToken opens a visible browser with a fresh private profile on the server
// host. The user signs in to ChatGPT there; the helper returns the session plus all chatgpt.com
// cookies, which are saved and loaded into the new auth's runtime. The UI polls /oauth/status.
func (h *Handler) RequestChatGPTWebToken(c *gin.Context) {
	state := "chatgpt-web-" + uuid.NewString()
	sessionProxyURL := oauthSessionProxyURLFromContext(c)
	cfg := h.oauthConfigWithProxy(sessionProxyURL)
	if cfg == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "configuration unavailable"})
		return
	}
	RegisterOAuthSessionWithProxy(state, chatgptweb.Provider, sessionProxyURL)
	resp := gin.H{"status": "ok", "url": "https://chatgpt.com/", "state": state, "flow": "device", "expires_in": int(chatgptWebLoginTimeout.Seconds())}
	bindOAuthSessionTarget(c, state, resp)

	// Re-login (?name=<auth file>) reuses that credential's own browser profile; a new login
	// starts from a fresh one.
	profileID, freshProfile := state, true
	if target, ok := oauthSessionTargetFromContext(c); ok && strings.TrimSpace(target.AuthID) != "" {
		profileID, freshProfile = target.AuthID, false
	}

	// Do not inherit the HTTP request cancellation: the browser stays open after the response.
	ctx := PopulateAuthContext(context.Background(), c)
	go func() {
		loginCtx, cancel := context.WithTimeout(ctx, chatgptWebLoginTimeout)
		defer cancel()
		go watchOAuthSessionCancel(loginCtx, cancel, state, chatgptweb.Provider)
		record, errLogin := chatgptWebBrowserLogin(loginCtx, cfg, profileID, freshProfile)
		if !IsOAuthSessionPending(state, chatgptweb.Provider) {
			return
		}
		if errLogin != nil {
			log.Warnf("ChatGPT Web browser login failed: %v", errLogin)
			SetOAuthSessionError(state, chatgptWebLoginError(errLogin))
			return
		}
		if _, okSaved := h.commitAndCompleteBuiltinOAuthSession(ctx, state, chatgptweb.Provider, sessionProxyURL, record, "Failed to save authentication tokens", true); okSaved {
			log.Info("ChatGPT Web authentication successful")
		}
	}()
	c.JSON(http.StatusOK, resp)
}

// chatgptWebLoginError maps helper failures to short messages for the login dialog.
func chatgptWebLoginError(err error) string {
	msg := err.Error()
	switch {
	case errors.Is(err, chatgptweb.ErrBrowserLoginRequired), errors.Is(err, context.DeadlineExceeded):
		return "Login was not completed in the browser window"
	case errors.Is(err, context.Canceled):
		return "Login cancelled"
	case strings.Contains(msg, "browser_not_found"):
		return "No Brave, Chrome or Chromium found; set chatgpt-web.browser.browser-executable"
	case errors.Is(err, exec.ErrNotFound):
		return "Node.js not found; install it or set chatgpt-web.browser.node-binary"
	}
	return "ChatGPT Web login failed"
}
