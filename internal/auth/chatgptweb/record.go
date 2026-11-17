package chatgptweb

import (
	"fmt"
	"strings"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/ojson"
	"github.com/google/uuid"
)

const (
	Provider = "chatgpt-web"

	MethodAccess    = "access"
	MethodRefresh   = "refresh"
	MethodSession   = "session"
	MethodBrowser   = "browser"
	MethodAnonymous = "anonymous"
)

const accessOnlyTTL = 24 * time.Hour

// RecordInput is the credential material used to build one auth record.
type RecordInput struct {
	AccessToken   string
	RefreshToken  string
	SessionToken  string
	DeviceID      string
	TeamAccountID string
	Email         string
	PlanType      string
	AuthMethod    string
	ProxyURL      string
	ExpiresAt     time.Time
	Now           time.Time
}

// Credential is the durable token set stored on an auth.
type Credential struct {
	AccessToken   string
	RefreshToken  string
	SessionToken  string
	DeviceID      string
	AccountID     string
	TeamAccountID string
	Email         string
	PlanType      string
	AuthMethod    string
	ExpiresAt     time.Time
}

// CreateAuthRecord builds a chatgpt-web auth from imported or renewed credentials.
func CreateAuthRecord(in RecordInput) (*auth.Auth, error) {
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	method := strings.TrimSpace(in.AuthMethod)
	if method == "" {
		return nil, fmt.Errorf("chatgpt-web: auth method required")
	}
	access := strings.TrimSpace(in.AccessToken)
	deviceID := strings.TrimSpace(in.DeviceID)
	if method == MethodAnonymous {
		if access != "" {
			return nil, fmt.Errorf("chatgpt-web: anonymous record must not include an access token")
		}
		if _, err := uuid.Parse(deviceID); err != nil {
			return nil, fmt.Errorf("chatgpt-web: anonymous device id must be a uuid")
		}
	} else if access == "" && method != MethodRefresh && method != MethodSession {
		return nil, fmt.Errorf("chatgpt-web: access token required")
	}

	cred := Credential{
		AccessToken:   access,
		RefreshToken:  strings.TrimSpace(in.RefreshToken),
		SessionToken:  strings.TrimSpace(in.SessionToken),
		DeviceID:      deviceID,
		TeamAccountID: strings.TrimSpace(in.TeamAccountID),
		Email:         strings.TrimSpace(in.Email),
		PlanType:      strings.TrimSpace(in.PlanType),
		AuthMethod:    method,
		ExpiresAt:     in.ExpiresAt.UTC(),
	}
	if access != "" {
		if claims, err := parseJWTClaims(access); err == nil {
			if cred.AccountID == "" {
				cred.AccountID = nestedString(claims, "https://api.openai.com/auth", "chatgpt_account_id")
			}
			if cred.Email == "" {
				cred.Email = nestedString(claims, "https://api.openai.com/profile", "email")
			}
			if cred.PlanType == "" {
				cred.PlanType = objectString(claims, "chatgpt_plan_type")
			}
			if cred.PlanType == "" {
				cred.PlanType = nestedString(claims, "https://api.openai.com/auth", "chatgpt_plan_type")
			}
			if cred.ExpiresAt.IsZero() {
				if exp := objectInt(claims, "exp"); exp > 0 {
					cred.ExpiresAt = time.Unix(exp, 0).UTC()
				}
			}
		}
	}
	if method == MethodAccess && cred.ExpiresAt.IsZero() {
		cred.ExpiresAt = now.UTC().Add(accessOnlyTTL)
	}
	if cred.DeviceID == "" {
		cred.DeviceID = uuid.NewString()
	}
	if method != MethodAnonymous && cred.PlanType == "" {
		cred.PlanType = "unknown"
	}

	id := cred.AccountID
	if id == "" {
		id = cred.DeviceID
	}
	metadata := credentialMetadata(cred, now)
	metadata["credential_version"] = int64(1)
	if proxy := strings.TrimSpace(in.ProxyURL); proxy != "" {
		metadata["proxy_url"] = proxy
	}
	storage := &TokenStorage{}
	storage.SetMetadata(metadata)
	record := &auth.Auth{
		ID:       Provider + "-" + id + ".json",
		Provider: Provider,
		FileName: Provider + "-" + id + ".json",
		Label:    cred.Email,
		Status:   auth.StatusActive,
		Metadata: metadata,
		Storage:  storage,
		Attributes: map[string]string{
			"email": cred.Email,
		},
	}
	if proxy := strings.TrimSpace(in.ProxyURL); proxy != "" {
		record.ProxyURL = proxy
	}
	return record, nil
}

