package airdrop

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/eventbus"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/native"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/server"
)

const (
	defaultDiscoverableSeconds = 600
	defaultMaxUploadBytes      = 2 << 30 // 2 GiB streaming cap per uploaded file
	sseKeepaliveInterval       = 20 * time.Second
	streamBufferBytes          = 64 * 1024
)

var copyPool = sync.Pool{
	New: func() any {
		buf := make([]byte, streamBufferBytes)
		return &buf
	},
}

// PluginConfig holds persisted user configuration for the AirDrop plugin.
type PluginConfig struct {
	Mode                 string `json:"mode"`
	RuntimeDir           string `json:"runtime_dir"`
	DiscoverableDefault  bool   `json:"discoverable_default"`
	AutoRestoreOnExit    bool   `json:"auto_restore_on_exit"`
	AutoRestoreOnDisable bool   `json:"auto_restore_on_disable"`
	DeviceName           string `json:"device_name"`
	AppleIDEnabled       bool   `json:"apple_id_enabled"`
	ReceiveMode          string `json:"receive_mode"`
}

// DefaultPluginConfig returns safe defaults for the AirDrop plugin.
func DefaultPluginConfig() PluginConfig {
	return PluginConfig{
		Mode:                 "ondemand",
		RuntimeDir:           "",
		DiscoverableDefault:  true,
		AutoRestoreOnExit:    true,
		AutoRestoreOnDisable: true,
		DeviceName:           "",
		AppleIDEnabled:       false,
		ReceiveMode:          "everyone",
	}
}

// ParsePluginConfig converts a generic map[string]any from plugins.Store into PluginConfig.
func ParsePluginConfig(raw map[string]any) PluginConfig {
	cfg := DefaultPluginConfig()
	if raw == nil {
		return cfg
	}
	if mode, ok := raw["mode"].(string); ok {
		mode = strings.ToLower(strings.TrimSpace(mode))
		if mode == "ondemand" || mode == "concurrent" {
			cfg.Mode = mode
		}
	}
	if dir, ok := raw["runtime_dir"].(string); ok {
		cfg.RuntimeDir = strings.TrimSpace(dir)
	}
	if v, ok := raw["discoverable_default"].(bool); ok {
		cfg.DiscoverableDefault = v
	}
	if v, ok := raw["auto_restore_on_exit"].(bool); ok {
		cfg.AutoRestoreOnExit = v
	}
	if v, ok := raw["auto_restore_on_disable"].(bool); ok {
		cfg.AutoRestoreOnDisable = v
	}
	if name, ok := raw["device_name"].(string); ok {
		cfg.DeviceName = strings.TrimSpace(name)
	}
	if v, ok := raw["apple_id_enabled"].(bool); ok {
		cfg.AppleIDEnabled = v
	}
	if recv, ok := raw["receive_mode"].(string); ok {
		recv = strings.ToLower(strings.TrimSpace(recv))
		if recv == "everyone" || recv == "contacts" {
			cfg.ReceiveMode = recv
		}
	}
	return cfg
}

// ValidateConfigMap validates and normalizes plugin config for plugins.Store.
func ValidateConfigMap(raw map[string]any) (map[string]any, error) {
	if raw == nil {
		return nil, errors.New("configuration must not be empty")
	}
	cfg := DefaultPluginConfig()
	if modeRaw, exists := raw["mode"]; exists {
		mode, ok := modeRaw.(string)
		if !ok {
			return nil, errors.New("mode must be a string")
		}
		mode = strings.ToLower(strings.TrimSpace(mode))
		if mode != "ondemand" && mode != "concurrent" {
			return nil, errors.New("mode must be ondemand or concurrent")
		}
		cfg.Mode = mode
	}
	if dirRaw, exists := raw["runtime_dir"]; exists {
		dirStr, ok := dirRaw.(string)
		if !ok {
			return nil, errors.New("runtime_dir must be a string")
		}
		validDir, err := ValidateRuntimeDir(dirStr)
		if err != nil {
			return nil, err
		}
		cfg.RuntimeDir = validDir
	}
	if v, ok := raw["discoverable_default"].(bool); ok {
		cfg.DiscoverableDefault = v
	}
	if v, ok := raw["auto_restore_on_exit"].(bool); ok {
		cfg.AutoRestoreOnExit = v
	}
	if v, ok := raw["auto_restore_on_disable"].(bool); ok {
		cfg.AutoRestoreOnDisable = v
	}
	if name, ok := raw["device_name"].(string); ok {
		trimmed := strings.TrimSpace(name)
		if len(trimmed) > 64 {
			return nil, errors.New("device_name exceeds 64 characters")
		}
		cfg.DeviceName = trimmed
	}
	if appleRaw, exists := raw["apple_id_enabled"]; exists {
		v, ok := appleRaw.(bool)
		if !ok {
			return nil, errors.New("apple_id_enabled must be a boolean")
		}
		cfg.AppleIDEnabled = v
	}
	if recvRaw, exists := raw["receive_mode"]; exists {
		recv, ok := recvRaw.(string)
		if !ok {
			return nil, errors.New("receive_mode must be a string")
		}
		recv = strings.ToLower(strings.TrimSpace(recv))
		if recv != "everyone" && recv != "contacts" {
			return nil, errors.New("receive_mode must be everyone or contacts")
		}
		cfg.ReceiveMode = recv
	}
	return map[string]any{
		"mode":                    cfg.Mode,
		"runtime_dir":             cfg.RuntimeDir,
		"discoverable_default":    cfg.DiscoverableDefault,
		"auto_restore_on_exit":    cfg.AutoRestoreOnExit,
		"auto_restore_on_disable": cfg.AutoRestoreOnDisable,
		"device_name":             cfg.DeviceName,
		"apple_id_enabled":        cfg.AppleIDEnabled,
		"receive_mode":            cfg.ReceiveMode,
	}, nil
}

// PeerDevice represents a nearby Apple AirDrop target discovered on AWDL/BLE.
type PeerDevice struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	Model            string    `json:"model"`
	DeviceType       string    `json:"device_type"`
	DeviceTypeSource string    `json:"device_type_source,omitempty"`
	RSSI             int       `json:"rssi"`
	Verified         bool      `json:"verified"`
	LastSeen         time.Time `json:"last_seen"`
	rawModel         string
}

