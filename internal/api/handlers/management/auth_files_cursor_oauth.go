package management

import (
	"context"
	"net/http"
	"strings"
	"time"

	cursorauth "github.com/Anony68/PhoenixProxyAPI/internal/auth/cursor"
	"github.com/Anony68/PhoenixProxyAPI/internal/util"
	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
)

// cursorLoginTimeout matches Cursor's deep-control session lifetime.
const cursorLoginTimeout = 15 * time.Minute

// RequestCursorToken starts Cursor's deep-control PKCE login as a device-style
// flow: it returns the login URL and state, then polls auth/poll in the
// background. The UI polls /oauth/status?state=... and cancels via DELETE /oauth/session.
func (h *Handler) RequestCursorToken(c *gin.Context) {
	params, errParams := cursorauth.NewLoginParams()
	if errParams != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to start cursor login"})
		return
	}
	state := "cursor-" + params.UUID
	sessionProxyURL := oauthSessionProxyURLFromContext(c)
	cfg := h.oauthConfigWithProxy(sessionProxyURL)
	RegisterOAuthSessionWithProxy(state, cursorauth.Provider, sessionProxyURL)
	resp := gin.H{"status": "ok", "url": params.LoginURL, "state": state, "flow": "device", "expires_in": int(cursorLoginTimeout.Seconds())}
	bindOAuthSessionTarget(c, state, resp)

	// Do not inherit the HTTP request cancellation: login continues after the URL is returned.
	ctx := PopulateAuthContext(context.Background(), c)
	go func() {
		pollCtx, cancel := context.WithTimeout(ctx, cursorLoginTimeout)
		defer cancel()
		go watchOAuthSessionCancel(pollCtx, cancel, state, cursorauth.Provider)
		client := &http.Client{Timeout: 30 * time.Second}
		if cfg != nil {
			client = util.SetProxy(&cfg.SDKConfig, client)
		}
		res, errWait := cursorauth.WaitForLogin(pollCtx, client, params, 2*time.Second)
		if !IsOAuthSessionPending(state, cursorauth.Provider) {
			return
		}
		if errWait != nil {
			SetOAuthSessionError(state, "Cursor login failed or expired")
			return
		}
		record, errRecord := cursorauth.CreateAuthRecord(cursorauth.RecordInput{
			AccessToken:  res.AccessToken,
			RefreshToken: res.RefreshToken,
			MachineID:    cursorauth.LocalMachineID(),
			AuthMethod:   "deep_control",
		})
		if errRecord != nil {
			SetOAuthSessionError(state, "Failed to create Cursor authentication record")
			return
		}
		if _, okSaved := h.commitAndCompleteBuiltinOAuthSession(ctx, state, cursorauth.Provider, sessionProxyURL, record, "Failed to save authentication tokens", true); okSaved {
			log.Info("Cursor authentication successful")
		}
	}()
	c.JSON(http.StatusOK, resp)
}

type cursorImportRequest struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	MachineID    string `json:"machine_id"`
	Email        string `json:"email"`
}

// ImportCursorToken saves a pasted Cursor access token (from Cursor IDE's
// state.vscdb cursorAuth/accessToken) plus optional refresh token and machine id.
func (h *Handler) ImportCursorToken(c *gin.Context) {
	var body cursorImportRequest
	if errBind := c.ShouldBindJSON(&body); errBind != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	access := cursorauth.StripTokenPrefix(strings.TrimSpace(body.AccessToken))
	machineID := strings.TrimSpace(body.MachineID)
	if errValidate := cursorauth.ValidateImport(access, machineID); errValidate != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": errValidate.Error()})
		return
	}
	record, errRecord := cursorauth.CreateAuthRecord(cursorauth.RecordInput{
		AccessToken:  access,
		RefreshToken: strings.TrimSpace(body.RefreshToken),
		MachineID:    machineID,
		Email:        strings.TrimSpace(body.Email),
		AuthMethod:   "imported",
	})
	if errRecord != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": errRecord.Error()})
		return
	}
	savedPath, errSave := h.saveTokenRecord(c.Request.Context(), record)
	if errSave != nil {
		log.Errorf("Failed to save Cursor credential: %v", errSave)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "save_failed"})
		return
	}
	email, _ := record.Metadata["email"].(string)
	c.JSON(http.StatusOK, gin.H{
		"status":    "ok",
		"auth_id":   record.ID,
		"auth-file": savedPath,
		"email":     email,
		"expired":   record.Metadata["expired"],
		"refresh":   strings.TrimSpace(body.RefreshToken) != "",
	})
}
