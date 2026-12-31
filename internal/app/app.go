package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/config"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/credentials"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/eventbus"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/logger"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/module"
	airdropModule "github.com/XyUFlaW1eSs/LocalBridge/internal/modules/airdrop"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/modules/clipboard"
	deviceModule "github.com/XyUFlaW1eSs/LocalBridge/internal/modules/device"
	fileModule "github.com/XyUFlaW1eSs/LocalBridge/internal/modules/files"
	pluginsModule "github.com/XyUFlaW1eSs/LocalBridge/internal/modules/plugins"
	procbridgeModule "github.com/XyUFlaW1eSs/LocalBridge/internal/modules/procbridge"
	settingsModule "github.com/XyUFlaW1eSs/LocalBridge/internal/modules/settings"
	syncModule "github.com/XyUFlaW1eSs/LocalBridge/internal/modules/sync"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/native"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/network"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/paths"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/privservice"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/server"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/syncstore"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/version"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/web"
)

type App struct {
	cfg        config.Config
	logger     *slog.Logger
	bus        *eventbus.Bus
	manager    *module.Manager
	server     *server.Server
	files      *fileModule.Module
	settings   *settingsModule.Module
	plugins    *pluginsModule.Module
	airdrop    *airdropModule.Module
	procbridge *procbridgeModule.Module
	resolver   *network.Resolver
	native     *native.Module
	modules    []string
	exit       chan struct{}
}

type Options struct {
	ConfigPath               string
	Executable               string
	Protector                credentials.Protector
	PrivController           privservice.Controller
	FolderPicker             settingsModule.FolderPickerFunc
	SaveAsPrompter           fileModule.SaveAsPrompter
	AirDropPipe              airdropModule.PipeClient
	AirDropRestorer          airdropModule.Restorer
	AirDropEngine            airdropModule.EngineRunner
	AirDropAppleID           airdropModule.AppleIDManager
	AirDropRuntimeManager    pluginsModule.RuntimeManager
	ProcBridgeClient         procbridgeModule.SidecarClient
	ProcBridgeRuntimeManager pluginsModule.RuntimeManager
}

func New(cfg config.Config) (*App, error) {
	return NewWithOptions(cfg, Options{})
}

