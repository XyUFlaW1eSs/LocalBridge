package procbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

type fakeSidecarClient struct {
	healthErr      error
	status         StatusResponse
	rules          []Rule
	upstreams      []Upstream
	processes      []ProcessInfo
	connections    []ConnectionSnapshot
	traffic        TrafficSummary
	shutdownCalled atomic.Bool
	startedEngine  atomic.Bool
}

func (f *fakeSidecarClient) Health(context.Context) (HealthResponse, error) {
	if f.healthErr != nil {
		return HealthResponse{}, f.healthErr
	}
	return HealthResponse{OK: true, Version: "0.1.0", Running: f.startedEngine.Load()}, nil
}

func (f *fakeSidecarClient) Status(context.Context) (StatusResponse, error) {
	if f.healthErr != nil {
		return StatusResponse{}, f.healthErr
	}
	return f.status, nil
}

func (f *fakeSidecarClient) StartEngine(context.Context) error {
	f.startedEngine.Store(true)
	return nil
}

func (f *fakeSidecarClient) StopEngine(context.Context) error {
	f.startedEngine.Store(false)
	return nil
}

func (f *fakeSidecarClient) ReloadEngine(context.Context) error { return nil }
func (f *fakeSidecarClient) Elevate(context.Context) error      { return nil }
func (f *fakeSidecarClient) Shutdown(context.Context) error {
	f.shutdownCalled.Store(true)
	return nil
}

func (f *fakeSidecarClient) GetConfig(context.Context) (map[string]any, error) {
	return map[string]any{"version": 1}, nil
}

func (f *fakeSidecarClient) PutConfig(_ context.Context, cfg map[string]any) (map[string]any, error) {
	return map[string]any{"config": cfg}, nil
}

func (f *fakeSidecarClient) ListRules(context.Context) ([]Rule, error) {
	return f.rules, nil
}

func (f *fakeSidecarClient) CreateRule(_ context.Context, r Rule) ([]Rule, error) {
	f.rules = append(f.rules, r)
	return f.rules, nil
}

func (f *fakeSidecarClient) UpdateRule(_ context.Context, id string, r Rule) ([]Rule, error) {
	for i := range f.rules {
		if f.rules[i].ID == id {
			f.rules[i] = r
		}
	}
	return f.rules, nil
}

func (f *fakeSidecarClient) DeleteRule(_ context.Context, id string) ([]Rule, error) {
	out := make([]Rule, 0, len(f.rules))
	for _, r := range f.rules {
		if r.ID != id {
			out = append(out, r)
		}
	}
	f.rules = out
	return f.rules, nil
}

func (f *fakeSidecarClient) ListUpstreams(context.Context) ([]Upstream, error) {
	return f.upstreams, nil
}

func (f *fakeSidecarClient) CreateUpstream(_ context.Context, u Upstream) ([]Upstream, error) {
	f.upstreams = append(f.upstreams, u)
	return f.upstreams, nil
}

func (f *fakeSidecarClient) UpdateUpstream(_ context.Context, id string, u Upstream) ([]Upstream, error) {
	for i := range f.upstreams {
		if f.upstreams[i].ID == id {
			f.upstreams[i] = u
		}
	}
	return f.upstreams, nil
}

func (f *fakeSidecarClient) DeleteUpstream(_ context.Context, id string) ([]Upstream, error) {
	out := make([]Upstream, 0, len(f.upstreams))
	for _, u := range f.upstreams {
		if u.ID != id {
			out = append(out, u)
		}
	}
	f.upstreams = out
	return f.upstreams, nil
}

func (f *fakeSidecarClient) TestUpstream(context.Context, string) (UpstreamTestResult, error) {
	return UpstreamTestResult{OK: true, LatencyMS: 12}, nil
}

func (f *fakeSidecarClient) ListProcesses(context.Context) ([]ProcessInfo, error) {
	return f.processes, nil
}

func (f *fakeSidecarClient) ListConnections(context.Context) ([]ConnectionSnapshot, error) {
	return f.connections, nil
}

func (f *fakeSidecarClient) TrafficSummary(context.Context) (TrafficSummary, error) {
	if f.traffic.History == nil {
		f.traffic.History = []TrafficLogEntry{}
	}
	return f.traffic, nil
}