// TransferItem describes an outgoing or incoming AirDrop file transfer.
type TransferItem struct {
	ID          string    `json:"id"`
	Direction   string    `json:"direction"` // send | receive
	PeerID      string    `json:"peer_id,omitempty"`
	PeerName    string    `json:"peer_name"`
	FileName    string    `json:"file_name"`
	Size        int64     `json:"size"`
	Progress    int       `json:"progress"`
	Status      string    `json:"status"` // pending_approval | queued | transferring | completed | failed | declined
	Error       string    `json:"error,omitempty"`
	SavedName   string    `json:"saved_name,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	stagedPath  string
	tempDir     string
	deleteStage bool
	fromEngine  bool
}

// QueuedFile represents a file staged for sending via Explorer or picker (omits sensitive host path).
type QueuedFile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	path string
}

// StatusSnapshot is the public/loopback view returned by GET /api/v1/airdrop/status and SSE events.
type StatusSnapshot struct {
	Enabled                      bool                `json:"enabled"`
	DeviceName                   string              `json:"device_name"`
	ServiceConnected             bool                `json:"service_connected"`
	ServiceState                 string              `json:"service_state,omitempty"`
	RuntimeFound                 bool                `json:"runtime_found"`
	RuntimeSource                string              `json:"runtime_source,omitempty"`
	EngineReady                  bool                `json:"engine_ready"`
	DriverState                  string              `json:"driver_state"` // oem_windows | awdl_active | restoring | unavailable
	Mode                         string              `json:"mode"`         // ondemand | concurrent | off
	EffectiveMode                string              `json:"effective_mode,omitempty"`
	ActiveNIC                    string              `json:"active_nic,omitempty"`
	WiFiState                    string              `json:"wifi_state,omitempty"`
	WiFiSSID                     string              `json:"wifi_ssid,omitempty"`
	WiFiScanning                 bool                `json:"wifi_scanning"`
	WiFiError                    string              `json:"wifi_error,omitempty"`
	WiFiNetworks                 []PipeWiFiNetwork   `json:"wifi_networks"`
	WiFiKnownNetworks            []PipeKnownNetwork  `json:"wifi_known_networks"`
	Channel                      int                 `json:"channel,omitempty"`
	Cards                        []PipeCardCandidate `json:"cards"`
	BluetoothReady               bool                `json:"bluetooth_ready"`
	Discoverable                 string              `json:"discoverable"` // off | everyone
	DiscoverableUntil            *time.Time          `json:"discoverable_until,omitempty"`
	DiscoverableRemainingSeconds int                 `json:"discoverable_remaining_seconds"`
	AppleIDEnabled               bool                `json:"apple_id_enabled"`
	ReceiveMode                  string              `json:"receive_mode"` // everyone | contacts
	AppleIdentity                AppleIdentityStatus `json:"apple_identity"`
	Notice                       string              `json:"notice,omitempty"`
	StandaloneConflict           bool                `json:"standalone_conflict"`
	ServicePathMismatch          bool                `json:"service_path_mismatch"`
	RuntimeManaged               bool                `json:"runtime_managed"`
	RuntimeState                 string              `json:"runtime_state,omitempty"`
	LastRestore                  *RestoreResult      `json:"last_restore,omitempty"`
	Peers                        []PeerDevice        `json:"peers"`
	Transfers                    []TransferItem      `json:"transfers"`
	QueuedFiles                  []QueuedFile        `json:"queued_files"`
}

// Options configures the AirDrop module.
type Options struct {
	Enabled                    bool
	Config                     PluginConfig
	ReceiveDir                 string
	DeviceName                 string
	Executable                 string
	PeerStorePath              string
	Bus                        *eventbus.Bus
	Pipe                       PipeClient
	Restorer                   Restorer
	Engine                     EngineRunner
	AppleID                    AppleIDManager
	ConfigSaver                func(patch map[string]any) error
	AutoAcceptProvider         func() bool
	AutoSaveReceiveDirProvider func() bool
	SaveAsPrompter             func(defaultDir, fileName string) (string, bool, error)
	MaxUploadBytes             int64
	Now                        func() time.Time
}

// Module implements LocalBridge's Apple AirDrop sidecar plugin module.
type Module struct {
	opts       Options
	logger     *slog.Logger
	pipe       PipeClient
	restorer   Restorer
	appleID    AppleIDManager
	now        func() time.Time
	receiveDir string

	mu                  sync.Mutex
	enabled             bool
	cfg                 PluginConfig
	runtimePaths        RuntimePaths
	engine              EngineRunner
	serviceID           string
	serviceConnected    bool
	serviceState        string
	driverState         string
	effectiveMode       string
	activeNIC           string
	wifiState           string
	wifiSSID            string
	wifiScanning        bool
	wifiError           string
	wifiNetworks        []PipeWiFiNetwork
	wifiKnownNetworks   []PipeKnownNetwork
	channel             int
	cards               []PipeCardCandidate
	bluetoothReady      bool
	awdlLinkUp          bool
	looking             bool
	manuallyPaused      bool
	activeSSE           int
	discoverable        string
	discoverableUntil   *time.Time
	discoverableTimer   *time.Timer
	notice              string
	standaloneConflict  bool
	servicePathMismatch bool
	runtimeState        string
	lastRestore         *RestoreResult
	peers               []PeerDevice
	peerStorePath       string
	peerProfiles        map[string]PeerProfile
	transfers           []TransferItem
	queuedFiles         []QueuedFile

	queryServiceStateFn   func(context.Context) string
	queryServiceDetailsFn func(context.Context) ServiceDetails
	detectConflictFn      func(context.Context) bool
	tryStartServiceFn     func(context.Context) error

	subsMu sync.Mutex
	subs   map[uint64]chan struct{}
	nextID uint64
}

// New creates a new AirDrop module.
func New(opts Options, logger *slog.Logger) *Module {
	if logger == nil {
		logger = slog.Default()
	}
	useRealService := opts.Pipe == nil
	if opts.Pipe == nil {
		opts.Pipe = NewPipeClient()
	}
	if opts.Restorer == nil {
		opts.Restorer = NewRestorer()
	}
	if opts.Engine == nil {
		opts.Engine = NewProcessEngine(logger)
	}
	if opts.AppleID == nil {
		opts.AppleID = NewAppleIDManager(logger)
	}
	if opts.Now == nil {
		opts.Now = func() time.Time { return time.Now().UTC() }
	}
	if opts.MaxUploadBytes <= 0 {
		opts.MaxUploadBytes = defaultMaxUploadBytes
	}
	if opts.Config.Mode == "" {
		opts.Config = DefaultPluginConfig()
	}
	runtimePaths := DiscoverRuntime(opts.Config.RuntimeDir, opts.Executable)
	receiveDir := strings.TrimSpace(opts.ReceiveDir)
	if receiveDir != "" {
		if absDir, err := filepath.Abs(filepath.Clean(receiveDir)); err == nil {
			receiveDir = absDir
		}
	}

	m := &Module{
		opts:              opts,
		logger:            logger,
		pipe:              opts.Pipe,
		restorer:          opts.Restorer,
		appleID:           opts.AppleID,
		engine:            opts.Engine,
		serviceID:         newServiceID(),
		now:               opts.Now,
		receiveDir:        receiveDir,
		enabled:           opts.Enabled,
		cfg:               opts.Config,
		runtimePaths:      runtimePaths,
		serviceState:      "not_installed",
		driverState:       "oem_windows",
		discoverable:      "off",
		cards:             []PipeCardCandidate{},
		wifiNetworks:      []PipeWiFiNetwork{},
		wifiKnownNetworks: []PipeKnownNetwork{},
		peers:             []PeerDevice{},
		peerStorePath:     strings.TrimSpace(opts.PeerStorePath),
		peerProfiles:      loadPeerProfiles(opts.PeerStorePath, logger),
		transfers:         []TransferItem{},
		queuedFiles:       []QueuedFile{},
		subs:              make(map[uint64]chan struct{}),
	}
	if useRealService {
		m.queryServiceStateFn = queryServiceState
		m.queryServiceDetailsFn = queryServiceDetails
		m.detectConflictFn = detectStandaloneNekoDropClient
		m.tryStartServiceFn = tryStartService
	}
	return m
}

func (m *Module) Name() string { return "airdrop" }

// Start synchronizes initial enabled state on startup.
func (m *Module) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	enabled := m.enabled
	m.mu.Unlock()

	if enabled {
		_ = m.SetEnabled(ctx, true)
	} else {
		m.refreshHardwareLockedSnapshot(ctx)
	}
	m.logger.Debug("airdrop module started", "enabled", enabled)
	return nil
}

// Stop guarantees the Wi-Fi NIC is restored to Windows OEM drivers before LocalBridge exits.
func (m *Module) Stop(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	wasEnabled := m.enabled
	wasActive := m.driverState == "awdl_active"
	autoRestore := m.cfg.AutoRestoreOnExit
	m.stopDiscoverableTimerLocked()
	paths := m.runtimePaths
	m.mu.Unlock()

	m.stopEngine()

	if (wasEnabled || wasActive) && autoRestore {
		res := m.restorer.ResetAndGiveBack(ctx, paths, m.pipe)
		m.mu.Lock()
		m.driverState = "oem_windows"
		if !res.Restored {
			m.driverState = "unavailable"
		}
		m.lastRestore = &res
		m.notice = res.Message
		m.mu.Unlock()
		m.broadcastUpdate()
	}
	m.logger.Debug("airdrop module stopped")
	return nil
}

// Routes registers the AirDrop HTTP management and SSE endpoints.
func (m *Module) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/airdrop/status", m.handleStatus)
	mux.HandleFunc("GET /api/v1/airdrop/cards", m.handleCards)
	mux.HandleFunc("GET /api/v1/airdrop/events", m.handleEvents)
	mux.HandleFunc("POST /api/v1/airdrop/discoverable", m.handleDiscoverable)
	mux.HandleFunc("POST /api/v1/airdrop/mode", m.handleMode)
	mux.HandleFunc("POST /api/v1/airdrop/identity/mode", m.handleIdentityMode)
	mux.HandleFunc("POST /api/v1/airdrop/identity/signin", m.handleIdentitySignIn)
	mux.HandleFunc("POST /api/v1/airdrop/identity/code", m.handleIdentityCode)
	mux.HandleFunc("POST /api/v1/airdrop/identity/cancel", m.handleIdentityCancel)
	mux.HandleFunc("POST /api/v1/airdrop/identity/refresh", m.handleIdentityRefresh)
	mux.HandleFunc("POST /api/v1/airdrop/identity/signout", m.handleIdentitySignOut)
	mux.HandleFunc("POST /api/v1/airdrop/identity/import-mac", m.handleIdentityImportMac)
	mux.HandleFunc("POST /api/v1/airdrop/identity/import-contacts", m.handleIdentityImportContacts)
	mux.HandleFunc("POST /api/v1/airdrop/peer/profile", m.handlePeerProfile)
	mux.HandleFunc("POST /api/v1/airdrop/send", m.handleSend)
	mux.HandleFunc("POST /api/v1/airdrop/queue", m.handleQueue)
	mux.HandleFunc("DELETE /api/v1/airdrop/queue", m.handleClearQueue)
	mux.HandleFunc("POST /api/v1/airdrop/receive/{id}/decision", m.handleReceiveDecision)
	mux.HandleFunc("POST /api/v1/airdrop/refresh", m.handleRefresh)
	mux.HandleFunc("POST /api/v1/airdrop/reset", m.handleReset)
	mux.HandleFunc("POST /api/v1/airdrop/wifi/scan", m.handleWifiScan)
	mux.HandleFunc("POST /api/v1/airdrop/wifi/connect", m.handleWifiConnect)
	mux.HandleFunc("POST /api/v1/airdrop/wifi/disconnect", m.handleWifiDisconnect)
	mux.HandleFunc("POST /api/v1/airdrop/wifi/forget", m.handleWifiForget)
	mux.HandleFunc("POST /api/v1/airdrop/wifi/auto", m.handleWifiAuto)
}

// SetEnabled enables or disables the AirDrop plugin at runtime.
// Disabling ALWAYS stops discoverability and restores the Windows OEM Wi-Fi driver.
func (m *Module) SetEnabled(ctx context.Context, enabled bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if !enabled {
		m.mu.Lock()
		m.enabled = false
		m.manuallyPaused = false
		m.stopDiscoverableTimerLocked()
		m.looking = false
		m.bluetoothReady = false
		m.awdlLinkUp = false
		m.wifiSSID = ""
		m.wifiScanning = false
		m.wifiError = ""
		m.wifiNetworks = []PipeWiFiNetwork{}
		m.wifiKnownNetworks = []PipeKnownNetwork{}
		m.peers = []PeerDevice{}
		autoRestore := m.cfg.AutoRestoreOnDisable
		paths := m.runtimePaths
		m.mu.Unlock()

		m.stopEngine()

		var res RestoreResult
		if autoRestore {
			res = m.restorer.ResetAndGiveBack(ctx, paths, m.pipe)
		} else {
			res = RestoreResult{
				Restored:  true,
				Method:    "skipped",
				Message:   "已关闭 AirDrop 插件",
				DriverOff: true,
			}
		}

		m.mu.Lock()
		if res.Restored {
			m.driverState = "oem_windows"
		}
		m.lastRestore = &res
		m.notice = res.Message
		m.mu.Unlock()
		m.broadcastUpdate()
		return nil
	}

	m.mu.Lock()
	m.enabled = true
	m.manuallyPaused = false
	m.notice = ""
	m.runtimePaths = DiscoverRuntime(m.cfg.RuntimeDir, m.opts.Executable)
	mode := m.cfg.Mode
	if mode == "" {
		mode = "ondemand"
	}
	discoverDefault := m.cfg.DiscoverableDefault
	m.mu.Unlock()

	m.ensureServiceRunning(ctx)

	// Synchronize with NekoDropService pipe if available (graceful degradation if sidecar isn't installed yet)
	m.refreshHardwareLockedSnapshot(ctx)
	if m.pipe != nil && m.pipe.Available(ctx) {
		_ = m.pipe.ClientOpen(ctx)
		_ = m.pipe.SetMode(ctx, mode)
		if cards, err := m.pipe.Cards(ctx); err == nil && len(cards.Candidates) > 0 {
			m.mu.Lock()
			m.cards = append([]PipeCardCandidate(nil), cards.Candidates...)
			m.mu.Unlock()
		}
		if err := m.ensureEngineStarted(ctx); err != nil {
			m.logger.Warn("failed to start AirDrop Python engine on enable", "error", err)
		}
	}

	if discoverDefault && m.pipe != nil && m.pipe.Available(ctx) {
		_ = m.setDiscoverable(ctx, "everyone", 0)
	} else {
		m.broadcastUpdate()
	}
	return nil
}

// ConfiguredRuntimeDir returns the current user-configured runtime_dir safely.
func (m *Module) ConfiguredRuntimeDir() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg.RuntimeDir
}

// ReloadRuntime re-discovers sidecar runtime binaries/markers, refreshes Windows service & conflict state,
// and notifies active SSE listeners.
func (m *Module) ReloadRuntime(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	m.runtimePaths = DiscoverRuntime(m.cfg.RuntimeDir, m.opts.Executable)
	if isOfflineNotice(m.notice) {
		m.notice = ""
	}
	enabled := m.enabled
	mode := m.cfg.Mode
	if mode == "" {
		mode = "ondemand"
	}
	discoverDefault := m.cfg.DiscoverableDefault
	paused := m.manuallyPaused
	alreadyListening := m.discoverable == "everyone"
	m.mu.Unlock()

	if enabled {
		m.ensureServiceRunning(ctx)
		m.refreshHardwareLockedSnapshot(ctx)
		if m.pipe != nil && m.pipe.Available(ctx) {
			_ = m.pipe.ClientOpen(ctx)
			_ = m.pipe.SetMode(ctx, mode)
			if discoverDefault && !paused && !alreadyListening {
				_ = m.setDiscoverable(ctx, "everyone", 0)
				return
			}
			_ = m.ensureEngineStarted(ctx)
		}
	} else {
		m.refreshHardwareLockedSnapshot(ctx)
	}
	m.broadcastUpdate()
}

// SetReceiveDir updates the active AirDrop receive directory at runtime and syncs it to the running engine.
func (m *Module) SetReceiveDir(dir string) error {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return errors.New("receive directory must not be empty")
	}
	absDir, err := filepath.Abs(filepath.Clean(trimmed))
	if err != nil {
		return fmt.Errorf("resolve receive directory: %w", err)
	}
	if err := os.MkdirAll(absDir, 0o700); err != nil {
		return fmt.Errorf("create receive directory: %w", err)
	}
	m.mu.Lock()
	m.receiveDir = absDir
	eng := m.engine
	deviceName := m.resolveDeviceNameLocked()
	enabled := m.enabled
	m.mu.Unlock()
	if enabled && eng != nil && eng.Running() {
		ask := true
		if m.opts.AutoAcceptProvider != nil {
			ask = !m.opts.AutoAcceptProvider()
		}
		_ = eng.UpdateSettings(deviceName, absDir, ask)
	}
	return nil
}

func (m *Module) promptSaveAsAirDropFilesAsync(dir string, fileNames []string) {
	if m.opts.AutoSaveReceiveDirProvider == nil || m.opts.AutoSaveReceiveDirProvider() || m.opts.SaveAsPrompter == nil {
		return
	}
	names := append([]string(nil), fileNames...)
	go func() {
		for _, rawName := range names {
			name := filepath.Base(strings.TrimSpace(rawName))
			if name == "" || name == "." {
				continue
			}
			srcPath := filepath.Join(dir, name)
			if _, err := os.Lstat(srcPath); err != nil {
				continue
			}
			targetPath, selected, err := m.opts.SaveAsPrompter(dir, name)
			if err != nil || !selected || strings.TrimSpace(targetPath) == "" {
				continue
			}
			if strings.EqualFold(filepath.Clean(srcPath), filepath.Clean(targetPath)) {
				continue
			}
			if err := os.MkdirAll(filepath.Dir(targetPath), 0o700); err != nil {
				continue
			}
			if err := os.Rename(srcPath, targetPath); err != nil {
				if copyErr := copyFileStreaming(srcPath, targetPath); copyErr == nil {
					_ = os.Remove(srcPath)
				}
			}
		}
	}()
}

// ApplyConfig applies updated plugin settings live.
func (m *Module) ApplyConfig(raw map[string]any) {
	cfg := ParsePluginConfig(raw)
	m.applyParsedConfig(cfg)
}

func (m *Module) applyParsedConfig(cfg PluginConfig) {
	m.mu.Lock()
	prevMode := m.cfg.Mode
	prevAppleID := m.cfg.AppleIDEnabled
	prevReceive := m.cfg.ReceiveMode
	m.cfg = cfg
	m.runtimePaths = DiscoverRuntime(cfg.RuntimeDir, m.opts.Executable)
	enabled := m.enabled
	eng := m.engine
	deviceName := m.resolveDeviceNameLocked()
	receiveDir := m.receiveDir
	m.mu.Unlock()

	if enabled && m.pipe != nil && prevMode != cfg.Mode {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if m.pipe.Available(ctx) {
			_ = m.pipe.SetMode(ctx, cfg.Mode)
		}
	}
	if enabled && eng != nil && eng.Running() {
		if prevAppleID != cfg.AppleIDEnabled || prevReceive != cfg.ReceiveMode {
			m.restartEnginePreservingLook(context.Background())
		} else {
			ask := true
			if m.opts.AutoAcceptProvider != nil {
				ask = !m.opts.AutoAcceptProvider()
			}
			_ = eng.UpdateSettings(deviceName, receiveDir, ask)
		}
	}
	m.refreshHardwareLockedSnapshot(context.Background())
	m.mu.Lock()
	shouldAutoListen := m.enabled && m.cfg.DiscoverableDefault && !m.manuallyPaused && m.discoverable == "off"
	isListening := m.enabled && m.discoverable == "everyone"
	m.mu.Unlock()
	if shouldAutoListen && m.pipe != nil && m.pipe.Available(context.Background()) {
		_ = m.setDiscoverable(context.Background(), "everyone", 0)
		return
	}
	if isListening {
		_ = m.ensureEngineStarted(context.Background())
	}
	m.broadcastUpdate()
}

// QueuePaths validates and stages local regular files for AirDrop sending (used by -airdrop-send).
func (m *Module) QueuePaths(rawPaths []string) ([]QueuedFile, error) {
	cleanPaths, err := native.ValidateSharePaths(rawPaths)
	if err != nil {
		return nil, err
	}
	staged := make([]QueuedFile, 0, len(cleanPaths))
	for _, p := range cleanPaths {
		info, statErr := os.Stat(p)
		if statErr != nil {
			return nil, errors.New("file does not exist")
		}
		staged = append(staged, QueuedFile{
			ID:   newID(),
			Name: filepath.Base(p),
			Size: info.Size(),
			path: p,
		})
	}
	m.mu.Lock()
	m.queuedFiles = append([]QueuedFile(nil), staged...)
	m.mu.Unlock()
	m.broadcastUpdate()
	return staged, nil
}

// Snapshot returns a thread-safe view of current AirDrop status.
func (m *Module) Snapshot(ctx context.Context) StatusSnapshot {
	m.refreshHardwareLockedSnapshot(ctx)

	m.mu.Lock()
	appleExe := m.runtimePaths.AppleIDExe
	m.mu.Unlock()

	var idStatus AppleIdentityStatus
	if m.appleID != nil {
		idStatus = m.appleID.Status(appleExe)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	remaining := 0
	var untilCopy *time.Time
	if m.discoverable == "everyone" && m.discoverableUntil != nil {
		diff := int(m.discoverableUntil.Sub(now).Seconds())
		if diff <= 0 {
			m.discoverable = "off"
			m.discoverableUntil = nil
			m.stopDiscoverableTimerLocked()
		} else {
			remaining = diff
			t := *m.discoverableUntil
			untilCopy = &t
		}
	}

	deviceName := m.resolveDeviceNameLocked()

	var restoreCopy *RestoreResult
	if m.lastRestore != nil {
		cp := *m.lastRestore
		restoreCopy = &cp
	}

	mode := m.cfg.Mode
	if !m.enabled {
		mode = "off"
	}

	appleIDEnabled := m.cfg.AppleIDEnabled && idStatus.Present
	receiveMode := "everyone"
	if appleIDEnabled && m.cfg.ReceiveMode == "contacts" {
		receiveMode = "contacts"
	}

	cards := make([]PipeCardCandidate, len(m.cards))
	copy(cards, m.cards)
	wifiNetworks := make([]PipeWiFiNetwork, len(m.wifiNetworks))
	copy(wifiNetworks, m.wifiNetworks)
	wifiKnown := make([]PipeKnownNetwork, len(m.wifiKnownNetworks))
	copy(wifiKnown, m.wifiKnownNetworks)
	peers := make([]PeerDevice, len(m.peers))
	copy(peers, m.peers)
	transfers := make([]TransferItem, len(m.transfers))
	copy(transfers, m.transfers)
	queued := make([]QueuedFile, len(m.queuedFiles))
	copy(queued, m.queuedFiles)

	return StatusSnapshot{
		Enabled:                      m.enabled,
		DeviceName:                   deviceName,
		ServiceConnected:             m.serviceConnected,
		ServiceState:                 m.serviceState,
		RuntimeFound:                 m.runtimePaths.Ready || m.runtimePaths.ServiceExe != "" || m.runtimePaths.EngineBinary != "" || m.runtimePaths.EngineScript != "",
		RuntimeSource:                m.runtimePaths.DiscoveredFrom,
		EngineReady:                  m.runtimePaths.HasPythonEngine() || m.runtimePaths.EngineBinary != "",
		DriverState:                  m.driverState,
		Mode:                         mode,
		EffectiveMode:                m.effectiveMode,
		ActiveNIC:                    m.activeNIC,
		WiFiState:                    m.wifiState,
		WiFiSSID:                     m.wifiSSID,
		WiFiScanning:                 m.wifiScanning,
		WiFiError:                    m.wifiError,
		WiFiNetworks:                 wifiNetworks,
		WiFiKnownNetworks:            wifiKnown,
		Channel:                      m.channel,
		Cards:                        cards,
		BluetoothReady:               m.bluetoothReady,
		Discoverable:                 m.discoverable,
		DiscoverableUntil:            untilCopy,
		DiscoverableRemainingSeconds: remaining,
		AppleIDEnabled:               appleIDEnabled,
		ReceiveMode:                  receiveMode,
		AppleIdentity:                idStatus,
		Notice:                       m.notice,
		StandaloneConflict:           m.standaloneConflict,
		ServicePathMismatch:          m.servicePathMismatch,
		RuntimeManaged:               m.runtimePaths.ManagedByLocalBridge,
		RuntimeState:                 m.runtimeState,
		LastRestore:                  restoreCopy,
		Peers:                        peers,
		Transfers:                    transfers,
		QueuedFiles:                  queued,
	}
}

// EnqueueIncoming registers an incoming AirDrop offer and honors LocalBridge auto_accept.
func (m *Module) EnqueueIncoming(ctx context.Context, peerName, fileName string, size int64, stagedTempPath string) (TransferItem, error) {
	safeName, err := SanitizeReceiveFilename(fileName)
	if err != nil {
		return TransferItem{}, err
	}
	if strings.TrimSpace(peerName) == "" {
		peerName = "Apple Device"
	}
	now := m.now()
	item := TransferItem{
		ID:          newID(),
		Direction:   "receive",
		PeerName:    peerName,
		FileName:    safeName,
		Size:        size,
		Progress:    0,
		Status:      "pending_approval",
		CreatedAt:   now,
		UpdatedAt:   now,
		stagedPath:  stagedTempPath,
		deleteStage: true,
	}

	autoAccept := false
	if m.opts.AutoAcceptProvider != nil {
		autoAccept = m.opts.AutoAcceptProvider()
	}

	m.mu.Lock()
	m.transfers = append([]TransferItem{item}, m.transfers...)
	m.mu.Unlock()

	if autoAccept {
		updated, accErr := m.decideReceive(item.ID, "accept")
		if accErr != nil {
			return updated, accErr
		}
		return updated, nil
	}

	if m.opts.Bus != nil {
		m.opts.Bus.Publish(eventbus.Event{
			Type: eventbus.FileReceiveRequested,
			Data: map[string]any{"source": "airdrop", "file_name": safeName, "peer_name": peerName},
		})
	}
	m.broadcastUpdate()
	return item, nil
}

func (m *Module) ensureServiceRunning(ctx context.Context) {
	if m.pipe != nil && m.pipe.Available(ctx) {
		return
	}
	if m.tryStartServiceFn == nil {
		return
	}
	state := ""
	switch {
	case m.queryServiceDetailsFn != nil:
		state = m.queryServiceDetailsFn(ctx).State
	case m.queryServiceStateFn != nil:
		state = m.queryServiceStateFn(ctx)
	default:
		return
	}
	if state != "stopped" {
		return
	}
	if err := m.tryStartServiceFn(ctx); err != nil {
		m.logger.Debug("best-effort start NekoDropService failed", "error", err)
		return
	}
	deadline := time.Now().Add(800 * time.Millisecond)
	for time.Now().Before(deadline) {
		if m.pipe != nil && m.pipe.Available(ctx) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func (m *Module) refreshHardwareLockedSnapshot(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	cfgRuntimeDir := m.cfg.RuntimeDir
	ready := m.runtimePaths.Ready
	m.mu.Unlock()

	var rediscovered *RuntimePaths
	if !ready {
		rp := DiscoverRuntime(cfgRuntimeDir, m.opts.Executable)
		rediscovered = &rp
	}

	queryCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()

	var (
		connected  bool
		ps         PipeStatus
		cards      []PipeCardCandidate
		svcDetails ServiceDetails
		conflict   bool
	)
	if m.pipe != nil {
		if st, err := m.pipe.Status(queryCtx); err == nil {
			connected = true
			ps = st
			svcDetails.State = "running"
			if c, err := m.pipe.Cards(queryCtx); err == nil {
				cards = c.Candidates
			}
		}
	}

	hasServicePathInfo := m.queryServiceDetailsFn != nil
	if m.queryServiceDetailsFn != nil {
		svcDetails = m.queryServiceDetailsFn(ctx)
		if connected && (svcDetails.State == "" || svcDetails.State == "not_installed") {
			svcDetails.State = "running"
		}
	} else if !connected {
		if m.queryServiceStateFn != nil {
			svcDetails.State = m.queryServiceStateFn(ctx)
		} else {
			svcDetails.State = "not_installed"
		}
	}
	if m.detectConflictFn != nil {
		conflict = m.detectConflictFn(ctx)
	}

	bundledDir, _ := ResolveBundledRuntimeDir(m.opts.Executable)
	configuredDir, _ := ValidateRuntimeDir(cfgRuntimeDir)
	var bundledPaths, configuredPaths RuntimePaths
	var bundledOK, configuredOK bool
	if bundledDir != "" {
		bundledPaths, bundledOK = inspectRuntimeDir(bundledDir, "bundled")
	}
	if configuredDir != "" {
		configuredPaths, configuredOK = inspectRuntimeDir(configuredDir, "configured")
	}
	eval := evaluateRuntimeState(runtimeEvalInput{
		BundledDir:      bundledDir,
		ConfiguredDir:   configuredDir,
		BundledPaths:    bundledPaths,
		BundledOK:       bundledOK,
		ConfiguredPaths: configuredPaths,
		ConfiguredOK:    configuredOK,
		Service:         svcDetails,
		Conflict:        conflict,
	})
	if !hasServicePathInfo && (svcDetails.State == "running" || svcDetails.State == "stopped") {
		eval.ServicePathMismatch = false
		if eval.State == "path_mismatch" {
			eval.State = "ready"
		}
	}

	svcState := svcDetails.State

	m.mu.Lock()
	defer m.mu.Unlock()
	if rediscovered != nil {
		m.runtimePaths = *rediscovered
	}
	m.serviceConnected = connected
	m.serviceState = svcState
	m.standaloneConflict = eval.ConflictDetected
	m.servicePathMismatch = eval.ServicePathMismatch
	m.runtimeState = eval.State
	if connected {
		if len(cards) > 0 {
			m.cards = append([]PipeCardCandidate(nil), cards...)
		}
		m.activeNIC = ps.Card
		m.wifiState = ps.WiFi
		m.wifiSSID = ps.SSID
		m.wifiScanning = ps.Scanning
		m.wifiError = ps.WiFiError
		if ps.Networks != nil {
			m.wifiNetworks = append([]PipeWiFiNetwork(nil), ps.Networks...)
		} else {
			m.wifiNetworks = []PipeWiFiNetwork{}
		}
		if ps.KnownNetworks != nil {
			m.wifiKnownNetworks = append([]PipeKnownNetwork(nil), ps.KnownNetworks...)
		} else {
			m.wifiKnownNetworks = []PipeKnownNetwork{}
		}
		m.channel = ps.Channel
		m.effectiveMode = ps.EffectiveMode
		switch ps.Radio {
		case "on", "starting":
			m.driverState = "awdl_active"
		case "error":
			m.driverState = "unavailable"
			if ps.Detail != "" {
				m.notice = ps.Detail
			}
		default:
			m.driverState = "oem_windows"
		}
		if ps.ConcurrentError != "" {
			m.notice = ps.ConcurrentError
		} else if m.enabled && eval.ConflictDetected && (m.notice == "" || isOfflineNotice(m.notice)) {
			m.notice = eval.ConflictDetail
		} else if m.enabled && eval.ServicePathMismatch && (m.notice == "" || isOfflineNotice(m.notice)) {
			m.notice = eval.Notice
		} else if !eval.ConflictDetected && !eval.ServicePathMismatch && ps.Radio != "error" && isOfflineNotice(m.notice) {
			m.notice = ""
		}
	} else {
		m.wifiSSID = ""
		m.wifiScanning = false
		m.wifiError = ""
		m.wifiNetworks = []PipeWiFiNetwork{}
		m.wifiKnownNetworks = []PipeKnownNetwork{}
		if m.driverState == "awdl_active" {
			m.driverState = "oem_windows"
		}
		if m.enabled {
			runtimeFound := m.runtimePaths.Ready || m.runtimePaths.ServiceExe != "" || m.runtimePaths.EngineBinary != "" || m.runtimePaths.EngineScript != ""
			switch {
			case eval.ConflictDetected:
				m.notice = eval.ConflictDetail
			case eval.ServicePathMismatch:
				m.notice = eval.Notice
			case svcState == "stopped":
				m.notice = "NekoDropService 已安装但未启动，请以管理员权限启动 NekoDropService 服务后点击重新检测。"
			case svcState == "not_installed":
				if !runtimeFound {
					m.notice = "未检测到 NekoDropService Sidecar 运行时；请先安装 NekoDropService（nekodrop 网卡服务）或在「扩展」详情中配置运行时目录。"
				} else {
					m.notice = "未检测到已注册的 NekoDropService Windows 服务，网卡当前保持 Windows 原厂驱动。"
				}
			case svcState == "unsupported":
				m.notice = "AirDrop 网卡侧车服务仅支持 Windows 平台。"
			default:
				m.notice = "NekoDropService 控制管道未连接，网卡当前保持 Windows 原厂驱动。"
			}
		}
	}
}

func isOfflineNotice(notice string) bool {
	return strings.HasPrefix(notice, "未检测到") ||
		strings.HasPrefix(notice, "NekoDropService ") ||
		strings.HasPrefix(notice, "检测到独立版") ||
		strings.HasPrefix(notice, "检测到 NekoDropService") ||
		strings.HasPrefix(notice, "AirDrop 网卡侧车")
}

func (m *Module) setDiscoverable(ctx context.Context, mode string, durationSeconds int) error {
	m.mu.Lock()
	if !m.enabled {
		m.mu.Unlock()
		return errors.New("airdrop plugin is disabled")
	}
	m.mu.Unlock()

	if mode == "everyone" && (m.pipe == nil || !m.pipe.Available(ctx)) {
		return errors.New("NekoDropService Sidecar 服务离线，无法开启 Apple AWDL 广播；请先安装或启动 NekoDropService")
	}

	m.mu.Lock()
	modeCfg := m.cfg.Mode
	if modeCfg == "" {
		modeCfg = "ondemand"
	}
	if mode == "everyone" {
		m.manuallyPaused = false
		m.stopDiscoverableTimerLocked()
		m.serviceConnected = true
		m.discoverable = "everyone"
		m.bluetoothReady = true
		if durationSeconds > 0 {
			until := m.now().Add(time.Duration(durationSeconds) * time.Second)
			m.discoverableUntil = &until
			m.discoverableTimer = time.AfterFunc(time.Duration(durationSeconds)*time.Second, func() {
				m.expireDiscoverable()
			})
		} else {
			m.discoverableUntil = nil
			m.discoverableTimer = nil
		}
	} else {
		m.manuallyPaused = true
		m.discoverable = "off"
		m.discoverableUntil = nil
		m.looking = false
		m.stopDiscoverableTimerLocked()
	}
	paths := m.runtimePaths
	eng := m.engine
	m.mu.Unlock()

	if mode == "everyone" {
		if m.pipe != nil && m.pipe.Available(ctx) {
			_ = m.pipe.ClientOpen(ctx)
			_ = m.pipe.SetMode(ctx, modeCfg)
			_ = m.pipe.Wake(ctx)
		}
		if err := m.ensureEngineStarted(ctx); err != nil {
			m.mu.Lock()
			m.notice = err.Error()
			m.mu.Unlock()
		} else if eng != nil && eng.Running() {
			if err := eng.Look(true); err == nil {
				m.mu.Lock()
				m.looking = true
				m.mu.Unlock()
			}
		}
	} else {
		if eng != nil && eng.Running() {
			_ = eng.Look(false)
		}
		m.stopEngine()
		if modeCfg == "ondemand" && m.pipe != nil && m.pipe.Available(ctx) {
			// In ondemand mode, pausing listening returns the Wi-Fi card to Windows OEM promptly.
			_ = m.restorer.ResetAndGiveBack(ctx, paths, m.pipe)
		}
	}
	m.refreshHardwareLockedSnapshot(ctx)
	m.broadcastUpdate()
	return nil
}

func (m *Module) expireDiscoverable() {
	m.mu.Lock()
	if m.discoverable != "everyone" {
		m.mu.Unlock()
		return
	}
	m.discoverable = "off"
	m.discoverableUntil = nil
	m.discoverableTimer = nil
	m.looking = false
	isOnDemand := m.cfg.Mode == "ondemand"
	paths := m.runtimePaths
	eng := m.engine
	m.mu.Unlock()

	if eng != nil && eng.Running() {
		_ = eng.Look(false)
	}
	if isOnDemand {
		m.stopEngine()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = m.restorer.ResetAndGiveBack(ctx, paths, m.pipe)
	}
	m.broadcastUpdate()
}

func (m *Module) stopDiscoverableTimerLocked() {
	if m.discoverableTimer != nil {
		m.discoverableTimer.Stop()
		m.discoverableTimer = nil
	}
	m.discoverable = "off"
	m.discoverableUntil = nil
}

func (m *Module) stopEngine() {
	m.mu.Lock()
	eng := m.engine
	m.looking = false
	m.awdlLinkUp = false
	m.mu.Unlock()

	if eng != nil && eng.Running() {
		if err := eng.Stop(); err != nil {
			m.logger.Debug("failed stopping AirDrop Python engine", "error", err)
		}
	}
}

func (m *Module) resolveDeviceNameLocked() string {
	deviceName := strings.TrimSpace(m.cfg.DeviceName)
	if deviceName == "" {
		deviceName = strings.TrimSpace(m.opts.DeviceName)
	}
	if deviceName == "" {
		if host, err := os.Hostname(); err == nil {
			deviceName = host
		} else {
			deviceName = "Windows PC"
		}
	}
	return deviceName
}

func (m *Module) ensureEngineStarted(ctx context.Context) error {
	m.mu.Lock()
	appleExe := m.runtimePaths.AppleIDExe
	m.mu.Unlock()

	var idStatus AppleIdentityStatus
	var idDir string
	if m.appleID != nil {
		idStatus = m.appleID.Status(appleExe)
		idDir = m.appleID.IdentityDir()
	}

	m.mu.Lock()
	if !m.enabled || !m.serviceConnected {
		m.mu.Unlock()
		return nil
	}
	if m.engine == nil || !m.runtimePaths.HasPythonEngine() {
		m.mu.Unlock()
		return nil
	}
	if m.engine.Running() {
		eng := m.engine
		wantLook := m.discoverable == "everyone" || (m.activeSSE > 0 && (m.driverState == "awdl_active" || m.awdlLinkUp))
		m.mu.Unlock()
		if wantLook {
			_ = eng.Look(true)
		}
		return nil
	}
	ask := true
	if m.opts.AutoAcceptProvider != nil {
		ask = !m.opts.AutoAcceptProvider()
	}
	var identityDir, receiveMode string
	if m.cfg.AppleIDEnabled && idStatus.Present && idDir != "" {
		identityDir = idDir
		if m.cfg.ReceiveMode == "contacts" {
			receiveMode = "contacts"
		} else {
			receiveMode = "everyone"
		}
	}
	opts := EngineStartOptions{
		PythonExe:    m.runtimePaths.PythonExe,
		EngineScript: m.runtimePaths.EngineScript,
		OpenSSLDir:   m.runtimePaths.OpenSSLDir,
		DeviceName:   m.resolveDeviceNameLocked(),
		ReceiveDir:   m.receiveDir,
		ServiceID:    m.serviceID,
		Ask:          ask,
		IdentityDir:  identityDir,
		ReceiveMode:  receiveMode,
	}
	eng := m.engine
	wantLook := m.discoverable == "everyone" || (m.activeSSE > 0 && (m.driverState == "awdl_active" || m.awdlLinkUp))
	m.mu.Unlock()

	if err := eng.Start(opts, m.handleEngineEvent, m.handleEngineExit); err != nil {
		return err
	}
	if wantLook {
		_ = eng.Look(true)
	}
	return nil
}

func (m *Module) restartEnginePreservingLook(ctx context.Context) {
	m.mu.Lock()
	enabled := m.enabled
	svcConn := m.serviceConnected
	eng := m.engine
	wasRunning := eng != nil && eng.Running()
	wasLooking := m.looking || m.discoverable == "everyone"
	m.mu.Unlock()

	if !enabled || !svcConn || !wasRunning {
		m.broadcastUpdate()
		return
	}

	m.stopEngine()
	if err := m.ensureEngineStarted(ctx); err != nil {
		m.mu.Lock()
		m.notice = err.Error()
		m.mu.Unlock()
		m.broadcastUpdate()
		return
	}
	if wasLooking && eng != nil && eng.Running() {
		if err := eng.Look(true); err == nil {
			m.mu.Lock()
			m.looking = true
			m.mu.Unlock()
		}
	}
	m.broadcastUpdate()
}

func (m *Module) handleStatus(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, m.Snapshot(r.Context()))
}

func (m *Module) handleCards(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	if m.pipe == nil || !m.pipe.Available(r.Context()) {
		writeJSON(w, http.StatusOK, map[string]any{
			"connected":  false,
			"candidates": []PipeCardCandidate{},
		})
		return
	}
	cards, err := m.pipe.Cards(r.Context())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"connected":  false,
			"candidates": []PipeCardCandidate{},
		})
		return
	}
	m.mu.Lock()
	candidates := make([]PipeCardCandidate, len(cards.Candidates))
	copy(candidates, cards.Candidates)
	m.cards = candidates
	m.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"connected":  true,
		"candidates": candidates,
	})
}

func (m *Module) handleEvents(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	ch, unsubscribe := m.subscribeEvents()
	defer unsubscribe()

	m.mu.Lock()
	m.activeSSE++
	enabled := m.enabled
	serviceConnected := m.serviceConnected
	hasEngine := m.runtimePaths.HasPythonEngine()
	eng := m.engine
	awdlReady := m.discoverable == "everyone"
	m.mu.Unlock()

	if enabled && serviceConnected && hasEngine && awdlReady {
		if err := m.ensureEngineStarted(r.Context()); err == nil && eng != nil && eng.Running() {
			_ = eng.Look(true)
		}
	}

	defer func() {
		m.mu.Lock()
		if m.activeSSE > 0 {
			m.activeSSE--
		}
		shouldStopLooking := m.activeSSE == 0 && m.discoverable != "everyone"
		engRef := m.engine
		m.mu.Unlock()
		if shouldStopLooking && engRef != nil && engRef.Running() {
			_ = engRef.Look(false)
		}
	}()

	sendSnapshot := func() bool {
		payload, err := json.Marshal(m.Snapshot(r.Context()))
		if err != nil {
			return true
		}
		if _, err := fmt.Fprintf(w, "event: status\ndata: %s\n\n", payload); err != nil {
			return false
		}
		_ = rc.Flush()
		return true
	}

	if !sendSnapshot() {
		return
	}

	ticker := time.NewTicker(sseKeepaliveInterval)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case _, ok := <-ch:
			if !ok {
				return
			}
			if !sendSnapshot() {
				return
			}
		case <-ticker.C:
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return
			}
			_ = rc.Flush()
		}
	}
}

func (m *Module) handleDiscoverable(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	body := http.MaxBytesReader(w, r.Body, 16*1024)
	var req struct {
		Mode            string `json:"mode"`
		DurationSeconds int    `json:"duration_seconds"`
	}
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid discoverable payload", r)
		return
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != "everyone" && mode != "off" {
		writeError(w, http.StatusBadRequest, "mode must be everyone or off", r)
		return
	}
	if err := m.setDiscoverable(r.Context(), mode, req.DurationSeconds); err != nil {
		writeError(w, http.StatusConflict, err.Error(), r)
		return
	}
	writeJSON(w, http.StatusOK, m.Snapshot(r.Context()))
}

func (m *Module) persistConfigPatch(ctx context.Context, patch map[string]any) error {
	if m.opts.ConfigSaver != nil {
		return m.opts.ConfigSaver(patch)
	}
	m.mu.Lock()
	next := m.cfg
	m.mu.Unlock()
	if mode, ok := patch["mode"].(string); ok {
		next.Mode = mode
	}
	if v, ok := patch["apple_id_enabled"].(bool); ok {
		next.AppleIDEnabled = v
	}
	if recv, ok := patch["receive_mode"].(string); ok {
		next.ReceiveMode = recv
	}
	m.applyParsedConfig(next)
	_ = ctx
	return nil
}

func (m *Module) handleMode(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	body := http.MaxBytesReader(w, r.Body, 8*1024)
	var req struct {
		Mode string `json:"mode"`
	}
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid mode payload", r)
		return
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != "ondemand" && mode != "concurrent" {
		writeError(w, http.StatusBadRequest, "mode must be ondemand or concurrent", r)
		return
	}
	if err := m.persistConfigPatch(r.Context(), map[string]any{"mode": mode}); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), r)
		return
	}
	writeJSON(w, http.StatusOK, m.Snapshot(r.Context()))
}

func (m *Module) handleIdentityMode(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	body := http.MaxBytesReader(w, r.Body, 8*1024)
	var req struct {
		AppleIDEnabled *bool  `json:"apple_id_enabled"`
		ReceiveMode    string `json:"receive_mode"`
	}
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid identity mode payload", r)
		return
	}

	m.mu.Lock()
	nextEnabled := m.cfg.AppleIDEnabled
	nextReceive := m.cfg.ReceiveMode
	appleExe := m.runtimePaths.AppleIDExe
	m.mu.Unlock()

	if req.AppleIDEnabled != nil {
		nextEnabled = *req.AppleIDEnabled
	}
	if strings.TrimSpace(req.ReceiveMode) != "" {
		rm := strings.ToLower(strings.TrimSpace(req.ReceiveMode))
		if rm != "everyone" && rm != "contacts" {
			writeError(w, http.StatusBadRequest, "receive_mode must be everyone or contacts", r)
			return
		}
		nextReceive = rm
	}
	if !nextEnabled {
		nextReceive = "everyone"
	}

	if nextEnabled {
		if m.appleID == nil || !m.appleID.Status(appleExe).Present {
			writeErrorWithCode(w, http.StatusConflict, "identity_not_configured", "未配置 Apple 证书身份，请先在「扩展 → AirDrop」设置中登录 Apple ID 或从 Mac 导入证书", r)
			return
		}
	}

	if err := m.persistConfigPatch(r.Context(), map[string]any{
		"apple_id_enabled": nextEnabled,
		"receive_mode":     nextReceive,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), r)
		return
	}
	writeJSON(w, http.StatusOK, m.Snapshot(r.Context()))
}

func (m *Module) handleIdentitySignIn(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	if m.appleID == nil {
		writeError(w, http.StatusServiceUnavailable, "apple identity manager is unavailable", r)
		return
	}
	body := http.MaxBytesReader(w, r.Body, 16*1024)
	var req struct {
		Email         string `json:"email"`
		Password      string `json:"password"`
		Region        string `json:"region,omitempty"`
		CountryCode   string `json:"country_code,omitempty"`
		ClientProfile string `json:"client_profile,omitempty"`
		ClientInfo    string `json:"client_info,omitempty"`
		UserAgent     string `json:"user_agent,omitempty"`
	}
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid sign-in payload", r)
		return
	}

	m.mu.Lock()
	appleExe := m.runtimePaths.AppleIDExe
	if appleExe == "" {
		m.runtimePaths = DiscoverRuntime(m.cfg.RuntimeDir, m.opts.Executable)
		appleExe = m.runtimePaths.AppleIDExe
	}
	m.mu.Unlock()

	signInOpts := AppleSignInOptions{
		Region:        req.Region,
		CountryCode:   req.CountryCode,
		ClientProfile: req.ClientProfile,
		ClientInfo:    req.ClientInfo,
		UserAgent:     req.UserAgent,
	}
	err := m.appleID.StartSignIn(appleExe, req.Email, req.Password, signInOpts, func() {
		st := m.appleID.Status(appleExe)
		if st.SignInState == "done" {
			m.mu.Lock()
			active := m.cfg.AppleIDEnabled
			m.mu.Unlock()
			if active {
				m.restartEnginePreservingLook(context.Background())
				return
			}
		}
		m.broadcastUpdate()
	})
	req.Password = ""
	if err != nil {
		writeAppleIDError(w, err, r)
		return
	}
	writeJSON(w, http.StatusAccepted, m.Snapshot(r.Context()))
}

func (m *Module) handleIdentityCode(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	if m.appleID == nil {
		writeError(w, http.StatusServiceUnavailable, "apple identity manager is unavailable", r)
		return
	}
	body := http.MaxBytesReader(w, r.Body, 4*1024)
	var req struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid code payload", r)
		return
	}
	if err := m.appleID.SubmitCode(req.Code); err != nil {
		writeAppleIDError(w, err, r)
		return
	}
	m.broadcastUpdate()
	writeJSON(w, http.StatusOK, m.Snapshot(r.Context()))
}

func (m *Module) handleIdentityCancel(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	if m.appleID != nil {
		if err := m.appleID.CancelSignIn(); err != nil {
			writeAppleIDError(w, err, r)
			return
		}
	}
	m.broadcastUpdate()
	writeJSON(w, http.StatusOK, m.Snapshot(r.Context()))
}

func (m *Module) handleIdentityRefresh(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	if m.appleID == nil {
		writeError(w, http.StatusServiceUnavailable, "apple identity manager is unavailable", r)
		return
	}
	m.mu.Lock()
	appleExe := m.runtimePaths.AppleIDExe
	if appleExe == "" {
		m.runtimePaths = DiscoverRuntime(m.cfg.RuntimeDir, m.opts.Executable)
		appleExe = m.runtimePaths.AppleIDExe
	}
	active := m.cfg.AppleIDEnabled
	m.mu.Unlock()

	if _, err := m.appleID.Refresh(appleExe); err != nil {
		writeAppleIDError(w, err, r)
		return
	}
	if active {
		m.restartEnginePreservingLook(r.Context())
	} else {
		m.broadcastUpdate()
	}
	writeJSON(w, http.StatusOK, m.Snapshot(r.Context()))
}

func (m *Module) handleIdentitySignOut(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	if m.appleID == nil {
		writeError(w, http.StatusServiceUnavailable, "apple identity manager is unavailable", r)
		return
	}
	m.mu.Lock()
	appleExe := m.runtimePaths.AppleIDExe
	wasAppleIDEnabled := m.cfg.AppleIDEnabled || m.cfg.ReceiveMode == "contacts"
	m.mu.Unlock()

	if err := m.appleID.SignOut(appleExe); err != nil {
		writeAppleIDError(w, err, r)
		return
	}
	if wasAppleIDEnabled {
		_ = m.persistConfigPatch(r.Context(), map[string]any{
			"apple_id_enabled": false,
			"receive_mode":     "everyone",
		})
	}
	m.restartEnginePreservingLook(r.Context())
	writeJSON(w, http.StatusOK, m.Snapshot(r.Context()))
}

func (m *Module) handleIdentityImportMac(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	if m.appleID == nil {
		writeError(w, http.StatusServiceUnavailable, "apple identity manager is unavailable", r)
		return
	}

	var req MacImportRequest
	var cleanupTmp string
	defer func() {
		if cleanupTmp != "" {
			_ = os.RemoveAll(cleanupTmp)
		}
	}()

	contentType := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(contentType, "multipart/form-data") {
		reader, err := r.MultipartReader()
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid multipart Mac import payload", r)
			return
		}
		tmpDir, tmpErr := os.MkdirTemp("", "localbridge-mac-import-*")
		if tmpErr != nil {
			writeError(w, http.StatusInternalServerError, "failed to allocate import staging directory", r)
			return
		}
		cleanupTmp = tmpDir
		const maxPartBytes = 16 << 20 // 16 MiB
		for {
			part, partErr := reader.NextPart()
			if errors.Is(partErr, io.EOF) {
				break
			}
			if partErr != nil {
				writeError(w, http.StatusBadRequest, "failed to read Mac import stream", r)
				return
			}
			field := part.FormName()
			if field == "passphrase" {
				data, _ := io.ReadAll(io.LimitReader(part, 1024))
				req.Passphrase = string(data)
				_ = part.Close()
				continue
			}
			var destName string
			switch field {
			case "certificate":
				destName = "certificate.pem"
			case "key":
				destName = "key.pem"
			case "record":
				destName = recordCmsFileName
			case "contacts":
				destName = "contacts.vcf"
			default:
				_ = part.Close()
				continue
			}
			data, readErr := io.ReadAll(io.LimitReader(part, maxPartBytes+1))
			_ = part.Close()
			if readErr != nil || int64(len(data)) > maxPartBytes {
				writeError(w, http.StatusBadRequest, "uploaded certificate or contacts file exceeds size limit", r)
				return
			}
			destPath := filepath.Join(tmpDir, destName)
			if writeErr := os.WriteFile(destPath, data, 0o600); writeErr != nil {
				writeError(w, http.StatusInternalServerError, "failed to stage Mac import file", r)
				return
			}
			clear(data)
			if field == "contacts" {
				req.ContactsFile = destPath
			}
		}
		req.Folder = tmpDir
	} else {
		body := http.MaxBytesReader(w, r.Body, 32*1024)
		if err := json.NewDecoder(body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid Mac import payload", r)
			return
		}
	}

	if _, err := m.appleID.ImportMac(req); err != nil {
		req.Passphrase = ""
		writeAppleIDError(w, err, r)
		return
	}
	req.Passphrase = ""

	m.mu.Lock()
	active := m.cfg.AppleIDEnabled
	m.mu.Unlock()
	if active {
		m.restartEnginePreservingLook(r.Context())
	} else {
		m.broadcastUpdate()
	}
	writeJSON(w, http.StatusOK, m.Snapshot(r.Context()))
}

func (m *Module) handleIdentityImportContacts(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	if m.appleID == nil {
		writeError(w, http.StatusServiceUnavailable, "apple identity manager is unavailable", r)
		return
	}

	contentType := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	var importErr error
	if strings.HasPrefix(contentType, "multipart/form-data") {
		reader, err := r.MultipartReader()
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid multipart contacts payload", r)
			return
		}
		const maxVCFBytes = 16 << 20 // 16 MiB
		var vcfData []byte
		for {
			part, partErr := reader.NextPart()
			if errors.Is(partErr, io.EOF) {
				break
			}
			if partErr != nil {
				writeError(w, http.StatusBadRequest, "failed to read contacts upload", r)
				return
			}
			if part.FormName() != "file" && part.FileName() == "" {
				_ = part.Close()
				continue
			}
			data, readErr := io.ReadAll(io.LimitReader(part, maxVCFBytes+1))
			_ = part.Close()
			if readErr != nil || int64(len(data)) > maxVCFBytes {
				writeError(w, http.StatusBadRequest, "contacts file exceeds 16 MiB limit", r)
				return
			}
			vcfData = data
			break
		}
		if len(vcfData) == 0 {
			writeError(w, http.StatusBadRequest, "contacts .vcf file is required", r)
			return
		}
		_, importErr = m.appleID.ImportContactsData(vcfData)
	} else {
		body := http.MaxBytesReader(w, r.Body, 32*1024)
		var req struct {
			Path string `json:"path"`
		}
		if err := json.NewDecoder(body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid contacts import payload", r)
			return
		}
		_, importErr = m.appleID.ImportContacts(req.Path)
	}

	if importErr != nil {
		writeAppleIDError(w, importErr, r)
		return
	}

	m.mu.Lock()
	active := m.cfg.AppleIDEnabled
	m.mu.Unlock()
	if active {
		m.restartEnginePreservingLook(r.Context())
	} else {
		m.broadcastUpdate()
	}
	writeJSON(w, http.StatusOK, m.Snapshot(r.Context()))
}

func writeAppleIDError(w http.ResponseWriter, err error, r *http.Request) {
	var ae *AppleIDError
	if errors.As(err, &ae) {
		status := http.StatusBadRequest
		switch ae.Code {
		case "busy", "not_waiting_code", "code_already_submitted", "no_identity", "no_tool", "signed_out":
			status = http.StatusConflict
		case "write_failed":
			status = http.StatusInternalServerError
		}
		writeErrorWithCode(w, status, ae.Code, ae.Message, r)
		return
	}
	writeError(w, http.StatusBadRequest, err.Error(), r)
}

func (m *Module) handleQueue(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	body := http.MaxBytesReader(w, r.Body, 128*1024)
	var req struct {
		Paths []string `json:"paths"`
	}
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid queue payload", r)
		return
	}
	staged, err := m.QueuePaths(req.Paths)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"queued_files": staged,
	})
}

func (m *Module) handleClearQueue(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	m.mu.Lock()
	m.queuedFiles = []QueuedFile{}
	m.mu.Unlock()
	m.broadcastUpdate()
	writeJSON(w, http.StatusOK, map[string]any{"queued_files": []QueuedFile{}})
}

func (m *Module) handleSend(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	m.mu.Lock()
	enabled := m.enabled
	m.mu.Unlock()
	if !enabled {
		writeError(w, http.StatusConflict, "airdrop plugin is disabled", r)
		return
	}

	contentType := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(contentType, "multipart/form-data") {
		m.handleSendMultipart(w, r)
		return
	}

	body := http.MaxBytesReader(w, r.Body, 128*1024)
	var req struct {
		PeerID  string   `json:"peer_id"`
		Paths   []string `json:"paths"`
		FileIDs []string `json:"file_ids"`
	}
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid send payload", r)
		return
	}

	targetPaths := append([]string(nil), req.Paths...)
	if len(targetPaths) == 0 && len(req.FileIDs) > 0 {
		m.mu.Lock()
		want := make(map[string]struct{}, len(req.FileIDs))
		for _, id := range req.FileIDs {
			want[id] = struct{}{}
		}
		for _, q := range m.queuedFiles {
			if _, ok := want[q.ID]; ok && q.path != "" {
				targetPaths = append(targetPaths, q.path)
			}
		}
		m.mu.Unlock()
	}

	cleanPaths, err := native.ValidateSharePaths(targetPaths)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), r)
		return
	}

	created := m.createOutgoingTransfers(req.PeerID, cleanPaths, false)
	writeJSON(w, http.StatusAccepted, map[string]any{
		"transfers": created,
		"status":    m.Snapshot(r.Context()),
	})
}

func (m *Module) handleSendMultipart(w http.ResponseWriter, r *http.Request) {
	reader, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid multipart upload", r)
		return
	}

	var peerID string
	var tempPaths []string
	var tempNames []string
	tmpDir, tmpDirErr := os.MkdirTemp("", "localbridge-airdrop-send-*")
	if tmpDirErr != nil {
		writeError(w, http.StatusInternalServerError, "failed to allocate streaming upload directory", r)
		return
	}
	cleanupBatch := func() {
		removeFiles(tempPaths)
		_ = os.RemoveAll(tmpDir)
	}

	bufPtr := copyPool.Get().(*[]byte)
	buf := *bufPtr
	defer copyPool.Put(bufPtr)

	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			cleanupBatch()
			writeError(w, http.StatusBadRequest, "failed to read multipart stream", r)
			return
		}
		field := part.FormName()
		if field == "peer_id" {
			data, _ := io.ReadAll(io.LimitReader(part, 256))
			peerID = strings.TrimSpace(string(data))
			_ = part.Close()
			continue
		}
		if part.FileName() == "" {
			_ = part.Close()
			continue
		}
		safeName, nameErr := SanitizeReceiveFilename(part.FileName())
		if nameErr != nil {
			_ = part.Close()
			cleanupBatch()
			writeError(w, http.StatusBadRequest, nameErr.Error(), r)
			return
		}
		targetPath := filepath.Join(tmpDir, safeName)
		if _, err := os.Stat(targetPath); err == nil {
			subDir, subErr := os.MkdirTemp(tmpDir, "file-*")
			if subErr != nil {
				_ = part.Close()
				cleanupBatch()
				writeError(w, http.StatusInternalServerError, "failed to allocate streaming sub-directory", r)
				return
			}
			targetPath = filepath.Join(subDir, safeName)
		}
		tmp, tmpErr := os.OpenFile(targetPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if tmpErr != nil {
			_ = part.Close()
			cleanupBatch()
			writeError(w, http.StatusInternalServerError, "failed to allocate streaming buffer file", r)
			return
		}
		limited := io.LimitReader(part, m.opts.MaxUploadBytes+1)
		n, copyErr := io.CopyBuffer(tmp, limited, buf)
		closeErr := tmp.Close()
		_ = part.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(targetPath)
			cleanupBatch()
			writeError(w, http.StatusInternalServerError, "failed while streaming upload", r)
			return
		}
		if n > m.opts.MaxUploadBytes {
			_ = os.Remove(targetPath)
			cleanupBatch()
			writeError(w, http.StatusRequestEntityTooLarge, "uploaded file exceeds maximum size", r)
			return
		}
		tempPaths = append(tempPaths, targetPath)
		tempNames = append(tempNames, safeName)
	}

	if len(tempPaths) == 0 {
		_ = os.RemoveAll(tmpDir)
		writeError(w, http.StatusBadRequest, "no files supplied", r)
		return
	}
	created := m.createOutgoingTransfersWithDir(peerID, tempPaths, tempNames, true, tmpDir)
	writeJSON(w, http.StatusAccepted, map[string]any{
		"transfers": created,
		"status":    m.Snapshot(r.Context()),
	})
}

func (m *Module) createOutgoingTransfers(peerID string, paths []string, tempFiles bool) []TransferItem {
	names := make([]string, len(paths))
	for i, p := range paths {
		names[i] = filepath.Base(p)
	}
	return m.createOutgoingTransfersWithDir(peerID, paths, names, tempFiles, "")
}

func (m *Module) createOutgoingTransfersWithNames(peerID string, paths []string, names []string, tempFiles bool) []TransferItem {
	return m.createOutgoingTransfersWithDir(peerID, paths, names, tempFiles, "")
}

func (m *Module) createOutgoingTransfersWithDir(peerID string, paths []string, names []string, tempFiles bool, tempDir string) []TransferItem {
	m.mu.Lock()
	targetPeerID := strings.TrimSpace(peerID)
	if targetPeerID == "" && len(m.peers) == 1 {
		targetPeerID = m.peers[0].ID
	}
	peerName := "附近 Apple 设备"
	if targetPeerID != "" {
		for _, p := range m.peers {
			if p.ID == targetPeerID {
				peerName = p.Name
				break
			}
		}
	}
	hasEngine := m.runtimePaths.HasPythonEngine() || m.runtimePaths.EngineBinary != ""
	serviceConnected := m.serviceConnected
	peerCount := len(m.peers)
	now := m.now()

	var preflightErr string
	switch {
	case !serviceConnected:
		preflightErr = "NekoDropService 未运行或未连接：当前电脑无法接入 Apple AWDL 广播，请检查 Sidecar 服务状态"
	case !hasEngine:
		preflightErr = "未找到 AirDrop 发送引擎（airdrop\\engine.py 与 python\\python.exe），请在扩展配置中设置运行时目录"
	case targetPeerID == "":
		if peerCount == 0 {
			preflightErr = "未检测到附近的 Apple 设备，请确认已开启监听并确认 iPhone 隔空投送已开启"
		} else {
			preflightErr = "请先在左侧空间雷达中选择要发送的目标 Apple 设备"
		}
	}

	created := make([]TransferItem, 0, len(paths))
	for i, p := range paths {
		var sz int64
		if info, err := os.Stat(p); err == nil {
			sz = info.Size()
		}
		item := TransferItem{
			ID:          newID(),
			Direction:   "send",
			PeerID:      targetPeerID,
			PeerName:    peerName,
			FileName:    names[i],
			Size:        sz,
			Progress:    0,
			Status:      "queued",
			CreatedAt:   now,
			UpdatedAt:   now,
			stagedPath:  p,
			tempDir:     tempDir,
			deleteStage: tempFiles,
		}
		if preflightErr != "" {
			item.Status = "failed"
			item.Error = preflightErr
			cleanupItemTemp(item)
		}
		created = append(created, item)
	}
	m.transfers = append(created, m.transfers...)
	m.queuedFiles = []QueuedFile{}
	m.mu.Unlock()

	if preflightErr == "" {
		if m.pipe != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			if m.pipe.Available(ctx) {
				_ = m.pipe.ClientOpen(ctx)
				_ = m.pipe.Wake(ctx)
			}
			cancel()
		}

		ctx := context.Background()
		startErr := m.ensureEngineStarted(ctx)

		m.mu.Lock()
		eng := m.engine
		hasPy := m.runtimePaths.HasPythonEngine()
		m.mu.Unlock()

		var dispatchErr error
		if startErr != nil {
			dispatchErr = fmt.Errorf("启动 AirDrop 发送引擎失败: %w", startErr)
		} else if !hasPy || eng == nil || !eng.Running() {
			dispatchErr = errors.New("AirDrop 发送引擎未能启动，请检查 python\\python.exe 与 airdrop\\engine.py")
		}

		for _, item := range created {
			if dispatchErr != nil {
				m.failTransferByID(item.ID, dispatchErr.Error())
				continue
			}
			if err := eng.SendFiles(item.ID, targetPeerID, []string{item.stagedPath}); err != nil {
				m.failTransferByID(item.ID, fmt.Sprintf("提交 AirDrop 发送任务失败: %v", err))
			}
		}
	}

	m.broadcastUpdate()
	return created
}

func (m *Module) handleReceiveDecision(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	body := http.MaxBytesReader(w, r.Body, 16*1024)
	var req struct {
		Action string `json:"action"`
	}
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid decision payload", r)
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action != "accept" && action != "decline" {
		writeError(w, http.StatusBadRequest, "action must be accept or decline", r)
		return
	}
	item, err := m.decideReceive(id, action)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"transfer": item,
		"status":   m.Snapshot(r.Context()),
	})
}

func (m *Module) decideReceive(id, action string) (TransferItem, error) {
	m.mu.Lock()
	idx := -1
	var target TransferItem
	for i := range m.transfers {
		if m.transfers[i].ID == id && m.transfers[i].Direction == "receive" {
			idx = i
			target = m.transfers[i]
			break
		}
	}
	if idx == -1 {
		m.mu.Unlock()
		return TransferItem{}, errors.New("incoming transfer not found")
	}
	if target.Status != "pending_approval" {
		m.mu.Unlock()
		return TransferItem{}, errors.New("incoming transfer is no longer pending")
	}

	if target.fromEngine {
		eng := m.engine
		accept := action == "accept"
		if accept {
			target.Status = "transferring"
		} else {
			target.Status = "declined"
		}
		target.UpdatedAt = m.now()
		m.transfers[idx] = target
		m.mu.Unlock()

		if eng != nil && eng.Running() {
			if err := eng.Answer(id, accept); err != nil {
				m.failTransferByID(id, err.Error())
				return target, err
			}
		}
		m.broadcastUpdate()
		return target, nil
	}

	if action == "decline" {
		if target.deleteStage && target.stagedPath != "" {
			_ = os.Remove(target.stagedPath)
		}
		target.Status = "declined"
		target.UpdatedAt = m.now()
		m.transfers[idx] = target
		m.mu.Unlock()
		m.broadcastUpdate()
		return target, nil
	}

	destPath, savedName, err := ResolveSafeReceivePath(m.receiveDir, target.FileName)
	if err != nil {
		m.mu.Unlock()
		return TransferItem{}, err
	}
	staged := target.stagedPath
	m.mu.Unlock()

	if staged != "" {
		if err := copyFileStreaming(staged, destPath); err != nil {
			return TransferItem{}, fmt.Errorf("save incoming AirDrop file: %w", err)
		}
		if target.deleteStage {
			_ = os.Remove(staged)
		}
	}

	m.mu.Lock()
	for i := range m.transfers {
		if m.transfers[i].ID == id {
			m.transfers[i].Status = "completed"
			m.transfers[i].Progress = 100
			m.transfers[i].SavedName = savedName
			m.transfers[i].UpdatedAt = m.now()
			target = m.transfers[i]
			break
		}
	}
	m.mu.Unlock()

	if m.opts.Bus != nil {
		m.opts.Bus.Publish(eventbus.Event{
			Type: eventbus.FileReceived,
			Data: map[string]any{"source": "airdrop", "saved_name": savedName, "peer_name": target.PeerName},
		})
	}
	m.mu.Lock()
	curReceiveDir := m.receiveDir
	m.mu.Unlock()
	m.promptSaveAsAirDropFilesAsync(curReceiveDir, []string{savedName})
	m.broadcastUpdate()
	return target, nil
}

func (m *Module) handleRefresh(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	m.mu.Lock()
	m.runtimePaths = DiscoverRuntime(m.cfg.RuntimeDir, m.opts.Executable)
	m.notice = ""
	enabled := m.enabled
	mode := m.cfg.Mode
	if mode == "" {
		mode = "ondemand"
	}
	discoverDefault := m.cfg.DiscoverableDefault
	paused := m.manuallyPaused
	alreadyListening := m.discoverable == "everyone"
	m.mu.Unlock()

	if enabled {
		m.ensureServiceRunning(r.Context())
		if m.pipe != nil && m.pipe.Available(r.Context()) {
			_ = m.pipe.ClientOpen(r.Context())
			_ = m.pipe.SetMode(r.Context(), mode)
		}
	}
	m.refreshHardwareLockedSnapshot(r.Context())
	if enabled && discoverDefault && !paused && !alreadyListening && m.pipe != nil && m.pipe.Available(r.Context()) {
		_ = m.setDiscoverable(r.Context(), "everyone", 0)
		writeJSON(w, http.StatusOK, m.Snapshot(r.Context()))
		return
	}
	if enabled && alreadyListening {
		if err := m.ensureEngineStarted(r.Context()); err != nil {
			m.mu.Lock()
			m.notice = err.Error()
			m.mu.Unlock()
		}
	}
	m.broadcastUpdate()
	writeJSON(w, http.StatusOK, m.Snapshot(r.Context()))
}

func (m *Module) handleReset(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	m.mu.Lock()
	m.driverState = "restoring"
	m.manuallyPaused = true
	m.stopDiscoverableTimerLocked()
	m.peers = []PeerDevice{}
	m.bluetoothReady = false
	paths := m.runtimePaths
	m.mu.Unlock()
	m.broadcastUpdate()

	m.stopEngine()
	res := m.restorer.ResetAndGiveBack(r.Context(), paths, m.pipe)

	m.mu.Lock()
	if res.Restored {
		m.driverState = "oem_windows"
	} else {
		m.driverState = "unavailable"
	}
	m.lastRestore = &res
	m.notice = res.Message
	m.mu.Unlock()
	m.broadcastUpdate()

	statusCode := http.StatusOK
	if !res.Restored {
		statusCode = http.StatusServiceUnavailable
	}
	writeJSON(w, statusCode, map[string]any{
		"restore": res,
		"status":  m.Snapshot(r.Context()),
	})
}

func (m *Module) ensureConcurrentWiFiPipe(w http.ResponseWriter, r *http.Request) bool {
	if !m.allow(w, r) {
		return false
	}
	m.mu.Lock()
	enabled := m.enabled
	mode := m.cfg.Mode
	effMode := m.effectiveMode
	m.mu.Unlock()
	if !enabled {
		writeError(w, http.StatusConflict, "airdrop plugin is disabled", r)
		return false
	}
	if mode != "concurrent" || (effMode != "" && effMode != "concurrent") {
		writeError(w, http.StatusConflict, "wifi selector is only available in concurrent mode", r)
		return false
	}
	if m.pipe == nil || !m.pipe.Available(r.Context()) {
		writeError(w, http.StatusServiceUnavailable, "NekoDropService Sidecar 服务离线", r)
		return false
	}
	return true
}

func (m *Module) handleWifiScan(w http.ResponseWriter, r *http.Request) {
	if !m.ensureConcurrentWiFiPipe(w, r) {
		return
	}
	var req struct {
		SSID string `json:"ssid"`
	}
	if r.Body != nil {
		body := http.MaxBytesReader(w, r.Body, 8*1024)
		if err := json.NewDecoder(body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid wifi scan payload", r)
			return
		}
	}
	if err := m.pipe.WifiScan(r.Context(), strings.TrimSpace(req.SSID)); err != nil {
		writeError(w, http.StatusBadGateway, err.Error(), r)
		return
	}
	m.broadcastUpdate()
	writeJSON(w, http.StatusOK, m.Snapshot(r.Context()))
}

func (m *Module) handleWifiConnect(w http.ResponseWriter, r *http.Request) {
	if !m.ensureConcurrentWiFiPipe(w, r) {
		return
	}
	body := http.MaxBytesReader(w, r.Body, 16*1024)
	var req struct {
		SSID     string `json:"ssid"`
		Password string `json:"password"`
		Auto     *bool  `json:"auto"`
		Hidden   bool   `json:"hidden"`
	}
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid wifi connect payload", r)
		return
	}
	ssid := strings.TrimSpace(req.SSID)
	if ssid == "" {
		writeError(w, http.StatusBadRequest, "ssid is required", r)
		return
	}
	auto := true
	if req.Auto != nil {
		auto = *req.Auto
	}
	// Security: req.Password is forwarded in-memory only to \\.\pipe\nekodrop and NEVER logged or stored.
	if err := m.pipe.WifiConnect(r.Context(), ssid, req.Password, auto, req.Hidden); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, ErrPipeUnavailable) {
			status = http.StatusServiceUnavailable
		}
		writeError(w, status, err.Error(), r)
		return
	}
	m.broadcastUpdate()
	writeJSON(w, http.StatusOK, m.Snapshot(r.Context()))
}

func (m *Module) handleWifiDisconnect(w http.ResponseWriter, r *http.Request) {
	if !m.ensureConcurrentWiFiPipe(w, r) {
		return
	}
	if err := m.pipe.WifiDisconnect(r.Context()); err != nil {
		writeError(w, http.StatusBadGateway, err.Error(), r)
		return
	}
	m.broadcastUpdate()
	writeJSON(w, http.StatusOK, m.Snapshot(r.Context()))
}

func (m *Module) handleWifiForget(w http.ResponseWriter, r *http.Request) {
	if !m.ensureConcurrentWiFiPipe(w, r) {
		return
	}
	body := http.MaxBytesReader(w, r.Body, 8*1024)
	var req struct {
		SSID string `json:"ssid"`
	}
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid wifi forget payload", r)
		return
	}
	ssid := strings.TrimSpace(req.SSID)
	if ssid == "" {
		writeError(w, http.StatusBadRequest, "ssid is required", r)
		return
	}
	if err := m.pipe.WifiForget(r.Context(), ssid); err != nil {
		writeError(w, http.StatusBadGateway, err.Error(), r)
		return
	}
	m.broadcastUpdate()
	writeJSON(w, http.StatusOK, m.Snapshot(r.Context()))
}

func (m *Module) handleWifiAuto(w http.ResponseWriter, r *http.Request) {
	if !m.ensureConcurrentWiFiPipe(w, r) {
		return
	}
	body := http.MaxBytesReader(w, r.Body, 8*1024)
	var req struct {
		SSID string `json:"ssid"`
		On   bool   `json:"on"`
	}
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid wifi auto payload", r)
		return
	}
	ssid := strings.TrimSpace(req.SSID)
	if ssid == "" {
		writeError(w, http.StatusBadRequest, "ssid is required", r)
		return
	}
	if err := m.pipe.WifiAuto(r.Context(), ssid, req.On); err != nil {
		writeError(w, http.StatusBadGateway, err.Error(), r)
		return
	}
	m.broadcastUpdate()
	writeJSON(w, http.StatusOK, m.Snapshot(r.Context()))
}

func (m *Module) subscribeEvents() (<-chan struct{}, func()) {
	m.subsMu.Lock()
	m.nextID++
	id := m.nextID
	ch := make(chan struct{}, 8)
	m.subs[id] = ch
	m.subsMu.Unlock()

	return ch, func() {
		m.subsMu.Lock()
		if c, ok := m.subs[id]; ok {
			delete(m.subs, id)
			close(c)
		}
		m.subsMu.Unlock()
	}
}

func (m *Module) broadcastUpdate() {
	m.subsMu.Lock()
	for _, ch := range m.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	m.subsMu.Unlock()
}

func (m *Module) allow(w http.ResponseWriter, r *http.Request) bool {
	if server.Authenticated(r) || isLoopbackRequest(r) {
		return true
	}
	writeError(w, http.StatusForbidden, "airdrop management requires loopback or authentication", r)
	return false
}

func isLoopbackRequest(r *http.Request) bool {
	host := strings.TrimSpace(r.RemoteAddr)
	if parsed, _, err := net.SplitHostPort(host); err == nil {
		host = parsed
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string, r *http.Request) {
	writeJSON(w, status, map[string]string{
		"error":      message,
		"request_id": strings.TrimSpace(r.Header.Get("X-Request-ID")),
	})
}

func writeErrorWithCode(w http.ResponseWriter, status int, code, message string, r *http.Request) {
	writeJSON(w, status, map[string]string{
		"error":      message,
		"code":       code,
		"request_id": strings.TrimSpace(r.Header.Get("X-Request-ID")),
	})
}

func copyFileStreaming(srcPath, dstPath string) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()

	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	bufPtr := copyPool.Get().(*[]byte)
	buf := *bufPtr
	defer copyPool.Put(bufPtr)

	if _, err := io.CopyBuffer(dst, src, buf); err != nil {
		_ = dst.Close()
		_ = os.Remove(dstPath)
		return err
	}
	if err := dst.Sync(); err != nil {
		_ = dst.Close()
		_ = os.Remove(dstPath)
		return err
	}
	return dst.Close()
}

func removeFiles(paths []string) {
	for _, p := range paths {
		_ = os.Remove(p)
	}
}

func newID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("%x", time.Now().UnixNano())
}

func newServiceID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("%012x", time.Now().UnixNano()&0xffffffffffff)
}

func (m *Module) failTransferByID(id, errMsg string) {
	m.mu.Lock()
	for i := range m.transfers {
		if m.transfers[i].ID == id {
			m.transfers[i].Status = "failed"
			m.transfers[i].Error = errMsg
			m.transfers[i].UpdatedAt = m.now()
			cleanupItemTemp(m.transfers[i])
			break
		}
	}
	m.mu.Unlock()
}

func cleanupItemTemp(item TransferItem) {
	if !item.deleteStage {
		return
	}
	if item.stagedPath != "" {
		_ = os.Remove(item.stagedPath)
		if parent := filepath.Dir(item.stagedPath); item.tempDir != "" && parent != item.tempDir {
			_ = os.Remove(parent)
		}
	}
	if item.tempDir != "" {
		_ = os.Remove(item.tempDir)
	}
}

func (m *Module) handleEngineExit(err error) {
	m.mu.Lock()
	wasEnabled := m.enabled
	m.awdlLinkUp = false
	m.looking = false
	if err != nil && wasEnabled {
		m.logger.Warn("AirDrop Python engine exited unexpectedly", "error", err)
		if m.notice == "" {
			m.notice = fmt.Sprintf("AirDrop 引擎意外退出（%s），请点击重新检测重试。", err.Error())
		}
	}
	m.mu.Unlock()
	m.broadcastUpdate()
}

func (m *Module) handleEngineEvent(ev EngineEvent) {
	switch ev.Event {
	case "link":
		m.mu.Lock()
		m.awdlLinkUp = ev.Up
		if ev.Up {
			m.driverState = "awdl_active"
		} else if !m.serviceConnected {
			m.driverState = "oem_windows"
		}
		m.mu.Unlock()
		m.broadcastUpdate()

	case "looking":
		m.mu.Lock()
		m.looking = ev.On
		m.bluetoothReady = ev.Beacon || ev.On
		m.mu.Unlock()
		m.broadcastUpdate()

	case "receiving":
		if !ev.On && ev.Reason == "port_held" {
			m.mu.Lock()
			m.notice = "AirDrop 接收端口（8771 等）被占用，如 nekodrop 托盘窗口正在运行，请先退出后再试。"
			m.mu.Unlock()
			m.broadcastUpdate()
		}

	case "peer":
		peerID := strings.TrimSpace(ev.ID)
		if peerID == "" {
			return
		}
		name := strings.TrimSpace(ev.Name)
		if name == "" {
			name = "Apple Device"
		}
		rawModel := strings.TrimSpace(ev.Model)

		m.mu.Lock()
		devType, displayModel, source, dirty := m.resolvePeerIdentityLocked(name, rawModel)
		updated := false
		for i := range m.peers {
			if m.peers[i].ID == peerID {
				m.peers[i].Name = name
				m.peers[i].Model = displayModel
				m.peers[i].DeviceType = devType
				m.peers[i].DeviceTypeSource = source
				m.peers[i].rawModel = rawModel
				m.peers[i].Verified = true
				m.peers[i].LastSeen = m.now()
				updated = true
				break
			}
		}
		if !updated {
			m.peers = append(m.peers, PeerDevice{
				ID:               peerID,
				Name:             name,
				Model:            displayModel,
				DeviceType:       devType,
				DeviceTypeSource: source,
				Verified:         true,
				LastSeen:         m.now(),
				rawModel:         rawModel,
			})
		}
		var snapshotToSave map[string]PeerProfile
		if dirty {
			snapshotToSave = m.snapshotPeerProfilesLocked()
		}
		m.mu.Unlock()
		if dirty {
			m.persistPeerProfiles(snapshotToSave)
		}
		m.broadcastUpdate()

	case "peer_gone":
		peerID := strings.TrimSpace(ev.ID)
		if peerID == "" {
			return
		}
		m.mu.Lock()
		filtered := make([]PeerDevice, 0, len(m.peers))
		for _, p := range m.peers {
			if p.ID != peerID {
				filtered = append(filtered, p)
			}
		}
		m.peers = filtered
		m.mu.Unlock()
		m.broadcastUpdate()

	case "asked":
		id := strings.TrimSpace(ev.ID)
		if id == "" {
			return
		}
		peerName := strings.TrimSpace(ev.Sender)
		if peerName == "" {
			peerName = "Apple Device"
		}
		fileName := "AirDrop 文件"
		if len(ev.Files) > 0 && strings.TrimSpace(ev.Files[0].Name) != "" {
			if len(ev.Files) == 1 {
				fileName = strings.TrimSpace(ev.Files[0].Name)
			} else {
				fileName = fmt.Sprintf("%s 等 %d 项", strings.TrimSpace(ev.Files[0].Name), len(ev.Files))
			}
		}
		var totalSize int64
		if ev.Total != nil && *ev.Total > 0 {
			totalSize = *ev.Total
		}
		now := m.now()
		autoAccept := m.opts.AutoAcceptProvider != nil && m.opts.AutoAcceptProvider()
		status := "pending_approval"
		if !ev.Waits || autoAccept {
			status = "transferring"
		}
		item := TransferItem{
			ID:         id,
			Direction:  "receive",
			PeerID:     strings.TrimSpace(ev.Peer),
			PeerName:   peerName,
			FileName:   fileName,
			Size:       totalSize,
			Progress:   0,
			Status:     status,
			CreatedAt:  now,
			UpdatedAt:  now,
			fromEngine: true,
		}
		m.mu.Lock()
		m.transfers = append([]TransferItem{item}, m.transfers...)
		eng := m.engine
		var askedSnapshotToSave map[string]PeerProfile
		var learnedDirty bool
		askedModel := strings.TrimSpace(ev.Model)
		if askedModel != "" && normalizePeerProfileKey(peerName) != "" {
			learnedDirty = m.learnPeerModelLocked(peerName, askedModel)
			if learnedDirty {
				askedSnapshotToSave = m.snapshotPeerProfilesLocked()
			}
		}
		m.mu.Unlock()

		if learnedDirty {
			m.persistPeerProfiles(askedSnapshotToSave)
		}

		if autoAccept && ev.Waits && eng != nil && eng.Running() {
			go func() {
				_ = eng.Answer(id, true)
			}()
		}
		if m.opts.Bus != nil {
			m.opts.Bus.Publish(eventbus.Event{
				Type: eventbus.FileReceiveRequested,
				Data: map[string]any{"source": "airdrop", "file_name": fileName, "peer_name": peerName},
			})
		}
		m.broadcastUpdate()

	case "incoming":
		id := strings.TrimSpace(ev.ID)
		if id == "" {
			return
		}
		m.mu.Lock()
		for i := range m.transfers {
			if m.transfers[i].ID == id {
				m.transfers[i].Status = "transferring"
				if ev.Total != nil && *ev.Total > 0 {
					m.transfers[i].Size = *ev.Total
				}
				total := m.transfers[i].Size
				if ev.Done != nil && total > 0 {
					pct := int((*ev.Done * 100) / total)
					if pct > 100 {
						pct = 100
					}
					if pct < 0 {
						pct = 0
					}
					m.transfers[i].Progress = pct
				}
				m.transfers[i].UpdatedAt = m.now()
				break
			}
		}
		m.mu.Unlock()
		m.broadcastUpdate()

	case "stored":
		id := strings.TrimSpace(ev.ID)
		if id == "" {
			return
		}
		saved := strings.Join(ev.Names, ", ")
		m.mu.Lock()
		var peerName string
		for i := range m.transfers {
			if m.transfers[i].ID == id {
				m.transfers[i].Status = "completed"
				m.transfers[i].Progress = 100
				if saved != "" {
					m.transfers[i].SavedName = saved
				}
				m.transfers[i].UpdatedAt = m.now()
				peerName = m.transfers[i].PeerName
				break
			}
		}
		m.mu.Unlock()
		if m.opts.Bus != nil {
			m.opts.Bus.Publish(eventbus.Event{
				Type: eventbus.FileReceived,
				Data: map[string]any{"source": "airdrop", "saved_name": saved, "peer_name": peerName},
			})
		}
		m.mu.Lock()
		curReceiveDir := m.receiveDir
		m.mu.Unlock()
		m.promptSaveAsAirDropFilesAsync(curReceiveDir, ev.Names)
		m.broadcastUpdate()

	case "lost":
		id := strings.TrimSpace(ev.ID)
		if id == "" {
			return
		}
		m.mu.Lock()
		for i := range m.transfers {
			if m.transfers[i].ID == id {
				m.transfers[i].Status = "failed"
				m.transfers[i].Error = formatEngineSendError(ev.Reason, ev.Detail)
				m.transfers[i].UpdatedAt = m.now()
				break
			}
		}
		m.mu.Unlock()
		m.broadcastUpdate()

	case "send":
		id := strings.TrimSpace(ev.ID)
		if id == "" {
			return
		}
		m.mu.Lock()
		for i := range m.transfers {
			if m.transfers[i].ID != id {
				continue
			}
			t := &m.transfers[i]
			if ev.Total != nil && *ev.Total > 0 {
				t.Size = *ev.Total
			}
			switch strings.ToLower(strings.TrimSpace(ev.State)) {
			case "asking":
				t.Status = "queued"
			case "sending":
				t.Status = "transferring"
				if ev.Done != nil && t.Size > 0 {
					pct := int((*ev.Done * 100) / t.Size)
					if pct > 99 {
						pct = 99
					}
					if pct < 0 {
						pct = 0
					}
					t.Progress = pct
				}
			case "finishing":
				t.Status = "transferring"
				t.Progress = 99
			case "sent":
				t.Status = "completed"
				t.Progress = 100
				cleanupItemTemp(*t)
			case "declined", "cancelled":
				t.Status = "declined"
				cleanupItemTemp(*t)
			case "failed":
				t.Status = "failed"
				t.Error = formatEngineSendError(ev.Reason, ev.Detail)
				cleanupItemTemp(*t)
			}
			t.UpdatedAt = m.now()
			break
		}
		m.mu.Unlock()
		m.broadcastUpdate()

	case "fatal":
		m.mu.Lock()
		msg := strings.TrimSpace(ev.Detail)
		if msg == "" {
			msg = strings.TrimSpace(ev.Reason)
		}
		if msg != "" {
			m.notice = "AirDrop 引擎异常: " + msg
		}
		m.mu.Unlock()
		m.broadcastUpdate()
	}
}

func inferDeviceType(model, name string) string {
	combined := strings.ToLower(strings.TrimSpace(model + " " + name))
	switch {
	case strings.Contains(combined, "ipad"):
		return "ipad"
	case strings.Contains(combined, "iphone") || strings.Contains(combined, "ipod"):
		return "iphone"
	case strings.Contains(combined, "macbook") ||
		strings.Contains(combined, "imac") ||
		strings.Contains(combined, "macmini") ||
		strings.Contains(combined, "mac mini") ||
		strings.Contains(combined, "macstudio") ||
		strings.Contains(combined, "mac studio") ||
		strings.Contains(combined, "macpro") ||
		strings.Contains(combined, "mac pro") ||
		strings.Contains(combined, "mac"):
		return "mac"
	case strings.Contains(combined, "android") ||
		strings.Contains(combined, "pixel") ||
		strings.Contains(combined, "galaxy") ||
		strings.Contains(combined, "samsung") ||
		strings.Contains(combined, "xiaomi") ||
		strings.Contains(combined, "redmi") ||
		strings.Contains(combined, "poco") ||
		strings.Contains(combined, "huawei") ||
		strings.Contains(combined, "honor") ||
		strings.Contains(combined, "oppo") ||
		strings.Contains(combined, "vivo") ||
		strings.Contains(combined, "oneplus") ||
		strings.Contains(combined, "realme") ||
		strings.Contains(combined, "sm-"):
		return "android"
	default:
		return "other"
	}
}

func (m *Module) resolvePeerIdentityLocked(name, reportedModel string) (deviceType, displayModel, source string, dirty bool) {
	key := normalizePeerProfileKey(name)
	trimmedModel := strings.TrimSpace(reportedModel)
	if prof, ok := m.peerProfiles[key]; ok && prof.Source == "custom" {
		deviceType = prof.DeviceType
		source = "custom"
		if trimmedModel != "" {
			displayModel = friendlyAppleModel(trimmedModel)
			if prof.Model != trimmedModel || prof.Name != name {
				prof.Name = name
				prof.Model = trimmedModel
				prof.UpdatedAt = m.now()
				m.peerProfiles[key] = prof
				dirty = true
			}
		} else if prof.Model != "" {
			displayModel = friendlyAppleModel(prof.Model)
		}
		return deviceType, displayModel, source, dirty
	}

	if trimmedModel != "" {
		deviceType = inferDeviceType(trimmedModel, name)
		displayModel = friendlyAppleModel(trimmedModel)
		source = "auto"
		if key != "" && deviceType != "other" {
			existing, ok := m.peerProfiles[key]
			if !ok || existing.DeviceType != deviceType || existing.Model != trimmedModel || existing.Name != name || existing.Source != "auto" {
				m.peerProfiles[key] = PeerProfile{
					Name:       name,
					DeviceType: deviceType,
					Model:      trimmedModel,
					Source:     "auto",
					UpdatedAt:  m.now(),
				}
				dirty = true
			}
		}
		return deviceType, displayModel, source, dirty
	}

	if prof, ok := m.peerProfiles[key]; ok && prof.Source == "auto" && prof.DeviceType != "" {
		return prof.DeviceType, friendlyAppleModel(prof.Model), "auto", false
	}

	return inferDeviceType("", name), "", "", false
}

func (m *Module) learnPeerModelLocked(name, reportedModel string) bool {
	key := normalizePeerProfileKey(name)
	trimmedModel := strings.TrimSpace(reportedModel)
	if key == "" || trimmedModel == "" {
		return false
	}
	inferredType := inferDeviceType(trimmedModel, name)
	dirty := false
	if existing, ok := m.peerProfiles[key]; ok && existing.Source == "custom" {
		if existing.Model == "" {
			existing.Model = trimmedModel
			existing.Name = name
			existing.UpdatedAt = m.now()
			m.peerProfiles[key] = existing
			dirty = true
		}
	} else if inferredType != "other" {
		if !ok || existing.DeviceType != inferredType || existing.Model != trimmedModel || existing.Name != name || existing.Source != "auto" {
			m.peerProfiles[key] = PeerProfile{
				Name:       name,
				DeviceType: inferredType,
				Model:      trimmedModel,
				Source:     "auto",
				UpdatedAt:  m.now(),
			}
			dirty = true
		}
	}

	for i := range m.peers {
		if normalizePeerProfileKey(m.peers[i].Name) != key {
			continue
		}
		rawM := m.peers[i].rawModel
		if rawM == "" {
			rawM = trimmedModel
			m.peers[i].rawModel = trimmedModel
		}
		devType, displayModel, source, _ := m.resolvePeerIdentityLocked(m.peers[i].Name, rawM)
		m.peers[i].DeviceType = devType
		m.peers[i].Model = displayModel
		m.peers[i].DeviceTypeSource = source
	}
	return dirty
}

func (m *Module) snapshotPeerProfilesLocked() map[string]PeerProfile {
	out := make(map[string]PeerProfile, len(m.peerProfiles))
	for k, v := range m.peerProfiles {
		out[k] = v
	}
	return out
}

func (m *Module) persistPeerProfiles(profiles map[string]PeerProfile) {
	if err := savePeerProfilesAtomic(m.peerStorePath, profiles); err != nil && m.logger != nil {
		m.logger.Warn("failed to persist airdrop peer profiles", "error", err)
	}
}

func (m *Module) handlePeerProfile(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	body := http.MaxBytesReader(w, r.Body, 16*1024)
	var req struct {
		PeerID     string `json:"peer_id"`
		Name       string `json:"name"`
		DeviceType string `json:"device_type"`
	}
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid peer profile payload", r)
		return
	}
	devType, ok := normalizeManualDeviceType(req.DeviceType)
	if !ok {
		writeError(w, http.StatusBadRequest, "device_type must be iphone, ipad, mac, android, other, or auto", r)
		return
	}

	m.mu.Lock()
	name := strings.TrimSpace(req.Name)
	if name == "" && strings.TrimSpace(req.PeerID) != "" {
		pid := strings.TrimSpace(req.PeerID)
		for _, p := range m.peers {
			if p.ID == pid {
				name = p.Name
				break
			}
		}
	}
	key := normalizePeerProfileKey(name)
	if key == "" {
		m.mu.Unlock()
		writeError(w, http.StatusBadRequest, "valid peer name is required", r)
		return
	}

	prevProfiles := m.snapshotPeerProfilesLocked()
	prevPeers := make([]PeerDevice, len(m.peers))
	copy(prevPeers, m.peers)

	if devType == "auto" {
		delete(m.peerProfiles, key)
	} else {
		existingModel := ""
		if existing, exists := m.peerProfiles[key]; exists {
			existingModel = existing.Model
		} else {
			for _, p := range m.peers {
				if normalizePeerProfileKey(p.Name) == key && p.rawModel != "" {
					existingModel = p.rawModel
					break
				}
			}
		}
		m.peerProfiles[key] = PeerProfile{
			Name:       name,
			DeviceType: devType,
			Model:      existingModel,
			Source:     "custom",
			UpdatedAt:  m.now(),
		}
	}

	for i := range m.peers {
		if normalizePeerProfileKey(m.peers[i].Name) != key {
			continue
		}
		resolvedType, displayModel, source, _ := m.resolvePeerIdentityLocked(m.peers[i].Name, m.peers[i].rawModel)
		m.peers[i].DeviceType = resolvedType
		m.peers[i].Model = displayModel
		m.peers[i].DeviceTypeSource = source
	}
	snapshot := m.snapshotPeerProfilesLocked()
	m.mu.Unlock()

	if err := savePeerProfilesAtomic(m.peerStorePath, snapshot); err != nil {
		m.mu.Lock()
		m.peerProfiles = prevProfiles
		m.peers = prevPeers
		m.mu.Unlock()
		writeError(w, http.StatusInternalServerError, "failed to save peer device profile", r)
		return
	}

	m.broadcastUpdate()
	writeJSON(w, http.StatusOK, m.Snapshot(r.Context()))
}

func formatEngineSendError(reason, detail string) string {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "gone":
		return "目标设备已离线或停止接收"
	case "no_answer":
		return "对方设备未响应隔空投送请求（超时）"
	case "stalled":
		return "传输连接中断或超时"
	case "unreadable":
		return "无法读取要发送的文件"
	case "broken", "unreachable":
		if strings.TrimSpace(detail) != "" {
			return "传输失败: " + strings.TrimSpace(detail)
		}
		return "与目标设备的 AWDL 连接中断"
	default:
		if strings.TrimSpace(detail) != "" {
			return strings.TrimSpace(detail)
		}
		if strings.TrimSpace(reason) != "" {
			return "传输失败: " + strings.TrimSpace(reason)
		}
		return "传输失败"
	}
}
