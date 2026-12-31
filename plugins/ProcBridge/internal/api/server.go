package api

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/autostart"
	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/config"
	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/engine"
)

const maxBodyBytes = 1 << 20 // 1 MiB

type ServerOptions struct {
	Store      *config.Store
	Engine     *engine.Manager
	TokenPath  string
	Token      string
	DataDir    string
	Version    string
	Logger     *slog.Logger
	UIHandler  http.Handler
	OnShutdown func()
	OnElevate  func() error
}

type Server struct {
	store      *config.Store
	engine     *engine.Manager
	tokenPath  string
	dataDir    string
	version    string
	logger     *slog.Logger
	uiHandler  http.Handler
	onShutdown func()
	onElevate  func() error

	tokMu sync.RWMutex
	token string
	mux   *http.ServeMux
}

func NewServer(opts ServerOptions) *Server {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	s := &Server{
		store:      opts.Store,
		engine:     opts.Engine,
		tokenPath:  opts.TokenPath,
		token:      opts.Token,
		dataDir:    opts.DataDir,
		version:    opts.Version,
		logger:     logger,
		uiHandler:  opts.UIHandler,
		onShutdown: opts.OnShutdown,
		onElevate:  opts.OnElevate,
		mux:        http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

func (s *Server) TokenPath() string { return s.tokenPath }

func (s *Server) currentToken() string {
	s.tokMu.RLock()
	defer s.tokMu.RUnlock()
	return s.token
}

func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Cache-Control", "no-store")
		s.mux.ServeHTTP(w, r)
	})
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /api/v1/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/v1/status", s.requireAuth(s.handleStatus))
	s.mux.HandleFunc("POST /api/v1/engine/start", s.requireAuth(s.handleEngineStart))
	s.mux.HandleFunc("POST /api/v1/engine/stop", s.requireAuth(s.handleEngineStop))
	s.mux.HandleFunc("POST /api/v1/engine/reload", s.requireAuth(s.handleEngineReload))
	s.mux.HandleFunc("POST /api/v1/engine/elevate", s.requireAuth(s.handleElevate))
	s.mux.HandleFunc("POST /api/v1/shutdown", s.requireAuth(s.handleShutdown))
	s.mux.HandleFunc("GET /api/v1/config", s.requireAuth(s.handleGetConfig))
	s.mux.HandleFunc("PUT /api/v1/config", s.requireAuth(s.handlePutConfig))
	s.mux.HandleFunc("GET /api/v1/rules", s.requireAuth(s.handleListRules))
	s.mux.HandleFunc("POST /api/v1/rules", s.requireAuth(s.handleCreateRule))
	s.mux.HandleFunc("PUT /api/v1/rules/{id}", s.requireAuth(s.handleUpdateRule))
	s.mux.HandleFunc("DELETE /api/v1/rules/{id}", s.requireAuth(s.handleDeleteRule))
	s.mux.HandleFunc("GET /api/v1/upstreams", s.requireAuth(s.handleListUpstreams))
	s.mux.HandleFunc("POST /api/v1/upstreams", s.requireAuth(s.handleCreateUpstream))
	s.mux.HandleFunc("PUT /api/v1/upstreams/{id}", s.requireAuth(s.handleUpdateUpstream))
	s.mux.HandleFunc("DELETE /api/v1/upstreams/{id}", s.requireAuth(s.handleDeleteUpstream))
	s.mux.HandleFunc("POST /api/v1/upstreams/{id}/test", s.requireAuth(s.handleTestUpstream))
	s.mux.HandleFunc("GET /api/v1/processes", s.requireAuth(s.handleListProcesses))
	s.mux.HandleFunc("GET /api/v1/connections", s.requireAuth(s.handleListConnections))
	s.mux.HandleFunc("GET /api/v1/traffic/summary", s.requireAuth(s.handleTrafficSummary))
	s.mux.HandleFunc("PUT /api/v1/traffic/config", s.requireAuth(s.handlePutTrafficConfig))
	s.mux.HandleFunc("GET /api/v1/events", s.requireAuth(s.handleEvents))
	s.mux.HandleFunc("POST /api/v1/token/rotate", s.requireAuth(s.handleRotateToken))

	if s.uiHandler != nil {
		s.mux.Handle("/", s.uiHandler)
	}
}

