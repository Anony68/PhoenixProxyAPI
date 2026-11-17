package config

// ChatGPTWebConfig is the optional browser-discovery settings for chatgpt-web.
type ChatGPTWebConfig struct {
	Browser ChatGPTWebBrowserConfig `yaml:"browser" json:"browser"`
}

// ChatGPTWebBrowserConfig names the Node binary and browser executable for the login helper.
// An empty browser path auto-detects Brave, Chrome, or Chromium.
type ChatGPTWebBrowserConfig struct {
	NodeBinary        string `yaml:"node-binary" json:"node-binary"`
	BrowserExecutable string `yaml:"browser-executable" json:"browser-executable"`
}
