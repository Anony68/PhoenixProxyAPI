// Package cursor implements Cursor IDE authentication: the deep-control PKCE
// login (no IDE required), access-token import, and refresh via
// exchange_user_api_key. Ported from OmniRoute's cursorLogin.ts / cursor.ts.
package cursor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/auth/devin"
	coreauth "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	"github.com/MoeForge/moego/base64"
	"github.com/google/uuid"
)

const (
	// Provider is the provider key used for Cursor credentials.
	Provider = "cursor"
	// LoginURL is the standalone deep-control login page.
	LoginURL = "https://cursor.com/loginDeepControl"
	// PollURL returns tokens once the browser login completes (404 while pending).
	PollURL = "https://api2.cursor.sh/auth/poll"
	// RefreshURL exchanges a refresh token for a new access token.
	RefreshURL = "https://api2.cursor.sh/auth/exchange_user_api_key"
	// APIBaseURL is the Cursor API host used for server config discovery.
	APIBaseURL = "https://api2.cursor.sh"

	expirySkew  = 5 * time.Minute
	fallbackTTL = time.Hour
	importTTL   = 24 * time.Hour
)

// PollStatus values returned by PollOnce.
const (
	PollPending = "pending"
	PollOK      = "ok"
	PollError   = "error"
)

// ErrRefreshUnauthorized means Cursor rejected the refresh token; re-login is required.
var ErrRefreshUnauthorized = errors.New("cursor refresh token rejected, re-authentication required")

// LoginParams carries one deep-control login attempt. Verifier must stay server-side.
type LoginParams struct {
	Verifier string
	UUID     string
	LoginURL string
}

// NewLoginParams generates PKCE values and the browser login URL.
func NewLoginParams() (*LoginParams, error) {
	pkce, errPKCE := devin.GeneratePKCECodes()
	if errPKCE != nil {
		return nil, errPKCE
	}
	id := uuid.NewString()
	q := url.Values{}
	q.Set("challenge", pkce.CodeChallenge)
	q.Set("uuid", id)
	q.Set("mode", "login")
	q.Set("redirectTarget", "cli")
	return &LoginParams{Verifier: pkce.CodeVerifier, UUID: id, LoginURL: LoginURL + "?" + q.Encode()}, nil
}

// PollResult is the outcome of one auth/poll call.
type PollResult struct {
	Status       string
	AccessToken  string
	RefreshToken string
	HTTPStatus   int
	Message      string
}

// ParsePollResponse maps an auth/poll HTTP response to a PollResult.
func ParsePollResponse(status int, body []byte) PollResult {
	if status == http.StatusNotFound {
		return PollResult{Status: PollPending}
	}
	if status < 200 || status >= 300 {
		return PollResult{Status: PollError, HTTPStatus: status, Message: fmt.Sprintf("Cursor auth poll failed: %d", status)}
	}
	var data struct {
		AccessToken  string `json:"accessToken"`
		RefreshToken string `json:"refreshToken"`
	}
	if errDecode := json.Unmarshal(body, &data); errDecode != nil || data.AccessToken == "" || data.RefreshToken == "" {
		return PollResult{Status: PollError, HTTPStatus: status, Message: "Cursor auth response missing tokens"}
	}
	return PollResult{Status: PollOK, AccessToken: data.AccessToken, RefreshToken: data.RefreshToken}
}

