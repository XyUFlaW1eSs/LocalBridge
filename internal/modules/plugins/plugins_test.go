package plugins

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testBuiltins(base time.Time) []PluginRecord {
	return []PluginRecord{
		{
			ID:             "alpha",
			Name:           "Alpha",
			DisplayName:    "Alpha Plugin",
			Version:        "1.0.0",
			Author:         "LocalBridge",
			Category:       "file-transfer",
			Description:    "First test plugin",
			Icon:           "airdrop",
			Enabled:        false,
			AddedAt:        base.Add(-2 * time.Hour),
			UpdatedAt:      base.Add(-2 * time.Hour),
			UsageCount:     2,
			WorkspaceRoute: "airdrop",
			Config:         map[string]any{"mode": "ondemand", "runtime_dir": ""},
		},
		{
			ID:             "beta",
			Name:           "Beta",
			DisplayName:    "Beta Plugin",
			Version:        "1.0.0",
			Author:         "LocalBridge",
			Category:       "utility",
			Description:    "Second test plugin",
			Icon:           "plugins",
			Enabled:        true,
			AddedAt:        base.Add(-1 * time.Hour),
			UpdatedAt:      base.Add(-30 * time.Minute),
			UsageCount:     10,
			WorkspaceRoute: "beta",
			Config:         map[string]any{"flag": true},
		},
	}
}

func TestStorePersistenceSortingAndReordering(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "data", "plugins.json")
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	store, err := NewStoreWithBuiltins(storePath, testBuiltins(base))
	if err != nil {
		t.Fatalf("NewStoreWithBuiltins failed: %v", err)
	}

	info, err := os.Stat(storePath)
	if err != nil {
		t.Fatalf("stat plugins.json: %v", err)
	}
	if !info.Mode().IsRegular() {
		t.Fatalf("plugins.json should be a regular file")
	}

	// Custom order initially: alpha, beta
	custom := store.List(SortCustom)
	if len(custom) != 2 || custom[0].ID != "alpha" || custom[1].ID != "beta" {
		t.Fatalf("unexpected custom order: %#v", custom)
	}
	// Usage sort: beta (10), alpha (2)
	byUsage := store.List(SortUsage)
	if byUsage[0].ID != "beta" || byUsage[1].ID != "alpha" {
		t.Fatalf("unexpected usage sort: %#v", byUsage)
	}
	// AddedAt desc: beta (-1h), alpha (-2h)
	byAdded := store.List(SortAddedAt)
	if byAdded[0].ID != "beta" || byAdded[1].ID != "alpha" {
		t.Fatalf("unexpected added_at sort: %#v", byAdded)
	}
	// UpdatedAt desc: beta (-30m), alpha (-2h)
	byUpdated := store.List(SortUpdatedAt)
	if byUpdated[0].ID != "beta" || byUpdated[1].ID != "alpha" {
		t.Fatalf("unexpected updated_at sort: %#v", byUpdated)
	}

	// Reorder custom: beta first, alpha second
	reordered, err := store.SetOrder([]string{"beta", "alpha"})
	if err != nil {
		t.Fatalf("SetOrder failed: %v", err)
	}
	if reordered[0].ID != "beta" || reordered[1].ID != "alpha" {
		t.Fatalf("unexpected reordered result: %#v", reordered)
	}

	// Reload from disk and verify order & fields persisted
	reloaded, err := NewStoreWithBuiltins(storePath, testBuiltins(base))
	if err != nil {
		t.Fatalf("reload store failed: %v", err)
	}
	customReloaded := reloaded.List(SortCustom)
	if customReloaded[0].ID != "beta" || customReloaded[1].ID != "alpha" {
		t.Fatalf("order did not persist across reload: %#v", customReloaded)
	}
}

func TestStoreRecoversFromCorruptJSON(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "plugins.json")
	if err := os.WriteFile(storePath, []byte("{corrupt json"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(storePath)
	if err != nil {
		t.Fatalf("NewStore failed on corrupt file: %v", err)
	}
	if !store.RecoveryState().Recovered || store.RecoveryState().Reason != "malformed" {
		t.Fatalf("expected malformed recovery state, got %#v", store.RecoveryState())
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	foundBackup := false
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".localbridge-plugins-recovery-") {
			foundBackup = true
			break
		}
	}
	if !foundBackup {
		t.Fatalf("expected recovery backup file in %s", dir)
	}
}

