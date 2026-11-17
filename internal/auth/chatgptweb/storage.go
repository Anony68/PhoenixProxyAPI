package chatgptweb

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Anony68/PhoenixProxyAPI/internal/auth/codex"
	"github.com/Anony68/PhoenixProxyAPI/internal/misc"
	"github.com/MoeForge/moego/ojson"
	log "github.com/sirupsen/logrus"
)

// TokenStorage persists chatgpt-web credentials in a PhoenixProxy auth file.
type TokenStorage struct {
	Type              string `json:"type"`
	AuthMethod        string `json:"auth_method,omitempty"`
	AccessToken       string `json:"access_token,omitempty"`
	RefreshToken      string `json:"refresh_token,omitempty"`
	SessionToken      string `json:"session_token,omitempty"`
	DeviceID          string `json:"device_id,omitempty"`
	AccountID         string `json:"account_id,omitempty"`
	TeamAccountID     string `json:"team_account_id,omitempty"`
	Email             string `json:"email,omitempty"`
	PlanType          string `json:"plan_type,omitempty"`
	Expire            string `json:"expired,omitempty"`
	LastRefresh       string `json:"last_refresh,omitempty"`
	CredentialVersion int64  `json:"credential_version,omitempty"`

	Metadata map[string]any `json:"-"`
}

// SetMetadata lets the token store merge status fields before saving.
func (ts *TokenStorage) SetMetadata(meta map[string]any) {
	ts.Metadata = meta
	if meta == nil {
		return
	}
	ts.Type = Provider
	ts.AuthMethod = metaString(meta, "auth_method")
	ts.AccessToken = metaString(meta, "access_token")
	ts.RefreshToken = metaString(meta, "refresh_token")
	ts.SessionToken = metaString(meta, "session_token")
	ts.DeviceID = metaString(meta, "device_id")
	ts.AccountID = metaString(meta, "account_id")
	ts.TeamAccountID = metaString(meta, "team_account_id")
	ts.Email = metaString(meta, "email")
	ts.PlanType = metaString(meta, "plan_type")
	ts.Expire = metaString(meta, "expired")
	ts.LastRefresh = metaString(meta, "last_refresh")
	ts.CredentialVersion = metaInt64(meta, "credential_version")
}

// SaveTokenToFile writes credentials atomically and refuses to replace a newer disk record.
func (ts *TokenStorage) SaveTokenToFile(authFilePath string) error {
	misc.LogSavingCredentials(authFilePath)
	if ts.Type == "" {
		ts.Type = Provider
	}
	return codex.WithFileLock(authFilePath, func() error {
		if err := keepNewerDiskCredential(authFilePath, ts); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(authFilePath), 0o700); err != nil {
			return fmt.Errorf("chatgpt-web token storage: create directory: %w", err)
		}
		data, errMerge := misc.MergeMetadata(ts, ts.Metadata)
		if errMerge != nil {
			return fmt.Errorf("chatgpt-web token storage: merge metadata: %w", errMerge)
		}
		if err := codex.WriteJSONFileAtomic(authFilePath, data); err != nil {
			return fmt.Errorf("chatgpt-web token storage: write token file: %w", err)
		}
		return nil
	})
}

func keepNewerDiskCredential(authFilePath string, incoming *TokenStorage) error {
	raw, err := os.ReadFile(authFilePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("chatgpt-web token storage: read existing: %w", err)
	}
	if len(raw) == 0 {
		return nil
	}
	existingRefresh := parseTime(existingString(raw, "last_refresh"))
	incomingRefresh := parseTime(incoming.LastRefresh)
	diskMetadata := mapFromRaw(raw)
	existingVersion := metaInt64(diskMetadata, "credential_version")
	incomingVersion := incoming.CredentialVersion
	stale := incomingVersion < existingVersion
	if !existingRefresh.IsZero() && incomingRefresh.Before(existingRefresh) {
		stale = true
	}
	if !existingRefresh.IsZero() && incomingRefresh.Equal(existingRefresh) && incomingVersion <= existingVersion && credentialFingerprint(diskMetadata) != credentialFingerprint(incoming.Metadata) {
		// Equal-time writers cannot prove freshness. Only a newer credential
		// version may replace the already-persisted generation.
		stale = true
	}
	if !stale {
		return nil
	}
	log.WithField("auth_file", filepath.Base(authFilePath)).Info("chatgpt-web: kept newer on-disk credential")
	merged := incoming.Metadata
	if merged == nil {
		merged = make(map[string]any)
	}
	for _, key := range credentialMetadataKeys {
		if value, ok := diskMetadata[key]; ok {
			merged[key] = value
		} else {
			delete(merged, key)
		}
	}
	incoming.SetMetadata(merged)
	return nil
}

func existingString(raw []byte, path string) string {
	return ojson.NewDoc(raw).Get(path).String()
}

func mapFromRaw(raw []byte) map[string]any {
	out := map[string]any{}
	if len(raw) == 0 {
		return out
	}
	// ojson.Doc.Get("") is not the root object; wrap like record.go JWT claims.
	doc := ojson.NewDocString(`{"root":` + string(raw) + `}`)
	doc.Get("root").ForEach(func(key, value ojson.Result) bool {
		name := key.String()
		if name == "" {
			return true
		}
		switch value.Type {
		case ojson.String:
			out[name] = value.String()
		case ojson.True:
			out[name] = true
		case ojson.False:
			out[name] = false
		case ojson.Number:
			out[name] = value.String()
		default:
			out[name] = value.Raw
		}
		return true
	})
	return out
}

var credentialMetadataKeys = []string{
	"auth_method", "access_token", "refresh_token", "session_token", "device_id",
	"account_id", "team_account_id", "email", "plan_type", "expired", "last_refresh", "credential_version",
}

func credentialFingerprint(metadata map[string]any) string {
	parts := make([]string, 0, len(credentialMetadataKeys))
	for _, key := range credentialMetadataKeys {
		if key == "last_refresh" || key == "credential_version" {
			continue
		}
		parts = append(parts, metaString(metadata, key))
	}
	return strings.Join(parts, "\x00")
}

func metaInt64(meta map[string]any, key string) int64 {
	if meta == nil {
		return 0
	}
	switch value := meta[key].(type) {
	case int:
		return int64(value)
	case int64:
		return value
	case float64:
		return int64(value)
	case string:
		parsed, _ := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		return parsed
	default:
		return 0
	}
}

func parseTime(value string) time.Time {
	if value == "" {
		return time.Time{}
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}
	}
	return parsed.UTC()
}