func (f *fakeSidecarClient) PutTrafficConfig(_ context.Context, cfg TrafficLogConfig) (TrafficSummary, error) {
	f.traffic.Config = cfg
	if f.traffic.History == nil {
		f.traffic.History = []TrafficLogEntry{}
	}
	return f.traffic, nil
}

func TestProcBridgeModuleEmptySlicesAndSanitizedErrors(t *testing.T) {
	client := &fakeSidecarClient{
		healthErr: errors.New(`dial failed reading C:\Users\secret\ProcBridge\api.token`),
	}
	mod := New(Options{
		Enabled: true,
		Config:  DefaultPluginConfig(),
		Client:  client,
	}, slog.Default())

	mux := http.NewServeMux()
	mod.Routes(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/procbridge/status", nil)
	req.RemoteAddr = "127.0.0.1:50000"
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 status snapshot even when sidecar offline, got %d", rec.Code)
	}
	body := rec.Body.String()
	if bytes.Contains(rec.Body.Bytes(), []byte(`C:\Users\secret`)) {
		t.Fatalf("host path leaked in status response: %s", body)
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"rules":[]`)) {
		t.Fatalf("expected empty JSON array for rules, got: %s", body)
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"upstreams":[]`)) {
		t.Fatalf("expected empty JSON array for upstreams, got: %s", body)
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"connections":[]`)) {
		t.Fatalf("expected empty JSON array for connections, got: %s", body)
	}
}

func TestProcBridgeStopCallsGracefulShutdown(t *testing.T) {
	client := &fakeSidecarClient{}
	cfg := DefaultPluginConfig()
	cfg.StopOnDisable = true
	mod := New(Options{
		Enabled: true,
		Config:  cfg,
		Client:  client,
	}, slog.Default())
	mod.markManagedRunning()

	if err := mod.SetEnabled(context.Background(), false); err != nil {
		t.Fatalf("SetEnabled(false): %v", err)
	}
	if !client.shutdownCalled.Load() {
		t.Fatal("expected graceful POST /api/v1/shutdown to be called when disabling managed sidecar")
	}
}

func TestProcBridgeLoopbackAuthGate(t *testing.T) {
	client := &fakeSidecarClient{}
	mod := New(Options{
		Enabled: true,
		Config:  DefaultPluginConfig(),
		Client:  client,
	}, slog.Default())

	mux := http.NewServeMux()
	mod.Routes(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/procbridge/status", nil)
	req.RemoteAddr = "192.168.1.50:54321"
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback unauthenticated request, got %d", rec.Code)
	}

	// Valid rule creation on loopback
	payload, _ := json.Marshal(Rule{
		ID: "r1", Name: "Python", Enabled: true, Priority: 10,
		MatchType: "process_name", Pattern: "python.exe", Protocol: "both", Action: "proxy", UpstreamID: "clash_rule",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/procbridge/rules", bytes.NewReader(payload))
	req.RemoteAddr = "127.0.0.1:54321"
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating rule on loopback, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestProcBridgeRejectsTraversalIDAndSanitizesConfig(t *testing.T) {
	client := &fakeSidecarClient{}
	mod := New(Options{
		Enabled: true,
		Config:  DefaultPluginConfig(),
		Client:  client,
	}, slog.Default())

	mux := http.NewServeMux()
	mod.Routes(mux)

	// Encoded traversal ID must be rejected with 400
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/procbridge/rules/..%2Fshutdown", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for traversal rule id, got %d", rec.Code)
	}
}

func TestProcBridgeTrafficSummaryAndConfig(t *testing.T) {
	client := &fakeSidecarClient{
		traffic: TrafficSummary{
			Config: TrafficLogConfig{Enabled: true, Granularity: "hourly"},
		},
	}
	mod := New(Options{
		Enabled: true,
		Config:  DefaultPluginConfig(),
		Client:  client,
	}, slog.Default())

	mux := http.NewServeMux()
	mod.Routes(mux)

	body := bytes.NewBufferString(`{"enabled":true,"granularity":"daily","log_dir":"D:\\Logs"}`)
	req := httptest.NewRequest(http.MethodPut, "/api/v1/procbridge/traffic/config", body)
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 updating traffic config, got %d: %s", rec.Code, rec.Body.String())
	}
	if client.traffic.Config.Granularity != "daily" || client.traffic.Config.LogDir != `D:\Logs` {
		t.Fatalf("unexpected saved traffic config: %+v", client.traffic.Config)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/procbridge/traffic", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 fetching traffic summary, got %d", rec.Code)
	}
}