func NewWithOptions(cfg config.Config, options Options) (*App, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	diagnosticConfig := cfg
	cfg, protection, err := resolveConfigCredentials(cfg, options.Protector)
	if err != nil {
		return nil, err
	}
	var tlsConfig server.TLSConfig
	if cfg.Server.TLSEnabled {
		var err error
		tlsConfig, err = server.LoadTLSCertificate(cfg.Server.TLSCertFile, cfg.Server.TLSKeyFile)
		if err != nil {
			return nil, fmt.Errorf("initialize TLS: %w", err)
		}
	}
	log := logger.New(cfg.Logging.Level, cfg.Logging.Format, nil)
	appLog := log.With("module", "app")
	bus := eventbus.New()
	manager := module.NewManager()
	enabledModules := make([]string, 0, 5)
	var jobStore *syncstore.Store
	if cfg.Sync.Enabled {
		var err error
		jobStore, err = syncstore.New(cfg.Sync.StorePath, cfg.Sync.MaxJobs, cfg.Sync.JobRetention)
		if err != nil {
			return nil, err
		}
		if err := manager.Register(syncModule.New(jobStore, log.With("module", "sync"))); err != nil {
			return nil, err
		}
		enabledModules = append(enabledModules, "sync")
	}
	settings, err := settingsModule.New(cfg.Settings, log.With("module", "settings"))
	if err != nil {
		return nil, err
	}
	if err := manager.Register(settings); err != nil {
		return nil, err
	}
	enabledModules = append(enabledModules, "settings")
	addressResolver := network.NewResolver(cfg.Server.Host, nil)
	settings.SetNetworkResolver(addressResolver, serverScheme(cfg), cfg.Server.Port)
	folderPicker := options.FolderPicker
	if folderPicker == nil {
		folderPicker = native.PickFolder
	}
	defaultReceiveDir := cfg.Files.ReceiveDir
	settings.SetReceiveDirConfig(defaultReceiveDir, folderPicker)
	saveAsPrompter := options.SaveAsPrompter
	if saveAsPrompter == nil {
		saveAsPrompter = func(defaultDir, fileName string) (string, bool, error) {
			return native.PickSaveFile("保存接收的文件", defaultDir, fileName)
		}
	}
	effectiveReceiveDir := settings.EffectiveReceiveDir()
	if effectiveReceiveDir != "" {
		cfg.Files.ReceiveDir = effectiveReceiveDir
	}
	privCtrl := options.PrivController
	if privCtrl == nil {
		privCtrl = privservice.NewClient(options.Executable)
	}
	privMod := privservice.NewModule(privCtrl, log.With("module", "privservice"))
	if err := manager.Register(privMod); err != nil {
		return nil, err
	}
	enabledModules = append(enabledModules, "privservice")

	var files *fileModule.Module
	if cfg.Files.Enabled {
		files, err = fileModule.NewWithBus(cfg.Files, bus, log.With("module", "files"))
		if err != nil {
			return nil, err
		}
		if err := manager.Register(files); err != nil {
			return nil, err
		}
		enabledModules = append(enabledModules, "files")
		files.SetAutoAcceptProvider(func() bool { return settings.Store().Get().AutoAccept })
		files.SetAutoSaveReceiveProvider(func() bool { return settings.Store().Get().AutoSaveReceiveDir })
		files.SetSaveAsPrompter(saveAsPrompter)
		files.SetPublicBaseURLProvider(func() string {
			resolution, err := addressResolver.Resolve(settings.Store().Get().LANAddress, serverScheme(cfg), cfg.Server.Port)
			if err != nil {
				return ""
			}
			return resolution.BaseURL
		})
	}
	devices, err := deviceModule.NewWithProtector(cfg.Device, cfg.Security, cfg.Discovery, cfg.Server.Port, nil, bus, jobStore, log.With("module", "device"), protection.Protector, protection.Enabled)
	if err != nil {
		return nil, err
	}
	devices.SetLocalTransport(cfg.Server.TLSEnabled, tlsConfig.Fingerprint)
	if err := manager.Register(devices); err != nil {
		return nil, err
	}
	enabledModules = append(enabledModules, "device")
	if cfg.Clipboard.Enabled {
		if err := manager.Register(clipboard.New(cfg.Clipboard, cfg.Device, bus, log.With("module", "clipboard"))); err != nil {
			return nil, err
		}
		enabledModules = append(enabledModules, "clipboard")
	}
	pluginsStorePath := filepath.Join(filepath.Dir(cfg.Settings.StorePath), "plugins.json")
	pluginsMod, err := pluginsModule.New(pluginsStorePath, log.With("module", "plugins"))
	if err != nil {
		return nil, err
	}
	var airdropInitialEnabled bool
	var airdropInitialCfg airdropModule.PluginConfig
	if rec, ok := pluginsMod.Store().Get("airdrop"); ok {
		airdropInitialEnabled = rec.Enabled
		airdropInitialCfg = airdropModule.ParsePluginConfig(rec.Config)
	} else {
		airdropInitialCfg = airdropModule.DefaultPluginConfig()
	}
	airdropMod := airdropModule.New(airdropModule.Options{
		Enabled:       airdropInitialEnabled,
		Config:        airdropInitialCfg,
		ReceiveDir:    cfg.Files.ReceiveDir,
		DeviceName:    cfg.Device.Name,
		Executable:    options.Executable,
		PeerStorePath: filepath.Join(filepath.Dir(cfg.Settings.StorePath), "airdrop_peers.json"),
		Bus:           bus,
		Pipe:          options.AirDropPipe,
		Restorer:      options.AirDropRestorer,
		Engine:        options.AirDropEngine,
		AppleID:       options.AirDropAppleID,
		ConfigSaver: func(patch map[string]any) error {
			_, err := pluginsMod.Store().UpdateConfig("airdrop", patch)
			return err
		},
		AutoAcceptProvider:         func() bool { return settings.Store().Get().AutoAccept },
		AutoSaveReceiveDirProvider: func() bool { return settings.Store().Get().AutoSaveReceiveDir },
		SaveAsPrompter:             saveAsPrompter,
	}, log.With("module", "airdrop"))
	settings.Store().AddListener(func(updated settingsModule.Settings) {
		targetDir := strings.TrimSpace(updated.ReceiveDir)
		if targetDir == "" {
			targetDir = defaultReceiveDir
		}
		if targetDir == "" {
			return
		}
		if files != nil {
			_ = files.SetReceiveDir(targetDir)
		}
		_ = airdropMod.SetReceiveDir(targetDir)
	})
	var procbridgeInitialEnabled bool
	var procbridgeInitialCfg procbridgeModule.PluginConfig
	if rec, ok := pluginsMod.Store().Get("procbridge"); ok {
		procbridgeInitialEnabled = rec.Enabled
		procbridgeInitialCfg = procbridgeModule.ParsePluginConfig(rec.Config)
	} else {
		procbridgeInitialCfg = procbridgeModule.DefaultPluginConfig()
	}
	unifiedProcBridgeDataDir := ""
	if settingsDir := filepath.Dir(cfg.Settings.StorePath); settingsDir != "" && filepath.IsAbs(settingsDir) {
		profileRoot := settingsDir
		if strings.EqualFold(filepath.Base(settingsDir), "data") {
			profileRoot = filepath.Dir(settingsDir)
		}
		unifiedProcBridgeDataDir = filepath.Join(profileRoot, "plugins", "prismflow")
		if userCfgDir, err := os.UserConfigDir(); err == nil && strings.TrimSpace(userCfgDir) != "" {
			for _, legacyName := range []string{"PrismFlow", "ProcBridge"} {
				paths.MigratePluginFiles(
					filepath.Join(userCfgDir, legacyName),
					unifiedProcBridgeDataDir,
					"config.json",
					[]string{"config.json", "api.token"},
				)
			}
		}
	}
	procbridgeMod := procbridgeModule.New(procbridgeModule.Options{
		Enabled:        procbridgeInitialEnabled,
		Config:         procbridgeInitialCfg,
		Executable:     options.Executable,
		UnifiedDataDir: unifiedProcBridgeDataDir,
		PrivController: privCtrl,
		Client:         options.ProcBridgeClient,
	}, log.With("module", "procbridge"))

	pluginsMod.Store().SetConfigValidator(func(id string, raw map[string]any) (map[string]any, error) {
		switch id {
		case "airdrop":
			return airdropModule.ValidateConfigMap(raw)
		case "procbridge":
			return procbridgeModule.ValidateConfigMap(raw)
		default:
			return raw, nil
		}
	})
	pluginsMod.Store().AddToggleHook(func(ctx context.Context, id string, enabled bool) error {
		switch id {
		case "airdrop":
			return airdropMod.SetEnabled(ctx, enabled)
		case "procbridge":
			return procbridgeMod.SetEnabled(ctx, enabled)
		default:
			return nil
		}
	})
	pluginsMod.Store().AddConfigListener(func(id string, raw map[string]any) {
		switch id {
		case "airdrop":
			airdropMod.ApplyConfig(raw)
		case "procbridge":
			procbridgeMod.ApplyConfig(raw)
		}
	})
	pluginsMod.SetAppVersion(version.Value)
	runtimeMgr := options.AirDropRuntimeManager
	if runtimeMgr == nil {
		runtimeMgr = newAirDropRuntimeAdapter(airdropRuntimeAdapterConfig{
			Executable:     options.Executable,
			DataDir:        filepath.Dir(cfg.Settings.StorePath),
			AppVersion:     version.Value,
			AirDrop:        airdropMod,
			Plugins:        pluginsMod,
			PrivController: privCtrl,
		})
	}
	pluginsMod.RegisterRuntimeManager(runtimeMgr)
	pbRuntimeMgr := options.ProcBridgeRuntimeManager
	if pbRuntimeMgr == nil {
		installBase := filepath.Dir(cfg.Settings.StorePath)
		if strings.TrimSpace(options.Executable) != "" {
			installBase = filepath.Dir(options.Executable)
		}
		pbSpec := pluginsModule.RuntimePackageSpec{
			ID:                    "procbridge",
			RuntimeKind:           pluginsModule.RuntimeKindSidecarBinary,
			TargetSubdir:          "plugins/prismflow",
			DefaultManifestURL:    pluginsModule.DefaultPluginsManifestURL,
			DefaultReleasePageURL: pluginsModule.DefaultPluginsReleasePageURL,
			UpstreamRepoURL:       "https://github.com/basil00/WinDivert/releases",
			RequiresElevation:     true,
			SupportsMirror:        true,
		}
		if rec, ok := pluginsMod.Store().Get("procbridge"); ok && rec.RuntimeSpec != nil {
			pbSpec = *rec.RuntimeSpec
		}
		if gm, err := pluginsModule.NewGenericSidecarRuntimeManager(pluginsModule.GenericSidecarConfig{
			Spec:             pbSpec,
			InstallDir:       filepath.Join(installBase, "plugins", "prismflow"),
			EntryBinary:      "prismflow.exe",
			AppVersion:       version.Value,
			MarketSettingsFn: pluginsMod.Store().GetMarketSettings,
			Logger:           log.With("module", "procbridge.runtime"),
		}); err == nil {
			pbRuntimeMgr = gm
		}
	}
	if pbRuntimeMgr != nil {
		pluginsMod.RegisterRuntimeManager(pbRuntimeMgr)
	}
	if err := manager.Register(pluginsMod); err != nil {
		return nil, err
	}
	enabledModules = append(enabledModules, "plugins")
	if err := manager.Register(airdropMod); err != nil {
		return nil, err
	}
	enabledModules = append(enabledModules, "airdrop")
	if err := manager.Register(procbridgeMod); err != nil {
		return nil, err
	}
	enabledModules = append(enabledModules, "procbridge")
	exitRequests := make(chan struct{})
	var exitOnce sync.Once
	nativeModule, err := native.New(native.Config{
		GUIURL:     fmt.Sprintf("%s://127.0.0.1:%d/app/", serverScheme(cfg), cfg.Server.Port),
		Executable: options.Executable,
		ConfigPath: options.ConfigPath,
		Settings:   settings.Store(),
		Bus:        bus,
		OnExit: func() {
			exitOnce.Do(func() { close(exitRequests) })
		},
	}, log.With("module", "native"))
	if err != nil {
		return nil, err
	}
	if err := manager.Register(nativeModule); err != nil {
		return nil, err
	}
	meta := manager.AggregateMetadata()
	capabilities := assembleCapabilities(meta.Capabilities, cfg.Server.TLSEnabled)
	devices.SetCapabilities(capabilities)
	srv := server.NewWithTLS(cfg.Server.Address(), cfg.Server.ReadTimeout, cfg.Server.WriteTimeout, cfg.Server.IdleTimeout, log.With("module", "http"), func(mux *http.ServeMux) {
		manager.Routes(mux)
		web.Routes(mux)
	}, tlsConfig)
	srv.SetAuthToken(authToken(cfg))
	srv.SetPeerTokenValidator(devices.ValidatePeerToken)
	srv.SetPublicPathPrefixes(meta.PublicPathPrefixes...)
	srv.SetLocalManagementRules(meta.LocalManagementPaths, meta.LocalManagementPrefixes)
	srv.SetQuietGetRules(meta.QuietGetPaths, meta.QuietGetPrefixes)
	srv.SetRuntimeInfo(server.RuntimeInfo{Version: version.Value, DeviceID: cfg.Device.ID, DeviceName: cfg.Device.Name, Capabilities: capabilities})
	srv.SetRuntimeConfig(diagnosticConfig.Diagnostics())
	return &App{
		cfg:        cfg,
		logger:     appLog,
		bus:        bus,
		manager:    manager,
		server:     srv,
		files:      files,
		settings:   settings,
		plugins:    pluginsMod,
		airdrop:    airdropMod,
		procbridge: procbridgeMod,
		resolver:   addressResolver,
		native:     nativeModule,
		modules:    enabledModules,
		exit:       exitRequests,
	}, nil
}

