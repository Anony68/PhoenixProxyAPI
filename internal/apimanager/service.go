package apimanager

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

type Encryptor interface {
	Encrypt([]byte) ([]byte, error)
	Decrypt([]byte) ([]byte, error)
}

type nopEncryptor struct{}

func (nopEncryptor) Encrypt(b []byte) ([]byte, error) { return append([]byte(nil), b...), nil }
func (nopEncryptor) Decrypt(b []byte) ([]byte, error) { return append([]byte(nil), b...), nil }

type Service struct {
	store Store
	enc   Encryptor
}

func NewService(store Store, enc Encryptor) *Service {
	if enc == nil {
		enc = nopEncryptor{}
	}
	return &Service{store: store, enc: enc}
}

func (s *Service) DB() *sql.DB {
	if s == nil {
		return nil
	}
	if dbProvider, ok := s.store.(interface{ DB() *sql.DB }); ok {
		return dbProvider.DB()
	}
	return nil
}

func (s *Service) Create(ctx context.Context, in CreateInput) (Key, string, error) {
	secret, err := GenerateSecret()
	if err != nil {
		return Key{}, "", fmt.Errorf("generate secret: %w", err)
	}
	now := time.Now().UTC()
	mode := in.ModelAccessMode
	if mode == "" {
		mode = "all"
	}
	scope := in.CatalogScope
	if scope == "" {
		scope = "all"
	}
	k := Key{
		ID:                   uuid.NewString(),
		Name:                 in.Name,
		KeyPrefix:            keyPrefixOf(secret),
		ModelAccessMode:      mode,
		AllowedModels:        in.AllowedModels,
		BlockedModels:        in.BlockedModels,
		AllowedCombos:        in.AllowedCombos,
		CatalogScope:         scope,
		AllowedEndpoints:     in.AllowedEndpoints,
		Scopes:               in.Scopes,
		MaxRequestsPerMinute: in.MaxRequestsPerMinute,
		MaxRequestsPerDay:    in.MaxRequestsPerDay,
		DailyUsageLimitUSD:   in.DailyUsageLimitUSD,
		WeeklyUsageLimitUSD:  in.WeeklyUsageLimitUSD,
		UsageLimitEnabled:    in.UsageLimitEnabled,
		MaxDevices:           in.MaxDevices,
		IPAllowlist:          in.IPAllowlist,
		AccessSchedule:       in.AccessSchedule,
		ExpiresAt:            in.ExpiresAt,
		IsActive:             true,
		CreatedAt:            now,
		UpdatedAt:            now,
	}
	enc, err := s.enc.Encrypt([]byte(secret))
	if err != nil {
		return Key{}, "", fmt.Errorf("encrypt secret: %w", err)
	}
	if err := s.store.Create(ctx, k, HashKey(secret), enc); err != nil {
		return Key{}, "", err
	}
	return k, secret, nil
}

// ErrSecretUnavailable reports a key whose secret was never stored, so it cannot be copied.
var ErrSecretUnavailable = errors.New("api key secret not stored")

// Secret returns the full key so the management UI can copy it again.
func (s *Service) Secret(ctx context.Context, id string) (string, error) {
	enc, err := s.store.GetSecret(ctx, id)
	if err != nil {
		return "", err
	}
	if len(enc) == 0 {
		return "", ErrSecretUnavailable
	}
	plain, err := s.enc.Decrypt(enc)
	if err != nil {
		return "", fmt.Errorf("decrypt secret: %w", err)
	}
	return string(plain), nil
}

func (s *Service) FindBySecret(ctx context.Context, secret string) (Key, error) {
	k, err := s.store.FindByHash(ctx, HashKey(secret))
	if err != nil {
		return Key{}, err
	}
	if err := checkAuthz(k); err != nil {
		return Key{}, err
	}
	return k, nil
}

func (s *Service) Revoke(ctx context.Context, id string) error {
	return s.store.Revoke(ctx, id)
}

func (s *Service) List(ctx context.Context) ([]Key, error) {
	return s.store.List(ctx)
}

func (s *Service) Get(ctx context.Context, id string) (Key, error) {
	return s.store.Get(ctx, id)
}

func (s *Service) Regenerate(ctx context.Context, id string) (Key, string, error) {
	if _, err := s.store.Get(ctx, id); err != nil {
		return Key{}, "", err
	}
	secret, err := GenerateSecret()
	if err != nil {
		return Key{}, "", fmt.Errorf("generate secret: %w", err)
	}
	enc, err := s.enc.Encrypt([]byte(secret))
	if err != nil {
		return Key{}, "", fmt.Errorf("encrypt secret: %w", err)
	}
	if err := s.store.SetSecret(ctx, id, HashKey(secret), keyPrefixOf(secret), enc); err != nil {
		return Key{}, "", err
	}
	k, err := s.store.Get(ctx, id)
	if err != nil {
		return Key{}, "", err
	}
	return k, secret, nil
}

func (s *Service) Import(ctx context.Context, name, secret string) (Key, error) {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return Key{}, fmt.Errorf("empty secret")
	}
	hash := HashKey(secret)
	if existing, err := s.store.FindByHash(ctx, hash); err == nil {
		return existing, nil
	} else if !errors.Is(err, ErrNotFound) {
		return Key{}, err
	}
	now := time.Now().UTC()
	k := Key{
		ID:              uuid.NewString(),
		Name:            name,
		KeyPrefix:       keyPrefixOf(secret),
		ModelAccessMode: "all",
		CatalogScope:    "all",
		IsActive:        true,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	enc, err := s.enc.Encrypt([]byte(secret))
	if err != nil {
		return Key{}, fmt.Errorf("encrypt secret: %w", err)
	}
	if err := s.store.Create(ctx, k, hash, enc); err != nil {
		return Key{}, err
	}
	return k, nil
}

func (s *Service) Count(ctx context.Context) (int, error) {
	return s.store.Count(ctx)
}

func (s *Service) Update(ctx context.Context, k Key) error {
	k.UpdatedAt = time.Now().UTC()
	return s.store.Update(ctx, k)
}

func checkAuthz(k Key) error {
	if k.RevokedAt != nil {
		return ErrRevoked
	}
	if k.IsBanned {
		return ErrBanned
	}
	if !k.IsActive {
		return ErrInactive
	}
	return nil
}
