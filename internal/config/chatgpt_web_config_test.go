package config_test

import (
	"testing"

	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	"gopkg.in/yaml.v3"
)

func TestChatGPTWebConfig(t *testing.T) {
	const rawYAML = `
chatgpt-web:
  browser:
    node-binary: node
    browser-executable: ""
`
	var cfg config.Config
	if err := yaml.Unmarshal([]byte(rawYAML), &cfg); err != nil {
		t.Fatalf("Unmarshal error: %v", err)
	}
	if cfg.ChatGPTWeb.Browser.NodeBinary != "node" {
		t.Fatalf("node-binary=%q", cfg.ChatGPTWeb.Browser.NodeBinary)
	}
	if cfg.ChatGPTWeb.Browser.BrowserExecutable != "" {
		t.Fatalf("browser=%+v", cfg.ChatGPTWeb.Browser)
	}
}
