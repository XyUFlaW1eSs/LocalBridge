package app

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/config"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/credentials"
	airdropModule "github.com/XyUFlaW1eSs/LocalBridge/internal/modules/airdrop"
	pluginsModule "github.com/XyUFlaW1eSs/LocalBridge/internal/modules/plugins"
)

type appTestProtector struct{}

func (appTestProtector) Name() string    { return "test-protector" }
func (appTestProtector) Available() bool { return true }
func (appTestProtector) Protect(purpose string, plaintext []byte) ([]byte, error) {
	return append(append([]byte(purpose), 0), plaintext...), nil
}
func (appTestProtector) Unprotect(purpose string, ciphertext []byte) ([]byte, error) {
	prefix := append([]byte(purpose), 0)
	if !bytes.HasPrefix(ciphertext, prefix) {
		return nil, errors.New("purpose mismatch")
	}
	return append([]byte(nil), ciphertext[len(prefix):]...), nil
}

func TestResolveConfigCredentials(t *testing.T) {
	cfg := config.Default()
	cfg.Security.CredentialProtection = "required"
	cfg.Security.CredentialStorePath = filepath.Join(t.TempDir(), "credentials.json")
	cfg.Security.AuthEnabled = true
	cfg.Security.BearerTokenRef = "management"
	cfg.Security.PairingCodeRef = "pairing"
	protector := appTestProtector{}
	store, err := credentials.NewStore(cfg.Security.CredentialStorePath, protector)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set("management", []byte("0123456789abcdef")); err != nil {
		t.Fatal(err)
	}
	if err := store.Set("pairing", []byte("pair-me")); err != nil {
		t.Fatal(err)
	}
	resolved, protection, err := resolveConfigCredentials(cfg, protector)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Security.BearerToken != "0123456789abcdef" || resolved.Security.PairingCode != "pair-me" || !protection.Enabled {
		t.Fatalf("unexpected resolved credentials or protection: %#v %#v", resolved.Security, protection)
	}
}

func TestSecretStringAndClearPreservesValueAndZerosSource(t *testing.T) {
	secret := []byte("temporary-secret")
	value := secretStringAndClear(secret)
	if value != "temporary-secret" {
		t.Fatalf("runtime string changed: %q", value)
	}
	if !bytes.Equal(secret, make([]byte, len(secret))) {
		t.Fatal("temporary plaintext was not cleared")
	}
}

