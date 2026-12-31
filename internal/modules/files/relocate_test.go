package files

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/config"
)

func TestDynamicReceiveDirAndSaveAsRelocation(t *testing.T) {
	base := t.TempDir()
	initialDir := filepath.Join(base, "recv-a")
	updatedDir := filepath.Join(base, "recv-b")
	customSaveDir := filepath.Join(base, "user-picked")

	cfg := config.Default().Files
	cfg.StorePath = filepath.Join(base, "files.json")
	cfg.ShareDir = filepath.Join(base, "shared")
	cfg.ReceiveDir = initialDir

	mod, err := New(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := mod.SetReceiveDir(updatedDir); err != nil {
		t.Fatalf("SetReceiveDir failed: %v", err)
	}
	if mod.store.ReceiveDir() != updatedDir {
		t.Fatalf("expected receive dir %q, got %q", updatedDir, mod.store.ReceiveDir())
	}

	prompted := make(chan string, 1)
	mod.SetAutoSaveReceiveProvider(func() bool { return false })
	mod.SetSaveAsPrompter(func(defaultDir, fileName string) (string, bool, error) {
		target := filepath.Join(customSaveDir, "renamed-"+fileName)
		prompted <- target
		return target, true, nil
	})

	receiver, err := mod.store.CreateReceiver(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("hello prismdock save-as flow")
	upload, _, err := mod.store.CreateUploadWithApprovalAndSession(receiver.Token, "demo.txt", int64(len(payload)), "", "key-1", "sess-1", true, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	mod.Routes(mux)

	req := httptest.NewRequest(http.MethodPut, "/receive/"+receiver.Token+"/uploads/"+upload.ID, bytes.NewReader(payload))
	req.Header.Set("Content-Range", "bytes 0-27/28")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload chunk status=%d body=%s", rec.Code, rec.Body.String())
	}

	select {
	case targetPath := <-prompted:
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if data, err := os.ReadFile(targetPath); err == nil && string(data) == string(payload) {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("relocated file did not appear at %q", targetPath)
	case <-time.After(2 * time.Second):
		t.Fatal("save-as prompter was not triggered when auto_save_receive_dir=false")
	}
}
