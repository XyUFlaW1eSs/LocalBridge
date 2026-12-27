package airdrop

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func createStubRuntimeDir(t *testing.T, dir string, withManaged bool, withDownloaded bool, manifest *runtimeManifestJSON) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "driver"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "airdrop"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "python"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"NekoDropService.exe":                           "service-stub",
		"install-airdrop.ps1":                           "# install",
		"uninstall-airdrop.ps1":                         "# uninstall",
		"restore.ps1":                                   "# restore",
		filepath.Join("driver", "winawdl_regproxy.inf"): "[Version]",
		filepath.Join("airdrop", "engine.py"):           "print('ok')",
		filepath.Join("python", "python.exe"):           "python-stub",
	}
	for rel, content := range files {
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if withManaged {
		data := `{"managed_by":"localbridge","version":"1.0.0"}`
		if err := os.WriteFile(filepath.Join(dir, ".localbridge-managed.json"), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if withDownloaded {
		if err := os.WriteFile(filepath.Join(dir, ".localbridge-downloaded"), []byte("downloaded\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if manifest != nil {
		raw, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func createTestRuntimeZip(t *testing.T, zipPath string, version, variant string) string {
	t.Helper()
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	entries := map[string]string{
		"NekoDropService.exe":         "new-service-exe",
		"install-airdrop.ps1":         "# install new",
		"uninstall-airdrop.ps1":       "# uninstall new",
		"restore.ps1":                 "# restore new",
		"driver/winawdl_regproxy.inf": "[Version]",
		"airdrop/engine.py":           "print('engine')",
		"python/python.exe":           "py-stub",
		"manifest.json":               `{"version":"` + version + `","appleid_variant":"` + variant + `","source":"downloaded","min_app_version":"0.3.0"}`,
	}
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func extractTestZip(ctx context.Context, zipPath, destDir string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, f := range r.File {
		target := filepath.Join(destDir, filepath.FromSlash(f.Name))
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.Create(target)
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, cpErr := io.Copy(out, rc)
		_ = out.Close()
		_ = rc.Close()
		if cpErr != nil {
			return cpErr
		}
	}
	return nil
}

func TestInspectRuntimeDirAndResolveBundled(t *testing.T) {
	base := t.TempDir()
	exePath := filepath.Join(base, "localbridge.exe")
	bundledDir, err := ResolveBundledRuntimeDir(exePath)
	if err != nil {
		t.Fatalf("ResolveBundledRuntimeDir failed: %v", err)
	}
	expected := filepath.Join(base, "plugins", "airdrop")
	if bundledDir != expected {
		t.Fatalf("expected %q, got %q", expected, bundledDir)
	}
	if _, err := ResolveBundledRuntimeDir(""); err == nil {
		t.Fatal("expected error for empty executablePath")
	}

	createStubRuntimeDir(t, bundledDir, true, true, &runtimeManifestJSON{
		Version:        "1.2.3",
		AppleIDVariant: "localbridge-patched",
		Source:         "downloaded",
	})

	rp := DiscoverRuntime("", exePath)
	if !rp.Ready {
		t.Fatalf("expected Ready=true, got %#v", rp)
	}
	if rp.InstallScript != filepath.Join(bundledDir, "install-airdrop.ps1") {
		t.Fatalf("unexpected InstallScript: %q", rp.InstallScript)
	}
	if rp.UninstallScript != filepath.Join(bundledDir, "uninstall-airdrop.ps1") {
		t.Fatalf("unexpected UninstallScript: %q", rp.UninstallScript)
	}
	if rp.DriverInf != filepath.Join(bundledDir, "driver", "winawdl_regproxy.inf") {
		t.Fatalf("unexpected DriverInf: %q", rp.DriverInf)
	}
	if !rp.ManagedByLocalBridge || !rp.DownloadedMarker {
		t.Fatalf("expected ManagedByLocalBridge && DownloadedMarker, got %#v", rp)
	}
	if rp.RuntimeVersion != "1.2.3" || rp.AppleIDVariant != "localbridge-patched" || rp.ManifestSource != "downloaded" {
		t.Fatalf("unexpected manifest metadata: %#v", rp)
	}
	if rp.BundledDir != bundledDir {
		t.Fatalf("expected BundledDir %q, got %q", bundledDir, rp.BundledDir)
	}
}

func TestValidateInplaceInstallDir(t *testing.T) {
	for _, bad := range []string{
		"",
		"   ",
		`relative\plugins\airdrop`,
		`\\fileserver\share\LocalBridge\plugins\airdrop`,
		`//fileserver/share/airdrop`,
		`C:\plugins\..\Windows`,
	} {
		if _, err := ValidateInplaceInstallDir(bad); !errors.Is(err, ErrInvalidInstallDir) {
			t.Fatalf("expected ErrInvalidInstallDir for %q, got %v", bad, err)
		}
	}

	if runtime.GOOS == "windows" {
		for _, badRoot := range []string{`C:\`, `C:`, `D:\`} {
			if _, err := ValidateInplaceInstallDir(badRoot); !errors.Is(err, ErrInvalidInstallDir) {
				t.Fatalf("expected ErrInvalidInstallDir for drive root %q, got %v", badRoot, err)
			}
		}
	} else {
		if _, err := ValidateInplaceInstallDir("/"); !errors.Is(err, ErrInvalidInstallDir) {
			t.Fatalf("expected ErrInvalidInstallDir for /, got %v", err)
		}
	}

	base := t.TempDir()
	targetReal := filepath.Join(base, "real-target")
	if err := os.MkdirAll(targetReal, 0o755); err != nil {
		t.Fatal(err)
	}
	symlinkPath := filepath.Join(base, "sym-link")
	if err := os.Symlink(targetReal, symlinkPath); err == nil {
		if _, err := ValidateInplaceInstallDir(filepath.Join(symlinkPath, "airdrop")); !errors.Is(err, ErrInvalidInstallDir) {
			t.Fatalf("expected ErrInvalidInstallDir for symlink path, got %v", err)
		}
	}

	oneDriveDir := filepath.Join(base, "OneDrive", "LocalBridge", "plugins", "airdrop")
	warnings, err := validateInplaceInstallDirWithRemovable(oneDriveDir, func(string) bool { return true })
	if err != nil {
		t.Fatalf("expected non-fatal warnings for OneDrive + removable drive, got err %v", err)
	}
	if len(warnings) != 2 {
		t.Fatalf("expected 2 warnings (OneDrive + removable), got %v", warnings)
	}
}

func TestParseSCQueryConfigSpacesAndUnicode(t *testing.T) {
	qcOut := `
[SC] QueryServiceConfig SUCCESS

SERVICE_NAME: NekoDropService
        TYPE               : 10  WIN32_OWN_PROCESS
        START_TYPE         : 2   AUTO_START
        ERROR_CONTROL      : 1   NORMAL
        BINARY_PATH_NAME   : "C:\Program Files\本地桥 测试\plugins\airdrop\NekoDropService.exe" --pipe
        DISPLAY_NAME       : NekoDropService
`
	binPath, startType := parseSCQueryConfig(qcOut)
	want := filepath.Clean(`C:\Program Files\本地桥 测试\plugins\airdrop\NekoDropService.exe`)
	if binPath != want {
		t.Fatalf("expected %q, got %q", want, binPath)
	}
	if startType != "auto" {
		t.Fatalf("expected startType auto, got %q", startType)
	}

	unquoted := `BINARY_PATH_NAME   : D:\Tools\nekodrop\NekoDropService.exe -service`
	binPath2, _ := parseSCQueryConfig(unquoted)
	if binPath2 != filepath.Clean(`D:\Tools\nekodrop\NekoDropService.exe`) {
		t.Fatalf("unexpected unquoted binPath: %q", binPath2)
	}
}

func TestRuntimeManagerAllStates(t *testing.T) {
	ctx := context.Background()

	// 1. not_installed
	base1 := t.TempDir()
	rm1 := NewRuntimeManager(filepath.Join(base1, "localbridge.exe"), filepath.Join(base1, "data"), nil)
	rm1.QueryServiceFn = func(context.Context) ServiceDetails { return ServiceDetails{State: "not_installed"} }
	rm1.DetectConflictFn = func(context.Context) bool { return false }
	rm1.IsRemovableFn = func(string) bool { return false }
	st1 := rm1.Status(ctx)
	if st1.State != "not_installed" || st1.PluginID != "airdrop" || st1.RuntimeKind != "sidecar_service" || st1.Warnings == nil {
		t.Fatalf("unexpected not_installed status: %#v", st1)
	}

	// 2. bundled_uninitialized
	base2 := t.TempDir()
	exe2 := filepath.Join(base2, "localbridge.exe")
	bundled2, _ := ResolveBundledRuntimeDir(exe2)
	createStubRuntimeDir(t, bundled2, false, false, &runtimeManifestJSON{
		Version:        "1.0.0",
		AppleIDVariant: "localbridge-patched",
		Source:         "bundled",
	})
	rm2 := NewRuntimeManager(exe2, filepath.Join(base2, "data"), nil)
	rm2.QueryServiceFn = func(context.Context) ServiceDetails { return ServiceDetails{State: "not_installed"} }
	rm2.DetectConflictFn = func(context.Context) bool { return false }
	rm2.IsRemovableFn = func(string) bool { return false }
	st2 := rm2.Status(ctx)
	if st2.State != "bundled_uninitialized" || !st2.CanProvision || st2.Source != "bundled" || st2.Variant != "localbridge-patched" {
		t.Fatalf("unexpected bundled_uninitialized status: %#v", st2)
	}

	// 3. ready (managed bundled)
	base3 := t.TempDir()
	exe3 := filepath.Join(base3, "localbridge.exe")
	bundled3, _ := ResolveBundledRuntimeDir(exe3)
	createStubRuntimeDir(t, bundled3, true, true, &runtimeManifestJSON{
		Version:        "1.1.0",
		AppleIDVariant: "upstream",
		Source:         "downloaded",
	})
	rm3 := NewRuntimeManager(exe3, filepath.Join(base3, "data"), nil)
	rm3.QueryServiceFn = func(context.Context) ServiceDetails {
		return ServiceDetails{State: "running", BinaryPath: filepath.Join(bundled3, "NekoDropService.exe"), StartType: "auto"}
	}
	rm3.DetectConflictFn = func(context.Context) bool { return false }
	rm3.IsRemovableFn = func(string) bool { return false }
	st3 := rm3.Status(ctx)
	if st3.State != "ready" || !st3.ServiceInstalled || !st3.ServiceRunning || !st3.ManagedByLocalBridge || st3.Source != "downloaded" || st3.Variant != "upstream" || !st3.CanRepair || !st3.CanUninstall {
		t.Fatalf("unexpected ready status: %#v", st3)
	}

	// 4. path_mismatch (service points to stale/old LocalBridge plugins/airdrop path)
	oldDir := filepath.Join(base3, "old-copy", "plugins", "airdrop")
	rm3.QueryServiceFn = func(context.Context) ServiceDetails {
		return ServiceDetails{State: "stopped", BinaryPath: filepath.Join(oldDir, "NekoDropService.exe")}
	}
	st4 := rm3.Status(ctx)
	if st4.State != "path_mismatch" || !st4.ServicePathMismatch || !st4.CanRepair {
		t.Fatalf("unexpected path_mismatch status: %#v", st4)
	}

	// 5. conflict (standalone nekodrop.exe running)
	rm3.DetectConflictFn = func(context.Context) bool { return true }
	st5 := rm3.Status(ctx)
	if st5.State != "conflict" || !st5.ConflictDetected || st5.ConflictDetail == "" || st5.CanProvision || st5.CanRepair || st5.CanUninstall {
		t.Fatalf("unexpected conflict status: %#v", st5)
	}

	// 6. incompatible (unsupported OS and min_app_version > AppVersion)
	rm3.DetectConflictFn = func(context.Context) bool { return false }
	rm3.QueryServiceFn = func(context.Context) ServiceDetails { return ServiceDetails{State: "unsupported"} }
	st6 := rm3.Status(ctx)
	if st6.State != "incompatible" {
		t.Fatalf("expected incompatible on unsupported OS, got %#v", st6)
	}

	// Also verify min_app_version mismatch -> incompatible
	base7 := t.TempDir()
	exe7 := filepath.Join(base7, "localbridge.exe")
	bundled7, _ := ResolveBundledRuntimeDir(exe7)
	createStubRuntimeDir(t, bundled7, false, false, &runtimeManifestJSON{
		Version:        "2.0.0",
		AppleIDVariant: "localbridge-patched",
		MinAppVersion:  "9.9.0",
	})
	rm7 := NewRuntimeManager(exe7, filepath.Join(base7, "data"), nil)
	rm7.AppVersion = "0.4.0"
	rm7.QueryServiceFn = func(context.Context) ServiceDetails { return ServiceDetails{State: "not_installed"} }
	rm7.DetectConflictFn = func(context.Context) bool { return false }
	rm7.IsRemovableFn = func(string) bool { return false }
	st7 := rm7.Status(ctx)
	if st7.State != "incompatible" {
		t.Fatalf("expected incompatible for min_app_version > AppVersion, got %#v", st7)
	}

	// Empty or "dev" (case-insensitive) AppVersion must be treated as compatible
	for _, devVer := range []string{"", "dev", "DEV", " Dev "} {
		rm7.AppVersion = devVer
		stDev := rm7.Status(ctx)
		if stDev.State != "bundled_uninitialized" {
			t.Fatalf("expected bundled_uninitialized for AppVersion=%q, got %#v", devVer, stDev)
		}
	}

	// Verify ImportZip also treats AppVersion="dev" as compatible
	zipPath := filepath.Join(base7, "dev-compat.zip")
	zipSHA := createTestRuntimeZip(t, zipPath, "2.1.0", "localbridge-patched")
	rm7.AppVersion = "dev"
	rm7.ExtractZipFn = extractTestZip
	stZipDev, err := rm7.ImportZip(ctx, zipPath, zipSHA)
	if err != nil {
		t.Fatalf("expected ImportZip with AppVersion=dev to succeed, got %v", err)
	}
	if stZipDev.State != "bundled_uninitialized" || stZipDev.InstalledVersion != "2.1.0" {
		t.Fatalf("unexpected status after ImportZip with AppVersion=dev: %#v", stZipDev)
	}

	// 7. error state (invalid UNC executable base)
	rmErr := NewRuntimeManager(`\\badserver\share\localbridge.exe`, filepath.Join(base1, "data"), nil)
	rmErr.QueryServiceFn = func(context.Context) ServiceDetails { return ServiceDetails{State: "not_installed"} }
	rmErr.DetectConflictFn = func(context.Context) bool { return false }
	rmErr.IsRemovableFn = func(string) bool { return false }
	stErr := rmErr.Status(ctx)
	if stErr.State != "error" || strings.Contains(stErr.Notice, `\\badserver`) {
		t.Fatalf("expected sanitized error state, got %#v", stErr)
	}
}

func TestExternalNekoDropCoexistenceProtectionAndForceTakeover(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	exePath := filepath.Join(base, "app", "localbridge.exe")
	bundledDir, _ := ResolveBundledRuntimeDir(exePath)
	createStubRuntimeDir(t, bundledDir, false, false, &runtimeManifestJSON{
		Version:        "1.0.0",
		AppleIDVariant: "localbridge-patched",
	})

	extDir := filepath.Join(base, "external-nekodrop")
	createStubRuntimeDir(t, extDir, false, false, nil)
	extExe := filepath.Join(extDir, "NekoDropService.exe")

	svcBin := extExe
	svcState := "running"
	var elevatedCalls [][]string

	mod := New(Options{
		Enabled:    true,
		Executable: exePath,
		Pipe:       &mockPipeClient{available: false},
		Restorer:   &spyRestorer{},
		Engine:     &mockEngineRunner{},
	}, nil)
	mod.queryServiceDetailsFn = func(context.Context) ServiceDetails {
		return ServiceDetails{State: svcState, BinaryPath: svcBin}
	}

	rm := NewRuntimeManager(exePath, filepath.Join(base, "data"), mod)
	rm.QueryServiceFn = func(context.Context) ServiceDetails {
		return ServiceDetails{State: svcState, BinaryPath: svcBin}
	}
	rm.DetectConflictFn = func(context.Context) bool { return false }
	rm.IsRemovableFn = func(string) bool { return false }
	rm.RunElevatedFn = func(_ context.Context, scriptPath string, args []string, _ string) error {
		elevatedCalls = append(elevatedCalls, append([]string{filepath.Base(scriptPath)}, args...))
		// Simulate takeover by updating service binary path and writing managed marker
		if filepath.Base(scriptPath) == "install-airdrop.ps1" {
			svcBin = filepath.Join(bundledDir, "NekoDropService.exe")
			_ = os.WriteFile(filepath.Join(bundledDir, ".localbridge-managed.json"), []byte(`{"managed_by":"localbridge"}`), 0o600)
		} else if filepath.Base(scriptPath) == "uninstall-airdrop.ps1" {
			svcState = "not_installed"
			svcBin = ""
		}
		return nil
	}

	st := rm.Status(ctx)
	if st.State != "ready" || st.Source != "external_nekodrop" || st.ManagedByLocalBridge || !st.CanSwitchToBundled || st.CanUninstall {
		t.Fatalf("unexpected external nekodrop coexistence status: %#v", st)
	}

	// Provision without forceTakeover -> ErrExternalServiceExists
	if _, err := rm.Provision(ctx, false); !errors.Is(err, ErrExternalServiceExists) {
		t.Fatalf("expected ErrExternalServiceExists, got %v", err)
	}
	// Repair on external service -> ErrExternalServiceExists
	if _, err := rm.Repair(ctx); !errors.Is(err, ErrExternalServiceExists) {
		t.Fatalf("expected ErrExternalServiceExists on Repair, got %v", err)
	}
	// Uninstall without force -> ErrExternalServiceProtected
	if _, err := rm.Uninstall(ctx, false, false); !errors.Is(err, ErrExternalServiceProtected) {
		t.Fatalf("expected ErrExternalServiceProtected, got %v", err)
	}

	// Provision with forceTakeover=true succeeds and switches service to bundledDir
	stTakeover, err := rm.Provision(ctx, true)
	if err != nil {
		t.Fatalf("Provision(forceTakeover=true) failed: %v", err)
	}
	if stTakeover.State != "ready" || !stTakeover.ManagedByLocalBridge || stTakeover.Source != "bundled" {
		t.Fatalf("expected ready managed bundled state after takeover, got %#v", stTakeover)
	}
	if len(elevatedCalls) != 1 || !containsArg(elevatedCalls[0], "-ForceTakeover") {
		t.Fatalf("expected install-airdrop.ps1 with -ForceTakeover, got %#v", elevatedCalls)
	}

	// Reset to external and verify Uninstall(force=true) passes -Force and calls DisablePluginFn
	svcBin = extExe
	disabledCalled := false
	rm.DisablePluginFn = func(context.Context) error {
		disabledCalled = true
		return nil
	}
	stUninstalled, err := rm.Uninstall(ctx, false, true)
	if err != nil {
		t.Fatalf("Uninstall(force=true) failed: %v", err)
	}
	if !disabledCalled || stUninstalled.ServiceInstalled {
		t.Fatalf("expected DisablePluginFn called and service uninstalled, got disabled=%v status=%#v", disabledCalled, stUninstalled)
	}
}

func TestRepairAndLockedACLStagingUpgrade(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	exePath := filepath.Join(base, "app", "localbridge.exe")
	dataDir := filepath.Join(base, "data")
	bundledDir, _ := ResolveBundledRuntimeDir(exePath)
	createStubRuntimeDir(t, bundledDir, true, false, &runtimeManifestJSON{
		Version:        "1.0.0",
		AppleIDVariant: "localbridge-patched",
	})

	svcBin := filepath.Join(base, "moved-old", "plugins", "airdrop", "NekoDropService.exe")
	svcState := "stopped"
	var calls [][]string

	mod := New(Options{
		Enabled:    true,
		Executable: exePath,
		Pipe:       &mockPipeClient{available: false},
		Restorer:   &spyRestorer{},
		Engine:     &mockEngineRunner{},
	}, nil)
	mod.queryServiceDetailsFn = func(context.Context) ServiceDetails {
		return ServiceDetails{State: svcState, BinaryPath: svcBin}
	}

	writable := false // Simulate ACL-locked targetDir
	rm := NewRuntimeManager(exePath, dataDir, mod)
	rm.QueryServiceFn = func(context.Context) ServiceDetails {
		return ServiceDetails{State: svcState, BinaryPath: svcBin}
	}
	rm.DetectConflictFn = func(context.Context) bool { return false }
	rm.IsRemovableFn = func(string) bool { return false }
	rm.ProbeWritableFn = func(string) bool { return writable }
	rm.ExtractZipFn = extractTestZip
	rm.RunElevatedFn = func(_ context.Context, scriptPath string, args []string, _ string) error {
		calls = append(calls, append([]string{scriptPath}, args...))
		if containsArg(args, "-RepairOnly") {
			svcBin = filepath.Join(bundledDir, "NekoDropService.exe")
			svcState = "running"
		}
		if idx := indexOfArg(args, "-StageDir"); idx >= 0 && idx+1 < len(args) {
			if err := copyDirectoryContents(args[idx+1], bundledDir); err != nil {
				return err
			}
			_ = os.RemoveAll(args[idx+1])
			svcState = "running"
		}
		return nil
	}

	// 1. Repair fixes path_mismatch
	stRepair, err := rm.Repair(ctx)
	if err != nil {
		t.Fatalf("Repair failed: %v", err)
	}
	if stRepair.State != "ready" || stRepair.ServicePathMismatch {
		t.Fatalf("expected ready without mismatch after Repair, got %#v", stRepair)
	}
	if len(calls) != 1 || !containsArg(calls[0], "-RepairOnly") {
		t.Fatalf("expected -RepairOnly call, got %#v", calls)
	}

	// 2. ImportZip into locked-ACL directory stages into <dataDir>/staging/airdrop/ready
	zipPath := filepath.Join(base, "upgrade.zip")
	zipSHA := createTestRuntimeZip(t, zipPath, "1.5.0", "localbridge-patched")

	// Wrong SHA-256 must fail
	if _, err := rm.ImportZip(ctx, zipPath, strings.Repeat("0", 64)); err == nil {
		t.Fatal("expected SHA-256 mismatch error")
	}

	stImport, err := rm.ImportZip(ctx, zipPath, zipSHA)
	if err != nil {
		t.Fatalf("ImportZip failed: %v", err)
	}
	if !stImport.PendingUpgrade || !stImport.CanProvision {
		t.Fatalf("expected PendingUpgrade && CanProvision when targetDir is ACL-locked, got %#v", stImport)
	}
	stageDir := filepath.Join(dataDir, "staging", "airdrop", "ready")
	if !isRegularFile(filepath.Join(stageDir, "NekoDropService.exe")) {
		t.Fatalf("expected staged NekoDropService.exe in %q", stageDir)
	}

	// 3. Provision applies -StageDir upgrade and cleans stageDir
	stUpgraded, err := rm.Provision(ctx, false)
	if err != nil {
		t.Fatalf("Provision staged upgrade failed: %v", err)
	}
	if stUpgraded.PendingUpgrade || stUpgraded.InstalledVersion != "1.5.0" || stUpgraded.Source != "downloaded" {
		t.Fatalf("expected upgraded v1.5.0 downloaded runtime without PendingUpgrade, got %#v", stUpgraded)
	}
	if _, err := os.Stat(stageDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stageDir removed after upgrade, got err=%v", err)
	}
	if len(calls) < 2 || !containsArg(calls[1], "-StageDir") {
		t.Fatalf("expected -StageDir argument in Provision call, got %#v", calls)
	}
}

func TestStartDownloadAndBusyLockAndPathSanitization(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	exePath := filepath.Join(base, "app", "localbridge.exe")
	dataDir := filepath.Join(base, "data")
	zipPath := filepath.Join(base, "source.zip")
	zipSHA := createTestRuntimeZip(t, zipPath, "2.0.0", "localbridge-patched")

	var mu sync.Mutex
	var downloadedURL string

	rm := NewRuntimeManager(exePath, dataDir, nil)
	rm.QueryServiceFn = func(context.Context) ServiceDetails { return ServiceDetails{State: "not_installed"} }
	rm.DetectConflictFn = func(context.Context) bool { return false }
	rm.IsRemovableFn = func(string) bool { return false }
	rm.ExtractZipFn = extractTestZip
	rm.MarketSettingsFn = func() (string, string) {
		return "https://example.com/plugins-manifest.json", "https://mirror.example.com"
	}
	rm.FetchManifestFn = func(_ context.Context, manifestURL, mirrorBase string) (ManifestEntry, error) {
		return ManifestEntry{
			ID:             "airdrop",
			Version:        "2.0.0",
			MinAppVersion:  "0.3.0",
			DownloadURL:    "https://github.com/example/airdrop.zip",
			SHA256:         zipSHA,
			AppleIDVariant: "localbridge-patched",
		}, nil
	}
	gateStarted := make(chan struct{})
	gateRelease := make(chan struct{})
	rm.DownloadFileFn = func(_ context.Context, downloadURL, destPath, expectedSHA256 string, onProgress func(done, total int64)) error {
		mu.Lock()
		downloadedURL = downloadURL
		mu.Unlock()
		if expectedSHA256 != zipSHA {
			return errors.New("unexpected sha")
		}
		onProgress(50, 100)
		close(gateStarted)
		<-gateRelease
		if err := copyRegularFile(zipPath, destPath); err != nil {
			return err
		}
		onProgress(100, 100)
		return nil
	}

	st, err := rm.StartDownload(ctx, "", "", "", "")
	if err != nil {
		t.Fatalf("StartDownload failed: %v", err)
	}
	if st.Progress.Action != "downloading" && st.Progress.Action != "extracting" && st.Progress.Action != "idle" {
		t.Fatalf("unexpected initial progress action: %#v", st.Progress)
	}

	<-gateStarted
	// Concurrent operation must fail with ErrOperationBusy while download is in flight
	if _, busyErr := rm.ImportZip(ctx, zipPath, zipSHA); !errors.Is(busyErr, ErrOperationBusy) {
		close(gateRelease)
		t.Fatalf("expected ErrOperationBusy while download in flight, got %v", busyErr)
	}
	close(gateRelease)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur := rm.Status(ctx)
		if cur.Progress.Action == "idle" && cur.State == "bundled_uninitialized" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	final := rm.Status(ctx)
	if final.State != "bundled_uninitialized" || final.InstalledVersion != "2.0.0" || final.Source != "downloaded" {
		t.Fatalf("expected downloaded v2.0.0 bundled_uninitialized, got %#v", final)
	}
	mu.Lock()
	gotURL := downloadedURL
	mu.Unlock()
	if gotURL != "https://mirror.example.com/https://github.com/example/airdrop.zip" {
		t.Fatalf("unexpected mirrored download URL: %q", gotURL)
	}

	// Verify sanitizeDiagnosticText strips drive & UNC paths
	sanitized := sanitizeDiagnosticText(`failed at "C:\Users\Alice Smith\Desktop\file.ps1" and '\\server\share\x'`)
	if strings.Contains(sanitized, `C:\`) || strings.Contains(sanitized, `\\server`) || strings.Contains(sanitized, "Alice") {
		t.Fatalf("diagnostic text still leaks path: %q", sanitized)
	}
}

func TestStartDownloadMirrorForwardingAndHTTPSValidation(t *testing.T) {
	ctx := context.Background()

	// (a) Reject http://insecure.example/pkg.zip even when https://mirror.example/ prefix is given
	base1 := t.TempDir()
	rm1 := NewRuntimeManager(filepath.Join(base1, "app", "localbridge.exe"), filepath.Join(base1, "data"), nil)
	rm1.QueryServiceFn = func(context.Context) ServiceDetails { return ServiceDetails{State: "not_installed"} }
	rm1.DetectConflictFn = func(context.Context) bool { return false }
	rm1.IsRemovableFn = func(string) bool { return false }
	rm1.ExtractZipFn = extractTestZip
	downloadCalled := false
	rm1.FetchManifestFn = func(_ context.Context, manifestURL, mirrorBase string) (ManifestEntry, error) {
		return ManifestEntry{
			ID:          "airdrop",
			Version:     "1.0.0",
			DownloadURL: "http://insecure.example/pkg.zip",
			SHA256:      strings.Repeat("a", 64),
		}, nil
	}
	rm1.DownloadFileFn = func(_ context.Context, downloadURL, destPath, expectedSHA256 string, _ func(done, total int64)) error {
		downloadCalled = true
		return nil
	}
	if _, err := rm1.StartDownload(ctx, "https://example.com/manifest.json", "https://mirror.example/", "", ""); err != nil {
		t.Fatalf("StartDownload returned unexpected sync error: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st := rm1.Status(ctx)
		if st.Progress.Action == "idle" && st.Progress.Error != "" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	st1 := rm1.Status(ctx)
	if downloadCalled {
		t.Fatal("DownloadFileFn must NOT be called for http://insecure.example/pkg.zip")
	}
	if !strings.Contains(st1.Progress.Error, "HTTPS") {
		t.Fatalf("expected HTTPS validation error in progress, got %#v", st1.Progress)
	}

	// Verify mirrorBase with query/fragment or userinfo is also rejected
	if _, err := defaultBuildMirroredURL("https://github.com/a/b.zip", "https://mirror.example/?x=1"); err == nil {
		t.Fatal("expected mirrorBase with query string to be rejected")
	}
	if _, err := defaultBuildMirroredURL("https://github.com/a/b.zip", "https://user:pass@mirror.example/"); err == nil {
		t.Fatal("expected mirrorBase with userinfo to be rejected")
	}

	// (b) Request mirrorBase is forwarded into FetchManifestFn even when MarketSettings mirrorBase is empty
	base2 := t.TempDir()
	zipPath := filepath.Join(base2, "ok.zip")
	zipSHA := createTestRuntimeZip(t, zipPath, "1.9.0", "localbridge-patched")
	rm2 := NewRuntimeManager(filepath.Join(base2, "app", "localbridge.exe"), filepath.Join(base2, "data"), nil)
	rm2.QueryServiceFn = func(context.Context) ServiceDetails { return ServiceDetails{State: "not_installed"} }
	rm2.DetectConflictFn = func(context.Context) bool { return false }
	rm2.IsRemovableFn = func(string) bool { return false }
	rm2.ExtractZipFn = extractTestZip
	rm2.MarketSettingsFn = func() (string, string) {
		return "https://example.com/plugins-manifest.json", ""
	}
	var seenMirror string
	var seenURL string
	rm2.FetchManifestFn = func(_ context.Context, manifestURL, mirrorBase string) (ManifestEntry, error) {
		seenMirror = mirrorBase
		return ManifestEntry{
			ID:          "airdrop",
			Version:     "1.9.0",
			DownloadURL: "https://github.com/example/airdrop.zip",
			SHA256:      zipSHA,
		}, nil
	}
	rm2.DownloadFileFn = func(_ context.Context, downloadURL, destPath, expectedSHA256 string, _ func(done, total int64)) error {
		seenURL = downloadURL
		return copyRegularFile(zipPath, destPath)
	}
	if _, err := rm2.StartDownload(ctx, "", "https://req-mirror.example", "", ""); err != nil {
		t.Fatalf("StartDownload failed: %v", err)
	}
	deadline2 := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline2) {
		st := rm2.Status(ctx)
		if st.Progress.Action == "idle" && st.State == "bundled_uninitialized" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if seenMirror != "https://req-mirror.example" {
		t.Fatalf("expected request mirrorBase forwarded to FetchManifestFn, got %q", seenMirror)
	}
	if seenURL != "https://req-mirror.example/https://github.com/example/airdrop.zip" {
		t.Fatalf("expected mirrored download URL, got %q", seenURL)
	}
}

func TestModuleReloadRuntimeAndDiagnosticSnapshot(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	exePath := filepath.Join(base, "localbridge.exe")
	bundledDir, _ := ResolveBundledRuntimeDir(exePath)
	createStubRuntimeDir(t, bundledDir, true, false, &runtimeManifestJSON{
		Version:        "1.0.0",
		AppleIDVariant: "localbridge-patched",
	})

	svcBin := filepath.Join(base, "other", "plugins", "airdrop", "NekoDropService.exe")
	conflict := true

	mod := New(Options{
		Enabled:    true,
		Executable: exePath,
		Pipe:       &mockPipeClient{available: false},
		Restorer:   &spyRestorer{},
		Engine:     &mockEngineRunner{},
	}, nil)
	mod.queryServiceDetailsFn = func(context.Context) ServiceDetails {
		return ServiceDetails{State: "stopped", BinaryPath: svcBin}
	}
	mod.detectConflictFn = func(context.Context) bool {
		return conflict
	}

	snap1 := mod.Snapshot(ctx)
	if !snap1.StandaloneConflict || snap1.RuntimeState != "conflict" || !snap1.RuntimeManaged {
		t.Fatalf("expected conflict + RuntimeManaged in Snapshot, got %#v", snap1)
	}
	if !strings.Contains(snap1.Notice, "nekodrop.exe") {
		t.Fatalf("expected conflict diagnostic notice, got %q", snap1.Notice)
	}

	// Resolve conflict but keep service path mismatch
	conflict = false
	mod.ReloadRuntime(ctx)
	snap2 := mod.Snapshot(ctx)
	if snap2.StandaloneConflict || !snap2.ServicePathMismatch || snap2.RuntimeState != "path_mismatch" {
		t.Fatalf("expected path_mismatch after conflict resolved, got %#v", snap2)
	}

	// Fix service binary path to bundledDir -> ready
	svcBin = filepath.Join(bundledDir, "NekoDropService.exe")
	mod.ReloadRuntime(ctx)
	snap3 := mod.Snapshot(ctx)
	if snap3.ServicePathMismatch || snap3.RuntimeState != "ready" {
		t.Fatalf("expected ready after path fixed, got %#v", snap3)
	}
}

func TestRuntimeManagerStartService(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	exePath := filepath.Join(base, "localbridge.exe")
	bundledDir, _ := ResolveBundledRuntimeDir(exePath)
	createStubRuntimeDir(t, bundledDir, true, false, &runtimeManifestJSON{
		Version:        "1.0.0",
		AppleIDVariant: "localbridge-patched",
	})

	svcState := "stopped"
	conflict := false
	startCalls := 0
	svcBin := filepath.Join(bundledDir, "NekoDropService.exe")

	rm := NewRuntimeManager(exePath, filepath.Join(base, "data"), nil)
	rm.QueryServiceFn = func(context.Context) ServiceDetails {
		return ServiceDetails{State: svcState, BinaryPath: svcBin}
	}
	rm.DetectConflictFn = func(context.Context) bool {
		return conflict
	}
	rm.StartServiceFn = func(context.Context) error {
		startCalls++
		svcState = "running"
		return nil
	}

	st0 := rm.Status(ctx)
	if st0.State != "ready" || !st0.ServiceInstalled || st0.ServiceRunning {
		t.Fatalf("expected ready+installed+stopped before start, got %#v", st0)
	}
	if !strings.Contains(st0.Notice, "启动服务") {
		t.Fatalf("expected notice to mention starting service, got %q", st0.Notice)
	}

	// Conflict blocks starting service
	conflict = true
	if _, err := rm.StartService(ctx); !errors.Is(err, ErrRuntimeConflict) {
		t.Fatalf("expected ErrRuntimeConflict during conflict, got %v", err)
	}
	conflict = false

	// Normal start transitions service to running
	st1, err := rm.StartService(ctx)
	if err != nil {
		t.Fatalf("StartService failed: %v", err)
	}
	if startCalls != 1 {
		t.Fatalf("expected 1 StartServiceFn call, got %d", startCalls)
	}
	if !st1.ServiceRunning || st1.State != "ready" {
		t.Fatalf("expected ready+running after StartService, got %#v", st1)
	}

	// Calling StartService when already running should be a no-op
	if _, err := rm.StartService(ctx); err != nil {
		t.Fatalf("StartService when already running failed: %v", err)
	}
	if startCalls != 1 {
		t.Fatalf("expected StartServiceFn not called when already running, got %d", startCalls)
	}

	// Not installed returns error
	svcState = "not_installed"
	if _, err := rm.StartService(ctx); err == nil {
		t.Fatal("expected error when service is not_installed")
	}
}

func containsArg(args []string, target string) bool {
	return indexOfArg(args, target) >= 0
}

func indexOfArg(args []string, target string) int {
	for i, a := range args {
		if a == target {
			return i
		}
	}
	return -1
}
