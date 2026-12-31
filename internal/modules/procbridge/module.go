package procbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/module"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/modules/plugins"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/privservice"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/server"
)

const maxRequestBodyBytes = 1 << 20

type Options struct {
	Enabled        bool
	Config         PluginConfig
	Executable     string
	UnifiedDataDir string
	PrivController privservice.Controller
	Client         SidecarClient
}

type Module struct {
	mu             sync.RWMutex
	enabled        bool
	cfg            PluginConfig
	executable     string
	unifiedDataDir string
	priv           privservice.Controller
	client         SidecarClient
	managedRunning bool
	logger         *slog.Logger
}

func New(opts Options, logger *slog.Logger) *Module {
	if logger == nil {
		logger = slog.Default()
	}
	cfg := opts.Config
	if cfg.APIPort == 0 {
		cfg = DefaultPluginConfig()
	}
	m := &Module{
		enabled:        opts.Enabled,
		cfg:            cfg,
		executable:     opts.Executable,
		unifiedDataDir: strings.TrimSpace(opts.UnifiedDataDir),
		priv:           opts.PrivController,
		logger:         logger,
	}
	if opts.Client != nil {
		m.client = opts.Client
	} else {
		m.client = NewHTTPClient(
			func() string {
				m.mu.RLock()
				port := m.cfg.APIPort
				m.mu.RUnlock()
				if port == 0 {
					port = 39200
				}
				return fmt.Sprintf("http://127.0.0.1:%d", port)
			},
			func() string {
				return m.effectiveDataDir()
			},
			func() string {
				m.mu.RLock()
				rt := m.cfg.RuntimeDir
				exe := m.executable
				m.mu.RUnlock()
				if bin := resolveSidecarBinary(rt, exe); bin != "" {
					return filepath.Dir(bin)
				}
				return rt
			},
		)
	}
	return m
}

func (m *Module) effectiveDataDir() string {
	m.mu.RLock()
	dir := strings.TrimSpace(m.cfg.DataDirName)
	unified := m.unifiedDataDir
	m.mu.RUnlock()
	if unified != "" && (dir == "" || strings.EqualFold(dir, "PrismFlow") || strings.EqualFold(dir, "ProcBridge")) {
		return unified
	}
	return dir
}

func (m *Module) Name() string { return "procbridge" }

func (m *Module) Metadata() module.Metadata {
	return module.Metadata{
		Capabilities: []string{"plugin.procbridge"},
		LocalManagementPrefixes: []string{
			"/api/v1/procbridge/",
		},
		QuietGetPaths: []string{
			"/api/v1/procbridge/status",
			"/api/v1/procbridge/processes",
			"/api/v1/procbridge/connections",
			"/api/v1/procbridge/traffic",
		},
	}
}

func (m *Module) Start(ctx context.Context) error {
	m.mu.RLock()
	enabled := m.enabled
	autoStart := m.cfg.AutoStartSidecar
	m.mu.RUnlock()
	if enabled && autoStart {
		go func() {
			startCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = m.ensureSidecarRunning(startCtx, false)
		}()
	}
	return nil
}

func (m *Module) Stop(ctx context.Context) error {
	m.mu.Lock()
	managed := m.managedRunning
	stopOnDisable := m.cfg.StopOnDisable
	m.managedRunning = false
	m.mu.Unlock()
	if managed && stopOnDisable {
		shutCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		_ = m.client.Shutdown(shutCtx)
	}
	return nil
}

func (m *Module) SetEnabled(ctx context.Context, enabled bool) error {
	m.mu.Lock()
	m.enabled = enabled
	managed := m.managedRunning
	autoStart := m.cfg.AutoStartSidecar
	stopOnDisable := m.cfg.StopOnDisable
	if !enabled {
		m.managedRunning = false
	}
	m.mu.Unlock()

	if !enabled {
		if managed && stopOnDisable {
			shutCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			_ = m.client.Shutdown(shutCtx)
		}
		return nil
	}
	if autoStart {
		go func() {
			startCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = m.ensureSidecarRunning(startCtx, false)
		}()
	}
	return nil
}

func (m *Module) ApplyConfig(raw map[string]any) {
	parsed := ParsePluginConfig(raw)
	m.mu.Lock()
	m.cfg = parsed
	m.mu.Unlock()
}

