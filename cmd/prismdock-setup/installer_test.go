package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/modules/settings"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/paths"
)

func buildTestSFX(t *testing.T, files map[string]string, meta SetupMeta) string {
	t.Helper()
	var buf bytes.Buffer
	stub := []byte("MZ-FAKE-STUB-PREFIX-FOR-TEST")
	buf.Write(stub)
	meta.StubBytes = int64(len(stub))

	zw := zip.NewWriter(&buf)
	metaRaw, _ := json.Marshal(meta)
	mw, err := zw.Create(setupMetaFileName)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = mw.Write(metaRaw)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(content))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	sfxPath := filepath.Join(t.TempDir(), "PrismDock-Setup-test.exe")
	if err := os.WriteFile(sfxPath, buf.Bytes(), 0o755); err != nil {
		t.Fatal(err)
	}
	return sfxPath
}

func TestOpenSelfExtractingPayloadAndExtractSafely(t *testing.T) {
	sfx := buildTestSFX(t, map[string]string{
		"prismdock.exe":         "fake-exe",
		"brand.json":            `{"id":"prismdock","app_name":"PrismDock","data_dir_name":"PrismDock"}`,
		"plugins/demo/tool.txt": "hello plugin",
	}, SetupMeta{
		AppName: "PrismDock",
		BrandID: "prismdock",
		Version: "v0.4.0",
		Variant: "lite",
		MainExe: "prismdock.exe",
	})

	zr, f, meta, err := openPayloadArchive(sfx)
	if err != nil {
		t.Fatalf("openPayloadArchive failed: %v", err)
	}
	defer f.Close()
	if meta.AppName != "PrismDock" || meta.Version != "v0.4.0" || meta.StubBytes <= 0 {
		t.Fatalf("unexpected setup meta: %+v", meta)
	}

	dest := filepath.Join(t.TempDir(), "install")
	written, err := extractPayloadSafely(zr, dest, nil)
	if err != nil {
		t.Fatalf("extractPayloadSafely failed: %v", err)
	}
	if written != 3 {
		t.Fatalf("expected 3 extracted files, got %d", written)
	}
	if data, err := os.ReadFile(filepath.Join(dest, "plugins", "demo", "tool.txt")); err != nil || string(data) != "hello plugin" {
		t.Fatalf("extracted nested file mismatch: %q %v", string(data), err)
	}

	// Verify uninstaller stub extraction strips ZIP payload cleanly.
	uninstPath, err := writeUninstallerStub(sfx, meta.StubBytes, dest)
	if err != nil {
		t.Fatalf("writeUninstallerStub failed: %v", err)
	}
	uninstData, err := os.ReadFile(uninstPath)
	if err != nil || string(uninstData) != "MZ-FAKE-STUB-PREFIX-FOR-TEST" {
		t.Fatalf("unexpected uninstaller stub content: %q %v", string(uninstData), err)
	}
}

func TestExtractPayloadRejectsZipSlip(t *testing.T) {
	sfx := buildTestSFX(t, map[string]string{
		"../escape.txt": "evil",
	}, SetupMeta{AppName: "PrismDock"})

	zr, f, _, err := openPayloadArchive(sfx)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	if _, err := extractPayloadSafely(zr, filepath.Join(t.TempDir(), "dest"), nil); err == nil {
		t.Fatal("expected Zip-Slip archive entry to be rejected")
	}
}

func TestApplyUserSettingsWritesReceiveDirAndAutoSaveSwitch(t *testing.T) {
	root := t.TempDir()
	recv := filepath.Join(t.TempDir(), "MyReceives")
	layout := paths.Layout{
		RootDir: root,
		DataDir: filepath.Join(root, "data"),
	}
	err := applyUserSettings(layout, InstallRequest{
		ReceiveDir:          recv,
		AutoSaveReceiveDir:  false,
		AutoStart:           true,
		ExplorerContextMenu: true,
	})
	if err != nil {
		t.Fatalf("applyUserSettings failed: %v", err)
	}
	store, err := settings.NewStore(filepath.Join(layout.DataDir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	got := store.Get()
	if got.ReceiveDir != recv || got.AutoSaveReceiveDir || !got.AutoStart || !got.ExplorerContextMenu {
		t.Fatalf("unexpected persisted installer settings: %+v", got)
	}
}
