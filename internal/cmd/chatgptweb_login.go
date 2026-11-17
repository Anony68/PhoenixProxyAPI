package cmd

import (
	"context"
	"fmt"

	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	sdkAuth "github.com/Anony68/PhoenixProxyAPI/sdk/auth"
	log "github.com/sirupsen/logrus"
)

// DoChatGPTWebLogin opens the ChatGPT Web browser login and saves the credential.
func DoChatGPTWebLogin(cfg *config.Config, options *LoginOptions) {
	if options == nil {
		options = &LoginOptions{}
	}

	promptFn := options.Prompt
	if promptFn == nil {
		promptFn = defaultProjectPrompt()
	}

	manager := newAuthManager()
	authOpts := &sdkAuth.LoginOptions{
		NoBrowser:    options.NoBrowser,
		CallbackPort: options.CallbackPort,
		Metadata:     map[string]string{},
		Prompt:       promptFn,
	}

	record, savedPath, err := manager.Login(context.Background(), "chatgpt-web", cfg, authOpts)
	if err != nil {
		log.Errorf("ChatGPT Web authentication failed: %v", err)
		return
	}

	if savedPath != "" {
		fmt.Printf("Authentication saved to %s\n", savedPath)
	}
	if record != nil && record.Label != "" {
		fmt.Printf("Authenticated as %s\n", record.Label)
	}
	fmt.Println("ChatGPT Web authentication successful!")
}