func (m *Module) markManagedRunning() {
	m.mu.Lock()
	m.managedRunning = true
	m.mu.Unlock()
}

func (m *Module) ensureSidecarRunning(ctx context.Context, elevate bool) error {
	dataDir := m.effectiveDataDir()
	m.mu.RLock()
	cfg := m.cfg
	exe := m.executable
	priv := m.priv
	m.mu.RUnlock()

	if h, err := m.client.Health(ctx); err == nil {
		if !elevate || h.IsAdmin {
			return nil
		}
		// Sidecar is running without admin rights; if PrismDock privilege service is installed,
		// restart through the service with zero UAC instead of prompting UAC.
		if priv != nil && priv.IsInstalled() {
			bin := resolveSidecarBinary(cfg.RuntimeDir, exe)
			if bin != "" {
				_ = m.client.Shutdown(ctx)
				time.Sleep(350 * time.Millisecond)
				args := buildSidecarArgs(cfg.APIPort, dataDir, true)
				if _, err := priv.StartPlugin(ctx, "procbridge", bin, args, filepath.Dir(bin)); err == nil {
					m.markManagedRunning()
					return m.waitForHealth(ctx, 5*time.Second)
				}
			}
		}
		return m.client.Elevate(ctx)
	}

	bin := resolveSidecarBinary(cfg.RuntimeDir, exe)
	if bin == "" {
		return fmt.Errorf("procbridge sidecar binary not installed")
	}

	// Prefer unified PrismDock privilege service when installed (zero UAC + instant WinDivert rights).
	if priv != nil && priv.IsInstalled() {
		args := buildSidecarArgs(cfg.APIPort, dataDir, elevate)
		if _, err := priv.StartPlugin(ctx, "procbridge", bin, args, filepath.Dir(bin)); err == nil {
			m.markManagedRunning()
			return m.waitForHealth(ctx, 5*time.Second)
		} else {
			m.logger.Warn("privilege service start for procbridge failed; falling back to direct launch", "error", err)
		}
	}

	if err := launchSidecarBinary(bin, cfg.APIPort, dataDir, elevate); err != nil {
		return err
	}
	m.markManagedRunning()
	return m.waitForHealth(ctx, 4*time.Second)
}

func (m *Module) waitForHealth(ctx context.Context, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := m.client.Health(ctx); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(150 * time.Millisecond):
		}
	}
	return nil
}

func (m *Module) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/procbridge/status", m.handleStatus)
	mux.HandleFunc("POST /api/v1/procbridge/sidecar/start", m.handleStartSidecar)
	mux.HandleFunc("POST /api/v1/procbridge/sidecar/stop", m.handleStopSidecar)
	mux.HandleFunc("POST /api/v1/procbridge/engine/start", m.handleStartEngine)
	mux.HandleFunc("POST /api/v1/procbridge/engine/stop", m.handleStopEngine)
	mux.HandleFunc("POST /api/v1/procbridge/engine/reload", m.handleReloadEngine)
	mux.HandleFunc("POST /api/v1/procbridge/engine/elevate", m.handleElevate)
	mux.HandleFunc("GET /api/v1/procbridge/config", m.handleGetConfig)
	mux.HandleFunc("PUT /api/v1/procbridge/config", m.handlePutConfig)
	mux.HandleFunc("GET /api/v1/procbridge/rules", m.handleListRules)
	mux.HandleFunc("POST /api/v1/procbridge/rules", m.handleCreateRule)
	mux.HandleFunc("PUT /api/v1/procbridge/rules/{id}", m.handleUpdateRule)
	mux.HandleFunc("DELETE /api/v1/procbridge/rules/{id}", m.handleDeleteRule)
	mux.HandleFunc("GET /api/v1/procbridge/upstreams", m.handleListUpstreams)
	mux.HandleFunc("POST /api/v1/procbridge/upstreams", m.handleCreateUpstream)
	mux.HandleFunc("PUT /api/v1/procbridge/upstreams/{id}", m.handleUpdateUpstream)
	mux.HandleFunc("DELETE /api/v1/procbridge/upstreams/{id}", m.handleDeleteUpstream)
	mux.HandleFunc("POST /api/v1/procbridge/upstreams/{id}/test", m.handleTestUpstream)
	mux.HandleFunc("GET /api/v1/procbridge/processes", m.handleListProcesses)
	mux.HandleFunc("GET /api/v1/procbridge/connections", m.handleListConnections)
	mux.HandleFunc("GET /api/v1/procbridge/traffic", m.handleTrafficSummary)
	mux.HandleFunc("PUT /api/v1/procbridge/traffic/config", m.handlePutTrafficConfig)
}

