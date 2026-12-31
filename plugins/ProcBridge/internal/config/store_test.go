package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigStoreAtomicSaveAndReload(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")

	store, err := NewStore(cfgPath)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	cfg := store.Get()
	if cfg.Version != 1 {
		t.Fatalf("expected version 1, got %d", cfg.Version)
	}
	if cfg.Rules == nil {
		t.Fatal("expected non-nil empty Rules slice")
	}
	if len(cfg.Upstreams) < 2 {
		t.Fatalf("expected default upstreams (39132 and 39133), got %d", len(cfg.Upstreams))
	}

	cfg.Brand.AppName = "RenamedBridge"
	cfg.Rules = []Rule{
		{
			ID:          "r1",
			Name:        "Cursor IDE",
			Enabled:     true,
			Priority:    10,
			MatchType:   MatchProcessName,
			Pattern:     "cursor.exe",
			Protocol:    ProtocolBoth,
			Action:      ActionProxy,
			UpstreamID:  "clash_airport_b",
			SniffDomain: true,
		},
	}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	reloaded, err := NewStore(cfgPath)
	if err != nil {
		t.Fatalf("reload NewStore: %v", err)
	}
	got := reloaded.Get()
	if got.Brand.AppName != "RenamedBridge" {
		t.Fatalf("expected persisted brand name RenamedBridge, got %q", got.Brand.AppName)
	}
	if len(got.Rules) != 1 || got.Rules[0].Pattern != "cursor.exe" {
		t.Fatalf("unexpected reloaded rules: %+v", got.Rules)
	}
}

func TestConfigStoreCorruptedRecoveryBackup(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte("{broken json"), 0o600); err != nil {
		t.Fatalf("write corrupt file: %v", err)
	}

	store, err := NewStore(cfgPath)
	if err != nil {
		t.Fatalf("expected corrupt config to recover cleanly, got error: %v", err)
	}
	if !store.Recovered() {
		t.Fatal("expected Recovered() to be true")
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	foundBackup := false
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "config.json.corrupt-") {
			foundBackup = true
			break
		}
	}
	if !foundBackup {
		t.Fatal("expected corrupted backup file to be created")
	}
}

func TestConfigValidationRejectsInvalidPortsAndDuplicateIDs(t *testing.T) {
	cfg := Default()
	cfg.Upstreams[0].Port = 70000
	if err := Validate(cfg); err == nil {
		t.Fatal("expected error for invalid upstream port")
	}

	cfg = Default()
	cfg.Upstreams = append(cfg.Upstreams, cfg.Upstreams[0])
	if err := Validate(cfg); err == nil {
		t.Fatal("expected error for duplicate upstream id")
	}

	cfg = Default()
	cfg.Rules = []Rule{
		{
			ID:         "r1",
			Enabled:    true,
			MatchType:  MatchProcessName,
			Pattern:    "python.exe",
			Protocol:   ProtocolBoth,
			Action:     ActionProxy,
			UpstreamID: "nonexistent",
		},
	}
	if err := Validate(cfg); err == nil {
		t.Fatal("expected error for unknown upstream_id in rule")
	}
}

func TestResolveDataDirPriority(t *testing.T) {
	tmp := t.TempDir()
	exeDir := filepath.Join(tmp, "app")
	if err := os.MkdirAll(exeDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	// Explicit wins
	explicit := filepath.Join(tmp, "custom-data")
	if got := ResolveDataDir(explicit, exeDir, "ProcBridge"); got != explicit {
		t.Fatalf("expected explicit dir %q, got %q", explicit, got)
	}

	// Portable flag next to exe wins over APPDATA
	if err := os.WriteFile(filepath.Join(exeDir, "portable.flag"), []byte("1"), 0o600); err != nil {
		t.Fatalf("write portable.flag: %v", err)
	}
	wantPortable := filepath.Join(exeDir, "data")
	if got := ResolveDataDir("", exeDir, "ProcBridge"); got != wantPortable {
		t.Fatalf("expected portable dir %q, got %q", wantPortable, got)
	}
}
