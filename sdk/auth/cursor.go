package auth

import (
	"context"
	"fmt"
	"net/http"
	"time"

	cursorauth "github.com/Anony68/PhoenixProxyAPI/internal/auth/cursor"
	"github.com/Anony68/PhoenixProxyAPI/internal/browser"
	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	"github.com/Anony68/PhoenixProxyAPI/internal/util"
	coreauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

// CursorAuthenticator implements Cursor's deep-control PKCE login.
type CursorAuthenticator struct{}

// NewCursorAuthenticator constructs a Cursor authenticator.
func NewCursorAuthenticator() *CursorAuthenticator { return &CursorAuthenticator{} }

// Provider returns the provider key.
func (a *CursorAuthenticator) Provider() string { return cursorauth.Provider }

// RefreshLead refreshes 10 minutes before the stored expiry.
func (a *CursorAuthenticator) RefreshLead() *time.Duration {
	lead := 10 * time.Minute
	return &lead
}

// Login opens the Cursor login page and polls until the browser login completes.
func (a *CursorAuthenticator) Login(ctx context.Context, cfg *config.Config, opts *LoginOptions) (*coreauth.Auth, error) {
	if cfg == nil {
		return nil, fmt.Errorf("cliproxy auth: configuration is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if opts == nil {
		opts = &LoginOptions{}
	}
	params, errParams := cursorauth.NewLoginParams()
	if errParams != nil {
		return nil, fmt.Errorf("cursor: failed to start login: %w", errParams)
	}
	fmt.Printf("\nTo authenticate with Cursor, visit:\n%s\n\n", params.LoginURL)
	if !opts.NoBrowser && browser.IsAvailable() {
		if errOpen := browser.OpenURL(params.LoginURL); errOpen != nil {
			log.Warnf("Failed to open browser automatically: %v", errOpen)
		}
	}
	waitCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	client := util.SetProxy(&cfg.SDKConfig, &http.Client{Timeout: 30 * time.Second})
	res, errWait := cursorauth.WaitForLogin(waitCtx, client, params, 2*time.Second)
	if errWait != nil {
		return nil, fmt.Errorf("cursor: login failed: %w", errWait)
	}
	return cursorauth.CreateAuthRecord(cursorauth.RecordInput{
		AccessToken:  res.AccessToken,
		RefreshToken: res.RefreshToken,
		MachineID:    cursorauth.LocalMachineID(),
		AuthMethod:   "deep_control",
	})
}