func TestResolveConfigCredentialsFailsForMissingOrShortManagementToken(t *testing.T) {
	protector := appTestProtector{}
	for name, prepare := range map[string]func(config.Config) error{
		"missing": func(config.Config) error { return nil },
		"short": func(cfg config.Config) error {
			store, err := credentials.NewStore(cfg.Security.CredentialStorePath, protector)
			if err != nil {
				return err
			}
			return store.Set("management", []byte("too-short"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := config.Default()
			cfg.Security.CredentialProtection = "required"
			cfg.Security.CredentialStorePath = filepath.Join(t.TempDir(), "credentials.json")
			cfg.Security.AuthEnabled = true
			cfg.Security.BearerTokenRef = "management"
			if err := prepare(cfg); err != nil {
				t.Fatal(err)
			}
			if _, _, err := resolveConfigCredentials(cfg, protector); err == nil {
				t.Fatalf("%s management token was accepted", name)
			}
		})
	}
}

func TestResolveProtectionUnavailableFailsUnlessDisabled(t *testing.T) {
	unavailable := unavailableAppProtector{}
	if _, err := credentials.ResolveProtection("auto", unavailable); err == nil {
		t.Fatal("auto protection accepted an unavailable platform protector")
	}
	protection, err := credentials.ResolveProtection("disabled", unavailable)
	if err != nil || protection.Enabled || protection.Effective != "disabled" {
		t.Fatalf("explicit disabled mode failed: %#v %v", protection, err)
	}
}

type unavailableAppProtector struct{}

func (unavailableAppProtector) Name() string    { return "unavailable" }
func (unavailableAppProtector) Available() bool { return false }
func (unavailableAppProtector) Protect(string, []byte) ([]byte, error) {
	return nil, credentials.ErrUnavailable
}
func (unavailableAppProtector) Unprotect(string, []byte) ([]byte, error) {
	return nil, credentials.ErrUnavailable
}

func newAppTestConfig(t *testing.T) config.Config {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Device.ID = "test-device-1"
	cfg.Device.Name = "Test Device"
	cfg.Device.RegistryPath = filepath.Join(dir, "devices.json")
	cfg.Discovery.Enabled = false
	cfg.Sync.StorePath = filepath.Join(dir, "sync.json")
	cfg.Files.StorePath = filepath.Join(dir, "files.json")
	cfg.Files.ShareDir = filepath.Join(dir, "shares")
	cfg.Files.ReceiveDir = filepath.Join(dir, "receives")
	cfg.Settings.StorePath = filepath.Join(dir, "settings.json")
	cfg.Security.AuthEnabled = true
	cfg.Security.BearerToken = "0123456789abcdef"
	cfg.Security.CredentialProtection = "disabled"
	cfg.Security.CredentialStorePath = filepath.Join(dir, "credentials.json")
	cfg.Logging.Level = "error"
	return cfg
}

type offlineAirDropPipe struct{}

func (offlineAirDropPipe) Available(context.Context) bool { return false }
func (offlineAirDropPipe) Status(context.Context) (airdropModule.PipeStatus, error) {
	return airdropModule.PipeStatus{}, airdropModule.ErrPipeUnavailable
}
func (offlineAirDropPipe) Cards(context.Context) (airdropModule.PipeCards, error) {
	return airdropModule.PipeCards{}, airdropModule.ErrPipeUnavailable
}
func (offlineAirDropPipe) SetMode(context.Context, string) error { return nil }
func (offlineAirDropPipe) Wake(context.Context) error            { return nil }
func (offlineAirDropPipe) Stop(context.Context) error            { return nil }
func (offlineAirDropPipe) ClientOpen(context.Context) error      { return nil }
func (offlineAirDropPipe) ClientQuit(context.Context) error      { return nil }
func (offlineAirDropPipe) WifiScan(context.Context, string) error {
	return airdropModule.ErrPipeUnavailable
}
func (offlineAirDropPipe) WifiConnect(context.Context, string, string, bool, bool) error {
	return airdropModule.ErrPipeUnavailable
}
func (offlineAirDropPipe) WifiDisconnect(context.Context) error {
	return airdropModule.ErrPipeUnavailable
}
func (offlineAirDropPipe) WifiForget(context.Context, string) error {
	return airdropModule.ErrPipeUnavailable
}
func (offlineAirDropPipe) WifiAuto(context.Context, string, bool) error {
	return airdropModule.ErrPipeUnavailable
}

type noopAirDropRestorer struct {
	calls int
}

func (r *noopAirDropRestorer) ResetAndGiveBack(context.Context, airdropModule.RuntimePaths, airdropModule.PipeClient) airdropModule.RestoreResult {
	r.calls++
	return airdropModule.RestoreResult{Restored: true, Method: "test-noop", DriverOff: true}
}

type noopAirDropEngine struct{}

func (noopAirDropEngine) Start(airdropModule.EngineStartOptions, func(airdropModule.EngineEvent), func(error)) error {
	return nil
}
func (noopAirDropEngine) Running() bool                             { return false }
func (noopAirDropEngine) Look(bool) error                           { return nil }
func (noopAirDropEngine) SendFiles(string, string, []string) error  { return nil }
func (noopAirDropEngine) Answer(string, bool) error                 { return nil }
func (noopAirDropEngine) Cancel(string) error                       { return nil }
func (noopAirDropEngine) UpdateSettings(string, string, bool) error { return nil }
func (noopAirDropEngine) Stop() error                               { return nil }

type noopAirDropAppleID struct {
	dir string
}

func (n noopAirDropAppleID) IdentityDir() string { return n.dir }
func (n noopAirDropAppleID) Status(string) airdropModule.AppleIdentityStatus {
	return airdropModule.AppleIdentityStatus{SignInState: "idle"}
}
func (n noopAirDropAppleID) StartSignIn(string, string, string, airdropModule.AppleSignInOptions, func()) error {
	return nil
}
func (n noopAirDropAppleID) SubmitCode(string) error { return nil }
func (n noopAirDropAppleID) CancelSignIn() error     { return nil }
func (n noopAirDropAppleID) Refresh(string) (airdropModule.AppleIdentityStatus, error) {
	return n.Status(""), nil
}
func (n noopAirDropAppleID) SignOut(string) error { return nil }
func (n noopAirDropAppleID) ImportMac(airdropModule.MacImportRequest) (airdropModule.AppleIdentityStatus, error) {
	return n.Status(""), nil
}
func (n noopAirDropAppleID) ImportContacts(string) (airdropModule.AppleIdentityStatus, error) {
	return n.Status(""), nil
}
func (n noopAirDropAppleID) ImportContactsData([]byte) (airdropModule.AppleIdentityStatus, error) {
	return n.Status(""), nil
}

type stubAirDropRuntimeManager struct {
	status        pluginsModule.RuntimeStatus
	statusErr     error
	downloadErr   error
	importErr     error
	provisionErr  error
	repairErr     error
	uninstallErr  error
	provisionOpts []pluginsModule.RuntimeProvisionOptions
	uninstallOpts []pluginsModule.RuntimeUninstallOptions
}

func (s *stubAirDropRuntimeManager) PluginID() string { return "airdrop" }

func (s *stubAirDropRuntimeManager) Status(context.Context) (pluginsModule.RuntimeStatus, error) {
	if s.statusErr != nil {
		return pluginsModule.RuntimeStatus{}, s.statusErr
	}
	st := s.status
	if st.PluginID == "" {
		st.PluginID = "airdrop"
	}
	if st.RuntimeKind == "" {
		st.RuntimeKind = pluginsModule.RuntimeKindSidecarService
	}
	if st.State == "" {
		st.State = pluginsModule.RuntimeStateNotInstalled
	}
	if st.Warnings == nil {
		st.Warnings = []string{}
	}
	if st.Progress.Action == "" {
		st.Progress.Action = "idle"
	}
	return st, nil
}

func (s *stubAirDropRuntimeManager) StartDownload(ctx context.Context, _ pluginsModule.RuntimeDownloadRequest) (pluginsModule.RuntimeStatus, error) {
	if s.downloadErr != nil {
		return pluginsModule.RuntimeStatus{}, s.downloadErr
	}
	return s.Status(ctx)
}

func (s *stubAirDropRuntimeManager) ImportZip(ctx context.Context, _ string, _ string) (pluginsModule.RuntimeStatus, error) {
	if s.importErr != nil {
		return pluginsModule.RuntimeStatus{}, s.importErr
	}
	return s.Status(ctx)
}

func (s *stubAirDropRuntimeManager) Provision(ctx context.Context, opts pluginsModule.RuntimeProvisionOptions) (pluginsModule.RuntimeStatus, error) {
	s.provisionOpts = append(s.provisionOpts, opts)
	if s.provisionErr != nil {
		return pluginsModule.RuntimeStatus{}, s.provisionErr
	}
	return s.Status(ctx)
}

func (s *stubAirDropRuntimeManager) Repair(ctx context.Context) (pluginsModule.RuntimeStatus, error) {
	if s.repairErr != nil {
		return pluginsModule.RuntimeStatus{}, s.repairErr
	}
	return s.Status(ctx)
}

func (s *stubAirDropRuntimeManager) Uninstall(ctx context.Context, opts pluginsModule.RuntimeUninstallOptions) (pluginsModule.RuntimeStatus, error) {
	s.uninstallOpts = append(s.uninstallOpts, opts)
	if s.uninstallErr != nil {
		return pluginsModule.RuntimeStatus{}, s.uninstallErr
	}
	return s.Status(ctx)
}

func newAppTestOptions() Options {
	return Options{
		AirDropPipe:           offlineAirDropPipe{},
		AirDropRestorer:       &noopAirDropRestorer{},
		AirDropEngine:         noopAirDropEngine{},
		AirDropAppleID:        noopAirDropAppleID{},
		AirDropRuntimeManager: &stubAirDropRuntimeManager{},
	}
}

func TestAppAggregatesModuleMetadataAndPreservesAuthBoundaries(t *testing.T) {
	cfg := newAppTestConfig(t)
	application, err := NewWithOptions(cfg, newAppTestOptions())
	if err != nil {
		t.Fatalf("NewWithOptions failed: %v", err)
	}

	// Verify /api/v1/system/capabilities exposes system + module + transport capabilities.
	capReq := httptest.NewRequest(http.MethodGet, "/api/v1/system/capabilities", nil)
	capReq.Header.Set("Authorization", "Bearer 0123456789abcdef")
	capRec := httptest.NewRecorder()
	application.server.Handler().ServeHTTP(capRec, capReq)
	if capRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/system/capabilities status = %d: %s", capRec.Code, capRec.Body.String())
	}
	var capBody struct {
		Capabilities []string `json:"capabilities"`
	}
	if err := json.Unmarshal(capRec.Body.Bytes(), &capBody); err != nil {
		t.Fatal(err)
	}
	wantCaps := []string{
		"system.health",
		"system.capabilities",
		"system.config.read",
		"sync.jobs",
		"system.privilege_service",
		"files.share",
		"files.download",
		"files.receive",
		"files.resume",
		"device.registry",
		"device.pairing",
		"device.discovery",
		"device.token.rotate",
		"clipboard.text.push",
		"clipboard.text.pull",
		"plugins.manage",
		"airdrop.transfer",
		"plugin.procbridge",
		"transport.http",
	}
	if !reflect.DeepEqual(capBody.Capabilities, wantCaps) {
		t.Fatalf("capabilities mismatch:\ngot:  %v\nwant: %v", capBody.Capabilities, wantCaps)
	}

	// Loopback exemptions from modules must apply while clipboard content routes stay protected.
	for _, tc := range []struct {
		method string
		path   string
		remote string
		want   int
	}{
		{http.MethodGet, "/api/v1/system/brand", "192.168.1.10:1234", http.StatusOK},
		{http.MethodGet, "/api/v1/system/service", "127.0.0.1:1234", http.StatusOK},
		{http.MethodGet, "/api/v1/system/service", "192.168.1.10:1234", http.StatusUnauthorized},
		{http.MethodGet, "/api/v1/clipboard/status", "127.0.0.1:1234", http.StatusOK},
		{http.MethodGet, "/api/v1/clipboard/status", "192.168.1.10:1234", http.StatusUnauthorized},
		{http.MethodGet, "/api/v1/clipboard/latest", "127.0.0.1:1234", http.StatusUnauthorized},
		{http.MethodPost, "/api/v1/clipboard", "127.0.0.1:1234", http.StatusUnauthorized},
		{http.MethodGet, "/api/v1/files/shares", "127.0.0.1:1234", http.StatusOK},
		{http.MethodGet, "/api/v1/settings", "127.0.0.1:1234", http.StatusOK},
		{http.MethodGet, "/api/v1/plugins", "127.0.0.1:1234", http.StatusOK},
		{http.MethodGet, "/api/v1/plugins", "192.168.1.10:1234", http.StatusUnauthorized},
		{http.MethodGet, "/api/v1/airdrop/status", "127.0.0.1:1234", http.StatusOK},
		{http.MethodGet, "/api/v1/airdrop/status", "192.168.1.10:1234", http.StatusUnauthorized},
		{http.MethodGet, "/api/v1/procbridge/status", "127.0.0.1:1234", http.StatusOK},
		{http.MethodGet, "/api/v1/procbridge/status", "192.168.1.10:1234", http.StatusUnauthorized},
		{http.MethodGet, "/api/v1/plugins/procbridge/runtime", "127.0.0.1:1234", http.StatusOK},
		{http.MethodGet, "/api/v1/devices", "127.0.0.1:1234", http.StatusUnauthorized},
		{http.MethodGet, "/share/nonexistent-token", "192.168.1.10:1234", http.StatusNotFound},
		{http.MethodGet, "/receive/nonexistent-token", "192.168.1.10:1234", http.StatusNotFound},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.RemoteAddr = tc.remote
		rec := httptest.NewRecorder()
		application.server.Handler().ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s %s from %s: got status %d, want %d (body=%s)", tc.method, tc.path, tc.remote, rec.Code, tc.want, rec.Body.String())
		}
	}
}

