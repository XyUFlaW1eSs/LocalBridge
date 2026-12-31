package settings

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"strings"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/config"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/network"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/server"
)

type FolderPickerFunc func(title, initialDir string) (string, bool, error)

type Module struct {
	store             *Store
	logger            *slog.Logger
	resolver          *network.Resolver
	scheme            string
	port              int
	defaultReceiveDir string
	folderPicker      FolderPickerFunc
}

func New(cfg config.SettingsConfig, logger *slog.Logger) (*Module, error) {
	if logger == nil {
		logger = slog.Default()
	}
	store, err := NewStore(cfg.StorePath)
	if err != nil {
		return nil, err
	}
	store.SetLogger(logger)
	if recovery := store.RecoveryState(); recovery.Recovered {
		logger.Warn("settings store recovered", "reason", recovery.Reason)
	}
	return &Module{store: store, logger: logger}, nil
}

func (m *Module) Name() string                { return "settings" }
func (m *Module) Start(context.Context) error { m.logger.Debug("settings module started"); return nil }
func (m *Module) Stop(context.Context) error  { m.logger.Debug("settings module stopped"); return nil }
func (m *Module) Store() *Store               { return m.store }

// SetNetworkResolver connects settings presentation to the same resolver used
// by file public URLs. The resolver is queried on each API read so interface
// changes are reflected without duplicating network state.
func (m *Module) SetNetworkResolver(resolver *network.Resolver, scheme string, port int) {
	m.resolver = resolver
	m.scheme = scheme
	m.port = port
}

// SetReceiveDirConfig connects settings presentation and folder browsing to
// the active default receive directory and platform folder picker.
func (m *Module) SetReceiveDirConfig(defaultDir string, picker FolderPickerFunc) {
	m.defaultReceiveDir = strings.TrimSpace(defaultDir)
	m.folderPicker = picker
}

// EffectiveReceiveDir returns the configured receive directory or the fallback default.
func (m *Module) EffectiveReceiveDir() string {
	if v := strings.TrimSpace(m.store.Get().ReceiveDir); v != "" {
		return v
	}
	return m.defaultReceiveDir
}

func (m *Module) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/settings", m.handleGet)
	mux.HandleFunc("PUT /api/v1/settings", m.handleSet)
	mux.HandleFunc("POST /api/v1/settings/reset", m.handleReset)
	mux.HandleFunc("PUT /api/v1/settings/runtime", m.handleApplyRuntime)
	mux.HandleFunc("POST /api/v1/settings/runtime/reset", m.handleResetRuntime)
	mux.HandleFunc("POST /api/v1/settings/runtime/discard", m.handleDiscardRuntime)
	mux.HandleFunc("POST /api/v1/settings/pick-receive-dir", m.handlePickReceiveDir)
}

func (m *Module) handlePickReceiveDir(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	if m.folderPicker == nil {
		writeError(w, http.StatusNotImplemented, "native folder picker is unavailable", r)
		return
	}
	selectedPath, selected, err := m.folderPicker("选择文件传输默认保存目录", m.EffectiveReceiveDir())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to open folder picker", r)
		return
	}
	if !selected {
		writeJSON(w, http.StatusOK, map[string]any{"selected": false, "path": ""})
		return
	}
	validated, err := ValidateReceiveDir(selectedPath)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"selected": true, "path": validated})
}

func (m *Module) handleGet(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, m.view())
}

func (m *Module) handleSet(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	value, ok := m.decodeAndValidateSettings(w, r)
	if !ok {
		return
	}
	if _, err := m.store.Set(value); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to persist settings", r)
		return
	}
	writeJSON(w, http.StatusOK, m.view())
}

func (m *Module) handleApplyRuntime(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	value, ok := m.decodeAndValidateSettings(w, r)
	if !ok {
		return
	}
	if _, err := m.store.Apply(value); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to apply settings", r)
		return
	}
	writeJSON(w, http.StatusOK, m.view())
}

func (m *Module) handleResetRuntime(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	if _, err := m.store.ApplyDefaults(); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to reset settings", r)
		return
	}
	writeJSON(w, http.StatusOK, m.view())
}