// PollOnce performs a single auth/poll request.
func PollOnce(ctx context.Context, client *http.Client, uuidValue, verifier string) (PollResult, error) {
	endpoint := PollURL + "?uuid=" + url.QueryEscape(uuidValue) + "&verifier=" + url.QueryEscape(verifier)
	req, errReq := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if errReq != nil {
		return PollResult{}, errReq
	}
	resp, errDo := client.Do(req)
	if errDo != nil {
		return PollResult{}, errDo
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return ParsePollResponse(resp.StatusCode, body), nil
}

// WaitForLogin polls every interval until tokens arrive, an error occurs, or ctx ends.
func WaitForLogin(ctx context.Context, client *http.Client, params *LoginParams, interval time.Duration) (PollResult, error) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		res, errPoll := PollOnce(ctx, client, params.UUID, params.Verifier)
		if errPoll != nil && ctx.Err() != nil {
			return PollResult{}, ctx.Err()
		}
		// Transient network errors keep polling; only a definitive response ends the wait.
		if errPoll == nil && res.Status != PollPending {
			if res.Status == PollError {
				return res, errors.New(res.Message)
			}
			return res, nil
		}
		select {
		case <-ctx.Done():
			return PollResult{}, ctx.Err()
		case <-ticker.C:
		}
	}
}

// TokenData is the result of a refresh.
type TokenData struct {
	AccessToken  string
	RefreshToken string
	ExpiresAt    time.Time
}

// Refresh exchanges refreshToken for a new access token. Cursor may omit a new
// refresh token; the old one is kept then.
func Refresh(ctx context.Context, client *http.Client, refreshToken string) (*TokenData, error) {
	if strings.TrimSpace(refreshToken) == "" {
		return nil, ErrRefreshUnauthorized
	}
	req, errReq := http.NewRequestWithContext(ctx, http.MethodPost, RefreshURL, bytes.NewReader([]byte("{}")))
	if errReq != nil {
		return nil, errReq
	}
	req.Header.Set("Authorization", "Bearer "+refreshToken)
	req.Header.Set("Content-Type", "application/json")
	resp, errDo := client.Do(req)
	if errDo != nil {
		return nil, fmt.Errorf("cursor refresh request failed: %w", errDo)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, ErrRefreshUnauthorized
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("cursor refresh failed with status %d", resp.StatusCode)
	}
	var data struct {
		AccessToken  string `json:"accessToken"`
		RefreshToken string `json:"refreshToken"`
	}
	if errDecode := json.Unmarshal(body, &data); errDecode != nil || data.AccessToken == "" {
		return nil, errors.New("cursor refresh response missing access token")
	}
	next := data.RefreshToken
	if next == "" {
		next = refreshToken
	}
	return &TokenData{AccessToken: data.AccessToken, RefreshToken: next, ExpiresAt: TokenExpiry(data.AccessToken, time.Now())}, nil
}

// JWTClaims holds the identity fields Cursor puts in its access token.
type JWTClaims struct {
	Sub   string
	Email string
	Exp   int64
}

// DecodeJWT reads the unverified payload of a Cursor JWT. ok is false for non-JWT tokens.
func DecodeJWT(token string) (JWTClaims, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return JWTClaims{}, false
	}
	raw, errDecode := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if errDecode != nil {
		return JWTClaims{}, false
	}
	var payload map[string]any
	if errJSON := json.Unmarshal(raw, &payload); errJSON != nil {
		return JWTClaims{}, false
	}
	var claims JWTClaims
	switch v := payload["sub"].(type) {
	case string:
		claims.Sub = v
	case float64:
		claims.Sub = fmt.Sprintf("%.0f", v)
	}
	if v, okEmail := payload["email"].(string); okEmail && strings.Contains(v, "@") {
		claims.Email = strings.ToLower(v)
	}
	if v, okExp := payload["exp"].(float64); okExp {
		claims.Exp = int64(v)
	}
	return claims, true
}

// TokenExpiry returns JWT exp minus a 5 minute skew, or now+1h when unknown.
func TokenExpiry(token string, now time.Time) time.Time {
	if claims, ok := DecodeJWT(token); ok && claims.Exp > 0 {
		return time.Unix(claims.Exp, 0).Add(-expirySkew)
	}
	return now.Add(fallbackTTL)
}

// StripTokenPrefix removes the "userId::" prefix Cursor stores on some session tokens.
func StripTokenPrefix(token string) string {
	if idx := strings.Index(token, "::"); idx >= 0 {
		return token[idx+2:]
	}
	return token
}

