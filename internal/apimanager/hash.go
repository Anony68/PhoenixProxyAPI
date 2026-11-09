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

func MaskKey(secret string) string {
	last4 := secret
	if len(secret) >= 4 {
		last4 = secret[len(secret)-4:]
	}
	return "phx_••••••••" + last4
}

func GenerateSecret() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "phx_" + hex.EncodeToString(buf), nil
}

func keyPrefixOf(secret string) string {
	if len(secret) <= 12 {
		return secret
	}
	return secret[:12]
}