func assembleCapabilities(moduleCapabilities []string, tlsEnabled bool) []string {
	transportCap := "transport.http"
	if tlsEnabled {
		transportCap = "transport.https"
	}
	raw := make([]string, 0, 3+len(moduleCapabilities)+1)
	raw = append(raw, "system.health", "system.capabilities", "system.config.read")
	raw = append(raw, moduleCapabilities...)
	raw = append(raw, transportCap)
	seen := make(map[string]struct{}, len(raw))
	result := make([]string, 0, len(raw))
	for _, cap := range raw {
		cap = strings.TrimSpace(cap)
		if cap == "" {
			continue
		}
		if _, ok := seen[cap]; ok {
			continue
		}
		seen[cap] = struct{}{}
		result = append(result, cap)
	}
	return result
}

func resolveConfigCredentials(cfg config.Config, protector credentials.Protector) (config.Config, credentials.Protection, error) {
	protection, err := credentials.ResolveProtection(cfg.Security.CredentialProtection, protector)
	if err != nil {
		return config.Config{}, credentials.Protection{}, err
	}
	if protection.Enabled {
		store, err := credentials.NewStore(cfg.Security.CredentialStorePath, protection.Protector)
		if err != nil {
			return config.Config{}, credentials.Protection{}, fmt.Errorf("initialize credential store: %w", err)
		}
		if cfg.Security.BearerTokenRef != "" {
			secret, err := store.Get(cfg.Security.BearerTokenRef)
			if err != nil {
				return config.Config{}, credentials.Protection{}, fmt.Errorf("resolve management token reference: %w", err)
			}
			cfg.Security.BearerToken = secretStringAndClear(secret)
		}
		if cfg.Security.PairingCodeRef != "" {
			secret, err := store.Get(cfg.Security.PairingCodeRef)
			if err != nil {
				return config.Config{}, credentials.Protection{}, fmt.Errorf("resolve pairing code reference: %w", err)
			}
			cfg.Security.PairingCode = secretStringAndClear(secret)
		}
	}
	if cfg.Security.AuthEnabled && len(cfg.Security.BearerToken) < 16 {
		return config.Config{}, credentials.Protection{}, errors.New("resolved management token must contain at least 16 characters when authentication is enabled")
	}
	return cfg, protection, nil
}