func TestStoreToggleHookAndRollback(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "plugins.json")
	store, err := NewStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	var hookCalls []bool
	failEnable := true
	store.AddToggleHook(func(_ context.Context, id string, enabled bool) error {
		hookCalls = append(hookCalls, enabled)
		if id == "airdrop" && enabled && failEnable {
			return errors.New("hardware driver locked")
		}
		return nil
	})

	if _, err := store.SetEnabled(context.Background(), "airdrop", true); err == nil {
		t.Fatal("expected toggle failure when hook fails")
	}
	rec, ok := store.Get("airdrop")
	if !ok || rec.Enabled {
		t.Fatalf("expected airdrop to remain disabled after failed hook, got %#v", rec)
	}

	failEnable = false
	rec, err = store.SetEnabled(context.Background(), "airdrop", true)
	if err != nil {
		t.Fatalf("expected toggle success, got %v", err)
	}
	if !rec.Enabled {
		t.Fatalf("expected airdrop enabled")
	}
	rec, err = store.SetEnabled(context.Background(), "airdrop", false)
	if err != nil {
		t.Fatalf("expected disable success, got %v", err)
	}
	if rec.Enabled {
		t.Fatalf("expected airdrop disabled")
	}
	if len(hookCalls) != 3 {
		t.Fatalf("expected 3 hook calls, got %v", hookCalls)
	}
}

func TestStoreConfigUpdateValidationAndReset(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "plugins.json")
	store, err := NewStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	store.SetConfigValidator(func(id string, cfg map[string]any) (map[string]any, error) {
		if id == "airdrop" {
			mode, _ := cfg["mode"].(string)
			if mode != "ondemand" && mode != "concurrent" {
				return nil, errors.New("mode must be ondemand or concurrent")
			}
		}
		return cfg, nil
	})

	var notifiedMode string
	store.AddConfigListener(func(_ string, cfg map[string]any) {
		notifiedMode, _ = cfg["mode"].(string)
	})

	if _, err := store.UpdateConfig("airdrop", map[string]any{"mode": "invalid"}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig, got %v", err)
	}
	rec, err := store.UpdateConfig("airdrop", map[string]any{"mode": "concurrent"})
	if err != nil {
		t.Fatalf("UpdateConfig failed: %v", err)
	}
	if rec.Config["mode"] != "concurrent" || notifiedMode != "concurrent" {
		t.Fatalf("unexpected updated config: %#v notified=%q", rec.Config, notifiedMode)
	}

	resetRec, err := store.ResetConfig("airdrop")
	if err != nil {
		t.Fatalf("ResetConfig failed: %v", err)
	}
	if resetRec.Config["mode"] != "ondemand" || notifiedMode != "ondemand" {
		t.Fatalf("expected reset config mode ondemand, got %#v notified=%q", resetRec.Config, notifiedMode)
	}
}