func (m *Module) handleDiscardRuntime(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	if _, err := m.store.Discard(); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to discard settings", r)
		return
	}
	writeJSON(w, http.StatusOK, m.view())
}

func (m *Module) decodeAndValidateSettings(w http.ResponseWriter, r *http.Request) (Settings, bool) {
	body := http.MaxBytesReader(w, r.Body, 64*1024)
	value := Settings{AutoSaveReceiveDir: true}
	if err := json.NewDecoder(body).Decode(&value); err != nil {
		writeError(w, http.StatusBadRequest, "invalid settings", r)
		return Settings{}, false
	}
	value.Version = version
	normalizedMode, err := NormalizeTrayMemoryMode(value.TrayMemoryMode)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid tray_memory_mode", r)
		return Settings{}, false
	}
	value.TrayMemoryMode = normalizedMode
	validatedDir, err := ValidateReceiveDir(value.ReceiveDir)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), r)
		return Settings{}, false
	}
	value.ReceiveDir = validatedDir
	if strings.TrimSpace(value.LANAddress) != "" {
		canonical, err := network.CanonicalAddress(value.LANAddress)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid LAN address", r)
			return Settings{}, false
		}
		value.LANAddress = canonical
	}
	if m.resolver != nil && strings.TrimSpace(value.LANAddress) != "" {
		resolution, err := m.resolver.Resolve("", m.scheme, m.port)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "LAN address candidates are unavailable", r)
			return Settings{}, false
		}
		if !candidateContains(resolution.Candidates, value.LANAddress) {
			writeError(w, http.StatusBadRequest, "LAN address is not a current network candidate", r)
			return Settings{}, false
		}
	}
	return value, true
}

func (m *Module) handleReset(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	_, err := m.store.Reset()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to reset settings", r)
		return
	}
	writeJSON(w, http.StatusOK, m.view())
}

func (m *Module) view() SettingsView {
	value := m.store.Get()
	effectiveDir := strings.TrimSpace(value.ReceiveDir)
	if effectiveDir == "" {
		effectiveDir = m.defaultReceiveDir
	}
	view := SettingsView{
		Settings:             value,
		HasUnsavedChanges:    m.store.HasUnsavedChanges(),
		DefaultReceiveDir:    m.defaultReceiveDir,
		EffectiveReceiveDir:  effectiveDir,
		ConfiguredLANAddress: value.LANAddress,
	}
	if m.resolver == nil {
		return view
	}
	resolution, err := m.resolver.Resolve(value.LANAddress, m.scheme, m.port)
	if err != nil {
		view.LANAddressNotice = "局域网地址发现失败，当前仅建议使用本机访问。"
		return view
	}
	view.LANAddressCandidates = resolution.Candidates
	view.LANAddressAvailable = resolution.Selected.Address != ""
	view.LANAddressValid = value.LANAddress == "" || resolution.Selected.Address == value.LANAddress
	view.LANSelectionState = "auto"
	if value.LANAddress != "" {
		view.LANSelectionState = "fallback"
		if view.LANAddressValid {
			view.LANSelectionState = "configured"
		} else {
			view.LANAddressNotice = "已保存的局域网地址当前不可用，已安全回退到最佳候选。"
		}
	}
	view.EffectiveLANAddress = resolution.Selected.Address
	view.LANBaseURL = resolution.BaseURL
	if !view.LANAddressAvailable {
		view.LANAddressNotice = "未发现可用的局域网地址，分享链接暂不可供其他设备访问。"
	}
	return view
}

func candidateContains(candidates []network.Candidate, address string) bool {
	for _, candidate := range candidates {
		if candidate.Address == address {
			return true
		}
	}
	return false
}

func (m *Module) allow(w http.ResponseWriter, r *http.Request) bool {
	if server.Authenticated(r) || loopback(r) {
		return true
	}
	writeError(w, http.StatusForbidden, "settings management requires loopback or authentication", r)
	return false
}

func loopback(r *http.Request) bool {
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
	writeJSON(w, status, map[string]string{"error": message, "request_id": strings.TrimSpace(r.Header.Get("X-Request-ID"))})
}