func TestAppDisabledModulesOmitCapabilitiesAndRules(t *testing.T) {
	cfg := newAppTestConfig(t)
	cfg.Sync.Enabled = false
	cfg.Files.Enabled = false
	cfg.Clipboard.Enabled = false

	application, err := NewWithOptions(cfg, newAppTestOptions())
	if err != nil {
		t.Fatalf("NewWithOptions failed: %v", err)
	}

	capReq := httptest.NewRequest(http.MethodGet, "/api/v1/system/capabilities", nil)
	capReq.Header.Set("Authorization", "Bearer 0123456789abcdef")
	capRec := httptest.NewRecorder()
	application.server.Handler().ServeHTTP(capRec, capReq)
	if capRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/system/capabilities status = %d", capRec.Code)
	}
	var capBody struct {
		Capabilities []string `json:"capabilities"`
	}
	if err := json.Unmarshal(capRec.Body.Bytes(), &capBody); err != nil {
		t.Fatal(err)
	}
	wantCaps := []string{
		"system.health",
		"system.capabilities",
		"system.config.read",
		"system.privilege_service",
		"device.registry",
		"device.pairing",
		"device.discovery",
		"device.token.rotate",
		"plugins.manage",
		"airdrop.transfer",
		"plugin.procbridge",
		"transport.http",
	}
	if !reflect.DeepEqual(capBody.Capabilities, wantCaps) {
		t.Fatalf("capabilities mismatch with disabled modules:\ngot:  %v\nwant: %v", capBody.Capabilities, wantCaps)
	}

	// Disabled files/clipboard paths should no longer be treated as public or loopback-exempt.
	for _, tc := range []struct {
		path   string
		remote string
		want   int
	}{
		{"/share/nonexistent-token", "192.168.1.10:1234", http.StatusUnauthorized},
		{"/receive/nonexistent-token", "192.168.1.10:1234", http.StatusUnauthorized},
		{"/api/v1/clipboard/status", "127.0.0.1:1234", http.StatusUnauthorized},
		{"/api/v1/files/shares", "127.0.0.1:1234", http.StatusUnauthorized},
		{"/api/v1/settings", "127.0.0.1:1234", http.StatusOK},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		req.RemoteAddr = tc.remote
		rec := httptest.NewRecorder()
		application.server.Handler().ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("GET %s from %s: got status %d, want %d", tc.path, tc.remote, rec.Code, tc.want)
		}
	}
}

func TestAssembleCapabilitiesDeduplicatesAndPreservesOrder(t *testing.T) {
	got := assembleCapabilities([]string{"device.registry", "system.health", "custom.cap", "custom.cap", " "}, true)
	want := []string{
		"system.health",
		"system.capabilities",
		"system.config.read",
		"device.registry",
		"custom.cap",
		"transport.https",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("assembleCapabilities mismatch:\ngot:  %v\nwant: %v", got, want)
	}
}

