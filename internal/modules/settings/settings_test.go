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

func TestDefaultsOnlyEnableNotificationSounds(t *testing.T) {
	defaults := Defaults()
	if defaults.AutoStart || defaults.MinimizeToTray || defaults.ExplorerContextMenu || defaults.AutoAccept || defaults.LANAddress != "" {
		t.Fatalf("unexpected enabled non-sound defaults: %#v", defaults)
	}
	if defaults.TrayMemoryMode != TrayMemoryModeDelayedRelease {
		t.Fatalf("default tray_memory_mode=%q, want %q", defaults.TrayMemoryMode, TrayMemoryModeDelayedRelease)
	}
	if !defaults.NotificationSound || !defaults.SendSound || !defaults.ReceiveSound {
		t.Fatalf("expected sound defaults to remain enabled: %#v", defaults)
	}
}

func TestSettingsRuntimeApplyDiscardAndPersistLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	store, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if store.HasUnsavedChanges() {
		t.Fatal("fresh store reported unsaved changes")
	}
	var applied []Settings
	store.AddApplier(func(_, next Settings) error {
		applied = append(applied, next)
		return nil
	})
	var notified []Settings
	store.AddListener(func(updated Settings) {
		notified = append(notified, updated)
	})

	runtimeValue := Defaults()
	runtimeValue.ExplorerContextMenu = true
	runtimeValue.AutoStart = true
	got, err := store.Apply(runtimeValue)
	if err != nil {
		t.Fatal(err)
	}
	if !got.ExplorerContextMenu || !store.Get().ExplorerContextMenu || !store.HasUnsavedChanges() {
		t.Fatalf("runtime apply did not update live state: got=%#v saved=%#v", got, store.Saved())
	}
	if store.Saved() != Defaults() || len(applied) != 1 || len(notified) != 1 {
		t.Fatalf("runtime apply mutated saved state or skipped callbacks: saved=%#v applied=%d notified=%d", store.Saved(), len(applied), len(notified))
	}

	reloaded, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Get() != Defaults() {
		t.Fatalf("runtime apply unexpectedly persisted to disk: %#v", reloaded.Get())
	}

	discarded, err := store.Discard()
	if err != nil {
		t.Fatal(err)
	}
	if discarded != Defaults() || store.Get() != Defaults() || store.HasUnsavedChanges() || len(applied) != 2 || len(notified) != 2 {
		t.Fatalf("discard did not restore saved state: discarded=%#v live=%#v applied=%d notified=%d", discarded, store.Get(), len(applied), len(notified))
	}
	if err := store.RestoreSaved(); err != nil {
		t.Fatal(err)
	}
	if len(applied) != 2 {
		t.Fatalf("RestoreSaved invoked applier when no unsaved changes existed: applied=%d", len(applied))
	}

	if _, err := store.Apply(runtimeValue); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyDefaults(); err != nil {
		t.Fatal(err)
	}
	if store.HasUnsavedChanges() {
		t.Fatal("ApplyDefaults back to Defaults still reported unsaved changes")
	}

	if _, err := store.Apply(runtimeValue); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Set(runtimeValue); err != nil {
		t.Fatal(err)
	}
	if store.HasUnsavedChanges() || store.Saved() != runtimeValue {
		t.Fatalf("Set did not promote runtime settings to saved: saved=%#v unsaved=%v", store.Saved(), store.HasUnsavedChanges())
	}
	reloaded, err = NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Get() != runtimeValue {
		t.Fatalf("persisted settings mismatch after Set: %#v", reloaded.Get())
	}
}

func TestSettingsRuntimeApplyFailureRollsBackWithoutPersisting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	store, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	failure := errors.New("injected runtime applier failure")
	store.AddApplier(func(_, next Settings) error {
		calls = append(calls, fmt.Sprintf("a:%v", next.ExplorerContextMenu))
		return nil
	})
	store.AddApplier(func(_, next Settings) error {
		calls = append(calls, fmt.Sprintf("b:%v", next.ExplorerContextMenu))
		if next.ExplorerContextMenu {
			return failure
		}
		return nil
	})
	next := Defaults()
	next.ExplorerContextMenu = true
	if _, err := store.Apply(next); !errors.Is(err, failure) {
		t.Fatalf("unexpected Apply error: %v", err)
	}
	if store.Get() != Defaults() || store.HasUnsavedChanges() {
		t.Fatalf("failed runtime Apply mutated store: live=%#v unsaved=%v", store.Get(), store.HasUnsavedChanges())
	}
	if strings.Join(calls, ",") != "a:true,b:true,b:false,a:false" {
		t.Fatalf("unexpected rollback order: %v", calls)
	}
}

