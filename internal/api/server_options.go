package api

import (
	"context"
	"path/filepath"
	"time"

	apimanageraccess "github.com/Anony68/PhoenixProxyAPI/internal/access/apimanager_access"
	"github.com/Anony68/PhoenixProxyAPI/internal/apimanager"
	"github.com/Anony68/PhoenixProxyAPI/internal/combo"
	"github.com/Anony68/PhoenixProxyAPI/internal/config"
	"github.com/Anony68/PhoenixProxyAPI/internal/logging"
	"github.com/Anony68/PhoenixProxyAPI/internal/pluginhost"
	"github.com/Anony68/PhoenixProxyAPI/internal/usage"
	sdkaccess "github.com/Anony68/PhoenixProxyAPI/sdk/access"
	"github.com/Anony68/PhoenixProxyAPI/sdk/api/handlers"
	"github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/auth"
	coreusage "github.com/Anony68/PhoenixProxyAPI/sdk/cliproxy/usage"
	"github.com/gin-gonic/gin"
)

type serverOptionConfig struct {
	extraMiddleware       []gin.HandlerFunc
	engineConfigurator    func(*gin.Engine)
	routerConfigurator    func(*gin.Engine, *handlers.BaseAPIHandler, *config.Config)
	requestLoggerFactory  func(*config.Config, string) logging.RequestLogger
	localPassword         string
	keepAliveEnabled      bool
	keepAliveTimeout      time.Duration
	keepAliveOnTimeout    func()
	postAuthHook          auth.PostAuthHook
	postAuthPersistHook   auth.PostAuthHook
	pluginHost            *pluginhost.Host
	configReloadHook      func(context.Context, *config.Config)
	exampleAPIKeySafeMode bool
	apiManager            *apimanager.Service
	apiManagerUsage       *usage.Recorder
	comboService          *combo.Service
}

// ServerOption customises HTTP server construction.
type ServerOption func(*serverOptionConfig)

func defaultRequestLoggerFactory(cfg *config.Config, configPath string) logging.RequestLogger {
	configDir := filepath.Dir(configPath)
	logsDir := logging.ResolveLogDirectory(cfg)
	logger := logging.NewFileRequestLogger(cfg.RequestLog, logsDir, configDir, cfg.ErrorLogsMaxFiles)
	logger.SetHomeEnabled(cfg != nil && cfg.Home.Enabled)
	return logger
}

func effectiveSDKConfig(cfg *config.Config) *config.SDKConfig {
	if cfg == nil {
		return nil
	}
	sdkCfg := cfg.SDKConfig
	sdkCfg.CodexOrphanDelegationCompatibility = cfg.Codex.OrphanDelegationCompatibility
	sdkCfg.CodexResponseSteering = cfg.Codex.ResponseSteering
	if cfg.CommercialMode {
		sdkCfg.RequestLog = false
	}
	return &sdkCfg
}

// WithMiddleware appends additional Gin middleware during server construction.
func WithMiddleware(mw ...gin.HandlerFunc) ServerOption {
	return func(cfg *serverOptionConfig) {
		cfg.extraMiddleware = append(cfg.extraMiddleware, mw...)
	}
}

// WithEngineConfigurator allows callers to mutate the Gin engine prior to middleware setup.
func WithEngineConfigurator(fn func(*gin.Engine)) ServerOption {
	return func(cfg *serverOptionConfig) {
		cfg.engineConfigurator = fn
	}
}

// WithRouterConfigurator appends a callback after default routes are registered.
func WithRouterConfigurator(fn func(*gin.Engine, *handlers.BaseAPIHandler, *config.Config)) ServerOption {
	return func(cfg *serverOptionConfig) {
		cfg.routerConfigurator = fn
	}
}

// WithLocalManagementPassword stores a runtime-only management password accepted for localhost requests.
func WithLocalManagementPassword(password string) ServerOption {
	return func(cfg *serverOptionConfig) {
		cfg.localPassword = password
	}
}

// WithKeepAliveEndpoint enables a keep-alive endpoint with the provided timeout and callback.
func WithKeepAliveEndpoint(timeout time.Duration, onTimeout func()) ServerOption {
	return func(cfg *serverOptionConfig) {
		if timeout <= 0 || onTimeout == nil {
			return
		}
		cfg.keepAliveEnabled = true
		cfg.keepAliveTimeout = timeout
		cfg.keepAliveOnTimeout = onTimeout
	}
}

// WithRequestLoggerFactory customises request logger creation.
func WithRequestLoggerFactory(factory func(*config.Config, string) logging.RequestLogger) ServerOption {
	return func(cfg *serverOptionConfig) {
		cfg.requestLoggerFactory = factory
	}
}

// WithPostAuthHook registers a hook to be called after auth record creation.
func WithPostAuthHook(hook auth.PostAuthHook) ServerOption {
	return func(cfg *serverOptionConfig) {
		cfg.postAuthHook = hook
	}
}

// WithPostAuthPersistHook registers a hook to be called after auth persistence.
func WithPostAuthPersistHook(hook auth.PostAuthHook) ServerOption {
	return func(cfg *serverOptionConfig) {
		cfg.postAuthPersistHook = hook
	}
}

// WithPluginHost registers dynamic plugin HTTP adapters with the server.
func WithPluginHost(host *pluginhost.Host) ServerOption {
	return func(cfg *serverOptionConfig) {
		cfg.pluginHost = host
	}
}

// WithConfigReloadHook registers a callback used after management saves config changes.
func WithConfigReloadHook(hook func(context.Context, *config.Config)) ServerOption {
	return func(cfg *serverOptionConfig) {
		cfg.configReloadHook = hook
	}
}

// WithExampleAPIKeySafeMode blocks proxy API endpoints while template API keys remain configured.
func WithExampleAPIKeySafeMode() ServerOption {
	return func(cfg *serverOptionConfig) {
		cfg.exampleAPIKeySafeMode = true
	}
}

// WithAPIManagerService attaches the API Manager service for management CRUD and request auth.
func WithAPIManagerService(svc *apimanager.Service) ServerOption {
	return func(cfg *serverOptionConfig) {
		cfg.apiManager = svc
		if svc == nil {
			apimanageraccess.Register(nil)
			apimanageraccess.SetQuota(nil)
			sdkaccess.ClearExclusiveProvider()
			combo.Register(nil)
			cfg.comboService = nil
			return
		}
		apimanageraccess.Register(svc)
		// Only API Manager keys may route inference requests; config access keys
		// become admin/bootstrap material imported into the store, not routable.
		sdkaccess.SetExclusiveProvider(apimanageraccess.ProviderType)
		if db := svc.DB(); db != nil {
			rec, q := usage.New(db)
			apimanageraccess.SetQuota(q)
			cfg.apiManagerUsage = rec
			coreusage.RegisterNamedPlugin("api-manager-usage", usage.NewSink(rec))
			comboSvc := combo.NewService(combo.NewStore(db), handlers.ComboModelExists)
			cfg.comboService = comboSvc
			combo.Register(comboSvc)
			rec.StartCostBackfill()
		}
	}
}

// WithComboService attaches an explicit combo service (tests / overrides).
func WithComboService(svc *combo.Service) ServerOption {
	return func(cfg *serverOptionConfig) {
		cfg.comboService = svc
		combo.Register(svc)
	}
}
