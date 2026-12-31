package privservice

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNormalizeStartupMode(t *testing.T) {
	if m, err := NormalizeStartupMode(""); err != nil || m != StartupModeAuto {
		t.Fatalf("empty mode = %q, %v", m, err)
	}
	if m, err := NormalizeStartupMode("on_demand"); err != nil || m != StartupModeOnDemand {
		t.Fatalf("on_demand = %q, %v", m, err)
	}
	if m, err := NormalizeStartupMode("follow_app"); err != nil || m != StartupModeOnDemand {
		t.Fatalf("follow_app = %q, %v", m, err)
	}
	if _, err := NormalizeStartupMode("bogus"); err == nil {
		t.Fatal("expected error for invalid startup mode")
	}
}

func TestValidatePluginExecutableEnforcesTrustedPluginRoot(t *testing.T) {
	root := t.TempDir()
	goodDir := filepath.Join(root, "plugins", "procbridge")
	if err := os.MkdirAll(goodDir, 0o755); err != nil {
		t.Fatal(err)
	}
	goodExe := filepath.Join(goodDir, "procbridge.exe")
	if err := os.WriteFile(goodExe, []byte("MZ"), 0o755); err != nil {
		t.Fatal(err)
	}

	got, err := ValidatePluginExecutable("procbridge", goodExe, []string{root})
	if err != nil || got != goodExe {
		t.Fatalf("expected valid plugin exe, got %q err=%v", got, err)
	}

	// Reject exe outside plugins/ subdirectory
	rootExe := filepath.Join(root, "evil.exe")
	_ = os.WriteFile(rootExe, []byte("MZ"), 0o755)
	if _, err := ValidatePluginExecutable("procbridge", rootExe, []string{root}); err == nil {
		t.Fatal("expected rejection for exe outside plugins/ subdirectory")
	}

	// Reject exe outside trusted root
	outsideDir := t.TempDir()
	outsideExe := filepath.Join(outsideDir, "plugins", "procbridge", "procbridge.exe")
	_ = os.MkdirAll(filepath.Dir(outsideExe), 0o755)
	_ = os.WriteFile(outsideExe, []byte("MZ"), 0o755)
	if _, err := ValidatePluginExecutable("procbridge", outsideExe, []string{root}); err == nil {
		t.Fatal("expected rejection for exe outside trusted root")
	}

	// Reject non-.exe and invalid plugin ID
	txtFile := filepath.Join(goodDir, "script.bat")
	_ = os.WriteFile(txtFile, []byte("echo hi"), 0o755)
	if _, err := ValidatePluginExecutable("procbridge", txtFile, []string{root}); err == nil {
		t.Fatal("expected rejection for non-.exe file")
	}
	if _, err := ValidatePluginExecutable("../evil", goodExe, []string{root}); err == nil {
		t.Fatal("expected rejection for invalid plugin ID")
	}
}

func TestValidateControlledServiceAllowlist(t *testing.T) {
	if err := ValidateControlledService("NekoDropService"); err != nil {
		t.Fatalf("expected NekoDropService allowed: %v", err)
	}
	if err := ValidateControlledService("WinDefend"); err == nil {
		t.Fatal("expected arbitrary Windows service rejected")
	}
}

func TestValidatePluginScriptAndArgs(t *testing.T) {
	root := t.TempDir()
	adDir := filepath.Join(root, "plugins", "airdrop")
	if err := os.MkdirAll(adDir, 0o755); err != nil {
		t.Fatal(err)
	}
	installScript := filepath.Join(adDir, "install-airdrop.ps1")
	if err := os.WriteFile(installScript, []byte("# ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	evilScript := filepath.Join(adDir, "evil.ps1")
	_ = os.WriteFile(evilScript, []byte("# evil"), 0o644)

	got, err := ValidatePluginScript("airdrop", installScript, []string{root})
	if err != nil || got != installScript {
		t.Fatalf("expected install-airdrop.ps1 allowed, got %q err=%v", got, err)
	}
	if _, err := ValidatePluginScript("airdrop", evilScript, []string{root}); err == nil {
		t.Fatal("expected non-allowlisted script rejected")
	}
	if _, err := ValidatePluginScript("unknown", installScript, []string{root}); err == nil {
		t.Fatal("expected unknown plugin rejected")
	}
	if _, err := ValidatePluginScript("airdrop", `\\server\share\plugins\airdrop\install-airdrop.ps1`, []string{root}); err == nil {
		t.Fatal("expected UNC script path rejected")
	}

	outside := filepath.Join(t.TempDir(), "plugins", "airdrop", "install-airdrop.ps1")
	_ = os.MkdirAll(filepath.Dir(outside), 0o755)
	_ = os.WriteFile(outside, []byte("# outside"), 0o644)
	if _, err := ValidatePluginScript("airdrop", outside, []string{root}); err == nil {
		t.Fatal("expected script outside trusted root rejected")
	}

	if err := ValidateScriptArgs("airdrop", []string{"-TargetDir", adDir, "-RepairOnly"}); err != nil {
		t.Fatalf("expected valid repair args accepted: %v", err)
	}
	if err := ValidateScriptArgs("airdrop", []string{"-TargetDir", adDir, "-Command", "whoami"}); err == nil {
		t.Fatal("expected arbitrary flag rejected")
	}
	if err := ValidateScriptArgs("airdrop", []string{"-TargetDir", `\\server\share\airdrop`}); err == nil {
		t.Fatal("expected UNC TargetDir rejected")
	}
	if err := ValidateScriptArgs("airdrop", []string{"-TargetDir", root + `\..\airdrop`}); err == nil {
		t.Fatal("expected traversal TargetDir rejected")
	}
}