func isLoopback(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func isAllowedLoopbackOrigin(rawOrigin string) bool {
	if strings.TrimSpace(rawOrigin) == "" {
		return true
	}
	u, err := url.Parse(rawOrigin)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

var pathSanitizeRe = regexp.MustCompile(`(?i)([a-z]:\\[^\s"']+|\\\\[^\s"']+|/(?:Users|home|var|etc|tmp)/[^\s"']+)`)

func sanitizeErrText(s string) string {
	return pathSanitizeRe.ReplaceAllString(strings.TrimSpace(s), "<local-path>")
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !isLoopback(r.RemoteAddr) {
			writeErr(w, http.StatusForbidden, "loopback access only")
			return
		}
		if !isAllowedLoopbackOrigin(r.Header.Get("Origin")) {
			writeErr(w, http.StatusForbidden, "cross-origin forbidden")
			return
		}
		cfg := s.store.Get()
		if cfg.API.DisableAuthOnLoopback {
			next(w, r)
			return
		}
		expected := s.currentToken()
		provided := extractBearer(r)
		if expected == "" || len(provided) != len(expected) || subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) != 1 {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next(w, r)
	}
}

func extractBearer(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	// Support SSE EventSource query token on loopback
	if r.URL.Path == "/api/v1/events" {
		if q := strings.TrimSpace(r.URL.Query().Get("token")); q != "" {
			return q
		}
	}
	return ""
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	cfg := s.store.Get()
	st := s.engine.Status()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"version":       s.version,
		"brand":         cfg.Brand,
		"running":       st.Running,
		"mode":          st.Mode,
		"driver_ready":  st.Driver.Available,
		"is_admin":      st.Driver.Elevated,
		"auth_required": !cfg.API.DisableAuthOnLoopback,
		"active_conns":  st.ActiveConnections,
	})
}

func (s *Server) handleRotateToken(w http.ResponseWriter, r *http.Request) {
	tok, err := RotateToken(s.tokenPath)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to rotate token")
		return
	}
	s.tokMu.Lock()
	s.token = tok
	s.tokMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"token": tok})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	cfg := s.store.Get()
	writeJSON(w, http.StatusOK, map[string]any{
		"brand":  cfg.Brand,
		"status": s.engine.Status(),
	})
}

