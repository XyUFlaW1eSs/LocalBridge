//go:build windows

package privservice

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNewServerStartupModePersistence(t *testing.T) {
	tmpProgramData := t.TempDir()
	t.Setenv("ProgramData", tmpProgramData)

	const dataDir = "PrismDockTest"
	dir := filepath.Join(tmpProgramData, dataDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "service.token"), []byte("test-token\n"), 0o644); err != nil {
		t.Fatalf("write token: %v", err)
	}
	if err := SaveServiceConfig(dataDir, ServiceConfig{
		ServiceName: "PrismDockNonExistentTestSvc",
		PipeName:    "prismdock-test",
		StartupMode: StartupModeOnDemand,
	}); err != nil {
		t.Fatalf("save service config: %v", err)
	}

	// Empty opts.StartupMode (normal SCM service launch without -startup-mode)
	// must honor persisted on_demand mode from service.json.
	srv, err := NewServer(ServerOptions{
		Version:     "test",
		ServiceName: "PrismDockNonExistentTestSvc",
		DataDirName: dataDir,
		PipePath:    `\\.\pipe\prismdock-test`,
		StartupMode: "",
	})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	resp := srv.dispatch(Request{Token: "test-token", Action: ActionStatus})
	if !resp.OK || resp.StartupMode != StartupModeOnDemand {
		t.Fatalf("expected startup_mode=%q, got ok=%v mode=%q err=%q", StartupModeOnDemand, resp.OK, resp.StartupMode, resp.Error)
	}

	// Explicit StartupMode override should still take precedence.
	srvAuto, err := NewServer(ServerOptions{
		Version:     "test",
		ServiceName: "PrismDockNonExistentTestSvc",
		DataDirName: dataDir,
		PipePath:    `\\.\pipe\prismdock-test`,
		StartupMode: StartupModeAuto,
	})
	if err != nil {
		t.Fatalf("NewServer explicit auto failed: %v", err)
	}
	respAuto := srvAuto.dispatch(Request{Token: "test-token", Action: ActionStatus})
	if !respAuto.OK || respAuto.StartupMode != StartupModeAuto {
		t.Fatalf("expected startup_mode=%q, got ok=%v mode=%q", StartupModeAuto, respAuto.OK, respAuto.StartupMode)
	}
}
