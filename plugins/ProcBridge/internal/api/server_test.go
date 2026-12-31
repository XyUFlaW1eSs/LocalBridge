package api

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/config"
	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/engine"
)

func newTestServer(t *testing.T) (*Server, *config.Store, string, *atomic.Bool) {
	t.Helper()
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Engine.Mode = config.EngineModeDryRun
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	tok, err := EnsureToken(filepath.Join(dir, "api.token"))
	if err != nil {
		t.Fatalf("EnsureToken: %v", err)
	}
	mgr := engine.NewManager(store.Get(), slog.Default())
	t.Cleanup(func() { _ = mgr.Stop() })

	var shutdownCalled atomic.Bool
	srv := NewServer(ServerOptions{
		Store:     store,
		Engine:    mgr,
		TokenPath: filepath.Join(dir, "api.token"),
		Token:     tok,
		Version:   "test",
		Logger:    slog.Default(),
		OnShutdown: func() {
			shutdownCalled.Store(true)
		},
	})
	return srv, store, tok, &shutdownCalled
}

func TestAPIAuthTokenBootstrapAndRejectUnauthorized(t *testing.T) {
	srv, store, tok, _ := newTestServer(t)
	if len(tok) < 32 {
		t.Fatalf("expected secure token length >= 32, got %d", len(tok))
	}
	if _, err := os.Stat(srv.TokenPath()); err != nil {
		t.Fatalf("token file missing: %v", err)
	}

	// /api/v1/health must work without token
	req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on health, got %d", rec.Code)
	}

	// /api/v1/status without token must return 401
	req = httptest.NewRequest(http.MethodGet, "/api/v1/status", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on status without token, got %d", rec.Code)
	}

	// With valid Bearer token must return 200
	req = httptest.NewRequest(http.MethodGet, "/api/v1/status", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid token, got %d: %s", rec.Code, rec.Body.String())
	}

	// When disable_auth_on_loopback is enabled, loopback succeeds without token
	cfg := store.Get()
	cfg.API.DisableAuthOnLoopback = true
	if err := store.Save(cfg); err != nil {
		t.Fatalf("save cfg: %v", err)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/status", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 when disable_auth_on_loopback=true, got %d", rec.Code)
	}
}

func TestAPIRulesAndUpstreamsCRUDAndShutdown(t *testing.T) {
	srv, _, tok, shutdownCalled := newTestServer(t)

	// GET /api/v1/rules starts as empty array [] (never null)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/rules", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /rules failed: %d", rec.Code)
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"rules":[]`)) {
		t.Fatalf("expected empty JSON array for rules, got: %s", rec.Body.String())
	}

	// POST /api/v1/rules
	body, _ := json.Marshal(config.Rule{
		ID:          "rule-cursor",
		Name:        "Cursor",
		Enabled:     true,
		Priority:    10,
		MatchType:   config.MatchProcessName,
		Pattern:     "cursor.exe",
		Protocol:    config.ProtocolBoth,
		Action:      config.ActionProxy,
		UpstreamID:  "clash_airport_b",
		SniffDomain: true,
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/rules", bytes.NewReader(body))
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /rules failed: %d %s", rec.Code, rec.Body.String())
	}

	// DELETE /api/v1/rules/rule-cursor
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/rules/rule-cursor", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE /rules failed: %d %s", rec.Code, rec.Body.String())
	}

	// POST /api/v1/shutdown invokes graceful shutdown
	req = httptest.NewRequest(http.MethodPost, "/api/v1/shutdown", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /shutdown failed: %d", rec.Code)
	}
	if !shutdownCalled.Load() {
		t.Fatal("expected OnShutdown callback to be invoked")
	}
}

func TestAPISecurityNoUnauthenticatedTokenLeakAndNoWinDivertDirOverride(t *testing.T) {
	srv, store, tok, _ := newTestServer(t)

	// Unauthenticated GET /api/v1/token must NOT leak the Bearer token
	req := httptest.NewRequest(http.MethodGet, "/api/v1/token", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code == http.StatusOK && bytes.Contains(rec.Body.Bytes(), []byte(tok)) {
		t.Fatalf("unauthenticated /api/v1/token leaked Bearer token!")
	}

	// PUT /api/v1/config must NOT allow overwriting engine.windivert_dir via HTTP API (prevents DLL hijack LPE)
	cfg := store.Get()
	cfg.Engine.WinDivertDir = `C:\Users\attacker\evil`
	body, _ := json.Marshal(cfg)
	req = httptest.NewRequest(http.MethodPut, "/api/v1/config", bytes.NewReader(body))
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if store.Get().Engine.WinDivertDir == `C:\Users\attacker\evil` {
		t.Fatal("HTTP API must not allow setting arbitrary engine.windivert_dir")
	}
}
