package apimanager

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
)

const keyHashSaltPrefix = "phxkey:v1\x00"

func HashKey(secret string) string {
	sum := sha256.Sum256([]byte(keyHashSaltPrefix + secret))
	return hex.EncodeToString(sum[:])
}

// MaskKey shows the start of a key from its stored prefix (sk- keys and older phx_ keys alike);
// only the first 12 characters are stored, so the tail cannot be shown.
func MaskKey(keyPrefix string) string {
	visible := keyPrefix
	if len(visible) > 8 {
		visible = visible[:8]
	}
	return visible + "••••••••"
}

func GenerateSecret() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	// sk- matches the OpenAI-style keys clients expect (and the keys imported from OmniRoute).
	return "sk-" + hex.EncodeToString(buf), nil
}

func keyPrefixOf(secret string) string {
	if len(secret) <= 12 {
		return secret
	}
	return secret[:12]
}