type AggregatedSnapshot struct {
	Enabled         bool                 `json:"enabled"`
	DisplayName     string               `json:"display_name"`
	SidecarOnline   bool                 `json:"sidecar_online"`
	BinaryInstalled bool                 `json:"binary_installed"`
	APIPort         int                  `json:"api_port"`
	Brand           BrandInfo            `json:"brand"`
	Engine          EngineStatus         `json:"engine"`
	Rules           []Rule               `json:"rules"`
	Upstreams       []Upstream           `json:"upstreams"`
	Connections     []ConnectionSnapshot `json:"connections"`
	Error           string               `json:"error,omitempty"`
}

func (m *Module) handleStatus(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	m.mu.RLock()
	enabled := m.enabled
	cfg := m.cfg
	exe := m.executable
	m.mu.RUnlock()

	snap := AggregatedSnapshot{
		Enabled:         enabled,
		DisplayName:     cfg.DisplayName,
		BinaryInstalled: resolveSidecarBinary(cfg.RuntimeDir, exe) != "",
		APIPort:         cfg.APIPort,
		Rules:           []Rule{},
		Upstreams:       []Upstream{},
		Connections:     []ConnectionSnapshot{},
	}

	if !enabled {
		writeJSON(w, http.StatusOK, snap)
		return
	}

	stRes, err := m.client.Status(r.Context())
	if err != nil {
		snap.Error = plugins.SanitizeDiagnosticText(err.Error())
		writeJSON(w, http.StatusOK, snap)
		return
	}
	snap.SidecarOnline = true
	snap.Brand = stRes.Brand
	snap.Engine = stRes.Status
	snap.Engine.LastError = plugins.SanitizeDiagnosticText(snap.Engine.LastError)
	snap.Engine.Driver.Detail = plugins.SanitizeDiagnosticText(snap.Engine.Driver.Detail)

	if rules, err := m.client.ListRules(r.Context()); err == nil && rules != nil {
		snap.Rules = rules
	}
	if ups, err := m.client.ListUpstreams(r.Context()); err == nil && ups != nil {
		snap.Upstreams = ups
	}
	if conns, err := m.client.ListConnections(r.Context()); err == nil && conns != nil {
		snap.Connections = conns
	}
	writeJSON(w, http.StatusOK, snap)
}

