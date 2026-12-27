package plugins

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	storeSchemaVersion = 1
	maxStoreBytes      = 128 * 1024
)

var (
	// ErrPluginNotFound indicates the requested plugin ID is not registered.
	ErrPluginNotFound = errors.New("plugin not found")
	// ErrInvalidOrder indicates a malformed or incomplete plugin order payload.
	ErrInvalidOrder = errors.New("invalid plugin order")
	// ErrInvalidConfig indicates a plugin configuration validation failure.
	ErrInvalidConfig = errors.New("invalid plugin configuration")
)

// SortMode controls ordering returned by Store.List.
type SortMode string

const (
	SortCustom    SortMode = "custom"
	SortUsage     SortMode = "usage"
	SortAddedAt   SortMode = "added_at"
	SortUpdatedAt SortMode = "updated_at"
)

// NormalizeSortMode validates and normalizes a plugin sort query parameter.
func NormalizeSortMode(raw string) (SortMode, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(SortCustom):
		return SortCustom, true
	case string(SortUsage):
		return SortUsage, true
	case string(SortAddedAt):
		return SortAddedAt, true
	case string(SortUpdatedAt):
		return SortUpdatedAt, true
	default:
		return "", false
	}
}

// PluginRecord represents the persisted metadata, state, and config of a plugin.
type PluginRecord struct {
	ID             string              `json:"id"`
	Name           string              `json:"name"`
	DisplayName    string              `json:"display_name"`
	Version        string              `json:"version"`
	Author         string              `json:"author"`
	Category       string              `json:"category"`
	Description    string              `json:"description"`
	Icon           string              `json:"icon"`
	Enabled        bool                `json:"enabled"`
	Order          int                 `json:"order"`
	AddedAt        time.Time           `json:"added_at"`
	UpdatedAt      time.Time           `json:"updated_at"`
	UsageCount     int64               `json:"usage_count"`
	WorkspaceRoute string              `json:"workspace_route,omitempty"`
	RuntimeKind    RuntimeKind         `json:"runtime_kind"`
	HasRuntime     bool                `json:"has_runtime"`
	Tags           []string            `json:"tags"`
	License        string              `json:"license"`
	RuntimeSpec    *RuntimePackageSpec `json:"runtime_spec,omitempty"`
	ConfigSchema   []PluginConfigField `json:"config_schema,omitempty"`
	Config         map[string]any      `json:"config"`
}

// ToggleHook runs when a plugin is enabled or disabled. Returning an error aborts the toggle.
type ToggleHook func(ctx context.Context, id string, enabled bool) error

// ConfigValidator validates and normalizes updated config before persistence.
type ConfigValidator func(id string, cfg map[string]any) (map[string]any, error)

// ConfigListener reacts after a plugin config update or reset is persisted.
type ConfigListener func(id string, cfg map[string]any)

// RecoveryState describes automatic recovery from corrupted store data on startup.
type RecoveryState struct {
	Recovered bool
	Reason    string
}

type storePayload struct {
	Version int             `json:"version"`
	Plugins []PluginRecord  `json:"plugins"`
	Market  *MarketSettings `json:"market,omitempty"`
}

// Store manages built-in plugin registrations, ordering, state, and config persistence.
type Store struct {
	path            string
	mu              sync.RWMutex
	plugins         map[string]PluginRecord
	defaults        map[string]PluginRecord
	market          MarketSettings
	toggleHooks     []ToggleHook
	configValidator ConfigValidator
	configListeners []ConfigListener
	recovery        RecoveryState
	logger          *slog.Logger
	now             func() time.Time
}

