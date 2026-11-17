package chatgptweb

import (
	"fmt"
	"strings"

	"github.com/bogdanfinn/tls-client/profiles"
)

const (
	DefaultUserAgent  = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/150.0.0.0 Safari/537.36"
	DefaultBuildID    = "prod-46437587156517d920436051cb9ab60a95f0503a"
	clientBuildNumber = "7823760"
	defaultTLSProfile = "chrome_150"
)

func tlsProfileForUserAgent(userAgent string) string {
	ua := strings.ToLower(userAgent)
	if strings.Contains(ua, "firefox/") {
		if major := browserMajor(userAgent, "Firefox/"); major != "" {
			candidate := "firefox_" + major
			if _, ok := profiles.MappedTLSClients[candidate]; ok {
				return candidate
			}
		}
	}
	if major := browserMajor(userAgent, "Chrome/"); major != "" {
		candidate := "chrome_" + major
		if _, ok := profiles.MappedTLSClients[candidate]; ok {
			return candidate
		}
	}
	return defaultTLSProfile
}

func browserMajor(userAgent, marker string) string {
	start := strings.Index(userAgent, marker)
	if start < 0 {
		return ""
	}
	rest := userAgent[start+len(marker):]
	end := strings.Index(rest, ".")
	if end <= 0 {
		return ""
	}
	return rest[:end]
}

func clientProfile(name string) (profiles.ClientProfile, error) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		key = defaultTLSProfile
	}
	profile, ok := profiles.MappedTLSClients[key]
	if !ok {
		return profiles.ClientProfile{}, fmt.Errorf("chatgpt-web: unknown tls profile %q", name)
	}
	return profile, nil
}
