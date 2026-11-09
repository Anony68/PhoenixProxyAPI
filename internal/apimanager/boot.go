package apimanager

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Anony68/PhoenixProxyAPI/internal/store/postgres"
	sqlitestore "github.com/Anony68/PhoenixProxyAPI/internal/store/sqlite"
)

type OpenOptions struct {
	AuthDir  string
	YAMLKeys []string
	Driver   string
	DSN      string
}

func OpenDefault(ctx context.Context, authDir string, yamlKeys []string) (*Service, error) {
	return Open(ctx, OpenOptions{AuthDir: authDir, YAMLKeys: yamlKeys})
}

func Open(ctx context.Context, opt OpenOptions) (*Service, error) {
	driver := strings.ToLower(strings.TrimSpace(opt.Driver))
	dsn := strings.TrimSpace(opt.DSN)
	if v := strings.TrimSpace(os.Getenv("PHOENIX_PROXY_API_MANAGER_DRIVER")); v != "" {
		driver = strings.ToLower(v)
	}
	if v := strings.TrimSpace(os.Getenv("PHOENIX_PROXY_API_MANAGER_DSN")); v != "" {
		dsn = v
	}
	if driver == "" {
		driver = "sqlite"
	}

	var (
		db  *sql.DB
		err error
	)
	switch driver {
	case "sqlite":
		if strings.TrimSpace(opt.AuthDir) == "" {
			return nil, fmt.Errorf("auth dir required")
		}
		dbPath := filepath.Join(opt.AuthDir, "api-manager.db")
		db, err = sqlitestore.Open(dbPath)
		if err != nil {
			return nil, fmt.Errorf("open api-manager db: %w", err)
		}
		if err := sqlitestore.Migrate(ctx, db); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("migrate api-manager db: %w", err)
		}
	case "postgres", "postgresql", "pgx":
		db, err = postgres.Open(dsn)
		if err != nil {
			return nil, fmt.Errorf("open api-manager postgres: %w", err)
		}
		if err := postgres.Migrate(ctx, db); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("migrate api-manager postgres: %w", err)
		}
	default:
		return nil, fmt.Errorf("unsupported api-manager driver %q", driver)
	}

	svc := NewService(NewStore(db), nil)
	if _, err := BootstrapFromYAML(ctx, svc, opt.YAMLKeys); err != nil {
		_ = db.Close()
		return nil, err
	}
	return svc, nil
}

func BootstrapFromYAML(ctx context.Context, svc *Service, yamlKeys []string) (int, error) {
	if svc == nil {
		return 0, nil
	}
	n, err := svc.Count(ctx)
	if err != nil {
		return 0, err
	}
	if n > 0 || len(yamlKeys) == 0 {
		return 0, nil
	}
	imported := 0
	for i, secret := range yamlKeys {
		secret = strings.TrimSpace(secret)
		if secret == "" {
			continue
		}
		name := fmt.Sprintf("yaml-bootstrap-%d", i+1)
		if _, err := svc.Import(ctx, name, secret); err != nil {
			return imported, fmt.Errorf("import %s: %w", name, err)
		}
		imported++
	}
	return imported, nil
}