// BuiltinPlugins returns the canonical list of built-in plugins shipped with LocalBridge.
func BuiltinPlugins(now time.Time) []PluginRecord {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return []PluginRecord{
		{
			ID:             "airdrop",
			Name:           "AirDrop",
			DisplayName:    "AirDrop 隔空投送",
			Version:        "1.0.0",
			Author:         "LocalBridge (Sidecar: nekodrop)",
			Category:       "file-transfer",
			Description:    "兼容 Apple AWDL 隔空投送协议与主流无线网卡驱动适配，关闭或退出后自动重置并立即归还 Windows 原厂驱动。",
			Icon:           "airdrop",
			Enabled:        false,
			Order:          0,
			AddedAt:        now,
			UpdatedAt:      now,
			UsageCount:     0,
			WorkspaceRoute: "airdrop",
			RuntimeKind:    RuntimeKindSidecarService,
			HasRuntime:     true,
			Tags:           []string{"airdrop", "awdl", "apple", "sidecar", "wifi"},
			License:        "GPL-2.0 / MIT (Sidecar)",
			RuntimeSpec: &RuntimePackageSpec{
				ID:                    "airdrop",
				RuntimeKind:           RuntimeKindSidecarService,
				TargetSubdir:          "plugins/airdrop",
				DefaultManifestURL:    DefaultPluginsManifestURL,
				DefaultReleasePageURL: DefaultPluginsReleasePageURL,
				UpstreamRepoURL:       "https://github.com/zheznanohana/nekodrop/releases",
				RequiresElevation:     true,
				SupportsMirror:        true,
			},
			ConfigSchema: []PluginConfigField{
				{
					Key:          "mode",
					Label:        "工作模式",
					Description:  "按需切换仅在开启 AirDrop 时接管无线网卡；并发模式尝试同时维持原有连接。",
					Type:         "select",
					DefaultValue: "ondemand",
					Options: []PluginConfigOption{
						{Value: "ondemand", Label: "按需切换 (On-Demand)"},
						{Value: "concurrent", Label: "并发模式 (Concurrent)"},
					},
				},
				{
					Key:          "runtime_dir",
					Label:        "自定义运行时目录",
					Description:  "可选：指定外部 nekodrop 或侧车运行时的本地目录路径。",
					Type:         "string",
					DefaultValue: "",
					Placeholder:  `C:\Program Files\nekodrop`,
				},
				{
					Key:          "discoverable_default",
					Label:        "默认开启可被发现",
					Description:  "启用 AirDrop 插件后默认允许附近 Apple 设备发现本机。",
					Type:         "boolean",
					DefaultValue: true,
				},
				{
					Key:          "auto_restore_on_exit",
					Label:        "退出时自动恢复网卡",
					Description:  "关闭 LocalBridge 主程序时自动归还 Windows 原厂无线网卡驱动。",
					Type:         "boolean",
					DefaultValue: true,
				},
				{
					Key:          "auto_restore_on_disable",
					Label:        "停用时自动恢复网卡",
					Description:  "在插件中心停用 AirDrop 时立即重置并恢复 Windows 原厂驱动。",
					Type:         "boolean",
					DefaultValue: true,
				},
				{
					Key:          "device_name",
					Label:        "广播设备名称",
					Description:  "留空时默认使用当前系统的 LocalBridge 设备名称。",
					Type:         "string",
					DefaultValue: "",
					Placeholder:  "LocalBridge PC",
				},
				{
					Key:          "apple_id_enabled",
					Label:        "启用 Apple ID 认证",
					Description:  "使用已同步或登录的 Apple ID 凭证进行仅联系人模式校验。",
					Type:         "boolean",
					DefaultValue: false,
				},
				{
					Key:          "receive_mode",
					Label:        "接收权限",
					Description:  "控制允许向本机发起隔空投送传输的设备范围。",
					Type:         "select",
					DefaultValue: "everyone",
					Options: []PluginConfigOption{
						{Value: "everyone", Label: "所有人 (Everyone)"},
						{Value: "contacts", Label: "仅联系人 (Contacts Only)"},
					},
				},
			},
			Config: map[string]any{
				"mode":                    "ondemand",
				"runtime_dir":             "",
				"discoverable_default":    true,
				"auto_restore_on_exit":    true,
				"auto_restore_on_disable": true,
				"device_name":             "",
				"apple_id_enabled":        false,
				"receive_mode":            "everyone",
			},
		},
		{
			ID:             "procbridge",
			Name:           "ProcBridge",
			DisplayName:    "ProcBridge 进程代理",
			Version:        "0.1.0",
			Author:         "LocalBridge (Sidecar: ProcBridge)",
			Category:       "network",
			Description:    "无需开启 Clash TUN 模式，将指定进程流量精准转发至 Clash 分流或机场 B 专用端口，兼容独立运行与本地 API 集成。",
			Icon:           "procbridge",
			Enabled:        false,
			Order:          1,
			AddedAt:        now,
			UpdatedAt:      now,
			UsageCount:     0,
			WorkspaceRoute: "procbridge",
			RuntimeKind:    RuntimeKindSidecarBinary,
			HasRuntime:     true,
			Tags:           []string{"proxy", "process", "clash", "windivert", "sidecar"},
			License:        "MIT / LGPL-3.0 (WinDivert Sidecar)",
			RuntimeSpec: &RuntimePackageSpec{
				ID:                    "procbridge",
				RuntimeKind:           RuntimeKindSidecarBinary,
				TargetSubdir:          "plugins/procbridge",
				DefaultManifestURL:    DefaultPluginsManifestURL,
				DefaultReleasePageURL: DefaultPluginsReleasePageURL,
				UpstreamRepoURL:       "https://github.com/basil00/WinDivert/releases",
				RequiresElevation:     true,
				SupportsMirror:        true,
			},
			ConfigSchema: []PluginConfigField{
				{
					Key:          "display_name",
					Label:        "自定义显示名称",
					Description:  "解耦插件在界面中展示的名称，方便日后随时更名。",
					Type:         "string",
					DefaultValue: "ProcBridge 进程代理",
					Placeholder:  "ProcBridge 进程代理",
				},
				{
					Key:          "api_port",
					Label:        "本地 API 端口",
					Description:  "ProcBridge 独立软件监听的本机回环 HTTP API 端口（默认 39200）。",
					Type:         "number",
					DefaultValue: 39200,
				},
				{
					Key:          "runtime_dir",
					Label:        "自定义运行时目录",
					Description:  "可选：指定已解压的 ProcBridge 独立程序目录（默认自动探测 plugins/procbridge）。",
					Type:         "string",
					DefaultValue: "",
					Placeholder:  `plugins\procbridge`,
				},
				{
					Key:          "auto_start_sidecar",
					Label:        "启用插件时自动启动侧车",
					Description:  "启用插件或打开 LocalBridge 时自动检测并拉起 ProcBridge 后台进程。",
					Type:         "boolean",
					DefaultValue: true,
				},
				{
					Key:          "stop_on_disable",
					Label:        "停用/退出时优雅停止侧车",
					Description:  "停用插件或退出 LocalBridge 时通过安全关闭接口停止由本程序拉起的侧车并释放驱动句柄。",
					Type:         "boolean",
					DefaultValue: true,
				},
			},
			Config: map[string]any{
				"display_name":       "ProcBridge 进程代理",
				"api_port":           39200,
				"runtime_dir":        "",
				"auto_start_sidecar": true,
				"stop_on_disable":    true,
				"data_dir_name":      "ProcBridge",
			},
		},
	}
}

