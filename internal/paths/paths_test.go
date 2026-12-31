package paths

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/config"
)

func TestResolveUserProfileDefault(t *testing.T) {
	cfgRoot := filepath.Join(t.TempDir(), "AppData", "Roaming")
	homeRoot := filepath.Join(t.TempDir(), "Users", "Alice")
	layout := resolveWithEnv(
		`C:\Program Files\PrismDock`,
		"PrismDock",
		func(string) string { return "" },
		func() (string, error) { return cfgRoot, nil },
		func() (string, error) { return homeRoot, nil },
	)
	if layout.Portable {
		t.Fatal("expected non-portable default layout")
	}
	if layout.RootDir != filepath.Join(cfgRoot, "PrismDock") {
		t.Fatalf("unexpected RootDir: %q", layout.RootDir)
	}
	if layout.DataDir != filepath.Join(cfgRoot, "PrismDock", "data") {
		t.Fatalf("unexpected DataDir: %q", layout.DataDir)
	}
	if layout.PluginsDataDir != filepath.Join(cfgRoot, "PrismDock", "plugins") {
		t.Fatalf("unexpected PluginsDataDir: %q", layout.PluginsDataDir)
	}
	if layout.DefaultReceiveDir != filepath.Join(homeRoot, "Downloads", "PrismDock") {
		t.Fatalf("unexpected DefaultReceiveDir: %q", layout.DefaultReceiveDir)
	}
}

func TestResolvePortableMode(t *testing.T) {
	exeDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(exeDir, "portable.flag"), nil, 0o600); err != nil {
		t.Fatalf("write portable.flag: %v", err)
	}
	layout := resolveWithEnv(
		exeDir,
		"PrismDock",
		func(string) string { return "" },
		func() (string, error) { return `C:\ShouldNotUse`, nil },
		func() (string, error) { return `C:\ShouldNotUse`, nil },
	)
	if !layout.Portable {
		t.Fatal("expected portable layout when portable.flag exists")
	}
	if layout.DataDir != filepath.Join(exeDir, "data") {
		t.Fatalf("unexpected portable DataDir: %q", layout.DataDir)
	}
}

func TestApplyToConfigRebasesRelativeAndPreservesAbsolute(t *testing.T) {
	cfg := config.Default()
	customAbs := filepath.Join(t.TempDir(), "custom-creds.json")
	cfg.Security.CredentialStorePath = customAbs

	layout := Layout{
		DataDir:           filepath.Join(t.TempDir(), "Roaming", "PrismDock", "data"),
		DefaultReceiveDir: filepath.Join(t.TempDir(), "Downloads", "PrismDock"),
	}
	ApplyToConfig(&cfg, layout)

	if cfg.Settings.StorePath != filepath.Join(layout.DataDir, "settings.json") {
		t.Fatalf("settings store path not rebased: %q", cfg.Settings.StorePath)
	}
	if cfg.Files.ReceiveDir != layout.DefaultReceiveDir {
		t.Fatalf("default receive dir not rebased to Downloads: %q", cfg.Files.ReceiveDir)
	}
	if cfg.Security.CredentialStorePath != customAbs {
		t.Fatalf("explicit absolute path should be preserved, got %q", cfg.Security.CredentialStorePath)
	}
}

func TestMigrateLegacyDataCopiesOnlyMissing(t *testing.T) {
	legacy := t.TempDir()
	targetRoot := t.TempDir()
	target := Layout{DataDir: filepath.Join(targetRoot, "data")}

	if err := os.WriteFile(filepath.Join(legacy, "settings.json"), []byte(`{"version":1,"auto_start":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "plugins.json"), []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(target.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Pre-populate settings.json in target so it must NOT be overwritten
	if err := os.WriteFile(filepath.Join(target.DataDir, "settings.json"), []byte(`{"version":1,"auto_start":false}`), 0o600); err != nil {
		t.Fatal(err)
	}

	migrated := MigrateLegacyData([]string{legacy}, target)
	if len(migrated) != 1 || migrated[0] != "plugins.json" {
		t.Fatalf("expected only plugins.json migrated, got %v", migrated)
	}
	got, err := os.ReadFile(filepath.Join(target.DataDir, "settings.json"))
	if err != nil || string(got) != `{"version":1,"auto_start":false}` {
		t.Fatalf("existing target settings.json was overwritten: %q %v", string(got), err)
	}
}