func (s *Server) handleEngineStart(w http.ResponseWriter, r *http.Request) {
	if err := s.engine.Start(r.Context()); err != nil {
		writeErr(w, http.StatusConflict, sanitizeErrText(err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": s.engine.Status()})
}

func (s *Server) handleEngineStop(w http.ResponseWriter, r *http.Request) {
	if err := s.engine.Stop(); err != nil {
		writeErr(w, http.StatusInternalServerError, sanitizeErrText(err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": s.engine.Status()})
}

func (s *Server) handleEngineReload(w http.ResponseWriter, r *http.Request) {
	if err := s.engine.Reload(s.store.Get()); err != nil {
		writeErr(w, http.StatusInternalServerError, sanitizeErrText(err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": s.engine.Status()})
}

func (s *Server) handleElevate(w http.ResponseWriter, r *http.Request) {
	if engine.IsElevated() {
		writeJSON(w, http.StatusOK, map[string]any{"elevated": true, "relaunching": false})
		return
	}
	if s.onElevate == nil {
		writeErr(w, http.StatusNotImplemented, "elevation relaunch not configured")
		return
	}
	if err := s.onElevate(); err != nil {
		writeErr(w, http.StatusConflict, sanitizeErrText(err.Error()))
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"elevated": false, "relaunching": true})
}

func (s *Server) handleShutdown(w http.ResponseWriter, r *http.Request) {
	_ = s.engine.Stop()
	writeJSON(w, http.StatusOK, map[string]any{"shutting_down": true})
	if s.onShutdown != nil {
		s.onShutdown()
	}
}

func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"config": s.store.Get()})
}

func (s *Server) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	var next config.Config
	if err := decodeJSON(w, r, &next); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	prev := s.store.Get()
	// Security invariant: never allow HTTP API callers to redirect DLL loading to an arbitrary WinDivertDir.
	next.Engine.WinDivertDir = prev.Engine.WinDivertDir
	if err := s.store.Save(next); err != nil {
		writeErr(w, http.StatusBadRequest, sanitizeErrText(err.Error()))
		return
	}
	saved := s.store.Get()
	if err := s.engine.Reload(saved); err != nil {
		s.logger.Warn("engine reload warning after config update", "err", err)
	}
	var autoStartWarn string
	if prev.AutoStart != saved.AutoStart || prev.Brand.AutostartKey != saved.Brand.AutostartKey || prev.Engine.AutoStartEngine != saved.Engine.AutoStartEngine {
		if exe, err := os.Executable(); err == nil {
			if err := autostart.Sync(saved.Brand.AutostartKey, exe, s.dataDir, saved.AutoStart, saved.Engine.AutoStartEngine); err != nil {
				autoStartWarn = sanitizeErrText(err.Error())
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"config":            saved,
		"autostart_warning": autoStartWarn,
	})
}

func (s *Server) handleListRules(w http.ResponseWriter, r *http.Request) {
	rules := s.store.Get().Rules
	if rules == nil {
		rules = []config.Rule{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": rules})
}

func (s *Server) handleCreateRule(w http.ResponseWriter, r *http.Request) {
	var rule config.Rule
	if err := decodeJSON(w, r, &rule); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(rule.ID) == "" {
		rule.ID = fmt.Sprintf("rule-%d", time.Now().UnixNano())
	}
	cfg := s.store.Get()
	cfg.Rules = append(cfg.Rules, rule)
	if err := s.store.Save(cfg); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = s.engine.Reload(s.store.Get())
	writeJSON(w, http.StatusCreated, map[string]any{"rule": rule, "rules": s.store.Get().Rules})
}

func (s *Server) handleUpdateRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var rule config.Rule
	if err := decodeJSON(w, r, &rule); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	rule.ID = id
	cfg := s.store.Get()
	found := false
	for i := range cfg.Rules {
		if cfg.Rules[i].ID == id {
			cfg.Rules[i] = rule
			found = true
			break
		}
	}
	if !found {
		writeErr(w, http.StatusNotFound, "rule not found")
		return
	}
	if err := s.store.Save(cfg); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = s.engine.Reload(s.store.Get())
	writeJSON(w, http.StatusOK, map[string]any{"rule": rule, "rules": s.store.Get().Rules})
}

func (s *Server) handleDeleteRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cfg := s.store.Get()
	next := make([]config.Rule, 0, len(cfg.Rules))
	found := false
	for _, item := range cfg.Rules {
		if item.ID == id {
			found = true
			continue
		}
		next = append(next, item)
	}
	if !found {
		writeErr(w, http.StatusNotFound, "rule not found")
		return
	}
	cfg.Rules = next
	if err := s.store.Save(cfg); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = s.engine.Reload(s.store.Get())
	writeJSON(w, http.StatusOK, map[string]any{"rules": s.store.Get().Rules})
}

func (s *Server) handleListUpstreams(w http.ResponseWriter, r *http.Request) {
	ups := s.store.Get().Upstreams
	if ups == nil {
		ups = []config.Upstream{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"upstreams": ups})
}

func (s *Server) handleCreateUpstream(w http.ResponseWriter, r *http.Request) {
	var up config.Upstream
	if err := decodeJSON(w, r, &up); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(up.ID) == "" {
		up.ID = fmt.Sprintf("up-%d", time.Now().UnixNano())
	}
	cfg := s.store.Get()
	if up.IsDefault {
		for i := range cfg.Upstreams {
			cfg.Upstreams[i].IsDefault = false
		}
	}
	cfg.Upstreams = append(cfg.Upstreams, up)
	if err := s.store.Save(cfg); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = s.engine.Reload(s.store.Get())
	writeJSON(w, http.StatusCreated, map[string]any{"upstream": up, "upstreams": s.store.Get().Upstreams})
}

func (s *Server) handleUpdateUpstream(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var up config.Upstream
	if err := decodeJSON(w, r, &up); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	up.ID = id
	cfg := s.store.Get()
	found := false
	for i := range cfg.Upstreams {
		if cfg.Upstreams[i].ID == id {
			cfg.Upstreams[i] = up
			found = true
		} else if up.IsDefault {
			cfg.Upstreams[i].IsDefault = false
		}
	}
	if !found {
		writeErr(w, http.StatusNotFound, "upstream not found")
		return
	}
	if err := s.store.Save(cfg); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = s.engine.Reload(s.store.Get())
	writeJSON(w, http.StatusOK, map[string]any{"upstream": up, "upstreams": s.store.Get().Upstreams})
}

func (s *Server) handleDeleteUpstream(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cfg := s.store.Get()
	next := make([]config.Upstream, 0, len(cfg.Upstreams))
	found := false
	for _, item := range cfg.Upstreams {
		if item.ID == id {
			found = true
			continue
		}
		next = append(next, item)
	}
	if !found {
		writeErr(w, http.StatusNotFound, "upstream not found")
		return
	}
	cfg.Upstreams = next
	if err := s.store.Save(cfg); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = s.engine.Reload(s.store.Get())
	writeJSON(w, http.StatusOK, map[string]any{"upstreams": s.store.Get().Upstreams})
}

func (s *Server) handleTestUpstream(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cfg := s.store.Get()
	var target *config.Upstream
	for i := range cfg.Upstreams {
		if cfg.Upstreams[i].ID == id {
			u := cfg.Upstreams[i]
			target = &u
			break
		}
	}
	if target == nil {
		writeErr(w, http.StatusNotFound, "upstream not found")
		return
	}
	latency, err := s.engine.TestUpstream(r.Context(), *target)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         false,
			"latency_ms": 0,
			"error":      err.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"latency_ms": latency.Milliseconds(),
	})
}

func (s *Server) handleListProcesses(w http.ResponseWriter, r *http.Request) {
	procs, err := s.engine.ListProcesses()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, sanitizeErrText(err.Error()))
		return
	}
	sanitized := make([]engine.ProcessInfo, 0, len(procs))
	for _, p := range procs {
		sanitized = append(sanitized, engine.ProcessInfo{PID: p.PID, Name: p.Name})
	}
	writeJSON(w, http.StatusOK, map[string]any{"processes": sanitized})
}

func (s *Server) handleListConnections(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"connections": s.engine.Connections()})
}