// NewStore opens or initializes the plugin store at path.
func NewStore(path string) (*Store, error) {
	return NewStoreWithBuiltins(path, nil)
}

// NewStoreWithBuiltins opens or initializes the plugin store with a custom builtin list (useful for tests).
func NewStoreWithBuiltins(path string, builtins []PluginRecord) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("plugins store path must not be empty")
	}
	nowFn := func() time.Time { return time.Now().UTC() }
	if len(builtins) == 0 {
		builtins = BuiltinPlugins(nowFn())
	}
	s := &Store{
		path:     path,
		plugins:  make(map[string]PluginRecord, len(builtins)),
		defaults: make(map[string]PluginRecord, len(builtins)),
		market:   DefaultMarketSettings(),
		logger:   slog.Default(),
		now:      nowFn,
	}
	for i, item := range builtins {
		item.Order = i
		if item.AddedAt.IsZero() {
			item.AddedAt = nowFn()
		}
		if item.UpdatedAt.IsZero() {
			item.UpdatedAt = item.AddedAt
		}
		if item.RuntimeKind == "" {
			item.RuntimeKind = RuntimeKindBuiltin
		}
		if item.Tags == nil {
			item.Tags = []string{}
		}
		item.Config = cloneConfig(item.Config)
		s.defaults[item.ID] = cloneRecord(item)
		s.plugins[item.ID] = cloneRecord(item)
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

// SetLogger sets the structured logger for internal recovery diagnostics.
func (s *Store) SetLogger(logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	s.mu.Lock()
	s.logger = logger
	s.mu.Unlock()
}

// RecoveryState reports whether corrupted persisted state was recovered during load.
func (s *Store) RecoveryState() RecoveryState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.recovery
}