// NormalizeAuthRecord assigns and, when file-backed, persists a stable device identity.
func NormalizeAuthRecord(record *auth.Auth, now time.Time) (bool, error) {
	if record == nil {
		return false, fmt.Errorf("chatgpt-web: auth is nil")
	}
	deviceID := metaString(record.Metadata, "device_id")
	if _, err := uuid.Parse(deviceID); err == nil {
		return false, nil
	}
	if record.Metadata == nil {
		record.Metadata = make(map[string]any)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	record.Metadata["device_id"] = uuid.NewString()
	record.Metadata["credential_version"] = metaInt64(record.Metadata, "credential_version") + 1
	record.Metadata["last_refresh"] = now.UTC().Format(time.RFC3339Nano)
	storage, ok := record.Storage.(*TokenStorage)
	if !ok || storage == nil {
		storage = &TokenStorage{}
		record.Storage = storage
	}
	storage.SetMetadata(record.Metadata)
	if record.Attributes != nil {
		if path := strings.TrimSpace(record.Attributes[auth.AttributePath]); path != "" {
			if err := storage.SaveTokenToFile(path); err != nil {
				return false, err
			}
		}
	}
	return true, nil
}

// CredentialFromAuth reads durable credentials from auth metadata.
func CredentialFromAuth(record *auth.Auth) (Credential, error) {
	if record == nil {
		return Credential{}, fmt.Errorf("chatgpt-web: auth is nil")
	}
	if _, err := NormalizeAuthRecord(record, time.Now().UTC()); err != nil {
		return Credential{}, err
	}
	meta := record.Metadata
	cred := Credential{
		AccessToken:   metaString(meta, "access_token"),
		RefreshToken:  metaString(meta, "refresh_token"),
		SessionToken:  metaString(meta, "session_token"),
		DeviceID:      metaString(meta, "device_id"),
		AccountID:     metaString(meta, "account_id"),
		TeamAccountID: metaString(meta, "team_account_id"),
		Email:         metaString(meta, "email"),
		PlanType:      metaString(meta, "plan_type"),
		AuthMethod:    metaString(meta, "auth_method"),
	}
	if raw := metaString(meta, "expired"); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return Credential{}, fmt.Errorf("chatgpt-web: parse expiry: %w", err)
		}
		cred.ExpiresAt = parsed.UTC()
	}
	return cred, nil
}

// ApplyCredential writes a renewed credential back onto the auth and its storage.
func ApplyCredential(record *auth.Auth, cred Credential, now time.Time) error {
	if record == nil {
		return fmt.Errorf("chatgpt-web: auth is nil")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if record.Metadata == nil {
		record.Metadata = map[string]any{}
	}
	for key, value := range credentialMetadata(cred, now) {
		record.Metadata[key] = value
	}
	record.Metadata["credential_version"] = metaInt64(record.Metadata, "credential_version") + 1
	storage, ok := record.Storage.(*TokenStorage)
	if !ok || storage == nil {
		storage = &TokenStorage{}
		record.Storage = storage
	}
	storage.SetMetadata(record.Metadata)
	record.Provider = Provider
	record.UpdatedAt = now.UTC()
	record.LastRefreshedAt = now.UTC()
	return nil
}

func credentialMetadata(cred Credential, now time.Time) map[string]any {
	meta := map[string]any{
		"type":         Provider,
		"auth_method":  cred.AuthMethod,
		"device_id":    cred.DeviceID,
		"last_refresh": now.UTC().Format(time.RFC3339Nano),
		// The auth manager's scheduler renews on this cadence; see renewOnce for what runs.
		"refresh_interval_seconds": int(sessionRefreshInterval / time.Second),
	}
	put := func(key, value string) {
		if strings.TrimSpace(value) != "" {
			meta[key] = value
		}
	}
	put("access_token", cred.AccessToken)
	put("refresh_token", cred.RefreshToken)
	put("session_token", cred.SessionToken)
	put("account_id", cred.AccountID)
	put("team_account_id", cred.TeamAccountID)
	put("email", cred.Email)
	put("plan_type", cred.PlanType)
	if !cred.ExpiresAt.IsZero() {
		meta["expired"] = cred.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return meta
}

func metaString(meta map[string]any, key string) string {
	if meta == nil {
		return ""
	}
	value, _ := meta[key].(string)
	return strings.TrimSpace(value)
}

func parseJWTClaims(token string) (*ojson.Doc, error) {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return nil, fmt.Errorf("chatgpt-web: invalid jwt")
	}
	payload := parts[1]
	decoded, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		if pad := len(payload) % 4; pad != 0 {
			payload += strings.Repeat("=", 4-pad)
		}
		decoded, err = base64.StdEncoding.DecodeString(payload)
		if err != nil {
			return nil, fmt.Errorf("chatgpt-web: decode jwt: %w", err)
		}
	}
	if len(decoded) == 0 || decoded[0] != '{' {
		return nil, fmt.Errorf("chatgpt-web: jwt claims are not an object")
	}
	// Wrap so callers can iterate the object. Doc.Get("") is not the root object.
	return ojson.NewDocString(`{"claims":` + string(decoded) + `}`), nil
}

// objectString reads one top-level string. Keys are matched literally because ojson paths treat '.' as a separator.
func objectString(doc *ojson.Doc, key string) string {
	if doc == nil {
		return ""
	}
	var found string
	doc.Get("claims").ForEach(func(k, v ojson.Result) bool {
		if k.String() == key && v.Type == ojson.String {
			found = strings.TrimSpace(v.String())
			return false
		}
		return true
	})
	return found
}

func objectInt(doc *ojson.Doc, key string) int64 {
	if doc == nil {
		return 0
	}
	var found int64
	doc.Get("claims").ForEach(func(k, v ojson.Result) bool {
		if k.String() == key && v.Type == ojson.Number {
			found = v.Int()
			return false
		}
		return true
	})
	return found
}

func nestedString(doc *ojson.Doc, objectKey, field string) string {
	if doc == nil {
		return ""
	}
	var raw string
	doc.Get("claims").ForEach(func(k, v ojson.Result) bool {
		if k.String() == objectKey && v.IsObject() {
			raw = v.Raw
			return false
		}
		return true
	})
	if raw == "" {
		return ""
	}
	child := ojson.NewDocString(`{"claims":` + raw + `}`)
	var found string
	child.Get("claims").ForEach(func(k, v ojson.Result) bool {
		if k.String() == field && v.Type == ojson.String {
			found = strings.TrimSpace(v.String())
			return false
		}
		return true
	})
	return found
}
