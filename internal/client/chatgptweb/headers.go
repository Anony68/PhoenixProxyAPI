package chatgptweb

import (
	"net/http"
	"strings"
)

// HeaderState is the explicit account and client data for one upstream request.
type HeaderState struct {
	ConversationID string
	DeviceID       string
	SessionID      string
	UserAgent      string
	BuildID        string
	AccessToken    string
	Anonymous      bool
	PUID           string
	TeamAccountID  string
	ContentType    string
	Accept         string
	TargetPath     string
}

// BuildHeaders returns browser headers from state. It does not read process globals.
func BuildHeaders(state HeaderState) http.Header {
	userAgent := strings.TrimSpace(state.UserAgent)
	if userAgent == "" {
		userAgent = DefaultUserAgent
	}
	buildID := strings.TrimSpace(state.BuildID)
	if buildID == "" {
		buildID = DefaultBuildID
	}
	accept := state.Accept
	if accept == "" {
		accept = "*/*"
	}
	referer := "https://chatgpt.com/"
	if state.ConversationID != "" {
		referer = "https://chatgpt.com/c/" + state.ConversationID
	}
	header := make(http.Header)
	header.Set("Accept", accept)
	header.Set("Accept-Language", "en-US,en;q=0.9")
	header.Set("Oai-Language", "en-US")
	header.Set("Origin", "https://chatgpt.com")
	header.Set("Referer", referer)
	major := browserMajor(userAgent, "Chrome/")
	if major == "" {
		major = "150"
	}
	header.Set("Sec-Ch-Ua", `"Chromium";v="`+major+`", "Google Chrome";v="`+major+`", "Not/A)Brand";v="99"`)
	platform, mobile := browserPlatform(userAgent)
	header.Set("Sec-Ch-Ua-Mobile", mobile)
	header.Set("Sec-Ch-Ua-Platform", `"`+platform+`"`)
	header.Set("Priority", "u=1, i")
	header.Set("Sec-Fetch-Dest", "empty")
	header.Set("Sec-Fetch-Mode", "cors")
	header.Set("Sec-Fetch-Site", "same-origin")
	header.Set("User-Agent", userAgent)
	header.Set("Oai-Client-Build-Number", clientBuildNumber)
	header.Set("Oai-Client-Version", buildID)
	if state.DeviceID != "" {
		header.Set("Oai-Device-Id", state.DeviceID)
	}
	if state.SessionID != "" {
		header.Set("Oai-Session-Id", state.SessionID)
	}
	if state.Anonymous && state.AccessToken != "" {
		header.Set("Oai-Device-Id", state.AccessToken)
	}
	if !state.Anonymous && state.AccessToken != "" {
		header.Set("Authorization", "Bearer "+state.AccessToken)
	}
	cookie := ""
	if state.PUID != "" {
		cookie = "_puid=" + state.PUID
	}
	if state.Anonymous && state.AccessToken != "" {
		if cookie != "" {
			cookie += "; "
		}
		cookie += "oai-did=" + state.AccessToken
	}
	if cookie != "" {
		header.Set("Cookie", cookie)
	}
	if team := strings.TrimSpace(state.TeamAccountID); team != "" {
		header.Set("Chatgpt-Account-Id", team)
	}
	if state.ContentType != "" {
		header.Set("Content-Type", state.ContentType)
	}
	if state.TargetPath != "" {
		header.Set("X-Openai-Target-Path", state.TargetPath)
		header.Set("X-Openai-Target-Route", state.TargetPath)
	}
	return header
}

func browserPlatform(userAgent string) (string, string) {
	ua := strings.ToLower(userAgent)
	switch {
	case strings.Contains(ua, "android"):
		return "Android", "?1"
	case strings.Contains(ua, "iphone"), strings.Contains(ua, "ipad"):
		return "iOS", "?1"
	case strings.Contains(ua, "mac os x"), strings.Contains(ua, "macintosh"):
		return "macOS", "?0"
	case strings.Contains(ua, "linux"):
		return "Linux", "?0"
	default:
		return "Windows", "?0"
	}
}
