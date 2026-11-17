package auth

import (
	"context"
	"fmt"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/auth/chatgptweb"
	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	coreauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
)

// ChatGPTWebAuthenticator logs in to ChatGPT Web through the browser helper.
type ChatGPTWebAuthenticator struct{}

// NewChatGPTWebAuthenticator constructs a ChatGPT Web authenticator.
func NewChatGPTWebAuthenticator() *ChatGPTWebAuthenticator { return &ChatGPTWebAuthenticator{} }

// Provider returns the provider key.
func (a *ChatGPTWebAuthenticator) Provider() string { return chatgptweb.Provider }

// RefreshLead returns nil. Renewal follows credential expiry inside Renew.
func (a *ChatGPTWebAuthenticator) RefreshLead() *time.Duration {
	return nil
}

// Login opens the browser helper and stores the resulting credential.
// Cloudflare cookies stay in the browser profile and the runtime jar, not in the auth file.
func (a *ChatGPTWebAuthenticator) Login(ctx context.Context, cfg *config.Config, _ *LoginOptions) (*coreauth.Auth, error) {
	if cfg == nil {
		return nil, fmt.Errorf("cliproxy auth: configuration is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return chatgptweb.LoginWithBrowser(ctx, cfg, "chatgpt-web-login", true)
}