func (s *Server) handleTrafficSummary(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.engine.TrafficSummary())
}

func (s *Server) handlePutTrafficConfig(w http.ResponseWriter, r *http.Request) {
	var next config.TrafficLogConfig
	if err := decodeJSON(w, r, &next); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	cfg := s.store.Get()
	cfg.TrafficLog = next
	if err := s.store.Save(cfg); err != nil {
		writeErr(w, http.StatusBadRequest, sanitizeErrText(err.Error()))
		return
	}
	_ = s.engine.Reload(s.store.Get())
	writeJSON(w, http.StatusOK, s.engine.TrafficSummary())
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch, unsub := s.engine.Subscribe()
	defer unsub()

	sendStatus := func() {
		payload, _ := json.Marshal(map[string]any{
			"status":      s.engine.Status(),
			"connections": s.engine.Connections(),
		})
		_, _ = fmt.Fprintf(w, "event: snapshot\ndata: %s\n\n", payload)
		flusher.Flush()
	}
	sendStatus()

	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ch:
			sendStatus()
		case <-ticker.C:
			sendStatus()
		}
	}
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	body := http.MaxBytesReader(w, r.Body, maxBodyBytes)
	raw, err := io.ReadAll(body)
	if err != nil {
		return fmt.Errorf("read request body: %w", err)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("invalid json payload: %w", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, code int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}
