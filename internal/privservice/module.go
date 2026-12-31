package privservice

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/module"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/server"
)

// Controller abstracts privilege service operations for testability and plugin integration.
type Controller interface {
	Status(ctx context.Context) ServiceStatus
	IsInstalled() bool
	EnsureRunning(ctx context.Context) error
	StartPlugin(ctx context.Context, pluginID, exePath string, args []string, workDir string) (ManagedPlugin, error)
	StopPlugin(ctx context.Context, pluginID string) error
	ControlService(ctx context.Context, targetService, action string) error
	RunScript(ctx context.Context, pluginID, scriptPath string, args []string) error
	SetStartupMode(ctx context.Context, mode string) error
	StartService(ctx context.Context) error
	StopService(ctx context.Context) error
	InstallElevated(startupMode string) error
	UninstallElevated() error
}

// Module exposes /api/v1/system/service/* management endpoints and coordinates
// on_demand service lifecycle with the desktop application.
type Module struct {
	client Controller
	logger *slog.Logger
}

func NewModule(client Controller, logger *slog.Logger) *Module {
	if logger == nil {
		logger = slog.Default()
	}
	return &Module{client: client, logger: logger}
}

func (m *Module) Name() string           { return "privservice" }
func (m *Module) Controller() Controller { return m.client }

func (m *Module) Metadata() module.Metadata {
	return module.Metadata{
		Capabilities: []string{"system.privilege_service"},
		LocalManagementPaths: []string{
			"/api/v1/system/service",
		},
		LocalManagementPrefixes: []string{
			"/api/v1/system/service/",
		},
		QuietGetPaths: []string{
			"/api/v1/system/service",
		},
	}
}

func (m *Module) Start(ctx context.Context) error {
	if m.client == nil {
		return nil
	}
	// If installed in on_demand mode and currently stopped, wake the service silently (zero UAC).
	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		st := m.client.Status(bgCtx)
		if st.Installed && !st.Running && st.StartupMode == StartupModeOnDemand {
			if err := m.client.EnsureRunning(bgCtx); err != nil {
				m.logger.Debug("auto-start on-demand privilege service skipped", "error", err)
			}
		}
	}()
	return nil
}

func (m *Module) Stop(ctx context.Context) error {
	if m.client == nil {
		return nil
	}
	st := m.client.Status(ctx)
	if st.Installed && st.Running && st.StartupMode == StartupModeOnDemand {
		_ = m.client.StopService(ctx)
	}
	return nil
}

func (m *Module) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/system/service", m.handleStatus)
	mux.HandleFunc("POST /api/v1/system/service/install", m.handleInstall)
	mux.HandleFunc("POST /api/v1/system/service/uninstall", m.handleUninstall)
	mux.HandleFunc("POST /api/v1/system/service/start", m.handleStart)
	mux.HandleFunc("POST /api/v1/system/service/stop", m.handleStop)
	mux.HandleFunc("PUT /api/v1/system/service/mode", m.handleSetMode)
}

func (m *Module) handleStatus(w http.ResponseWriter, r *http.Request) {
	if !allowLocalOrAuth(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, m.client.Status(r.Context()))
}

func (m *Module) handleInstall(w http.ResponseWriter, r *http.Request) {
	if !allowLocalOrAuth(w, r) {
		return
	}
	var body struct {
		StartupMode string `json:"startup_mode"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024)).Decode(&body)
	mode, err := NormalizeStartupMode(body.StartupMode)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error(), r)
		return
	}
	if err := m.client.InstallElevated(mode); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error(), r)
		return
	}
	writeJSON(w, http.StatusOK, m.client.Status(r.Context()))
}

func (m *Module) handleUninstall(w http.ResponseWriter, r *http.Request) {
	if !allowLocalOrAuth(w, r) {
		return
	}
	if err := m.client.UninstallElevated(); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error(), r)
		return
	}
	writeJSON(w, http.StatusOK, m.client.Status(r.Context()))
}

func (m *Module) handleStart(w http.ResponseWriter, r *http.Request) {
	if !allowLocalOrAuth(w, r) {
		return
	}
	if err := m.client.StartService(r.Context()); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error(), r)
		return
	}
	writeJSON(w, http.StatusOK, m.client.Status(r.Context()))
}

func (m *Module) handleStop(w http.ResponseWriter, r *http.Request) {
	if !allowLocalOrAuth(w, r) {
		return
	}
	if err := m.client.StopService(r.Context()); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error(), r)
		return
	}
	writeJSON(w, http.StatusOK, m.client.Status(r.Context()))
}

func (m *Module) handleSetMode(w http.ResponseWriter, r *http.Request) {
	if !allowLocalOrAuth(w, r) {
		return
	}
	var body struct {
		StartupMode string `json:"startup_mode"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body", r)
		return
	}
	mode, err := NormalizeStartupMode(body.StartupMode)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error(), r)
		return
	}
	if err := m.client.SetStartupMode(r.Context(), mode); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error(), r)
		return
	}
	writeJSON(w, http.StatusOK, m.client.Status(r.Context()))
}

func allowLocalOrAuth(w http.ResponseWriter, r *http.Request) bool {
	if server.Authenticated(r) || isLoopback(r) {
		return true
	}
	writeErr(w, http.StatusForbidden, "privilege service management requires loopback or authentication", r)
	return false
}

func isLoopback(r *http.Request) bool {
	host := strings.TrimSpace(r.RemoteAddr)
	if parsed, _, err := net.SplitHostPort(host); err == nil {
		host = parsed
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string, r *http.Request) {
	writeJSON(w, status, map[string]string{
		"error":      msg,
		"request_id": strings.TrimSpace(r.Header.Get("X-Request-ID")),
	})
}
