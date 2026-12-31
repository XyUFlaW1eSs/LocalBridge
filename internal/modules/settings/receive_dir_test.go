package settings

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/config"
)

func TestReceiveDirAndAutoSaveSettings(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "settings.json")
	defaultRecv := filepath.Join(dir, "default-received")
	customRecv := filepath.Join(dir, "custom-received")
	if err := os.MkdirAll(customRecv, 0o700); err != nil {
		t.Fatal(err)
	}

	// Legacy settings.json without auto_save_receive_dir must default AutoSaveReceiveDir to true.
	if err := os.WriteFile(storePath, []byte(`{"version":1,"auto_accept":true,"notification_sound":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	mod, err := New(config.SettingsConfig{StorePath: storePath}, nil)
	if err != nil {
		t.Fatalf("New settings module: %v", err)
	}
	mod.SetReceiveDirConfig(defaultRecv, func(title, initial string) (string, bool, error) {
		return customRecv, true, nil
	})
	if !mod.Store().Get().AutoSaveReceiveDir {
		t.Fatal("legacy settings without auto_save_receive_dir must default to true")
	}
	if mod.EffectiveReceiveDir() != defaultRecv {
		t.Fatalf("expected effective dir %q, got %q", defaultRecv, mod.EffectiveReceiveDir())
	}

	mux := http.NewServeMux()
	mod.Routes(mux)

	// Pick receive dir endpoint.
	pickReq := httptest.NewRequest(http.MethodPost, "/api/v1/settings/pick-receive-dir", nil)
	pickReq.RemoteAddr = "127.0.0.1:1234"
	pickRec := httptest.NewRecorder()
	mux.ServeHTTP(pickRec, pickReq)
	if pickRec.Code != http.StatusOK {
		t.Fatalf("pick-receive-dir status=%d body=%s", pickRec.Code, pickRec.Body.String())
	}
	var pickResp struct {
		Selected bool   `json:"selected"`
		Path     string `json:"path"`
	}
	if err := json.Unmarshal(pickRec.Body.Bytes(), &pickResp); err != nil {
		t.Fatal(err)
	}
	if !pickResp.Selected || pickResp.Path != customRecv {
		t.Fatalf("unexpected pick response: %+v", pickResp)
	}

	// Save custom receive_dir and auto_save_receive_dir=false.
	payload, _ := json.Marshal(map[string]any{
		"version":               1,
		"receive_dir":           customRecv,
		"auto_save_receive_dir": false,
	})
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/settings", bytes.NewReader(payload))
	putReq.RemoteAddr = "127.0.0.1:1234"
	putRec := httptest.NewRecorder()
	mux.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/settings failed: %d %s", putRec.Code, putRec.Body.String())
	}
	if mod.Store().Get().AutoSaveReceiveDir {
		t.Fatal("expected AutoSaveReceiveDir=false after save")
	}
	if mod.EffectiveReceiveDir() != customRecv {
		t.Fatalf("expected EffectiveReceiveDir=%q, got %q", customRecv, mod.EffectiveReceiveDir())
	}

	// Reject relative or UNC paths.
	for _, bad := range []string{"relative/path", `\\server\share\dir`} {
		badPayload, _ := json.Marshal(map[string]any{"version": 1, "receive_dir": bad})
		badReq := httptest.NewRequest(http.MethodPut, "/api/v1/settings", bytes.NewReader(badPayload))
		badReq.RemoteAddr = "127.0.0.1:1234"
		badRec := httptest.NewRecorder()
		mux.ServeHTTP(badRec, badReq)
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for invalid receive_dir %q, got %d", bad, badRec.Code)
		}
	}
}