// AddToggleHook registers a hook called whenever a plugin's enabled state changes.
func (s *Store) AddToggleHook(hook ToggleHook) {
	if hook == nil {
		return
	}
	s.mu.Lock()
	s.toggleHooks = append(s.toggleHooks, hook)
	s.mu.Unlock()
}

// SetConfigValidator sets the validator invoked prior to saving updated plugin configuration.
func (s *Store) SetConfigValidator(validator ConfigValidator) {
	s.mu.Lock()
	s.configValidator = validator
	s.mu.Unlock()
}

// AddConfigListener registers a callback invoked after plugin configuration changes are persisted.
func (s *Store) AddConfigListener(listener ConfigListener) {
	if listener == nil {
		return
	}
	s.mu.Lock()
	s.configListeners = append(s.configListeners, listener)
	s.mu.Unlock()
}

// List returns all registered plugins sorted according to sortBy.
func (s *Store) List(sortBy SortMode) []PluginRecord {
	s.mu.RLock()
	items := make([]PluginRecord, 0, len(s.plugins))
	for _, rec := range s.plugins {
		items = append(items, cloneRecord(rec))
	}
	s.mu.RUnlock()

	sortPlugins(items, sortBy)
	return items
}

// Get returns a snapshot of a single plugin record by ID.
func (s *Store) Get(id string) (PluginRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.plugins[id]
	if !ok {
		return PluginRecord{}, false
	}
	return cloneRecord(rec), true
}

// SetOrder updates the custom order of all registered plugins and persists atomically.
func (s *Store) SetOrder(ids []string) ([]PluginRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(ids) != len(s.plugins) {
		return nil, fmt.Errorf("%w: expected %d plugin ids, got %d", ErrInvalidOrder, len(s.plugins), len(ids))
	}
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if _, exists := s.plugins[id]; !exists {
			return nil, fmt.Errorf("%w: unknown plugin %q", ErrInvalidOrder, id)
		}
		if _, dup := seen[id]; dup {
			return nil, fmt.Errorf("%w: duplicate plugin %q", ErrInvalidOrder, id)
		}
		seen[id] = struct{}{}
	}

	snapshot := clonePluginMap(s.plugins)
	for idx, id := range ids {
		rec := s.plugins[strings.TrimSpace(id)]
		rec.Order = idx
		s.plugins[rec.ID] = rec
	}
	if err := s.saveLocked(); err != nil {
		s.plugins = snapshot
		return nil, err
	}

	result := make([]PluginRecord, 0, len(s.plugins))
	for _, rec := range s.plugins {
		result = append(result, cloneRecord(rec))
	}
	sortPlugins(result, SortCustom)
	return result, nil
}

// SetEnabled toggles a plugin's enabled state, executing toggle hooks before committing.
func (s *Store) SetEnabled(ctx context.Context, id string, enabled bool) (PluginRecord, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	s.mu.Lock()
	rec, ok := s.plugins[id]
	if !ok {
		s.mu.Unlock()
		return PluginRecord{}, ErrPluginNotFound
	}
	hooks := append([]ToggleHook(nil), s.toggleHooks...)
	previousEnabled := rec.Enabled
	if previousEnabled == enabled {
		// Even on idempotent disable requests, run hooks to guarantee hardware state is clean.
		if !enabled {
			s.mu.Unlock()
			for _, hook := range hooks {
				if err := hook(ctx, id, false); err != nil {
					return PluginRecord{}, err
				}
			}
			return cloneRecord(rec), nil
		}
		s.mu.Unlock()
		return cloneRecord(rec), nil
	}
	s.mu.Unlock()

	// Execute hooks outside store lock so hooks can inspect store config or perform I/O cleanly,
	// tracking executed hooks for rollback on failure.
	executed := make([]ToggleHook, 0, len(hooks))
	for _, hook := range hooks {
		executed = append(executed, hook)
		if err := hook(ctx, id, enabled); err != nil {
			for i := len(executed) - 2; i >= 0; i-- {
				_ = executed[i](ctx, id, previousEnabled)
			}
			return PluginRecord{}, err
		}
	}

	s.mu.Lock()
	rec, ok = s.plugins[id]
	if !ok {
		s.mu.Unlock()
		return PluginRecord{}, ErrPluginNotFound
	}
	snapshot := cloneRecord(rec)
	rec.Enabled = enabled
	rec.UpdatedAt = s.now()
	s.plugins[id] = rec
	if err := s.saveLocked(); err != nil {
		s.plugins[id] = snapshot
		s.mu.Unlock()
		for i := len(executed) - 1; i >= 0; i-- {
			_ = executed[i](ctx, id, previousEnabled)
		}
		return PluginRecord{}, err
	}
	out := cloneRecord(rec)
	s.mu.Unlock()
	return out, nil
}

