package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/config"
)

func TestSettingsPersistenceAndReset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	store, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	value := Defaults()
	value.AutoStart = true
	listenerCalls := 0
	store.AddListener(func(updated Settings) {
		listenerCalls++
		if !updated.AutoStart {
			t.Errorf("listener received stale settings: %#v", updated)
		}
	})
	if _, err := store.Set(value); err != nil {
		t.Fatal(err)
	}
	if listenerCalls != 1 {
		t.Fatalf("settings listener calls=%d", listenerCalls)
	}
	reloaded, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.Get().AutoStart {
		t.Fatal("settings did not persist")
	}
	reset, err := reloaded.Reset()
	if err != nil {
		t.Fatal(err)
	}
	if reset.AutoStart || reset.Version != version {
		t.Fatalf("unexpected defaults: %#v", reset)
	}
}

func TestSettingsResetNotifiesWithPersistedDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	store, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	value := Defaults()
	value.AutoStart = true
	value.ExplorerContextMenu = true
	if _, err := store.Set(value); err != nil {
		t.Fatal(err)
	}
	var updates []Settings
	store.AddListener(func(updated Settings) { updates = append(updates, updated) })
	reset, err := store.Reset()
	if err != nil {
		t.Fatal(err)
	}
	if len(updates) != 1 || updates[0] != Defaults() || reset != Defaults() || reset.AutoStart || reset.ExplorerContextMenu {
		t.Fatalf("reset listener did not receive persisted defaults: updates=%#v reset=%#v", updates, reset)
	}
}

func TestSettingsRecoveryPreservesInvalidContent(t *testing.T) {
	cases := []struct {
		name   string
		data   []byte
		reason string
	}{
		{name: "malformed", data: []byte(`{"version":1,`), reason: "malformed"},
		{name: "future version", data: []byte(`{"version":2,"auto_start":true}`), reason: "unsupported_version"},
		{name: "oversized", data: bytes.Repeat([]byte("x"), maxStoreBytes+1), reason: "oversized"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "settings.json")
			if err := os.WriteFile(path, tc.data, 0o600); err != nil {
				t.Fatal(err)
			}

			store, err := NewStore(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := store.RecoveryState(); !got.Recovered || got.Reason != tc.reason {
				t.Fatalf("unexpected recovery state: %#v", got)
			}
			if got := store.Get(); got != Defaults() {
				t.Fatalf("recovery did not install defaults: %#v", got)
			}
			persisted, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Equal(persisted, tc.data) || !bytes.Contains(persisted, []byte(`"version": 1`)) {
				t.Fatalf("defaults were not persisted: %s", persisted)
			}

			backups, err := filepath.Glob(filepath.Join(dir, ".localbridge-settings-recovery-*.json"))
			if err != nil {
				t.Fatal(err)
			}
			if len(backups) != 1 {
				t.Fatalf("recovery backup count=%d, files=%v", len(backups), backups)
			}
			backup, err := os.ReadFile(backups[0])
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(backup, tc.data) {
				t.Fatal("recovery backup did not preserve the original bytes")
			}
		})
	}
}

func TestSettingsRecoveryBackupFailurePreservesOriginal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	original := []byte(`{"version":1,`)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := newStore(path, func([]byte) error { return errors.New("injected backup failure") })
	if err == nil {
		t.Fatal("recovery unexpectedly continued after backup failure")
	}
	if !strings.Contains(err.Error(), "preserve original") {
		t.Fatalf("unexpected recovery failure: %v", err)
	}
	if strings.Contains(err.Error(), dir) {
		t.Fatalf("recovery failure leaked the settings path: %v", err)
	}
	after, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !bytes.Equal(after, original) {
		t.Fatal("original settings changed after backup failure")
	}
}

func TestSettingsModuleLogsRecoveryOnceWithoutSensitiveDetails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	original := []byte(`{"version":1,"lan_address":"private-marker",`)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	if _, err := New(config.SettingsConfig{StorePath: path}, logger); err != nil {
		t.Fatal(err)
	}
	text := logs.String()
	if strings.Count(text, "settings store recovered") != 1 {
		t.Fatalf("recovery warning count=%d: %s", strings.Count(text, "settings store recovered"), text)
	}
	if strings.Contains(text, dir) || strings.Contains(text, "private-marker") {
		t.Fatalf("recovery warning leaked sensitive details: %s", text)
	}
}

func TestSettingsOrdinaryFilesystemErrorsStillFail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings-directory")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := NewStore(path); err == nil {
		t.Fatal("directory settings path unexpectedly recovered")
	}
}

func TestSettingsResetFailureDoesNotNotifyListener(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	store, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	listenerCalls := 0
	store.AddListener(func(Settings) { listenerCalls++ })
	invalidTarget := filepath.Join(t.TempDir(), "settings-directory")
	if err := os.Mkdir(invalidTarget, 0o700); err != nil {
		t.Fatal(err)
	}
	store.path = invalidTarget
	if _, err := store.Reset(); err == nil {
		t.Fatal("reset unexpectedly persisted over a directory")
	}
	if listenerCalls != 0 {
		t.Fatalf("reset failure notified listener %d times", listenerCalls)
	}
}

func TestSettingsHTTPAndRemoteBoundary(t *testing.T) {
	module, err := New(config.SettingsConfig{StorePath: filepath.Join(t.TempDir(), "settings.json")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	module.Routes(mux)
	remote := httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil)
	remote.RemoteAddr = "192.168.1.9:1234"
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, remote)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("remote settings status=%d", recorder.Code)
	}
	body, _ := json.Marshal(Settings{Version: version, AutoStart: true})
	request := httptest.NewRequest(http.MethodPut, "/api/v1/settings", bytes.NewReader(body))
	request.RemoteAddr = "127.0.0.1:1234"
	request.Header.Set("Content-Type", "application/json")
	recorder = httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("local settings update status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}