func TestAppAirDropToggleStatusAndEmbeddedWebAssets(t *testing.T) {
	cfg := newAppTestConfig(t)
	restorer := &noopAirDropRestorer{}
	application, err := NewWithOptions(cfg, Options{
		AirDropPipe:           offlineAirDropPipe{},
		AirDropRestorer:       restorer,
		AirDropEngine:         noopAirDropEngine{},
		AirDropAppleID:        noopAirDropAppleID{},
		AirDropRuntimeManager: &stubAirDropRuntimeManager{},
	})
	if err != nil {
		t.Fatalf("NewWithOptions failed: %v", err)
	}
	handler := application.server.Handler()

	// Enable AirDrop plugin via API
	toggleReq := httptest.NewRequest(http.MethodPost, "/api/v1/plugins/airdrop/toggle", bytes.NewBufferString(`{"enabled":true}`))
	toggleReq.RemoteAddr = "127.0.0.1:4321"
	toggleRec := httptest.NewRecorder()
	handler.ServeHTTP(toggleRec, toggleReq)
	if toggleRec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/plugins/airdrop/toggle status = %d: %s", toggleRec.Code, toggleRec.Body.String())
	}

	// Verify /api/v1/airdrop/status returns non-null empty arrays and accurate isolated offline state
	statusReq := httptest.NewRequest(http.MethodGet, "/api/v1/airdrop/status", nil)
	statusReq.RemoteAddr = "127.0.0.1:4321"
	statusRec := httptest.NewRecorder()
	handler.ServeHTTP(statusRec, statusReq)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/airdrop/status status = %d: %s", statusRec.Code, statusRec.Body.String())
	}
	statusBody := statusRec.Body.String()
	for _, needle := range []string{
		`"enabled":true`,
		`"cards":[]`,
		`"peers":[]`,
		`"transfers":[]`,
		`"queued_files":[]`,
		`"wifi_networks":[]`,
		`"wifi_known_networks":[]`,
		`"service_state":"not_installed"`,
	} {
		if !strings.Contains(statusBody, needle) {
			t.Fatalf("expected %s in status JSON: %s", needle, statusBody)
		}
	}

	// Verify disabling uses injected restorer without invoking host restore scripts or live pipe
	disableReq := httptest.NewRequest(http.MethodPost, "/api/v1/plugins/airdrop/toggle", bytes.NewBufferString(`{"enabled":false}`))
	disableReq.RemoteAddr = "127.0.0.1:4321"
	disableRec := httptest.NewRecorder()
	handler.ServeHTTP(disableRec, disableReq)
	if disableRec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/plugins/airdrop/toggle disable status = %d: %s", disableRec.Code, disableRec.Body.String())
	}
	if restorer.calls != 1 {
		t.Fatalf("expected injected restorer called once on disable, got %d", restorer.calls)
	}

	// Verify /app/ serves rebuilt index.html
	appReq := httptest.NewRequest(http.MethodGet, "/app/", nil)
	appReq.RemoteAddr = "127.0.0.1:4321"
	appRec := httptest.NewRecorder()
	handler.ServeHTTP(appRec, appReq)
	if appRec.Code != http.StatusOK {
		t.Fatalf("GET /app/ status = %d", appRec.Code)
	}
	if !strings.Contains(appRec.Body.String(), "PrismDock") || !strings.Contains(appRec.Body.String(), "/app/assets/index-") {
		t.Fatalf("unexpected /app/ HTML: %s", appRec.Body.String())
	}

	// Re-enable AirDrop and verify POST /api/v1/airdrop/mode persists to plugins.Store
	reEnableReq := httptest.NewRequest(http.MethodPost, "/api/v1/plugins/airdrop/toggle", bytes.NewBufferString(`{"enabled":true}`))
	reEnableReq.RemoteAddr = "127.0.0.1:4321"
	reEnableRec := httptest.NewRecorder()
	handler.ServeHTTP(reEnableRec, reEnableReq)
	if reEnableRec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/plugins/airdrop/toggle re-enable = %d: %s", reEnableRec.Code, reEnableRec.Body.String())
	}

	modeReq := httptest.NewRequest(http.MethodPost, "/api/v1/airdrop/mode", bytes.NewBufferString(`{"mode":"concurrent"}`))
	modeReq.RemoteAddr = "127.0.0.1:4321"
	modeRec := httptest.NewRecorder()
	handler.ServeHTTP(modeRec, modeReq)
	if modeRec.Code != http.StatusOK || !strings.Contains(modeRec.Body.String(), `"mode":"concurrent"`) {
		t.Fatalf("POST /api/v1/airdrop/mode = %d: %s", modeRec.Code, modeRec.Body.String())
	}

	pluginsReq := httptest.NewRequest(http.MethodGet, "/api/v1/plugins", nil)
	pluginsReq.RemoteAddr = "127.0.0.1:4321"
	pluginsRec := httptest.NewRecorder()
	handler.ServeHTTP(pluginsRec, pluginsReq)
	if pluginsRec.Code != http.StatusOK || !strings.Contains(pluginsRec.Body.String(), `"mode":"concurrent"`) {
		t.Fatalf("expected persisted concurrent mode in /api/v1/plugins, got %d: %s", pluginsRec.Code, pluginsRec.Body.String())
	}

	idReq := httptest.NewRequest(http.MethodPost, "/api/v1/airdrop/identity/mode", bytes.NewBufferString(`{"apple_id_enabled":true}`))
	idReq.RemoteAddr = "127.0.0.1:4321"
	idRec := httptest.NewRecorder()
	handler.ServeHTTP(idRec, idReq)
	if idRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when enabling apple_id_enabled without cert, got %d: %s", idRec.Code, idRec.Body.String())
	}
}

func buildTestAirDropRuntimeZip(t *testing.T, files map[string]string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create zip entry %s: %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("write zip entry %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	raw := buf.Bytes()
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:])
}