var machineIDPattern = regexp.MustCompile(`(?i)^[a-f0-9]{32,}$`)

// ValidateImport checks a pasted access token and optional machine id.
func ValidateImport(accessToken, machineID string) error {
	if len(strings.TrimSpace(accessToken)) < 50 {
		return errors.New("invalid token format: token appears too short")
	}
	if machineID != "" && !machineIDPattern.MatchString(strings.ReplaceAll(machineID, "-", "")) {
		return errors.New("invalid machine id format: expected UUID or hex")
	}
	return nil
}

// Checksum builds the legacy x-cursor-checksum header value (Jyh cipher):
// 6 big-endian bytes of unix-millis/1e6, obfuscated with a rolling key and
// URL-safe base64 without padding, followed by the machine id.
// agent.v1 AgentService/Run does not require it; kept for the aiserver API.
func Checksum(machineID string, now time.Time) string {
	// Cursor computes this in JavaScript, where >> works on int32 and masks the
	// shift count to 5 bits (>>40 is >>8, >>32 is >>0). Reproduce that exactly.
	ts := int32(now.UnixMilli() / 1_000_000)
	b := make([]byte, 0, 6)
	for _, shift := range []uint{40, 32, 24, 16, 8, 0} {
		b = append(b, byte(ts>>(shift%32)))
	}
	key := byte(165)
	for i := range b {
		b[i] = (b[i] ^ key) + byte(i)
		key = b[i]
	}
	return base64.RawURLEncoding.EncodeToString(b) + machineID
}

// RecordInput is the data needed to build a Cursor auth record.
type RecordInput struct {
	AccessToken  string
	RefreshToken string
	MachineID    string
	Email        string
	// AuthMethod is "deep_control" or "imported".
	AuthMethod string
	Now        time.Time
}

var fileNameSanitizer = regexp.MustCompile(`[^a-zA-Z0-9@._-]`)

// CreateAuthRecord builds the auth record persisted as cursor-<identity>.json.
func CreateAuthRecord(in RecordInput) (*coreauth.Auth, error) {
	access := strings.TrimSpace(in.AccessToken)
	if access == "" {
		return nil, errors.New("cursor access token is required")
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	claims, _ := DecodeJWT(StripTokenPrefix(access))
	email := strings.TrimSpace(in.Email)
	if email == "" {
		email = claims.Email
	}
	identity := email
	if identity == "" {
		identity = claims.Sub
	}
	if identity == "" {
		sum := sha256.Sum256([]byte(access))
		identity = fmt.Sprintf("user-%x", sum[:8])
	}
	fileID := fileNameSanitizer.ReplaceAllString(identity, "_")
	if len(fileID) > 160 {
		sum := sha256.Sum256([]byte(identity))
		fileID = fmt.Sprintf("user-%x", sum[:8])
	}
	expiry := TokenExpiry(StripTokenPrefix(access), now)
	if in.RefreshToken == "" && claims.Exp == 0 {
		expiry = now.Add(importTTL)
	}
	fileName := fmt.Sprintf("cursor-%s.json", fileID)
	metadata := map[string]any{
		"type":         Provider,
		"access_token": access,
		"expired":      expiry.UTC().Format(time.RFC3339),
		"auth_method":  in.AuthMethod,
		"last_refresh": now.UTC().Format(time.RFC3339),
	}
	if in.RefreshToken != "" {
		metadata["refresh_token"] = strings.TrimSpace(in.RefreshToken)
	}
	if in.MachineID != "" {
		metadata["machine_id"] = in.MachineID
	}
	if email != "" {
		metadata["email"] = email
	}
	if claims.Sub != "" {
		metadata["account_id"] = claims.Sub
	}
	label := "Cursor"
	if email != "" {
		label = fmt.Sprintf("Cursor (%s)", email)
	}
	return &coreauth.Auth{
		ID:       fileName,
		Provider: Provider,
		FileName: fileName,
		Label:    label,
		Status:   coreauth.StatusActive,
		Metadata: metadata,
	}, nil
}