func secretStringAndClear(secret []byte) string {
	value := string(secret)
	clear(secret)
	return value
}

func serverScheme(cfg config.Config) string {
	if cfg.Server.TLSEnabled {
		return "https"
	}
	return "http"
}

func authToken(cfg config.Config) string {
	if !cfg.Security.AuthEnabled {
		return ""
	}
	return cfg.Security.BearerToken
}

func (a *App) Start(ctx context.Context) error {
	if err := a.manager.Start(ctx); err != nil {
		return err
	}
	go func() {
		if err := a.server.Start(); err != nil {
			a.logger.Error("HTTP server stopped unexpectedly", "error", err)
		}
	}()
	return nil
}

func (a *App) Shutdown(ctx context.Context) error {
	var first error
	if err := a.server.Shutdown(ctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		first = err
	}
	moduleCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := a.manager.Stop(moduleCtx); err != nil && first == nil {
		first = err
	}
	return first
}

func (a *App) Logger() *slog.Logger    { return a.logger }
func (a *App) EventBus() *eventbus.Bus { return a.bus }

func (a *App) LogStartupSummary(appVersion string) {
	if a == nil || a.logger == nil {
		return
	}
	scheme := serverScheme(a.cfg)
	guiURL := fmt.Sprintf("%s://127.0.0.1:%d/app/", scheme, a.cfg.Server.Port)
	lanURL := ""
	if a.resolver != nil && a.settings != nil {
		if resolution, err := a.resolver.Resolve(a.settings.Store().Get().LANAddress, scheme, a.cfg.Server.Port); err == nil {
			lanURL = resolution.BaseURL
		}
	}
	attrs := []any{
		"version", appVersion,
		"gui", guiURL,
	}
	if lanURL != "" {
		attrs = append(attrs, "lan", lanURL)
	}
	attrs = append(attrs,
		"modules", strings.Join(a.modules, ","),
		"auth", a.cfg.Security.AuthEnabled,
		"tls", a.cfg.Server.TLSEnabled,
	)
	a.logger.Info("LocalBridge ready", attrs...)
}

func (a *App) ExitRequests() <-chan struct{} { return a.exit }

func (a *App) SharePaths(paths []string, idempotencyKey string) (fileModule.Share, error) {
	if a.files == nil {
		return fileModule.Share{}, errors.New("file sharing is disabled")
	}
	return a.files.CreateShare(paths, idempotencyKey)
}

func (a *App) OpenGUI(view string) error {
	if a.native == nil {
		return errors.New("native integration is unavailable")
	}
	return a.native.OpenGUI(view)
}

func (a *App) QueueAirDropPaths(paths []string) error {
	if a.airdrop == nil {
		return errors.New("airdrop plugin is unavailable")
	}
	_, err := a.airdrop.QueuePaths(paths)
	return err
}