func TestSettingsRuntimeHTTPWorkflowAndSecurity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	module, err := New(config.SettingsConfig{StorePath: path}, nil)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	module.Routes(mux)

	for _, tc := range []struct {
		method string
		target string
	}{
		{http.MethodPut, "/api/v1/settings/runtime"},
		{http.MethodPost, "/api/v1/settings/runtime/reset"},
		{http.MethodPost, "/api/v1/settings/runtime/discard"},
	} {
		remote := httptest.NewRequest(tc.method, tc.target, bytes.NewReader([]byte(`{"version":1}`)))
		remote.RemoteAddr = "192.168.1.9:1234"
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, remote)
		if recorder.Code != http.StatusForbidden {
			t.Fatalf("remote %s %s status=%d", tc.method, tc.target, recorder.Code)
		}
	}

	body, _ := json.Marshal(Settings{Version: version, ExplorerContextMenu: true, NotificationSound: true, SendSound: true, ReceiveSound: true})
	applyReq := httptest.NewRequest(http.MethodPut, "/api/v1/settings/runtime", bytes.NewReader(body))
	applyReq.RemoteAddr = "127.0.0.1:1234"
	applyReq.Header.Set("Content-Type", "application/json")
	applyRec := httptest.NewRecorder()
	mux.ServeHTTP(applyRec, applyReq)
	if applyRec.Code != http.StatusOK {
		t.Fatalf("runtime apply status=%d body=%s", applyRec.Code, applyRec.Body.String())
	}
	var view SettingsView
	if err := json.Unmarshal(applyRec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if !view.ExplorerContextMenu || !view.HasUnsavedChanges {
		t.Fatalf("unexpected runtime apply view: %#v", view)
	}

	discardReq := httptest.NewRequest(http.MethodPost, "/api/v1/settings/runtime/discard", nil)
	discardReq.RemoteAddr = "127.0.0.1:1234"
	discardRec := httptest.NewRecorder()
	mux.ServeHTTP(discardRec, discardReq)
	if discardRec.Code != http.StatusOK {
		t.Fatalf("runtime discard status=%d body=%s", discardRec.Code, discardRec.Body.String())
	}
	if err := json.Unmarshal(discardRec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.ExplorerContextMenu || view.HasUnsavedChanges {
		t.Fatalf("unexpected runtime discard view: %#v", view)
	}

	persisted := Defaults()
	persisted.AutoAccept = true
	if _, err := module.Store().Set(persisted); err != nil {
		t.Fatal(err)
	}
	resetReq := httptest.NewRequest(http.MethodPost, "/api/v1/settings/runtime/reset", nil)
	resetReq.RemoteAddr = "127.0.0.1:1234"
	resetRec := httptest.NewRecorder()
	mux.ServeHTTP(resetRec, resetReq)
	if resetRec.Code != http.StatusOK {
		t.Fatalf("runtime reset status=%d body=%s", resetRec.Code, resetRec.Body.String())
	}
	if err := json.Unmarshal(resetRec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.AutoAccept || !view.HasUnsavedChanges || module.Store().Saved() != persisted {
		t.Fatalf("runtime reset did not keep saved snapshot separate: view=%#v saved=%#v", view, module.Store().Saved())
	}

	module.Store().AddApplier(func(_, _ Settings) error { return errors.New(`C:\secret\registry path`) })
	errReq := httptest.NewRequest(http.MethodPut, "/api/v1/settings/runtime", bytes.NewReader(body))
	errReq.RemoteAddr = "127.0.0.1:1234"
	errReq.Header.Set("Content-Type", "application/json")
	errReq.Header.Set("X-Request-ID", "runtime-err-1")
	errRec := httptest.NewRecorder()
	mux.ServeHTTP(errRec, errReq)
	if errRec.Code != http.StatusInternalServerError || !strings.Contains(errRec.Body.String(), "failed to apply settings") || !strings.Contains(errRec.Body.String(), "runtime-err-1") || strings.Contains(errRec.Body.String(), "registry path") {
		t.Fatalf("runtime apply exposed internal error: status=%d body=%s", errRec.Code, errRec.Body.String())
	}
}

func TestTrayMemoryModeBackwardCompatibilityAndValidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{name: "missing field", raw: `{"version":1,"minimize_to_tray":true,"notification_sound":true,"send_sound":true,"receive_sound":true}`},
		{name: "empty field", raw: `{"version":1,"minimize_to_tray":true,"tray_memory_mode":"","notification_sound":true,"send_sound":true,"receive_sound":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.json")
			if err := os.WriteFile(path, []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			store, err := NewStore(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := store.RecoveryState(); got.Recovered {
				t.Fatalf("legacy settings unexpectedly triggered recovery: %#v", got)
			}
			if got := store.Get().TrayMemoryMode; got != TrayMemoryModeDelayedRelease {
				t.Fatalf("loaded tray_memory_mode=%q, want %q", got, TrayMemoryModeDelayedRelease)
			}
			if store.HasUnsavedChanges() {
				t.Fatal("normalized legacy settings reported unsaved changes")
			}
		})
	}

	t.Run("corrupted tray_memory_mode recovers to defaults", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(path, []byte(`{"version":1,"tray_memory_mode":"bogus"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		store, err := NewStore(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := store.RecoveryState(); !got.Recovered || got.Reason != "invalid_tray_memory_mode" {
			t.Fatalf("unexpected recovery state: %#v", got)
		}
		if store.Get() != Defaults() {
			t.Fatalf("recovered settings=%#v, want defaults=%#v", store.Get(), Defaults())
		}
	})

	t.Run("http validation and normalization", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		module, err := New(config.SettingsConfig{StorePath: path}, nil)
		if err != nil {
			t.Fatal(err)
		}
		mux := http.NewServeMux()
		module.Routes(mux)

		// Omitted tray_memory_mode normalizes to delayed_release.
		omittedReq := httptest.NewRequest(http.MethodPut, "/api/v1/settings", strings.NewReader(`{"version":1,"minimize_to_tray":true}`))
		omittedReq.RemoteAddr = "127.0.0.1:1234"
		omittedRec := httptest.NewRecorder()
		mux.ServeHTTP(omittedRec, omittedReq)
		if omittedRec.Code != http.StatusOK {
			t.Fatalf("omitted mode status=%d body=%s", omittedRec.Code, omittedRec.Body.String())
		}
		var view SettingsView
		if err := json.Unmarshal(omittedRec.Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		if view.TrayMemoryMode != TrayMemoryModeDelayedRelease {
			t.Fatalf("omitted tray_memory_mode=%q, want %q", view.TrayMemoryMode, TrayMemoryModeDelayedRelease)
		}

		// All valid enum modes succeed across runtime apply and persisted set, and discard/reset work.
		for _, mode := range []string{TrayMemoryModeHide, TrayMemoryModeImmediateRelease, TrayMemoryModeDelayedRelease} {
			payload := fmt.Sprintf(`{"version":1,"minimize_to_tray":true,"tray_memory_mode":%q}`, mode)
			req := httptest.NewRequest(http.MethodPut, "/api/v1/settings/runtime", strings.NewReader(payload))
			req.RemoteAddr = "127.0.0.1:1234"
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("runtime mode %q status=%d body=%s", mode, rec.Code, rec.Body.String())
			}
			if got := module.Store().Get().TrayMemoryMode; got != mode {
				t.Fatalf("store mode=%q, want %q", got, mode)
			}
		}

		discardReq := httptest.NewRequest(http.MethodPost, "/api/v1/settings/runtime/discard", nil)
		discardReq.RemoteAddr = "127.0.0.1:1234"
		discardRec := httptest.NewRecorder()
		mux.ServeHTTP(discardRec, discardReq)
		if discardRec.Code != http.StatusOK || module.Store().Get().TrayMemoryMode != TrayMemoryModeDelayedRelease {
			t.Fatalf("discard failed: status=%d mode=%q", discardRec.Code, module.Store().Get().TrayMemoryMode)
		}

		// Non-empty invalid values return 400 Bad Request on both endpoints.
		for _, endpoint := range []string{"/api/v1/settings", "/api/v1/settings/runtime"} {
			for _, badMode := range []string{"invalid", "HIDE", " "} {
				payload := fmt.Sprintf(`{"version":1,"tray_memory_mode":%q}`, badMode)
				req := httptest.NewRequest(http.MethodPut, endpoint, strings.NewReader(payload))
				req.RemoteAddr = "127.0.0.1:1234"
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("%s with %q returned status=%d, want 400 (body=%s)", endpoint, badMode, rec.Code, rec.Body.String())
				}
			}
		}
	})
}
