package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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

func TestSettingsTransactionSuccessAndReset(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var transitions []string
	var order []string
	store.AddApplier(func(previous, next Settings) error {
		order = append(order, "apply")
		transitions = append(transitions, fmt.Sprintf("%v->%v", previous.AutoStart, next.AutoStart))
		return nil
	})
	store.persist = func(value Settings) error {
		order = append(order, "persist")
		return store.saveValue(value)
	}
	var listenerCalls int
	store.AddListener(func(Settings) { listenerCalls++; order = append(order, "listener") })
	value := Defaults()
	value.AutoStart = true
	if _, err := store.Set(value); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Reset(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(transitions, ",") != "false->true,true->false" || strings.Join(order, ",") != "apply,persist,listener,apply,persist,listener" || listenerCalls != 2 || store.Get() != Defaults() {
		t.Fatalf("successful settings transaction state: transitions=%v order=%v listeners=%d value=%#v", transitions, order, listenerCalls, store.Get())
	}
}

func TestSettingsApplierFailureLeavesPersistedAndMemoryState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	store, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	failure := errors.New("injected applier failure")
	store.AddApplier(func(_, next Settings) error {
		if next.AutoStart {
			return failure
		}
		return nil
	})
	listenerCalls := 0
	store.AddListener(func(Settings) { listenerCalls++ })
	value := Defaults()
	value.AutoStart = true
	if _, err := store.Set(value); !errors.Is(err, failure) {
		t.Fatalf("unexpected applier error: %v", err)
	}
	if store.Get() != Defaults() || listenerCalls != 0 {
		t.Fatalf("failed applier changed store: value=%#v listeners=%d", store.Get(), listenerCalls)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, original) {
		t.Fatal("failed applier changed settings file")
	}
}

func TestSettingsAppliersRollbackInReverseIncludingFailure(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	for _, name := range []string{"a", "b", "c"} {
		name := name
		store.AddApplier(func(_, next Settings) error {
			if next.AutoStart {
				calls = append(calls, name+"+")
				if name == "c" {
					return errors.New("third applier failed")
				}
				return nil
			}
			calls = append(calls, name+"-")
			return nil
		})
	}
	value := Defaults()
	value.AutoStart = true
	if _, err := store.Set(value); err == nil {
		t.Fatal("failed applier transaction unexpectedly succeeded")
	}
	if strings.Join(calls, ",") != "a+,b+,c+,c-,b-,a-" {
		t.Fatalf("unexpected applier order: %v", calls)
	}
	if store.Get() != Defaults() {
		t.Fatalf("rollback changed in-memory settings: %#v", store.Get())
	}
}

func TestSettingsPersistenceFailureRollsBackExternalState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	store, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	failure := errors.New("injected persistence failure")
	store.persist = func(Settings) error { return failure }
	var calls []string
	store.AddApplier(func(_, next Settings) error {
		if next.AutoStart {
			calls = append(calls, "apply")
		} else {
			calls = append(calls, "rollback")
		}
		return nil
	})
	listenerCalls := 0
	store.AddListener(func(Settings) { listenerCalls++ })
	value := Defaults()
	value.AutoStart = true
	if _, err := store.Set(value); !errors.Is(err, failure) {
		t.Fatalf("unexpected persistence error: %v", err)
	}
	if strings.Join(calls, ",") != "apply,rollback" || store.Get() != Defaults() || listenerCalls != 0 {
		t.Fatalf("persistence rollback state: calls=%v value=%#v listeners=%d", calls, store.Get(), listenerCalls)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, original) {
		t.Fatal("persistence failure changed settings file")
	}
}

func TestSettingsRollbackFailureJoinsAndLogsErrors(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	primary := errors.New("primary persistence failure")
	rollback := errors.New("rollback failure")
	store.persist = func(Settings) error { return primary }
	store.AddApplier(func(_, next Settings) error {
		if next.AutoStart {
			return nil
		}
		return rollback
	})
	var logs bytes.Buffer
	store.SetLogger(slog.New(slog.NewTextHandler(&logs, nil)))
	value := Defaults()
	value.AutoStart = true
	_, err = store.Set(value)
	if !errors.Is(err, primary) || !errors.Is(err, rollback) {
		t.Fatalf("transaction errors were not joined: %v", err)
	}
	if !strings.Contains(logs.String(), "settings transaction rollback failed") || !strings.Contains(logs.String(), "rollback failure") {
		t.Fatalf("rollback failure was not logged: %s", logs.String())
	}
}

func TestSettingsTransactionsSerializeConcurrentSets(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	active, maximum := 0, 0
	store.AddApplier(func(_, _ Settings) error {
		mu.Lock()
		active++
		if active > maximum {
			maximum = active
		}
		runtime.Gosched()
		active--
		mu.Unlock()
		return nil
	})
	var wait sync.WaitGroup
	for index := 0; index < 16; index++ {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			value := Defaults()
			value.AutoStart = index%2 == 0
			if _, err := store.Set(value); err != nil {
				t.Errorf("concurrent Set failed: %v", err)
			}
		}(index)
	}
	wait.Wait()
	if maximum != 1 {
		t.Fatalf("settings appliers ran concurrently: maximum=%d", maximum)
	}
}

func TestSettingsHTTPApplierFailureUsesGenericError(t *testing.T) {
	module, err := New(config.SettingsConfig{StorePath: filepath.Join(t.TempDir(), "settings.json")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	module.store.AddApplier(func(_, _ Settings) error { return errors.New("C:\\secret\\registry path") })
	mux := http.NewServeMux()
	module.Routes(mux)
	body, _ := json.Marshal(Settings{Version: version, AutoStart: true})
	request := httptest.NewRequest(http.MethodPut, "/api/v1/settings", bytes.NewReader(body))
	request.RemoteAddr = "127.0.0.1:1234"
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Request-ID", "request-123")
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusInternalServerError || !strings.Contains(recorder.Body.String(), "failed to persist settings") || !strings.Contains(recorder.Body.String(), "request-123") || strings.Contains(recorder.Body.String(), "registry path") {
		t.Fatalf("settings applier error was exposed: status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	reset := httptest.NewRequest(http.MethodPost, "/api/v1/settings/reset", nil)
	reset.RemoteAddr = "127.0.0.1:1234"
	reset.Header.Set("X-Request-ID", "request-reset")
	resetRecorder := httptest.NewRecorder()
	mux.ServeHTTP(resetRecorder, reset)
	if resetRecorder.Code != http.StatusInternalServerError || !strings.Contains(resetRecorder.Body.String(), "failed to reset settings") || !strings.Contains(resetRecorder.Body.String(), "request-reset") || strings.Contains(resetRecorder.Body.String(), "registry path") {
		t.Fatalf("settings reset applier error was exposed: status=%d body=%s", resetRecorder.Code, resetRecorder.Body.String())
	}
}