func (m *Module) handleStartSidecar(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	var req struct {
		Elevate bool `json:"elevate"`
	}
	_ = decodeOptionalJSON(w, r, &req)
	if err := m.ensureSidecarRunning(r.Context(), req.Elevate); err != nil {
		writeError(w, http.StatusConflict, plugins.SanitizeDiagnosticText(err.Error()), r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleStopSidecar(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	m.mu.Lock()
	m.managedRunning = false
	m.mu.Unlock()
	if err := m.client.Shutdown(r.Context()); err != nil {
		writeError(w, http.StatusConflict, plugins.SanitizeDiagnosticText(err.Error()), r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleStartEngine(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	if err := m.client.StartEngine(r.Context()); err != nil {
		writeError(w, http.StatusConflict, plugins.SanitizeDiagnosticText(err.Error()), r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleStopEngine(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	if err := m.client.StopEngine(r.Context()); err != nil {
		writeError(w, http.StatusConflict, plugins.SanitizeDiagnosticText(err.Error()), r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleReloadEngine(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	if err := m.client.ReloadEngine(r.Context()); err != nil {
		writeError(w, http.StatusConflict, plugins.SanitizeDiagnosticText(err.Error()), r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleElevate(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	if m.priv != nil && m.priv.IsInstalled() {
		if err := m.ensureSidecarRunning(r.Context(), true); err != nil {
			writeError(w, http.StatusConflict, plugins.SanitizeDiagnosticText(err.Error()), r)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "via_service": true})
		return
	}
	if err := m.client.Elevate(r.Context()); err != nil {
		writeError(w, http.StatusConflict, plugins.SanitizeDiagnosticText(err.Error()), r)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true})
}

func isValidResourceID(id string) bool {
	s := strings.TrimSpace(id)
	if s == "" || len(s) > 128 {
		return false
	}
	if strings.Contains(s, "..") || strings.ContainsAny(s, `/\?&#%`+"\x00") {
		return false
	}
	return true
}

func sanitizeConfigMap(cfg map[string]any) map[string]any {
	if cfg == nil {
		return nil
	}
	if eng, ok := cfg["engine"].(map[string]any); ok {
		if dir, ok := eng["windivert_dir"].(string); ok && dir != "" {
			eng["windivert_dir"] = plugins.SanitizeDiagnosticText(dir)
		}
	}
	if ups, ok := cfg["upstreams"].([]any); ok {
		for _, item := range ups {
			if u, ok := item.(map[string]any); ok {
				if p, exists := u["password"].(string); exists && p != "" {
					u["password"] = "********"
				}
			}
		}
	}
	return cfg
}

func (m *Module) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	cfg, err := m.client.GetConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, plugins.SanitizeDiagnosticText(err.Error()), r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"config": sanitizeConfigMap(cfg)})
}

func (m *Module) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	var payload map[string]any
	if err := decodeJSON(w, r, &payload); err != nil {
		writeError(w, http.StatusBadRequest, "invalid config payload", r)
		return
	}
	res, err := m.client.PutConfig(r.Context(), payload)
	if err != nil {
		writeError(w, http.StatusBadRequest, plugins.SanitizeDiagnosticText(err.Error()), r)
		return
	}
	if warn, ok := res["autostart_warning"].(string); ok && warn != "" {
		res["autostart_warning"] = plugins.SanitizeDiagnosticText(warn)
	}
	if cfgMap, ok := res["config"].(map[string]any); ok {
		res["config"] = sanitizeConfigMap(cfgMap)
	}
	writeJSON(w, http.StatusOK, res)
}

func (m *Module) handleListRules(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	rules, err := m.client.ListRules(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, plugins.SanitizeDiagnosticText(err.Error()), r)
		return
	}
	if rules == nil {
		rules = []Rule{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": rules})
}

func (m *Module) handleCreateRule(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	var rule Rule
	if err := decodeJSON(w, r, &rule); err != nil {
		writeError(w, http.StatusBadRequest, "invalid rule payload", r)
		return
	}
	rules, err := m.client.CreateRule(r.Context(), rule)
	if err != nil {
		writeError(w, http.StatusBadRequest, plugins.SanitizeDiagnosticText(err.Error()), r)
		return
	}
	if rules == nil {
		rules = []Rule{}
	}
	writeJSON(w, http.StatusCreated, map[string]any{"rules": rules})
}

func (m *Module) handleUpdateRule(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	id := r.PathValue("id")
	if !isValidResourceID(id) {
		writeError(w, http.StatusBadRequest, "invalid rule id", r)
		return
	}
	var rule Rule
	if err := decodeJSON(w, r, &rule); err != nil {
		writeError(w, http.StatusBadRequest, "invalid rule payload", r)
		return
	}
	rules, err := m.client.UpdateRule(r.Context(), id, rule)
	if err != nil {
		writeError(w, http.StatusBadRequest, plugins.SanitizeDiagnosticText(err.Error()), r)
		return
	}
	if rules == nil {
		rules = []Rule{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": rules})
}

func (m *Module) handleDeleteRule(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	id := r.PathValue("id")
	if !isValidResourceID(id) {
		writeError(w, http.StatusBadRequest, "invalid rule id", r)
		return
	}
	rules, err := m.client.DeleteRule(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusBadRequest, plugins.SanitizeDiagnosticText(err.Error()), r)
		return
	}
	if rules == nil {
		rules = []Rule{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": rules})
}

func (m *Module) handleListUpstreams(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	ups, err := m.client.ListUpstreams(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, plugins.SanitizeDiagnosticText(err.Error()), r)
		return
	}
	if ups == nil {
		ups = []Upstream{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"upstreams": ups})
}

func (m *Module) handleCreateUpstream(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	var up Upstream
	if err := decodeJSON(w, r, &up); err != nil {
		writeError(w, http.StatusBadRequest, "invalid upstream payload", r)
		return
	}
	ups, err := m.client.CreateUpstream(r.Context(), up)
	if err != nil {
		writeError(w, http.StatusBadRequest, plugins.SanitizeDiagnosticText(err.Error()), r)
		return
	}
	if ups == nil {
		ups = []Upstream{}
	}
	writeJSON(w, http.StatusCreated, map[string]any{"upstreams": ups})
}

func (m *Module) handleUpdateUpstream(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	id := r.PathValue("id")
	if !isValidResourceID(id) {
		writeError(w, http.StatusBadRequest, "invalid upstream id", r)
		return
	}
	var up Upstream
	if err := decodeJSON(w, r, &up); err != nil {
		writeError(w, http.StatusBadRequest, "invalid upstream payload", r)
		return
	}
	ups, err := m.client.UpdateUpstream(r.Context(), id, up)
	if err != nil {
		writeError(w, http.StatusBadRequest, plugins.SanitizeDiagnosticText(err.Error()), r)
		return
	}
	if ups == nil {
		ups = []Upstream{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"upstreams": ups})
}

func (m *Module) handleDeleteUpstream(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	id := r.PathValue("id")
	if !isValidResourceID(id) {
		writeError(w, http.StatusBadRequest, "invalid upstream id", r)
		return
	}
	ups, err := m.client.DeleteUpstream(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusBadRequest, plugins.SanitizeDiagnosticText(err.Error()), r)
		return
	}
	if ups == nil {
		ups = []Upstream{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"upstreams": ups})
}

func (m *Module) handleTestUpstream(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	id := r.PathValue("id")
	if !isValidResourceID(id) {
		writeError(w, http.StatusBadRequest, "invalid upstream id", r)
		return
	}
	res, err := m.client.TestUpstream(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusBadGateway, plugins.SanitizeDiagnosticText(err.Error()), r)
		return
	}
	res.Error = plugins.SanitizeDiagnosticText(res.Error)
	writeJSON(w, http.StatusOK, res)
}

func (m *Module) handleListProcesses(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	procs, err := m.client.ListProcesses(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, plugins.SanitizeDiagnosticText(err.Error()), r)
		return
	}
	sanitized := make([]ProcessInfo, 0, len(procs))
	for _, p := range procs {
		// Strip full host directory paths from API response; keep only PID and executable name.
		sanitized = append(sanitized, ProcessInfo{PID: p.PID, Name: p.Name})
	}
	writeJSON(w, http.StatusOK, map[string]any{"processes": sanitized})
}

func (m *Module) handleListConnections(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	conns, err := m.client.ListConnections(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, plugins.SanitizeDiagnosticText(err.Error()), r)
		return
	}
	if conns == nil {
		conns = []ConnectionSnapshot{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"connections": conns})
}

func (m *Module) handleTrafficSummary(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	sum, err := m.client.TrafficSummary(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, plugins.SanitizeDiagnosticText(err.Error()), r)
		return
	}
	writeJSON(w, http.StatusOK, sum)
}

func (m *Module) handlePutTrafficConfig(w http.ResponseWriter, r *http.Request) {
	if !m.allow(w, r) {
		return
	}
	var cfg TrafficLogConfig
	if err := decodeJSON(w, r, &cfg); err != nil {
		writeError(w, http.StatusBadRequest, "invalid traffic log config payload", r)
		return
	}
	sum, err := m.client.PutTrafficConfig(r.Context(), cfg)
	if err != nil {
		writeError(w, http.StatusBadRequest, plugins.SanitizeDiagnosticText(err.Error()), r)
		return
	}
	writeJSON(w, http.StatusOK, sum)
}

func (m *Module) allow(w http.ResponseWriter, r *http.Request) bool {
	if server.Authenticated(r) || isLoopbackRequest(r) {
		return true
	}
	writeError(w, http.StatusForbidden, "procbridge management requires loopback or authentication", r)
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

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBodyBytes))
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBodyBytes))
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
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