func TestAppPluginMarketSettingsAndCatalogRoutes(t *testing.T) {
	zipBytes, zipSHA := buildTestAirDropRuntimeZip(t, map[string]string{
		"NekoDropService.exe":   "service-binary",
		"install-airdrop.ps1":   "Write-Host install",
		"uninstall-airdrop.ps1": "Write-Host uninstall",
		"manifest.json":         `{"version":"0.4.0","appleid_variant":"localbridge-patched","min_app_version":"0.3.0"}`,
	})

	var tlsSrv *httptest.Server
	tlsSrv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/plugins-manifest.json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(pluginsModule.RuntimeManifest{
				SchemaVersion: 1,
				AppVersion:    "0.4.0",
				Plugins: map[string]pluginsModule.RuntimeManifestEntry{
					"airdrop": {
						ID:             "airdrop",
						Name:           "AirDrop",
						DisplayName:    "AirDrop 隔空投送",
						Category:       "file-transfer",
						Description:    "Apple AirDrop sidecar runtime",
						RuntimeKind:    pluginsModule.RuntimeKindSidecarService,
						Version:        "0.4.0",
						MinAppVersion:  "0.3.0",
						AssetName:      "localbridge-plugin-airdrop-0.4.0-win-x64.zip",
						DownloadURL:    tlsSrv.URL + "/airdrop-runtime.zip",
						SizeBytes:      int64(len(zipBytes)),
						SHA256:         zipSHA,
						AppleIDVariant: "localbridge-patched",
						Tags:           []string{"airdrop", "apple"},
					},
				},
			})
		case "/airdrop-runtime.zip":
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer tlsSrv.Close()

	cfg := newAppTestConfig(t)
	application, err := NewWithOptions(cfg, newAppTestOptions())
	if err != nil {
		t.Fatalf("NewWithOptions failed: %v", err)
	}
	application.plugins.SetCatalogHTTPClient(tlsSrv.Client())
	handler := application.server.Handler()

	// Auth and loopback boundary checks for market settings and catalog.
	for _, tc := range []struct {
		method string
		path   string
		remote string
		auth   bool
		want   int
	}{
		{http.MethodGet, "/api/v1/plugins/market/settings", "192.168.1.20:5555", false, http.StatusUnauthorized},
		{http.MethodGet, "/api/v1/plugins/market/settings", "192.168.1.20:5555", true, http.StatusOK},
		{http.MethodPut, "/api/v1/plugins/market/settings", "192.168.1.20:5555", false, http.StatusUnauthorized},
		{http.MethodGet, "/api/v1/plugins/catalog", "192.168.1.20:5555", false, http.StatusUnauthorized},
		{http.MethodGet, "/api/v1/plugins/airdrop/runtime", "192.168.1.20:5555", false, http.StatusUnauthorized},
		{http.MethodGet, "/api/v1/plugins/airdrop/runtime", "192.168.1.20:5555", true, http.StatusOK},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.RemoteAddr = tc.remote
		if tc.auth {
			req.Header.Set("Authorization", "Bearer 0123456789abcdef")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s %s (remote=%s auth=%v) = %d, want %d (body=%s)", tc.method, tc.path, tc.remote, tc.auth, rec.Code, tc.want, rec.Body.String())
		}
	}

	// Reject non-HTTPS market URLs.
	badMarketReq := httptest.NewRequest(http.MethodPut, "/api/v1/plugins/market/settings", bytes.NewBufferString(`{"manifest_url":"http://insecure.example/manifest.json"}`))
	badMarketReq.RemoteAddr = "127.0.0.1:4321"
	badMarketRec := httptest.NewRecorder()
	handler.ServeHTTP(badMarketRec, badMarketReq)
	if badMarketRec.Code != http.StatusBadRequest {
		t.Fatalf("PUT insecure manifest_url = %d, want 400: %s", badMarketRec.Code, badMarketRec.Body.String())
	}

	// Update market settings to point to test TLS manifest server.
	payload, _ := json.Marshal(map[string]any{
		"manifest_url":   tlsSrv.URL + "/plugins-manifest.json",
		"mirror_base":    "",
		"custom_sources": []string{tlsSrv.URL + "/plugins-manifest.json"},
	})
	putMarketReq := httptest.NewRequest(http.MethodPut, "/api/v1/plugins/market/settings", bytes.NewReader(payload))
	putMarketReq.RemoteAddr = "127.0.0.1:4321"
	putMarketRec := httptest.NewRecorder()
	handler.ServeHTTP(putMarketRec, putMarketReq)
	if putMarketRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/plugins/market/settings = %d: %s", putMarketRec.Code, putMarketRec.Body.String())
	}

	// GET /api/v1/plugins/market/settings returns saved values.
	getMarketReq := httptest.NewRequest(http.MethodGet, "/api/v1/plugins/market/settings", nil)
	getMarketReq.RemoteAddr = "127.0.0.1:4321"
	getMarketRec := httptest.NewRecorder()
	handler.ServeHTTP(getMarketRec, getMarketReq)
	if getMarketRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/plugins/market/settings = %d: %s", getMarketRec.Code, getMarketRec.Body.String())
	}
	var marketResp struct {
		Settings pluginsModule.MarketSettings `json:"settings"`
	}
	if err := json.Unmarshal(getMarketRec.Body.Bytes(), &marketResp); err != nil {
		t.Fatal(err)
	}
	if marketResp.Settings.ManifestURL != tlsSrv.URL+"/plugins-manifest.json" {
		t.Fatalf("saved manifest_url = %q", marketResp.Settings.ManifestURL)
	}

	// GET /api/v1/plugins/catalog merges remote manifest + local plugin + runtime status.
	catReq := httptest.NewRequest(http.MethodGet, "/api/v1/plugins/catalog", nil)
	catReq.RemoteAddr = "127.0.0.1:4321"
	catRec := httptest.NewRecorder()
	handler.ServeHTTP(catRec, catReq)
	if catRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/plugins/catalog = %d: %s", catRec.Code, catRec.Body.String())
	}
	var catResp pluginsModule.CatalogResponse
	if err := json.Unmarshal(catRec.Body.Bytes(), &catResp); err != nil {
		t.Fatal(err)
	}
	if catResp.RemoteError != "" {
		t.Fatalf("unexpected remote_error in catalog: %q", catResp.RemoteError)
	}
	if len(catResp.Items) == 0 {
		t.Fatal("expected at least one catalog item")
	}
	var foundAirDrop *pluginsModule.CatalogEntry
	for i := range catResp.Items {
		if catResp.Items[i].ID == "airdrop" {
			foundAirDrop = &catResp.Items[i]
			break
		}
	}
	if foundAirDrop == nil {
		t.Fatalf("airdrop entry missing from catalog: %#v", catResp.Items)
	}
	if foundAirDrop.LatestVersion != "0.4.0" || foundAirDrop.SHA256 != zipSHA || !foundAirDrop.Compatible {
		t.Fatalf("unexpected catalog airdrop entry: %#v", foundAirDrop)
	}
	if foundAirDrop.Runtime == nil || foundAirDrop.Runtime.State != pluginsModule.RuntimeStateNotInstalled {
		t.Fatalf("unexpected catalog runtime status: %#v", foundAirDrop.Runtime)
	}

	// Close manifest server and force refresh: catalog must fall back gracefully with remote_error.
	tlsSrv.Close()
	refreshReq := httptest.NewRequest(http.MethodPost, "/api/v1/plugins/catalog/refresh", nil)
	refreshReq.RemoteAddr = "127.0.0.1:4321"
	refreshRec := httptest.NewRecorder()
	handler.ServeHTTP(refreshRec, refreshReq)
	if refreshRec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/plugins/catalog/refresh = %d: %s", refreshRec.Code, refreshRec.Body.String())
	}
	var refreshResp pluginsModule.CatalogResponse
	if err := json.Unmarshal(refreshRec.Body.Bytes(), &refreshResp); err != nil {
		t.Fatal(err)
	}
	if refreshResp.RemoteError == "" || len(refreshResp.Items) == 0 {
		t.Fatalf("expected graceful fallback with remote_error and local items, got %#v", refreshResp)
	}
}