// UpdateConfig merges patch keys into a plugin's configuration, validates, and persists atomically.
func (s *Store) UpdateConfig(id string, patch map[string]any) (PluginRecord, error) {
	s.mu.Lock()
	rec, ok := s.plugins[id]
	if !ok {
		s.mu.Unlock()
		return PluginRecord{}, ErrPluginNotFound
	}

	merged := cloneConfig(rec.Config)
	for k, v := range patch {
		merged[k] = v
	}
	validator := s.configValidator
	listeners := append([]ConfigListener(nil), s.configListeners...)
	s.mu.Unlock()

	if validator != nil {
		validated, err := validator(id, merged)
		if err != nil {
			return PluginRecord{}, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
		}
		merged = validated
	}

	s.mu.Lock()
	rec, ok = s.plugins[id]
	if !ok {
		s.mu.Unlock()
		return PluginRecord{}, ErrPluginNotFound
	}
	snapshot := cloneRecord(rec)
	rec.Config = cloneConfig(merged)
	rec.UpdatedAt = s.now()
	s.plugins[id] = rec
	if err := s.saveLocked(); err != nil {
		s.plugins[id] = snapshot
		s.mu.Unlock()
		return PluginRecord{}, err
	}
	out := cloneRecord(rec)
	s.mu.Unlock()

	for _, listener := range listeners {
		listener(id, cloneConfig(out.Config))
	}
	return out, nil
}

// ResetConfig restores a plugin's configuration to its built-in default values.
func (s *Store) ResetConfig(id string) (PluginRecord, error) {
	s.mu.Lock()
	rec, ok := s.plugins[id]
	def, defOK := s.defaults[id]
	if !ok || !defOK {
		s.mu.Unlock()
		return PluginRecord{}, ErrPluginNotFound
	}
	snapshot := cloneRecord(rec)
	rec.Config = cloneConfig(def.Config)
	rec.UpdatedAt = s.now()
	s.plugins[id] = rec
	listeners := append([]ConfigListener(nil), s.configListeners...)
	if err := s.saveLocked(); err != nil {
		s.plugins[id] = snapshot
		s.mu.Unlock()
		return PluginRecord{}, err
	}
	out := cloneRecord(rec)
	s.mu.Unlock()

	for _, listener := range listeners {
		listener(id, cloneConfig(out.Config))
	}
	return out, nil
}

// RecordUsage increments the usage counter for the given plugin and persists atomically.
func (s *Store) RecordUsage(id string) (PluginRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.plugins[id]
	if !ok {
		return PluginRecord{}, ErrPluginNotFound
	}
	snapshot := cloneRecord(rec)
	rec.UsageCount++
	s.plugins[id] = rec
	if err := s.saveLocked(); err != nil {
		s.plugins[id] = snapshot
		return PluginRecord{}, err
	}
	return cloneRecord(rec), nil
}

// GetMarketSettings returns a snapshot of the persisted plugin market configuration.
func (s *Store) GetMarketSettings() MarketSettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneMarketSettings(s.market)
}

