package apimanager

import (
	"context"
	"errors"
)

var (
	ErrNotFound = errors.New("api key not found")
	ErrInactive = errors.New("api key inactive")
	ErrRevoked  = errors.New("api key revoked")
	ErrBanned   = errors.New("api key banned")
)

type Store interface {
	Create(ctx context.Context, k Key, keyHash string, secretEnc []byte) error
	Get(ctx context.Context, id string) (Key, error)
	List(ctx context.Context) ([]Key, error)
	Update(ctx context.Context, k Key) error
	Revoke(ctx context.Context, id string) error
	FindByHash(ctx context.Context, keyHash string) (Key, error)
	SetSecret(ctx context.Context, id, keyHash, keyPrefix string, secretEnc []byte) error
	// GetSecret returns the stored (encrypted) secret; nil when the key predates secret storage.
	GetSecret(ctx context.Context, id string) ([]byte, error)
	Count(ctx context.Context) (int, error)
}
