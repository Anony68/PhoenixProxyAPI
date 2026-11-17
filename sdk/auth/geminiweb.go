package auth

import (
	"context"
	"fmt"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/auth/geminiweb"
	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	coreauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	"github.com/google/uuid"
)

// GeminiWebAuthenticator logs in to gemini.google.com through the browser helper.
type GeminiWebAuthenticator struct{}

// NewGeminiWebAuthenticator constructs a Gemini Web authenticator.
func NewGeminiWebAuthenticator() *GeminiWebAuthenticator { return &GeminiWebAuthenticator{} }

// Provider returns the provider key.
func (a *GeminiWebAuthenticator) Provider() string { return geminiweb.Provider }

// RefreshLead returns nil. Cookie rotation runs on the auth's refresh_interval_seconds.
func (a *GeminiWebAuthenticator) RefreshLead() *time.Duration { return nil }

// Login opens the browser helper on a fresh profile and returns the Gemini cookie credential.
func (a *GeminiWebAuthenticator) Login(ctx context.Context, cfg *config.Config, _ *LoginOptions) (*coreauth.Auth, error) {
	if cfg == nil {
		return nil, fmt.Errorf("cliproxy auth: configuration is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return geminiweb.LoginWithBrowser(ctx, cfg, "gemini-web-login-"+uuid.NewString(), true)
}