// UpdateMarketSettings validates HTTPS URLs and atomically persists plugin market preferences.
func (s *Store) UpdateMarketSettings(next MarketSettings) (MarketSettings, error) {
	normalized, err := normalizeAndValidateMarketSettings(next)
	if err != nil {
		return MarketSettings{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot := cloneMarketSettings(s.market)
	s.market = cloneMarketSettings(normalized)
	if err := s.saveLocked(); err != nil {
		s.market = snapshot
		return MarketSettings{}, err
	}
	return cloneMarketSettings(s.market), nil
}

func normalizeAndValidateMarketSettings(raw MarketSettings) (MarketSettings, error) {
	manifestURL := strings.TrimSpace(raw.ManifestURL)
	if manifestURL != "" {
		if _, err := validateRemoteURL(manifestURL); err != nil {
			return MarketSettings{}, fmt.Errorf("%w: manifest_url: %v", ErrInvalidMarketSettings, err)
		}
	}
	mirrorBase := strings.TrimSpace(raw.MirrorBase)
	if mirrorBase != "" {
		parsed, err := validateRemoteURL(mirrorBase)
		if err != nil {
			return MarketSettings{}, fmt.Errorf("%w: mirror_base: %v", ErrInvalidMarketSettings, err)
		}
		if parsed.RawQuery != "" || parsed.Fragment != "" {
			return MarketSettings{}, fmt.Errorf("%w: mirror_base must not contain query or fragment", ErrInvalidMarketSettings)
		}
		mirrorBase = strings.TrimRight(parsed.String(), "/")
	}

	custom := make([]string, 0, len(raw.CustomSources))
	seen := make(map[string]struct{}, len(raw.CustomSources))
	for _, entry := range raw.CustomSources {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			continue
		}
		if _, err := validateRemoteURL(trimmed); err != nil {
			return MarketSettings{}, fmt.Errorf("%w: custom_sources: %v", ErrInvalidMarketSettings, err)
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		custom = append(custom, trimmed)
	}

	return MarketSettings{
		ManifestURL:   manifestURL,
		MirrorBase:    mirrorBase,
		CustomSources: custom,
	}, nil
}

func sortPlugins(items []PluginRecord, mode SortMode) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		switch mode {
		case SortUsage:
			if a.UsageCount != b.UsageCount {
				return a.UsageCount > b.UsageCount
			}
			return a.Order < b.Order
		case SortAddedAt:
			if !a.AddedAt.Equal(b.AddedAt) {
				return a.AddedAt.After(b.AddedAt)
			}
			return a.Order < b.Order
		case SortUpdatedAt:
			if !a.UpdatedAt.Equal(b.UpdatedAt) {
				return a.UpdatedAt.After(b.UpdatedAt)
			}
			return a.Order < b.Order
		default:
			if a.Order != b.Order {
				return a.Order < b.Order
			}
			return a.ID < b.ID
		}
	})
}

func (s *Store) load() error {
	file, err := os.Open(s.path)
	if errors.Is(err, os.ErrNotExist) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.saveLocked()
	}
	if err != nil {
		return fmt.Errorf("read plugins store: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return fmt.Errorf("stat plugins store: %w", err)
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return errors.New("plugins store is not a regular file")
	}
	if info.Size() > maxStoreBytes {
		_ = file.Close()
		return s.recoverInvalid("oversized", nil)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxStoreBytes+1))
	closeErr := file.Close()
	if err != nil {
		return fmt.Errorf("read plugins store: %w", err)
	}
	if closeErr != nil {
		return fmt.Errorf("close plugins store: %w", closeErr)
	}
	if len(data) > maxStoreBytes {
		return s.recoverInvalid("oversized", nil)
	}
	var payload storePayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return s.recoverInvalid("malformed", data)
	}
	if payload.Version != storeSchemaVersion {
		return s.recoverInvalid("unsupported_version", data)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, persisted := range payload.Plugins {
		def, exists := s.defaults[persisted.ID]
		if !exists {
			continue
		}
		merged := cloneRecord(def)
		merged.Enabled = persisted.Enabled
		merged.Order = persisted.Order
		if !persisted.AddedAt.IsZero() {
			merged.AddedAt = persisted.AddedAt
		}
		if !persisted.UpdatedAt.IsZero() {
			merged.UpdatedAt = persisted.UpdatedAt
		}
		merged.UsageCount = persisted.UsageCount
		if persisted.Config != nil {
			for k, v := range persisted.Config {
				merged.Config[k] = v
			}
		}
		s.plugins[merged.ID] = merged
	}
	if payload.Market != nil {
		s.market = normalizeLoadedMarketSettings(*payload.Market)
	}
	return nil
}

func normalizeLoadedMarketSettings(raw MarketSettings) MarketSettings {
	out := MarketSettings{
		ManifestURL:   strings.TrimSpace(raw.ManifestURL),
		MirrorBase:    strings.TrimSpace(raw.MirrorBase),
		CustomSources: make([]string, 0, len(raw.CustomSources)),
	}
	for _, src := range raw.CustomSources {
		if trimmed := strings.TrimSpace(src); trimmed != "" {
			out.CustomSources = append(out.CustomSources, trimmed)
		}
	}
	return out
}

