package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/config"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/credentials"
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

func TestAppAggregatesModuleMetadataAndPreservesAuthBoundaries(t *testing.T) {
	cfg := newAppTestConfig(t)
	application, err := NewWithOptions(cfg, Options{})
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
		{http.MethodGet, "/api/v1/clipboard/status", "127.0.0.1:1234", http.StatusOK},
		{http.MethodGet, "/api/v1/clipboard/status", "192.168.1.10:1234", http.StatusUnauthorized},
		{http.MethodGet, "/api/v1/clipboard/latest", "127.0.0.1:1234", http.StatusUnauthorized},
		{http.MethodPost, "/api/v1/clipboard", "127.0.0.1:1234", http.StatusUnauthorized},
		{http.MethodGet, "/api/v1/files/shares", "127.0.0.1:1234", http.StatusOK},
		{http.MethodGet, "/api/v1/settings", "127.0.0.1:1234", http.StatusOK},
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

	application, err := NewWithOptions(cfg, Options{})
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
		"device.registry",
		"device.pairing",
		"device.discovery",
		"device.token.rotate",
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
