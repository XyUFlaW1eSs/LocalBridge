package brand

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBrandDefaultAndExternalOverride(t *testing.T) {
	def := Default()
	if def.ID != "procbridge" {
		t.Fatalf("expected default id procbridge, got %q", def.ID)
	}
	if def.AppName != "ProcBridge" {
		t.Fatalf("expected default app_name ProcBridge, got %q", def.AppName)
	}
	if def.AutostartKey != "ProcBridge" || def.DataDirName != "ProcBridge" {
		t.Fatalf("unexpected default keys: %+v", def)
	}

	dir := t.TempDir()
	overridePath := filepath.Join(dir, "brand.json")
	payload := `{"app_name":"MyCustomProxy","display_name_zh":"我的进程代理"}`
	if err := os.WriteFile(overridePath, []byte(payload), 0o600); err != nil {
		t.Fatalf("write override: %v", err)
	}

	loaded, err := Load(filepath.Join(dir, "missing.json"), overridePath)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if loaded.AppName != "MyCustomProxy" {
		t.Fatalf("expected overridden app_name MyCustomProxy, got %q", loaded.AppName)
	}
	if loaded.DisplayNameZH != "我的进程代理" {
		t.Fatalf("expected overridden display_name_zh, got %q", loaded.DisplayNameZH)
	}
	// Untouched fields must be preserved from default
	if loaded.ID != "procbridge" {
		t.Fatalf("expected default ID preserved, got %q", loaded.ID)
	}
	if loaded.DisplayNameEN != def.DisplayNameEN {
		t.Fatalf("expected default DisplayNameEN preserved, got %q", loaded.DisplayNameEN)
	}
}