func TestModuleHTTPEndpointsAndLoopbackSecurity(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "plugins.json")
	mod, err := New(storePath, nil)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mod.Routes(mux)

	// Non-loopback unauthenticated request must be forbidden
	req := httptest.NewRequest(http.MethodGet, "/api/v1/plugins", nil)
	req.RemoteAddr = "192.168.1.50:12345"
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback client, got %d", rr.Code)
	}

	// Loopback GET list
	req = httptest.NewRequest(http.MethodGet, "/api/v1/plugins?sort=custom", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on loopback GET, got %d: %s", rr.Code, rr.Body.String())
	}
	var listResp struct {
		Plugins []PluginRecord `json:"plugins"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Plugins) == 0 || listResp.Plugins[0].ID != "airdrop" {
		t.Fatalf("expected builtin airdrop plugin, got %#v", listResp.Plugins)
	}

	// Toggle plugin via HTTP
	toggleBody := bytes.NewBufferString(`{"enabled":true}`)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/plugins/airdrop/toggle", toggleBody)
	req.RemoteAddr = "127.0.0.1:54321"
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on toggle, got %d: %s", rr.Code, rr.Body.String())
	}

	// Record usage via HTTP
	req = httptest.NewRequest(http.MethodPost, "/api/v1/plugins/airdrop/usage", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on usage, got %d", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), `"usage_count":1`) {
		t.Fatalf("expected usage_count:1 in response, got %s", rr.Body.String())
	}

	// Invalid order returns 400
	req = httptest.NewRequest(http.MethodPut, "/api/v1/plugins/order", bytes.NewBufferString(`{"order":["unknown"]}`))
	req.RemoteAddr = "127.0.0.1:54321"
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid order, got %d", rr.Code)
	}
}

func TestBuiltinAirDropContractAndBackwardCompatLoad(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "plugins.json")

	// Write a legacy plugins.json lacking runtime_kind, tags, license, runtime_spec, config_schema, and market
	legacyJSON := `{
  "version": 1,
  "plugins": [
    {
      "id": "airdrop",
      "name": "AirDrop",
      "display_name": "AirDrop",
      "version": "1.0.0",
      "author": "LocalBridge",
      "category": "file-transfer",
      "description": "legacy",
      "icon": "airdrop",
      "enabled": true,
      "order": 0,
      "usage_count": 7,
      "config": {"mode": "concurrent"}
    }
  ]
}`
	if err := os.WriteFile(storePath, []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	store, err := NewStore(storePath)
	if err != nil {
		t.Fatalf("NewStore failed on legacy plugins.json: %v", err)
	}
	rec, ok := store.Get("airdrop")
	if !ok {
		t.Fatal("expected airdrop record")
	}
	if !rec.Enabled || rec.UsageCount != 7 || rec.Config["mode"] != "concurrent" {
		t.Fatalf("legacy state was not preserved: %#v", rec)
	}
	if rec.RuntimeKind != RuntimeKindSidecarService || !rec.HasRuntime {
		t.Fatalf("unexpected runtime metadata: kind=%q has_runtime=%v", rec.RuntimeKind, rec.HasRuntime)
	}
	if rec.Tags == nil || len(rec.Tags) == 0 || rec.License == "" {
		t.Fatalf("expected non-nil tags and license, got tags=%#v license=%q", rec.Tags, rec.License)
	}
	if rec.RuntimeSpec == nil || rec.RuntimeSpec.TargetSubdir != "plugins/airdrop" ||
		!rec.RuntimeSpec.RequiresElevation || !rec.RuntimeSpec.SupportsMirror ||
		rec.RuntimeSpec.DefaultManifestURL != DefaultPluginsManifestURL {
		t.Fatalf("unexpected RuntimeSpec: %#v", rec.RuntimeSpec)
	}
	if len(rec.ConfigSchema) == 0 {
		t.Fatal("expected non-empty ConfigSchema for airdrop")
	}

	market := store.GetMarketSettings()
	if market.ManifestURL != DefaultPluginsManifestURL || market.CustomSources == nil {
		t.Fatalf("unexpected default market settings: %#v", market)
	}
}

func TestMarketSettingsPersistenceAndValidation(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "plugins.json")
	store, err := NewStore(storePath)
	if err != nil {
		t.Fatal(err)
	}

	// Reject insecure http:// URLs in production mode
	allowInsecureLoopbackURLsForTest.Store(false)
	if _, err := store.UpdateMarketSettings(MarketSettings{
		ManifestURL: "http://example.com/manifest.json",
	}); !errors.Is(err, ErrInvalidMarketSettings) {
		t.Fatalf("expected ErrInvalidMarketSettings for http manifest_url, got %v", err)
	}
	if _, err := store.UpdateMarketSettings(MarketSettings{
		ManifestURL: DefaultPluginsManifestURL,
		MirrorBase:  "http://mirror.example.com",
	}); !errors.Is(err, ErrInvalidMarketSettings) {
		t.Fatalf("expected ErrInvalidMarketSettings for http mirror_base, got %v", err)
	}
	if _, err := store.UpdateMarketSettings(MarketSettings{
		ManifestURL:   DefaultPluginsManifestURL,
		CustomSources: []string{"ftp://bad.example.com/a.json"},
	}); !errors.Is(err, ErrInvalidMarketSettings) {
		t.Fatalf("expected ErrInvalidMarketSettings for invalid custom_source, got %v", err)
	}

	// Valid HTTPS settings persist across reload
	saved, err := store.UpdateMarketSettings(MarketSettings{
		ManifestURL:   "https://example.com/custom-manifest.json",
		MirrorBase:    "https://ghproxy.example.com/",
		CustomSources: []string{"https://extra.example.com/plugins.json", "https://extra.example.com/plugins.json"},
	})
	if err != nil {
		t.Fatalf("UpdateMarketSettings failed: %v", err)
	}
	if saved.MirrorBase != "https://ghproxy.example.com" || len(saved.CustomSources) != 1 {
		t.Fatalf("unexpected normalized market settings: %#v", saved)
	}

	reloaded, err := NewStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	got := reloaded.GetMarketSettings()
	if got.ManifestURL != "https://example.com/custom-manifest.json" ||
		got.MirrorBase != "https://ghproxy.example.com" ||
		len(got.CustomSources) != 1 {
		t.Fatalf("market settings did not persist across reload: %#v", got)
	}
}

type stubConflictRuntimeManager struct {
	id         string
	installDir string
}

func (s *stubConflictRuntimeManager) PluginID() string { return s.id }
func (s *stubConflictRuntimeManager) Status(context.Context) (RuntimeStatus, error) {
	return RuntimeStatus{
		PluginID:         s.id,
		RuntimeKind:      RuntimeKindSidecarService,
		State:            RuntimeStateConflict,
		Source:           "external_nekodrop",
		ConflictDetected: true,
		ConflictDetail:   `external service points to ` + filepath.Join(s.installDir, "NekoDropService.exe"),
		CanProvision:     true,
		CanUninstall:     true,
		Warnings:         []string{`checked ` + filepath.Join(s.installDir, "NekoDropService.exe")},
	}, nil
}
func (s *stubConflictRuntimeManager) StartDownload(context.Context, RuntimeDownloadRequest) (RuntimeStatus, error) {
	return RuntimeStatus{}, ErrRuntimeBusy
}
func (s *stubConflictRuntimeManager) ImportZip(context.Context, string, string) (RuntimeStatus, error) {
	return RuntimeStatus{}, ErrInvalidZip
}
func (s *stubConflictRuntimeManager) Provision(_ context.Context, opts RuntimeProvisionOptions) (RuntimeStatus, error) {
	if !opts.ForceTakeover {
		return RuntimeStatus{}, ErrTakeoverRequired
	}
	return RuntimeStatus{
		PluginID:             s.id,
		RuntimeKind:          RuntimeKindSidecarService,
		State:                RuntimeStateReady,
		Source:               "bundled",
		ManagedByLocalBridge: true,
		Warnings:             []string{},
	}, nil
}
func (s *stubConflictRuntimeManager) Repair(context.Context) (RuntimeStatus, error) {
	return RuntimeStatus{PluginID: s.id, RuntimeKind: RuntimeKindSidecarService, State: RuntimeStateReady, Warnings: []string{}}, nil
}
func (s *stubConflictRuntimeManager) Uninstall(_ context.Context, opts RuntimeUninstallOptions) (RuntimeStatus, error) {
	if !opts.Force {
		return RuntimeStatus{}, ErrProtectedExternalService
	}
	return RuntimeStatus{PluginID: s.id, RuntimeKind: RuntimeKindSidecarService, State: RuntimeStateNotInstalled, Warnings: []string{}}, nil
}

func TestModuleRuntimeAndCatalogEndpoints(t *testing.T) {
	enableLoopbackURLsForTest(t)

	tmp := t.TempDir()
	storePath := filepath.Join(tmp, "plugins.json")
	builtins := []PluginRecord{
		BuiltinPlugins(time.Now().UTC())[0],
		{
			ID:          "sidecar-bin",
			Name:        "SidecarBin",
			DisplayName: "Sidecar Binary",
			Version:     "1.0.0",
			Author:      "LocalBridge",
			Category:    "utility",
			Description: "Binary sidecar test plugin",
			Icon:        "plugins",
			RuntimeKind: RuntimeKindSidecarBinary,
			HasRuntime:  true,
			Tags:        []string{"tool"},
			License:     "MIT",
			RuntimeSpec: &RuntimePackageSpec{
				ID:             "sidecar-bin",
				RuntimeKind:    RuntimeKindSidecarBinary,
				TargetSubdir:   "plugins/sidecar-bin",
				SupportsMirror: true,
			},
			Config: map[string]any{},
		},
	}
	store, err := NewStoreWithBuiltins(storePath, builtins)
	if err != nil {
		t.Fatal(err)
	}
	mod := NewWithStore(store, nil)
	t.Cleanup(func() { _ = mod.Stop(context.Background()) })

	// Verify metadata QuietGetPrefixes
	meta := mod.Metadata()
	foundQuietPrefix := false
	for _, p := range meta.QuietGetPrefixes {
		if p == "/api/v1/plugins/" {
			foundQuietPrefix = true
			break
		}
	}
	if !foundQuietPrefix {
		t.Fatalf("expected /api/v1/plugins/ in QuietGetPrefixes, got %#v", meta.QuietGetPrefixes)
	}

	mux := http.NewServeMux()
	mod.Routes(mux)

	// 1. Auth/loopback 403 gating on all 10 new routes
	gatedRoutes := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/plugins/market/settings"},
		{http.MethodPut, "/api/v1/plugins/market/settings"},
		{http.MethodGet, "/api/v1/plugins/catalog"},
		{http.MethodPost, "/api/v1/plugins/catalog/refresh"},
		{http.MethodGet, "/api/v1/plugins/airdrop/runtime"},
		{http.MethodPost, "/api/v1/plugins/airdrop/runtime/download"},
		{http.MethodPost, "/api/v1/plugins/airdrop/runtime/import"},
		{http.MethodPost, "/api/v1/plugins/airdrop/runtime/provision"},
		{http.MethodPost, "/api/v1/plugins/airdrop/runtime/repair"},
		{http.MethodPost, "/api/v1/plugins/airdrop/runtime/uninstall"},
	}
	for _, rt := range gatedRoutes {
		req := httptest.NewRequest(rt.method, rt.path, nil)
		req.RemoteAddr = "192.168.1.99:5555"
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("%s %s non-loopback expected 403, got %d: %s", rt.method, rt.path, rr.Code, rr.Body.String())
		}
	}

	// 2. Register managers (conflict stub for airdrop, real GenericSidecarRuntimeManager for sidecar-bin)
	mod.RegisterRuntimeManager(&stubConflictRuntimeManager{
		id:         "airdrop",
		installDir: `C:\Program Files\nekodrop`,
	})

	zipBytes := buildTestZipBytes(t, []struct {
		name          string
		body          []byte
		mode          os.FileMode
		externalAttrs uint32
	}{
		{name: "bin.exe", body: []byte("sidecar-bin-v1"), mode: 0o755},
	})
	zipSum := sha256.Sum256(zipBytes)
	zipSHA := hex.EncodeToString(zipSum[:])

	var manifestHits atomic.Int32
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			manifestHits.Add(1)
			_ = json.NewEncoder(w).Encode(RuntimeManifest{
				SchemaVersion: 1,
				GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
				AppVersion:    "1.0.0",
				Plugins: map[string]RuntimeManifestEntry{
					"sidecar-bin": {
						ID:          "sidecar-bin",
						Name:        "SidecarBin",
						DisplayName: "Sidecar Binary",
						RuntimeKind: RuntimeKindSidecarBinary,
						Version:     "1.5.0",
						AssetName:   "sidecar-bin.zip",
						DownloadURL: srvURL + "/sidecar-bin.zip",
						SizeBytes:   int64(len(zipBytes)),
						SHA256:      zipSHA,
						Tags:        []string{"remote-tag"},
					},
					"remote-only": {
						ID:          "remote-only",
						Name:        "RemoteOnly",
						DisplayName: "Remote Only Plugin",
						Category:    "utility",
						RuntimeKind: RuntimeKindSidecarBinary,
						Version:     "0.9.0",
						DownloadURL: srvURL + "/sidecar-bin.zip",
						SHA256:      zipSHA,
					},
				},
			})
		case "/sidecar-bin.zip":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(zipBytes)
		case "/fail.json":
			w.WriteHeader(http.StatusBadGateway)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	mod.SetCatalogHTTPClient(srv.Client())

	binMgr, err := NewGenericSidecarRuntimeManager(GenericSidecarConfig{
		Spec:             *builtins[1].RuntimeSpec,
		InstallDir:       filepath.Join(tmp, "plugins", "sidecar-bin"),
		EntryBinary:      "bin.exe",
		AppVersion:       "1.0.0",
		HTTPClient:       srv.Client(),
		MarketSettingsFn: store.GetMarketSettings,
	})
	if err != nil {
		t.Fatal(err)
	}
	mod.RegisterRuntimeManager(binMgr)

	// 3. PUT market settings -> failing URL -> catalog degrades gracefully with remote_error (200 OK)
	putBadReq := httptest.NewRequest(http.MethodPut, "/api/v1/plugins/market/settings", bytes.NewBufferString(`{"manifest_url":"`+srv.URL+`/fail.json","mirror_base":"","custom_sources":[]}`))
	putBadReq.RemoteAddr = "127.0.0.1:1111"
	putBadRR := httptest.NewRecorder()
	mux.ServeHTTP(putBadRR, putBadReq)
	if putBadRR.Code != http.StatusOK {
		t.Fatalf("PUT market settings failed: %d: %s", putBadRR.Code, putBadRR.Body.String())
	}

	catFailReq := httptest.NewRequest(http.MethodGet, "/api/v1/plugins/catalog", nil)
	catFailReq.RemoteAddr = "127.0.0.1:1111"
	catFailRR := httptest.NewRecorder()
	mux.ServeHTTP(catFailRR, catFailReq)
	if catFailRR.Code != http.StatusOK {
		t.Fatalf("expected 200 fallback on catalog failure, got %d: %s", catFailRR.Code, catFailRR.Body.String())
	}
	var catFailResp CatalogResponse
	if err := json.Unmarshal(catFailRR.Body.Bytes(), &catFailResp); err != nil {
		t.Fatal(err)
	}
	if catFailResp.RemoteError == "" || len(catFailResp.Items) < 2 {
		t.Fatalf("expected remote_error and local items, got %#v", catFailResp)
	}

	// 4. PUT valid manifest URL -> catalog merges + caches; refresh bypasses cache
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/plugins/market/settings", bytes.NewBufferString(`{"manifest_url":"`+srv.URL+`/manifest.json","mirror_base":"","custom_sources":[]}`))
	putReq.RemoteAddr = "127.0.0.1:1111"
	putRR := httptest.NewRecorder()
	mux.ServeHTTP(putRR, putReq)
	if putRR.Code != http.StatusOK {
		t.Fatalf("PUT market settings failed: %d: %s", putRR.Code, putRR.Body.String())
	}

	for i := 0; i < 2; i++ {
		catReq := httptest.NewRequest(http.MethodGet, "/api/v1/plugins/catalog", nil)
		catReq.RemoteAddr = "127.0.0.1:1111"
		catRR := httptest.NewRecorder()
		mux.ServeHTTP(catRR, catReq)
		if catRR.Code != http.StatusOK {
			t.Fatalf("GET catalog failed: %d: %s", catRR.Code, catRR.Body.String())
		}
		var resp CatalogResponse
		if err := json.Unmarshal(catRR.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.RemoteError != "" || len(resp.Items) != 3 {
			t.Fatalf("expected 3 merged catalog items without remote_error, got %#v", resp)
		}
	}
	if hits := manifestHits.Load(); hits != 1 {
		t.Fatalf("expected catalog cache hit (1 fetch), got %d fetches", hits)
	}

	refreshReq := httptest.NewRequest(http.MethodPost, "/api/v1/plugins/catalog/refresh", nil)
	refreshReq.RemoteAddr = "127.0.0.1:1111"
	refreshRR := httptest.NewRecorder()
	mux.ServeHTTP(refreshRR, refreshReq)
	if refreshRR.Code != http.StatusOK || manifestHits.Load() != 2 {
		t.Fatalf("expected refresh to hit manifest again: code=%d hits=%d", refreshRR.Code, manifestHits.Load())
	}

	// 5. Runtime status scrubs host paths & returns 409 on conflict without force
	rtReq := httptest.NewRequest(http.MethodGet, "/api/v1/plugins/airdrop/runtime", nil)
	rtReq.RemoteAddr = "127.0.0.1:1111"
	rtRR := httptest.NewRecorder()
	mux.ServeHTTP(rtRR, rtReq)
	if rtRR.Code != http.StatusOK {
		t.Fatalf("GET runtime failed: %d", rtRR.Code)
	}
	if strings.Contains(rtRR.Body.String(), `C:\\Program Files`) || strings.Contains(rtRR.Body.String(), "NekoDropService.exe") {
		t.Fatalf("runtime response leaked host path: %s", rtRR.Body.String())
	}

	provConflictReq := httptest.NewRequest(http.MethodPost, "/api/v1/plugins/airdrop/runtime/provision", bytes.NewBufferString(`{"force_takeover":false}`))
	provConflictReq.RemoteAddr = "127.0.0.1:1111"
	provConflictRR := httptest.NewRecorder()
	mux.ServeHTTP(provConflictRR, provConflictReq)
	if provConflictRR.Code != http.StatusConflict {
		t.Fatalf("expected 409 on provision without force_takeover, got %d", provConflictRR.Code)
	}

	provForceReq := httptest.NewRequest(http.MethodPost, "/api/v1/plugins/airdrop/runtime/provision", bytes.NewBufferString(`{"force_takeover":true}`))
	provForceReq.RemoteAddr = "127.0.0.1:1111"
	provForceRR := httptest.NewRecorder()
	mux.ServeHTTP(provForceRR, provForceReq)
	if provForceRR.Code != http.StatusOK {
		t.Fatalf("expected 200 on provision with force_takeover, got %d: %s", provForceRR.Code, provForceRR.Body.String())
	}

	uninstProtectedReq := httptest.NewRequest(http.MethodPost, "/api/v1/plugins/airdrop/runtime/uninstall", bytes.NewBufferString(`{"delete_files":false,"force":false}`))
	uninstProtectedReq.RemoteAddr = "127.0.0.1:1111"
	uninstProtectedRR := httptest.NewRecorder()
	mux.ServeHTTP(uninstProtectedRR, uninstProtectedReq)
	if uninstProtectedRR.Code != http.StatusConflict {
		t.Fatalf("expected 409 on uninstall protected service without force, got %d", uninstProtectedRR.Code)
	}

	// 6. Multipart import (SHA mismatch -> 400; valid SHA -> 200)
	makeImportReq := func(sha string) *http.Request {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		if sha != "" {
			_ = mw.WriteField("expected_sha256", sha)
		}
		fw, err := mw.CreateFormFile("file", "sidecar-bin.zip")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(fw, bytes.NewReader(zipBytes))
		_ = mw.Close()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/plugins/sidecar-bin/runtime/import", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.RemoteAddr = "127.0.0.1:1111"
		return req
	}

	badImportRR := httptest.NewRecorder()
	mux.ServeHTTP(badImportRR, makeImportReq(strings.Repeat("0", 64)))
	if badImportRR.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on import SHA mismatch, got %d: %s", badImportRR.Code, badImportRR.Body.String())
	}

	okImportRR := httptest.NewRecorder()
	mux.ServeHTTP(okImportRR, makeImportReq(zipSHA))
	if okImportRR.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid multipart import, got %d: %s", okImportRR.Code, okImportRR.Body.String())
	}
	if !strings.Contains(okImportRR.Body.String(), `"state":"ready"`) {
		t.Fatalf("expected state ready after import, got %s", okImportRR.Body.String())
	}

	// 7. Async download endpoint -> 202 Accepted
	dlReq := httptest.NewRequest(http.MethodPost, "/api/v1/plugins/sidecar-bin/runtime/download", bytes.NewBufferString(`{}`))
	dlReq.RemoteAddr = "127.0.0.1:1111"
	dlRR := httptest.NewRecorder()
	mux.ServeHTTP(dlRR, dlReq)
	if dlRR.Code != http.StatusAccepted {
		t.Fatalf("expected 202 on runtime download, got %d: %s", dlRR.Code, dlRR.Body.String())
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st, _ := binMgr.Status(context.Background())
		if st.State == RuntimeStateReady && st.InstalledVersion == "1.5.0" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	st, _ := binMgr.Status(context.Background())
	if st.InstalledVersion != "1.5.0" {
		t.Fatalf("expected downloaded version 1.5.0, got %#v", st)
	}
}
