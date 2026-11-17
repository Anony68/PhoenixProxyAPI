package geminiweb

import (
	"strings"

	"github.com/MoeForge/moego/ojson"
)

// Cookie names Google uses for the signed-in Gemini web session.
const (
	CookiePSID   = "__Secure-1PSID"
	CookiePSIDTS = "__Secure-1PSIDTS"
	CookiePSIDCC = "__Secure-1PSIDCC"
)

// rotatingCookies are refreshed by Google every few minutes. gemini.google.com authenticates from
// __Secure-1PSID plus the stable cookies without them, and a stale value triggers an
// accounts.google.com "CookieMismatch" redirect, so they are dropped before every request
// (verified 2026-11 against the live site).
var rotatingCookies = map[string]bool{
	CookiePSIDTS: true, CookiePSIDCC: true,
	"__Secure-3PSIDTS": true, "__Secure-3PSIDCC": true, "SIDCC": true,
}

var cookieAttributes = map[string]bool{"path": true, "domain": true, "expires": true, "max-age": true, "secure": true, "httponly": true, "samesite": true, "priority": true, "partitioned": true}

type cookiePair struct{ name, value string }

// NormalizeCookieInput turns a pasted Cookie header, a bare __Secure-1PSID value, or a browser
// JSON export ({"name":"value"}, {"cookies":{...}}, or [{"name":..,"value":..}]) into a
// "name=value; ..." header. Cookie attributes and empty values are dropped.
func NormalizeCookieInput(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "cookie:") {
		trimmed = strings.TrimSpace(trimmed[len("cookie:"):])
	}
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		if pairs := cookiePairsFromJSON(trimmed); len(pairs) > 0 {
			return joinPairs(pairs)
		}
		return ""
	}
	if !strings.Contains(trimmed, "=") {
		return CookiePSID + "=" + trimmed
	}
	return joinPairs(parseCookieHeader(trimmed))
}

// CookieValue returns the value of name in a cookie header.
func CookieValue(header, name string) string {
	for _, pair := range parseCookieHeader(header) {
		if pair.name == name {
			return pair.value
		}
	}
	return ""
}

// StripRotatingCookies drops the fast-rotating cookies from a Cookie header, keeping the order of
// the rest. The request is then built from __Secure-1PSID plus the stable auth cookies.
func StripRotatingCookies(header string) string {
	var kept []cookiePair
	for _, pair := range parseCookieHeader(header) {
		if rotatingCookies[pair.name] {
			continue
		}
		kept = append(kept, pair)
	}
	return joinPairs(kept)
}

func parseCookieHeader(raw string) []cookiePair {
	var out []cookiePair
	index := map[string]int{}
	for _, part := range strings.Split(raw, ";") {
		name, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if !ok || name == "" || value == "" || cookieAttributes[strings.ToLower(name)] {
			continue
		}
		if i, dup := index[name]; dup {
			out[i].value = value
			continue
		}
		index[name] = len(out)
		out = append(out, cookiePair{name, value})
	}
	return out
}

func cookiePairsFromJSON(raw string) []cookiePair {
	if !ojson.Valid(raw) {
		return nil
	}
	root := ojson.Parse(raw)
	if cookies := root.Get("cookies"); cookies.Exists() {
		root = cookies
	}
	var out []cookiePair
	if root.IsArray() {
		for _, item := range root.Array() {
			name, value := strings.TrimSpace(item.Get("name").String()), strings.TrimSpace(item.Get("value").String())
			if name != "" && value != "" {
				out = append(out, cookiePair{name, value})
			}
		}
		return out
	}
	root.ForEach(func(key, value ojson.Result) bool {
		if value.Type == ojson.String && strings.TrimSpace(value.String()) != "" {
			out = append(out, cookiePair{key.String(), strings.TrimSpace(value.String())})
		}
		return true
	})
	return out
}

func joinPairs(pairs []cookiePair) string {
	parts := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		parts = append(parts, pair.name+"="+pair.value)
	}
	return strings.Join(parts, "; ")
}
