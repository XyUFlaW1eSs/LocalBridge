package brand

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultBrandIsPrismDock(t *testing.T) {
	b := Default()
	if b.AppName != "PrismDock" {
		t.Fatalf("expected default AppName PrismDock, got %q", b.AppName)
	}
	if b.ID != "prismdock" {
		t.Fatalf("expected default ID prismdock, got %q", b.ID)
	}
	if b.DataDirName != "PrismDock" {
		t.Fatalf("expected default DataDirName PrismDock, got %q", b.DataDirName)
	}
	if b.ServiceName != "PrismDockService" {
		t.Fatalf("expected default ServiceName PrismDockService, got %q", b.ServiceName)
	}
	if b.PipePath() != `\\.\pipe\prismdock-service` {
		t.Fatalf("unexpected pipe path: %q", b.PipePath())
	}
	if b.ExplorerLabel() != "使用 PrismDock 发送" {
		t.Fatalf("unexpected explorer label: %q", b.ExplorerLabel())
	}
}

func TestLoadOverrideAndFallbackDerivation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "brand.json")
	if err := os.WriteFile(path, []byte(`{
		"id": "MyHub",
		"app_name": "MyHub",
		"data_dir_name": "MyHubData",
		"service_name": "MyHubSvc"
	}`), 0o600); err != nil {
		t.Fatalf("write brand.json: %v", err)
	}
	b, err := Load(filepath.Join(dir, "missing.json"), path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if b.ID != "myhub" || b.AppName != "MyHub" || b.DataDirName != "MyHubData" || b.ServiceName != "MyHubSvc" {
		t.Fatalf("unexpected merged brand: %+v", b)
	}
	if b.ExplorerLabel() != "使用 MyHub 发送" {
		t.Fatalf("unexpected explorer label: %q", b.ExplorerLabel())
	}
}

func TestNormalizeSanitizesUnsafeNames(t *testing.T) {
	b := Normalize(Brand{
		AppName:         "SafeApp",
		DataDirName:     "../evil\\path",
		ServicePipeName: "bad/pipe:name",
	})
	if b.DataDirName == "../evil\\path" || b.DataDirName == "" {
		t.Fatalf("expected sanitized DataDirName, got %q", b.DataDirName)
	}
	if b.ServicePipeName != "badpipename" {
		t.Fatalf("expected sanitized ServicePipeName, got %q", b.ServicePipeName)
	}
}

func TestLoadMalformedReturnsError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "brand.json")
	if err := os.WriteFile(path, []byte(`{invalid`), 0o600); err != nil {
		t.Fatalf("write malformed brand: %v", err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected error for malformed brand.json")
	}
}
