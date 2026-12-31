package privservice

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

type fakeController struct {
	installed   bool
	running     bool
	startupMode string
	installs    int
	uninstalls  int
	starts      int
	stops       int
	modeChanges int
}

func (f *fakeController) Status(context.Context) ServiceStatus {
	mode := f.startupMode
	if mode == "" {
		mode = StartupModeAuto
	}
	return ServiceStatus{
		Supported:       true,
		BinaryAvailable: true,
		Installed:       f.installed,
		Running:         f.running,
		Connected:       f.running,
		ServiceName:     "PrismDockService",
		StartupMode:     mode,
		ManagedPlugins:  []ManagedPlugin{},
	}
}
func (f *fakeController) IsInstalled() bool                   { return f.installed }
func (f *fakeController) EnsureRunning(context.Context) error { f.running = true; return nil }
func (f *fakeController) StartPlugin(context.Context, string, string, []string, string) (ManagedPlugin, error) {
	return ManagedPlugin{Running: true, PID: 1234}, nil
}
func (f *fakeController) StopPlugin(context.Context, string) error             { return nil }
func (f *fakeController) ControlService(context.Context, string, string) error { return nil }
func (f *fakeController) RunScript(context.Context, string, string, []string) error {
	return nil
}
func (f *fakeController) SetStartupMode(_ context.Context, mode string) error {
	f.startupMode = mode
	f.modeChanges++
	return nil
}
func (f *fakeController) StartService(context.Context) error {
	f.running = true
	f.starts++
	return nil
}
func (f *fakeController) StopService(context.Context) error {
	f.running = false
	f.stops++
	return nil
}
func (f *fakeController) InstallElevated(mode string) error {
	f.installed = true
	f.running = true
	f.startupMode = mode
	f.installs++
	return nil
}
func (f *fakeController) UninstallElevated() error {
	f.installed = false
	f.running = false
	f.uninstalls++
	return nil
}

func TestPrivServiceModuleEndpointsAndAuthBoundary(t *testing.T) {
	ctrl := &fakeController{}
	mod := NewModule(ctrl, nil)
	mux := http.NewServeMux()
	mod.Routes(mux)

	// Remote unauthenticated call must be rejected with 403.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/system/service", nil)
	req.RemoteAddr = "192.168.1.99:54321"
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for remote unauthenticated call, got %d", rec.Code)
	}

	// Loopback install in on_demand mode.
	installReq := httptest.NewRequest(http.MethodPost, "/api/v1/system/service/install", bytes.NewBufferString(`{"startup_mode":"on_demand"}`))
	installReq.RemoteAddr = "127.0.0.1:12345"
	installRec := httptest.NewRecorder()
	mux.ServeHTTP(installRec, installReq)
	if installRec.Code != http.StatusOK {
		t.Fatalf("install returned %d: %s", installRec.Code, installRec.Body.String())
	}
	var st ServiceStatus
	if err := json.Unmarshal(installRec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.Installed || !st.Running || st.StartupMode != StartupModeOnDemand {
		t.Fatalf("unexpected status after install: %+v", st)
	}

	// Switch mode to auto.
	modeReq := httptest.NewRequest(http.MethodPut, "/api/v1/system/service/mode", bytes.NewBufferString(`{"startup_mode":"auto"}`))
	modeReq.RemoteAddr = "127.0.0.1:12345"
	modeRec := httptest.NewRecorder()
	mux.ServeHTTP(modeRec, modeReq)
	if modeRec.Code != http.StatusOK || ctrl.startupMode != StartupModeAuto {
		t.Fatalf("mode switch failed: code=%d mode=%q", modeRec.Code, ctrl.startupMode)
	}

	// Reject invalid mode.
	badReq := httptest.NewRequest(http.MethodPut, "/api/v1/system/service/mode", bytes.NewBufferString(`{"startup_mode":"invalid"}`))
	badReq.RemoteAddr = "127.0.0.1:12345"
	badRec := httptest.NewRecorder()
	mux.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid startup mode, got %d", badRec.Code)
	}

	// Uninstall.
	uninstReq := httptest.NewRequest(http.MethodPost, "/api/v1/system/service/uninstall", nil)
	uninstReq.RemoteAddr = "127.0.0.1:12345"
	uninstRec := httptest.NewRecorder()
	mux.ServeHTTP(uninstRec, uninstReq)
	if uninstRec.Code != http.StatusOK || ctrl.installed {
		t.Fatalf("uninstall failed: code=%d installed=%v", uninstRec.Code, ctrl.installed)
	}
}