func TestAppAirDropRuntimeAdapterEndToEndAndErrorMapping(t *testing.T) {
	zipBytes, zipSHA := buildTestAirDropRuntimeZip(t, map[string]string{
		"NekoDropService.exe":   "service-binary",
		"install-airdrop.ps1":   "Write-Host install",
		"uninstall-airdrop.ps1": "Write-Host uninstall",
		"manifest.json":         `{"version":"0.4.1","appleid_variant":"localbridge-patched","min_app_version":"0.3.0"}`,
	})

	var tlsSrv *httptest.Server
	tlsSrv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/plugins-manifest.json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(pluginsModule.RuntimeManifest{
				SchemaVersion: 1,
				AppVersion:    "0.4.1",
				Plugins: map[string]pluginsModule.RuntimeManifestEntry{
					"airdrop": {
						ID:             "airdrop",
						Name:           "AirDrop",
						RuntimeKind:    pluginsModule.RuntimeKindSidecarService,
						Version:        "0.4.1",
						MinAppVersion:  "0.3.0",
						AssetName:      "localbridge-plugin-airdrop-0.4.1-win-x64.zip",
						DownloadURL:    tlsSrv.URL + "/airdrop-runtime.zip",
						SizeBytes:      int64(len(zipBytes)),
						SHA256:         zipSHA,
						AppleIDVariant: "localbridge-patched",
					},
				},
			})
		case "/airdrop-runtime.zip":
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer tlsSrv.Close()

	cfg := newAppTestConfig(t)
	exeDir := t.TempDir()
	fakeExe := filepath.Join(exeDir, "localbridge.exe")
	restorer := &noopAirDropRestorer{}

	application, err := NewWithOptions(cfg, Options{
		Executable:      fakeExe,
		AirDropPipe:     offlineAirDropPipe{},
		AirDropRestorer: restorer,
		AirDropEngine:   noopAirDropEngine{},
		AirDropAppleID:  noopAirDropAppleID{},
		// Placeholder overwritten below with isolated adapter wired to tlsSrv.Client().
		AirDropRuntimeManager: &stubAirDropRuntimeManager{},
	})
	if err != nil {
		t.Fatalf("NewWithOptions failed: %v", err)
	}

	svcDetails := airdropModule.ServiceDetails{State: "not_installed"}
	conflictActive := false
	elevatedCalls := 0
	isolatedRM := airdropModule.NewRuntimeManager(fakeExe, filepath.Dir(cfg.Settings.StorePath), application.airdrop)
	isolatedRM.QueryServiceFn = func(context.Context) airdropModule.ServiceDetails { return svcDetails }
	isolatedRM.DetectConflictFn = func(context.Context) bool { return conflictActive }
	isolatedRM.RunElevatedFn = func(_ context.Context, _ string, _ []string, _ string) error {
		elevatedCalls++
		return nil
	}
	adapter := newAirDropRuntimeAdapter(airdropRuntimeAdapterConfig{
		Executable: fakeExe,
		DataDir:    filepath.Dir(cfg.Settings.StorePath),
		AppVersion: "dev",
		AirDrop:    application.airdrop,
		Plugins:    application.plugins,
		HTTPClient: tlsSrv.Client(),
		Manager:    isolatedRM,
	})
	application.plugins.RegisterRuntimeManager(adapter)
	application.plugins.SetCatalogHTTPClient(tlsSrv.Client())
	handler := application.server.Handler()

	// 1. Initial runtime status returns not_installed + attached RuntimePackageSpec.
	rtReq := httptest.NewRequest(http.MethodGet, "/api/v1/plugins/airdrop/runtime", nil)
	rtReq.RemoteAddr = "127.0.0.1:4321"
	rtRec := httptest.NewRecorder()
	handler.ServeHTTP(rtRec, rtReq)
	if rtRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/plugins/airdrop/runtime = %d: %s", rtRec.Code, rtRec.Body.String())
	}
	var rtResp struct {
		Runtime pluginsModule.RuntimeStatus `json:"runtime"`
	}
	if err := json.Unmarshal(rtRec.Body.Bytes(), &rtResp); err != nil {
		t.Fatal(err)
	}
	if rtResp.Runtime.State != pluginsModule.RuntimeStateNotInstalled || rtResp.Runtime.Spec == nil || rtResp.Runtime.Spec.ID != "airdrop" {
		t.Fatalf("unexpected initial runtime response: %#v", rtResp.Runtime)
	}

	// 2. Reject insecure non-HTTPS download URL with 400 Bad Request.
	badDlReq := httptest.NewRequest(http.MethodPost, "/api/v1/plugins/airdrop/runtime/download", bytes.NewBufferString(`{"download_url":"http://example.com/runtime.zip"}`))
	badDlReq.RemoteAddr = "127.0.0.1:4321"
	badDlRec := httptest.NewRecorder()
	handler.ServeHTTP(badDlRec, badDlReq)
	if badDlRec.Code != http.StatusBadRequest {
		t.Fatalf("POST insecure download_url = %d, want 400: %s", badDlRec.Code, badDlRec.Body.String())
	}

	// 3. Download runtime from TLS manifest server and wait for bundled_uninitialized.
	dlPayload, _ := json.Marshal(map[string]string{
		"manifest_url": tlsSrv.URL + "/plugins-manifest.json",
	})
	dlReq := httptest.NewRequest(http.MethodPost, "/api/v1/plugins/airdrop/runtime/download", bytes.NewReader(dlPayload))
	dlReq.RemoteAddr = "127.0.0.1:4321"
	dlRec := httptest.NewRecorder()
	handler.ServeHTTP(dlRec, dlReq)
	if dlRec.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v1/plugins/airdrop/runtime/download = %d: %s", dlRec.Code, dlRec.Body.String())
	}

	deadline := time.Now().Add(5 * time.Second)
	var settled pluginsModule.RuntimeStatus
	for time.Now().Before(deadline) {
		pollReq := httptest.NewRequest(http.MethodGet, "/api/v1/plugins/airdrop/runtime", nil)
		pollReq.RemoteAddr = "127.0.0.1:4321"
		pollRec := httptest.NewRecorder()
		handler.ServeHTTP(pollRec, pollReq)
		if pollRec.Code != http.StatusOK {
			t.Fatalf("poll runtime status = %d", pollRec.Code)
		}
		var body struct {
			Runtime pluginsModule.RuntimeStatus `json:"runtime"`
		}
		if err := json.Unmarshal(pollRec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		settled = body.Runtime
		if settled.Progress.Error != "" {
			t.Fatalf("download failed unexpectedly: %s", settled.Progress.Error)
		}
		if settled.State == pluginsModule.RuntimeStateBundledUninitialized && settled.Progress.Action == "idle" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if settled.State != pluginsModule.RuntimeStateBundledUninitialized || settled.Source != "downloaded" || settled.InstalledVersion != "0.4.1" {
		t.Fatalf("runtime did not settle to downloaded bundled_uninitialized: %#v", settled)
	}
	if _, err := os.Stat(filepath.Join(exeDir, "plugins", "airdrop", "NekoDropService.exe")); err != nil {
		t.Fatalf("expected extracted NekoDropService.exe in temp exe dir: %v", err)
	}

	// 4. Error mapping: external standalone service requires force_takeover (409) and is protected on uninstall (409).
	extDir := t.TempDir()
	extExe := filepath.Join(extDir, "NekoDropService.exe")
	if err := os.WriteFile(extExe, []byte("ext"), 0o644); err != nil {
		t.Fatal(err)
	}
	svcDetails = airdropModule.ServiceDetails{State: "stopped", BinaryPath: extExe}

	provReq := httptest.NewRequest(http.MethodPost, "/api/v1/plugins/airdrop/runtime/provision", bytes.NewBufferString(`{}`))
	provReq.RemoteAddr = "127.0.0.1:4321"
	provRec := httptest.NewRecorder()
	handler.ServeHTTP(provRec, provReq)
	if provRec.Code != http.StatusConflict {
		t.Fatalf("provision without force_takeover = %d, want 409: %s", provRec.Code, provRec.Body.String())
	}

	uninstReq := httptest.NewRequest(http.MethodPost, "/api/v1/plugins/airdrop/runtime/uninstall", bytes.NewBufferString(`{"delete_files":false,"force":false}`))
	uninstReq.RemoteAddr = "127.0.0.1:4321"
	uninstRec := httptest.NewRecorder()
	handler.ServeHTTP(uninstRec, uninstReq)
	if uninstRec.Code != http.StatusConflict {
		t.Fatalf("uninstall external service without force = %d, want 409: %s", uninstRec.Code, uninstRec.Body.String())
	}

	// 5. Error mapping: conflict returns 409; managed uninstall disables plugin and invokes restorer.
	conflictActive = true
	confReq := httptest.NewRequest(http.MethodPost, "/api/v1/plugins/airdrop/runtime/repair", nil)
	confReq.RemoteAddr = "127.0.0.1:4321"
	confRec := httptest.NewRecorder()
	handler.ServeHTTP(confRec, confReq)
	if confRec.Code != http.StatusConflict {
		t.Fatalf("repair during conflict = %d, want 409: %s", confRec.Code, confRec.Body.String())
	}

	conflictActive = false
	svcDetails = airdropModule.ServiceDetails{
		State:      "running",
		BinaryPath: filepath.Join(exeDir, "plugins", "airdrop", "NekoDropService.exe"),
	}
	toggleReq := httptest.NewRequest(http.MethodPost, "/api/v1/plugins/airdrop/toggle", bytes.NewBufferString(`{"enabled":true}`))
	toggleReq.RemoteAddr = "127.0.0.1:4321"
	toggleRec := httptest.NewRecorder()
	handler.ServeHTTP(toggleRec, toggleReq)
	if toggleRec.Code != http.StatusOK {
		t.Fatalf("enable airdrop = %d: %s", toggleRec.Code, toggleRec.Body.String())
	}

	uninstManagedReq := httptest.NewRequest(http.MethodPost, "/api/v1/plugins/airdrop/runtime/uninstall", bytes.NewBufferString(`{"delete_files":false,"force":false}`))
	uninstManagedReq.RemoteAddr = "127.0.0.1:4321"
	uninstManagedRec := httptest.NewRecorder()
	handler.ServeHTTP(uninstManagedRec, uninstManagedReq)
	if uninstManagedRec.Code != http.StatusOK {
		t.Fatalf("managed uninstall = %d: %s", uninstManagedRec.Code, uninstManagedRec.Body.String())
	}
	if elevatedCalls == 0 {
		t.Fatal("expected elevated uninstall hook to be called")
	}
	if restorer.calls == 0 {
		t.Fatal("expected restorer to be called when uninstall disables plugin")
	}
	if rec, ok := application.plugins.Store().Get("airdrop"); !ok || rec.Enabled {
		t.Fatalf("expected airdrop plugin disabled after uninstall, got %#v (ok=%v)", rec, ok)
	}

	// 6. Multipart ZIP import via /api/v1/plugins/airdrop/runtime/import (SHA mismatch -> 400, valid -> 200).
	buildImportReq := func(sha string) *http.Request {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		if sha != "" {
			_ = mw.WriteField("expected_sha256", sha)
		}
		fw, err := mw.CreateFormFile("file", "runtime.zip")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(zipBytes); err != nil {
			t.Fatal(err)
		}
		if err := mw.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/plugins/airdrop/runtime/import", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.RemoteAddr = "127.0.0.1:4321"
		return req
	}

	svcDetails = airdropModule.ServiceDetails{State: "not_installed"}
	badImportRec := httptest.NewRecorder()
	handler.ServeHTTP(badImportRec, buildImportReq(strings.Repeat("0", 64)))
	if badImportRec.Code != http.StatusBadRequest {
		t.Fatalf("import with mismatched sha256 = %d, want 400: %s", badImportRec.Code, badImportRec.Body.String())
	}

	okImportRec := httptest.NewRecorder()
	handler.ServeHTTP(okImportRec, buildImportReq(zipSHA))
	if okImportRec.Code != http.StatusOK {
		t.Fatalf("import with valid sha256 = %d: %s", okImportRec.Code, okImportRec.Body.String())
	}

	// 7. Error mapping via mapAirDropRuntimeError for busy & invalid install dir.
	if err := mapAirDropRuntimeError(airdropModule.ErrOperationBusy); !errors.Is(err, pluginsModule.ErrRuntimeBusy) {
		t.Fatalf("expected ErrRuntimeBusy, got %v", err)
	}
	if err := mapAirDropRuntimeError(airdropModule.ErrInvalidInstallDir); !errors.Is(err, pluginsModule.ErrInvalidMarketSettings) {
		t.Fatalf("expected ErrInvalidMarketSettings, got %v", err)
	}
}

func TestAppAirDropRuntimeAdapterMirrorForwardingAndHTTPSValidation(t *testing.T) {
	zipBytes, zipSHA := buildTestAirDropRuntimeZip(t, map[string]string{
		"NekoDropService.exe":   "service-binary",
		"install-airdrop.ps1":   "Write-Host install",
		"uninstall-airdrop.ps1": "Write-Host uninstall",
		"manifest.json":         `{"version":"0.4.2","min_app_version":"0.3.0"}`,
	})

	manifestDownloadURL := "https://upstream.example/airdrop-runtime.zip"
	var requestedPaths []string
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestedPaths = append(requestedPaths, r.URL.Path)
		switch r.URL.Path {
		case "/mirror/https:/upstream.example/plugins-manifest.json", "/mirror/https://upstream.example/plugins-manifest.json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(pluginsModule.RuntimeManifest{
				SchemaVersion: 1,
				AppVersion:    "0.4.2",
				Plugins: map[string]pluginsModule.RuntimeManifestEntry{
					"airdrop": {
						ID:            "airdrop",
						Name:          "AirDrop",
						RuntimeKind:   pluginsModule.RuntimeKindSidecarService,
						Version:       "0.4.2",
						MinAppVersion: "0.3.0",
						DownloadURL:   manifestDownloadURL,
						SizeBytes:     int64(len(zipBytes)),
						SHA256:        zipSHA,
					},
				},
			})
		case "/mirror/https:/upstream.example/airdrop-runtime.zip", "/mirror/https://upstream.example/airdrop-runtime.zip":
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer tlsSrv.Close()

	cfg := newAppTestConfig(t)
	exeDir := t.TempDir()
	fakeExe := filepath.Join(exeDir, "localbridge.exe")
	application, err := NewWithOptions(cfg, Options{
		Executable:            fakeExe,
		AirDropPipe:           offlineAirDropPipe{},
		AirDropRestorer:       &noopAirDropRestorer{},
		AirDropEngine:         noopAirDropEngine{},
		AirDropAppleID:        noopAirDropAppleID{},
		AirDropRuntimeManager: &stubAirDropRuntimeManager{},
	})
	if err != nil {
		t.Fatalf("NewWithOptions failed: %v", err)
	}

	isolatedRM := airdropModule.NewRuntimeManager(fakeExe, filepath.Dir(cfg.Settings.StorePath), application.airdrop)
	isolatedRM.QueryServiceFn = func(context.Context) airdropModule.ServiceDetails {
		return airdropModule.ServiceDetails{State: "not_installed"}
	}
	isolatedRM.DetectConflictFn = func(context.Context) bool { return false }
	adapter := newAirDropRuntimeAdapter(airdropRuntimeAdapterConfig{
		Executable: fakeExe,
		DataDir:    filepath.Dir(cfg.Settings.StorePath),
		AppVersion: "dev",
		AirDrop:    application.airdrop,
		Plugins:    application.plugins,
		HTTPClient: tlsSrv.Client(),
		Manager:    isolatedRM,
	})
	application.plugins.RegisterRuntimeManager(adapter)
	handler := application.server.Handler()

	pollUntilIdle := func() pluginsModule.RuntimeStatus {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/plugins/airdrop/runtime", nil)
			req.RemoteAddr = "127.0.0.1:4321"
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("poll runtime status = %d", rec.Code)
			}
			var body struct {
				Runtime pluginsModule.RuntimeStatus `json:"runtime"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.Runtime.Progress.Action == "idle" {
				return body.Runtime
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("timed out waiting for runtime download job to become idle")
		return pluginsModule.RuntimeStatus{}
	}

	// 1. Per-request mirror_base must be forwarded into FetchManifestFn even when saved MarketSettings.MirrorBase is empty.
	payload, _ := json.Marshal(map[string]string{
		"manifest_url": "https://upstream.example/plugins-manifest.json",
		"mirror_base":  tlsSrv.URL + "/mirror",
	})
	dlReq := httptest.NewRequest(http.MethodPost, "/api/v1/plugins/airdrop/runtime/download", bytes.NewReader(payload))
	dlReq.RemoteAddr = "127.0.0.1:4321"
	dlRec := httptest.NewRecorder()
	handler.ServeHTTP(dlRec, dlReq)
	if dlRec.Code != http.StatusAccepted {
		t.Fatalf("POST /runtime/download with per-request mirror_base = %d: %s", dlRec.Code, dlRec.Body.String())
	}
	settled := pollUntilIdle()
	if settled.Progress.Error != "" {
		t.Fatalf("expected mirrored manifest + package download to succeed, got error: %s", settled.Progress.Error)
	}
	if settled.InstalledVersion != "0.4.2" {
		t.Fatalf("expected installed version 0.4.2, got %q", settled.InstalledVersion)
	}
	if len(requestedPaths) < 2 {
		t.Fatalf("expected mirrored manifest and zip requests on test server, got %v", requestedPaths)
	}

	// 2. Reject insecure http:// download_url inside manifest even when wrapped with HTTPS mirror_base.
	manifestDownloadURL = "http://insecure.example/airdrop-runtime.zip"
	requestedPaths = nil
	badReq := httptest.NewRequest(http.MethodPost, "/api/v1/plugins/airdrop/runtime/download", bytes.NewReader(payload))
	badReq.RemoteAddr = "127.0.0.1:4321"
	badRec := httptest.NewRecorder()
	handler.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusAccepted {
		t.Fatalf("POST /runtime/download = %d: %s", badRec.Code, badRec.Body.String())
	}
	failed := pollUntilIdle()
	if !strings.Contains(failed.Progress.Error, "https scheme is required") && !strings.Contains(failed.Progress.Error, "invalid remote url") {
		t.Fatalf("expected BuildMirroredURLFn to reject http:// download_url under https mirror, got %q", failed.Progress.Error)
	}
	for _, p := range requestedPaths {
		if strings.Contains(p, "insecure.example") {
			t.Fatalf("insecure download_url must never be requested through mirror: %v", requestedPaths)
		}
	}
}