func (s *Store) recoverInvalid(reason string, data []byte) error {
	if err := s.backupInvalid(data); err != nil {
		return fmt.Errorf("recover plugins store (%s): preserve original: %w", reason, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, def := range s.defaults {
		s.plugins[id] = cloneRecord(def)
	}
	s.market = DefaultMarketSettings()
	if err := s.saveLocked(); err != nil {
		return fmt.Errorf("recover plugins store (%s): persist defaults: %w", reason, err)
	}
	s.recovery = RecoveryState{Recovered: true, Reason: reason}
	return nil
}

func (s *Store) backupInvalid(data []byte) error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create plugins directory: %w", err)
	}
	for attempt := 0; attempt < 8; attempt++ {
		suffix := make([]byte, 12)
		if _, err := rand.Read(suffix); err != nil {
			return fmt.Errorf("generate recovery name: %w", err)
		}
		name := filepath.Join(dir, ".localbridge-plugins-recovery-"+hex.EncodeToString(suffix)+".json")
		backup, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("create recovery backup: %w", err)
		}
		keep := false
		cleanup := func() {
			if backup != nil {
				_ = backup.Close()
			}
			if !keep {
				_ = os.Remove(name)
			}
		}
		if data != nil {
			_, err = backup.Write(data)
		} else {
			var src *os.File
			src, err = os.Open(s.path)
			if err == nil {
				_, err = io.Copy(backup, src)
				if closeErr := src.Close(); err == nil {
					err = closeErr
				}
			}
		}
		if err == nil {
			err = backup.Sync()
		}
		if closeErr := backup.Close(); err == nil {
			err = closeErr
		}
		backup = nil
		if err != nil {
			cleanup()
			return fmt.Errorf("write recovery backup: %w", err)
		}
		keep = true
		cleanup()
		return nil
	}
	return errors.New("create recovery backup: name collision")
}

func (s *Store) saveLocked() error {
	items := make([]PluginRecord, 0, len(s.plugins))
	for _, rec := range s.plugins {
		items = append(items, cloneRecord(rec))
	}
	sortPlugins(items, SortCustom)

	marketCopy := cloneMarketSettings(s.market)
	payload := storePayload{
		Version: storeSchemaVersion,
		Plugins: items,
		Market:  &marketCopy,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create plugins directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".localbridge-plugins-*")
	if err != nil {
		return fmt.Errorf("create plugins temp file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("protect plugins store: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write plugins store: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync plugins store: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close plugins store: %w", err)
	}
	if err := replacePluginsFile(tmpName, s.path); err != nil {
		return fmt.Errorf("replace plugins store: %w", err)
	}
	return nil
}

func cloneRecord(rec PluginRecord) PluginRecord {
	out := rec
	out.Config = cloneConfig(rec.Config)
	if len(rec.Tags) == 0 {
		out.Tags = []string{}
	} else {
		out.Tags = append([]string(nil), rec.Tags...)
	}
	if rec.RuntimeSpec != nil {
		specCopy := *rec.RuntimeSpec
		out.RuntimeSpec = &specCopy
	}
	if len(rec.ConfigSchema) > 0 {
		schemaCopy := make([]PluginConfigField, len(rec.ConfigSchema))
		for i, field := range rec.ConfigSchema {
			schemaCopy[i] = field
			if len(field.Options) > 0 {
				schemaCopy[i].Options = append([]PluginConfigOption(nil), field.Options...)
			}
		}
		out.ConfigSchema = schemaCopy
	}
	return out
}

func cloneMarketSettings(src MarketSettings) MarketSettings {
	out := src
	if len(src.CustomSources) == 0 {
		out.CustomSources = []string{}
	} else {
		out.CustomSources = append([]string(nil), src.CustomSources...)
	}
	return out
}

func cloneConfig(src map[string]any) map[string]any {
	if src == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(src))
	maps.Copy(out, src)
	return out
}

func clonePluginMap(src map[string]PluginRecord) map[string]PluginRecord {
	out := make(map[string]PluginRecord, len(src))
	for k, v := range src {
		out[k] = cloneRecord(v)
	}
	return out
}
