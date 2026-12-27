package airdrop

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type mockPipeClient struct {
	mu            sync.Mutex
	available     bool
	status        PipeStatus
	cards         PipeCards
	commands      []string
	modeSet       string
	stopErr       error
	stopReached   bool
	wifiConnectFn func(ssid, password string, auto, hidden bool) error
	wifiPassSeen  string
}

func (m *mockPipeClient) Available(context.Context) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.available
}

func (m *mockPipeClient) Status(context.Context) (PipeStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.available {
		return PipeStatus{}, ErrPipeUnavailable
	}
	return m.status, nil
}

func (m *mockPipeClient) Cards(context.Context) (PipeCards, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.available {
		return PipeCards{}, ErrPipeUnavailable
	}
	return m.cards, nil
}

func (m *mockPipeClient) SetMode(_ context.Context, mode string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.commands = append(m.commands, "mode:"+mode)
	m.modeSet = mode
	m.status.Mode = mode
	m.status.EffectiveMode = mode
	return nil
}

func (m *mockPipeClient) Wake(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.commands = append(m.commands, "wake")
	m.status.Radio = "on"
	return nil
}

func (m *mockPipeClient) Stop(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.commands = append(m.commands, "stop")
	if m.stopErr != nil {
		return m.stopErr
	}
	m.stopReached = true
	m.status.Radio = "off"
	return nil
}

func (m *mockPipeClient) ClientOpen(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.commands = append(m.commands, "client-open")
	return nil
}

func (m *mockPipeClient) ClientQuit(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.commands = append(m.commands, "client-quit")
	return nil
}

func (m *mockPipeClient) WifiScan(_ context.Context, ssid string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.available {
		return ErrPipeUnavailable
	}
	m.commands = append(m.commands, "wifi-scan:"+ssid)
	m.status.Scanning = true
	return nil
}

func (m *mockPipeClient) WifiConnect(_ context.Context, ssid, password string, auto, hidden bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.available {
		return ErrPipeUnavailable
	}
	m.commands = append(m.commands, "wifi-connect:"+ssid)
	m.wifiPassSeen = password
	if m.wifiConnectFn != nil {
		return m.wifiConnectFn(ssid, password, auto, hidden)
	}
	m.status.WiFi = "connected"
	m.status.SSID = ssid
	return nil
}

func (m *mockPipeClient) WifiDisconnect(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.available {
		return ErrPipeUnavailable
	}
	m.commands = append(m.commands, "wifi-disconnect")
	m.status.WiFi = "disconnected"
	m.status.SSID = ""
	return nil
}

func (m *mockPipeClient) WifiForget(_ context.Context, ssid string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.available {
		return ErrPipeUnavailable
	}
	m.commands = append(m.commands, "wifi-forget:"+ssid)
	return nil
}

func (m *mockPipeClient) WifiAuto(_ context.Context, ssid string, on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.available {
		return ErrPipeUnavailable
	}
	if on {
		m.commands = append(m.commands, "wifi-auto:"+ssid+":on")
	} else {
		m.commands = append(m.commands, "wifi-auto:"+ssid+":off")
	}
	return nil
}

type spyRestorer struct {
	mu    sync.Mutex
	calls int
	res   RestoreResult
}

func (s *spyRestorer) ResetAndGiveBack(ctx context.Context, paths RuntimePaths, pipe PipeClient) RestoreResult {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	if pipe != nil && pipe.Available(ctx) {
		_ = pipe.Stop(ctx)
		_ = pipe.ClientQuit(ctx)
	}
	if s.res.Method == "" {
		return RestoreResult{
			Restored:  true,
			Method:    "pipe",
			Message:   "mock driver returned to OEM",
			DriverOff: true,
		}
	}
	return s.res
}

func TestEnableDisableAndStopForceDriverReset(t *testing.T) {
	pipe := &mockPipeClient{
		available: true,
		status: PipeStatus{
			Connected: true,
			Radio:     "off",
			Mode:      "ondemand",
			Card:      "Intel Wi-Fi 6E AX210",
		},
		cards: PipeCards{
			Candidates: []PipeCardCandidate{{HardwareID: "PCI\\VEN_8086", Name: "Intel AX210", Recognized: true}},
		},
	}
	restorer := &spyRestorer{}
	mod := New(Options{
		ReceiveDir: t.TempDir(),
		DeviceName: "Test-PC",
		Pipe:       pipe,
		Restorer:   restorer,
	}, nil)

	if err := mod.SetEnabled(context.Background(), true); err != nil {
		t.Fatalf("SetEnabled(true) failed: %v", err)
	}
	if pipe.modeSet != "ondemand" {
		t.Fatalf("expected ondemand mode set on enable, got %q", pipe.modeSet)
	}

	// Enable discoverable (10 min) wakes pipe
	if err := mod.setDiscoverable(context.Background(), "everyone", 600); err != nil {
		t.Fatalf("setDiscoverable failed: %v", err)
	}
	snap := mod.Snapshot(context.Background())
	if snap.Discoverable != "everyone" || snap.DriverState != "awdl_active" {
		t.Fatalf("expected everyone + awdl_active, got discoverable=%q driver=%q", snap.Discoverable, snap.DriverState)
	}

	// Disable forces OEM driver return via Restorer + pipe.Stop
	if err := mod.SetEnabled(context.Background(), false); err != nil {
		t.Fatalf("SetEnabled(false) failed: %v", err)
	}
	if restorer.calls != 1 || !pipe.stopReached {
		t.Fatalf("expected driver restore on disable: calls=%d stopReached=%v", restorer.calls, pipe.stopReached)
	}
	snap = mod.Snapshot(context.Background())
	if snap.Enabled || snap.Discoverable != "off" || snap.DriverState != "oem_windows" {
		t.Fatalf("expected clean off/oem_windows after disable, got %#v", snap)
	}

	// Re-enable and call Module.Stop(ctx) -> guarantees driver give-back on exit
	pipe.stopReached = false
	_ = mod.SetEnabled(context.Background(), true)
	_ = mod.setDiscoverable(context.Background(), "everyone", 600)
	if err := mod.Stop(context.Background()); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if !pipe.stopReached || restorer.calls < 2 {
		t.Fatalf("expected Stop(ctx) to force driver give-back, calls=%d stopReached=%v", restorer.calls, pipe.stopReached)
	}
}

func TestSecurityPathValidationAndLoopbackGuard(t *testing.T) {
	// ValidateRuntimeDir rejects traversal
	if _, err := ValidateRuntimeDir(`C:\plugins\..\Windows`); err == nil {
		t.Fatal("expected traversal rejection in runtime_dir")
	}
	if _, err := ValidateRuntimeDir(`relative\path`); err == nil {
		t.Fatal("expected relative path rejection in runtime_dir")
	}

	// SanitizeReceiveFilename rejects traversal and reserved names
	badNames := []string{"../evil.txt", `..\..\boot.ini`, "CON", "con.txt", "LPT1.bin", "bad\x00name.txt", "a:b.txt"}
	for _, name := range badNames {
		if _, err := SanitizeReceiveFilename(name); err == nil {
			t.Fatalf("unsafe filename %q was accepted", name)
		}
	}

	receiveDir := t.TempDir()
	path1, saved1, err := ResolveSafeReceivePath(receiveDir, "report.pdf")
	if err != nil || saved1 != "report.pdf" || !strings.HasPrefix(path1, receiveDir) {
		t.Fatalf("unexpected resolved path: %q %q err=%v", path1, saved1, err)
	}
	if err := os.WriteFile(path1, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, saved2, err := ResolveSafeReceivePath(receiveDir, "report.pdf")
	if err != nil || saved2 != "report (1).pdf" {
		t.Fatalf("expected collision-safe filename, got %q err=%v", saved2, err)
	}

	// Non-loopback client rejected on HTTP routes
	mod := New(Options{ReceiveDir: receiveDir, Pipe: &mockPipeClient{}, Restorer: &spyRestorer{}}, nil)
	mux := http.NewServeMux()
	mod.Routes(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/airdrop/reset", nil)
	req.RemoteAddr = "192.168.10.99:5555"
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthenticated non-loopback request, got %d", rr.Code)
	}
}

func TestIncomingReceiveApprovalAndAutoAccept(t *testing.T) {
	receiveDir := t.TempDir()
	autoAccept := false
	mod := New(Options{
		ReceiveDir:         receiveDir,
		Pipe:               &mockPipeClient{},
		Restorer:           &spyRestorer{},
		AutoAcceptProvider: func() bool { return autoAccept },
	}, nil)

	stage1 := filepath.Join(t.TempDir(), "photo.jpg")
	if err := os.WriteFile(stage1, []byte("jpeg-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Manual approval path
	item, err := mod.EnqueueIncoming(context.Background(), "iPhone 16 Pro", "photo.jpg", 10, stage1)
	if err != nil || item.Status != "pending_approval" {
		t.Fatalf("expected pending_approval, got %#v err=%v", item, err)
	}

	mux := http.NewServeMux()
	mod.Routes(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/airdrop/receive/"+item.ID+"/decision", bytes.NewBufferString(`{"action":"accept"}`))
	req.RemoteAddr = "127.0.0.1:4567"
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on accept, got %d: %s", rr.Code, rr.Body.String())
	}
	destBytes, err := os.ReadFile(filepath.Join(receiveDir, "photo.jpg"))
	if err != nil || string(destBytes) != "jpeg-bytes" {
		t.Fatalf("expected accepted file in receiveDir, got %q err=%v", string(destBytes), err)
	}

	// Auto-accept path
	autoAccept = true
	stage2 := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(stage2, []byte("auto-data"), 0o600); err != nil {
		t.Fatal(err)
	}
	item2, err := mod.EnqueueIncoming(context.Background(), "MacBook Pro", "notes.txt", 9, stage2)
	if err != nil || item2.Status != "completed" {
		t.Fatalf("expected auto_accept completed transfer, got %#v err=%v", item2, err)
	}
	destBytes2, err := os.ReadFile(filepath.Join(receiveDir, "notes.txt"))
	if err != nil || string(destBytes2) != "auto-data" {
		t.Fatalf("expected auto-accepted file in receiveDir, got %q err=%v", string(destBytes2), err)
	}
}

func TestMultipartStreamingSendAndSSEEvents(t *testing.T) {
	mod := New(Options{
		Enabled:    true,
		ReceiveDir: t.TempDir(),
		Pipe:       &mockPipeClient{available: true},
		Restorer:   &spyRestorer{},
	}, nil)
	mux := http.NewServeMux()
	mod.Routes(mux)

	// Start real httptest server for SSE stream testing
	srv := httptest.NewServer(mux)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sseReq, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1/airdrop/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("connect SSE failed: %v", err)
	}
	defer sseResp.Body.Close()

	reader := bufio.NewReader(sseResp.Body)
	firstEventLine, err := reader.ReadString('\n')
	if err != nil || !strings.HasPrefix(firstEventLine, "event: status") {
		t.Fatalf("expected initial SSE event: status, got %q err=%v", firstEventLine, err)
	}

	// Queue via HTTP and verify private host path is NOT leaked in JSON status
	tmpFile := filepath.Join(t.TempDir(), "secret-source-file.txt")
	if err := os.WriteFile(tmpFile, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	qBody, _ := json.Marshal(map[string]any{"paths": []string{tmpFile}})
	qReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/airdrop/queue", bytes.NewReader(qBody))
	qResp, err := http.DefaultClient.Do(qReq)
	if err != nil || qResp.StatusCode != http.StatusOK {
		t.Fatalf("queue failed: resp=%v err=%v", qResp, err)
	}
	_ = qResp.Body.Close()

	statusResp, err := http.Get(srv.URL + "/api/v1/airdrop/status")
	if err != nil {
		t.Fatal(err)
	}
	var rawStatus bytes.Buffer
	_, _ = rawStatus.ReadFrom(statusResp.Body)
	_ = statusResp.Body.Close()
	if strings.Contains(rawStatus.String(), filepath.Dir(tmpFile)) {
		t.Fatalf("status leaked source directory path: %s", rawStatus.String())
	}
	if !strings.Contains(rawStatus.String(), "secret-source-file.txt") {
		t.Fatalf("expected queued filename in status: %s", rawStatus.String())
	}

	// Test multipart streaming upload to /api/v1/airdrop/send
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("peer_id", "peer-1")
	fw, _ := mw.CreateFormFile("files", "drop.bin")
	_, _ = fw.Write([]byte("streamed-content"))
	_ = mw.Close()

	sendResp, err := http.Post(srv.URL+"/api/v1/airdrop/send", mw.FormDataContentType(), &mpBuf)
	if err != nil {
		t.Fatal(err)
	}
	_ = sendResp.Body.Close()
	if sendResp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted on multipart send, got %d", sendResp.StatusCode)
	}
}

func TestSnapshotJSONNeverEmitsNullSlices(t *testing.T) {
	mod := New(Options{
		Enabled:    true,
		ReceiveDir: t.TempDir(),
		Pipe:       &mockPipeClient{available: false},
		Restorer:   &spyRestorer{},
	}, nil)

	snap := mod.Snapshot(context.Background())
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	body := string(raw)
	for _, field := range []string{`"cards":[]`, `"peers":[]`, `"transfers":[]`, `"queued_files":[]`, `"wifi_networks":[]`, `"wifi_known_networks":[]`} {
		if !strings.Contains(body, field) {
			t.Fatalf("expected %s (non-null empty array) in snapshot JSON: %s", field, body)
		}
	}
	for _, bad := range []string{`"cards":null`, `"peers":null`, `"transfers":null`, `"queued_files":null`, `"wifi_networks":null`, `"wifi_known_networks":null`} {
		if strings.Contains(body, bad) {
			t.Fatalf("snapshot JSON must never contain %s: %s", bad, body)
		}
	}
}

func TestDiscoverableFailsWhenSidecarOfflineAndRefreshWorks(t *testing.T) {
	pipe := &mockPipeClient{available: false}
	mod := New(Options{
		Enabled:    true,
		ReceiveDir: t.TempDir(),
		Pipe:       pipe,
		Restorer:   &spyRestorer{},
	}, nil)

	if err := mod.setDiscoverable(context.Background(), "everyone", 600); err == nil {
		t.Fatal("expected setDiscoverable(everyone) to fail when sidecar pipe is offline")
	}
	snap := mod.Snapshot(context.Background())
	if snap.Discoverable != "off" || snap.BluetoothReady {
		t.Fatalf("expected discoverable=off and bluetooth_ready=false when offline, got %#v", snap)
	}

	mux := http.NewServeMux()
	mod.Routes(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/airdrop/refresh", nil)
	req.RemoteAddr = "127.0.0.1:4321"
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/v1/airdrop/refresh, got %d: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"cards":[]`) {
		t.Fatalf("expected non-null arrays in refresh response: %s", rr.Body.String())
	}
}

type mockEngineRunner struct {
	mu       sync.Mutex
	running  bool
	started  int
	stopped  int
	lookHist []bool
	sent     []struct {
		id    string
		peer  string
		files []string
	}
	answered []struct {
		id     string
		accept bool
	}
	onEvent  func(EngineEvent)
	onExit   func(error)
	lastOpts EngineStartOptions
}

func (m *mockEngineRunner) Start(opts EngineStartOptions, onEvent func(EngineEvent), onExit func(error)) error {
	m.mu.Lock()
	m.running = true
	m.started++
	m.lastOpts = opts
	m.onEvent = onEvent
	m.onExit = onExit
	m.mu.Unlock()
	return nil
}

func (m *mockEngineRunner) Running() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running
}

func (m *mockEngineRunner) Look(on bool) error {
	m.mu.Lock()
	m.lookHist = append(m.lookHist, on)
	m.mu.Unlock()
	return nil
}

func (m *mockEngineRunner) SendFiles(id, peer string, files []string) error {
	m.mu.Lock()
	m.sent = append(m.sent, struct {
		id    string
		peer  string
		files []string
	}{id: id, peer: peer, files: append([]string(nil), files...)})
	m.mu.Unlock()
	return nil
}

func (m *mockEngineRunner) Answer(id string, accept bool) error {
	m.mu.Lock()
	m.answered = append(m.answered, struct {
		id     string
		accept bool
	}{id: id, accept: accept})
	m.mu.Unlock()
	return nil
}

func (m *mockEngineRunner) Cancel(string) error { return nil }

func (m *mockEngineRunner) UpdateSettings(string, string, bool) error { return nil }

func (m *mockEngineRunner) Stop() error {
	m.mu.Lock()
	was := m.running
	m.running = false
	if was {
		m.stopped++
	}
	m.mu.Unlock()
	return nil
}

func (m *mockEngineRunner) emit(ev EngineEvent) {
	m.mu.Lock()
	cb := m.onEvent
	m.mu.Unlock()
	if cb != nil {
		cb(ev)
	}
}

func (m *mockEngineRunner) exit(err error) {
	m.mu.Lock()
	m.running = false
	cb := m.onExit
	m.mu.Unlock()
	if cb != nil {
		cb(err)
	}
}

func TestDiscoverRuntimeDetectsNekoDropPythonEngine(t *testing.T) {
	root := t.TempDir()
	for _, sub := range []string{"python", "airdrop", "openssl", "appleid"} {
		if err := os.MkdirAll(filepath.Join(root, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{
		"NekoDropService.exe",
		"restore.ps1",
		filepath.Join("python", "python.exe"),
		filepath.Join("airdrop", "engine.py"),
		filepath.Join("appleid", "appleid.exe"),
	} {
		if err := os.WriteFile(filepath.Join(root, rel), []byte("stub"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	rp := DiscoverRuntime(root, "")
	if !rp.Ready || !rp.HasPythonEngine() {
		t.Fatalf("expected Ready && HasPythonEngine(), got %#v", rp)
	}
	if rp.PythonExe != filepath.Join(root, "python", "python.exe") {
		t.Fatalf("unexpected PythonExe: %q", rp.PythonExe)
	}
	if rp.EngineScript != filepath.Join(root, "airdrop", "engine.py") {
		t.Fatalf("unexpected EngineScript: %q", rp.EngineScript)
	}
	if rp.EngineBinary != rp.EngineScript {
		t.Fatalf("expected EngineBinary fallback to EngineScript, got %q", rp.EngineBinary)
	}
	if rp.OpenSSLDir != filepath.Join(root, "openssl") {
		t.Fatalf("unexpected OpenSSLDir: %q", rp.OpenSSLDir)
	}
	if rp.AppleIDExe != filepath.Join(root, "appleid", "appleid.exe") {
		t.Fatalf("unexpected AppleIDExe: %q", rp.AppleIDExe)
	}
}

func TestEnginePeerDiscoverySendAndReceiveFlow(t *testing.T) {
	root := t.TempDir()
	for _, sub := range []string{"python", "airdrop"} {
		if err := os.MkdirAll(filepath.Join(root, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{
		"NekoDropService.exe",
		"restore.ps1",
		filepath.Join("python", "python.exe"),
		filepath.Join("airdrop", "engine.py"),
	} {
		if err := os.WriteFile(filepath.Join(root, rel), []byte("stub"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	pipe := &mockPipeClient{
		available: true,
		status: PipeStatus{
			Connected: true,
			Radio:     "off",
			Mode:      "ondemand",
			Card:      "Intel Wi-Fi 6 AX201",
		},
	}
	restorer := &spyRestorer{}
	eng := &mockEngineRunner{}
	cfg := DefaultPluginConfig()
	cfg.RuntimeDir = root

	mod := New(Options{
		Enabled:    true,
		Config:     cfg,
		ReceiveDir: t.TempDir(),
		DeviceName: "Win-PC",
		Pipe:       pipe,
		Restorer:   restorer,
		Engine:     eng,
	}, nil)

	if err := mod.SetEnabled(context.Background(), true); err != nil {
		t.Fatalf("SetEnabled(true) failed: %v", err)
	}
	if !eng.Running() || eng.started != 1 {
		t.Fatalf("expected engine started on enable, running=%v started=%d", eng.Running(), eng.started)
	}

	if err := mod.setDiscoverable(context.Background(), "everyone", 600); err != nil {
		t.Fatalf("setDiscoverable failed: %v", err)
	}
	eng.mu.Lock()
	lookCount := len(eng.lookHist)
	lastLook := lookCount > 0 && eng.lookHist[lookCount-1]
	eng.mu.Unlock()
	if !lastLook {
		t.Fatalf("expected Look(true) after setDiscoverable(everyone), lookHist=%v", eng.lookHist)
	}

	// Simulate iPhone discovered by engine.py
	eng.emit(EngineEvent{Event: "link", Up: true})
	eng.emit(EngineEvent{Event: "looking", On: true, Beacon: true})
	eng.emit(EngineEvent{
		Event:   "peer",
		ID:      "iphone-1",
		Name:    "Boyji iPhone",
		Model:   "iPhone16,2",
		Address: "fe80::1234",
	})

	snap := mod.Snapshot(context.Background())
	if snap.DriverState != "awdl_active" || !snap.BluetoothReady {
		t.Fatalf("expected awdl_active and bluetooth_ready, got driver=%q bt=%v", snap.DriverState, snap.BluetoothReady)
	}
	if len(snap.Peers) != 1 || snap.Peers[0].ID != "iphone-1" || snap.Peers[0].DeviceType != "iphone" {
		t.Fatalf("expected 1 iphone peer, got %#v", snap.Peers)
	}

	// Send via HTTP multipart upload
	mux := http.NewServeMux()
	mod.Routes(mux)

	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("peer_id", "iphone-1")
	fw, _ := mw.CreateFormFile("files", "vacation.jpg")
	_, _ = fw.Write([]byte("photo-data"))
	_ = mw.Close()

	sendReq := httptest.NewRequest(http.MethodPost, "/api/v1/airdrop/send", &mpBuf)
	sendReq.Header.Set("Content-Type", mw.FormDataContentType())
	sendReq.RemoteAddr = "127.0.0.1:4000"
	sendRR := httptest.NewRecorder()
	mux.ServeHTTP(sendRR, sendReq)
	if sendRR.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted on send, got %d: %s", sendRR.Code, sendRR.Body.String())
	}

	eng.mu.Lock()
	if len(eng.sent) != 1 || eng.sent[0].peer != "iphone-1" || !strings.HasSuffix(eng.sent[0].files[0], "vacation.jpg") {
		t.Fatalf("unexpected SendFiles call: %#v", eng.sent)
	}
	sentID := eng.sent[0].id
	eng.mu.Unlock()

	total := int64(10)
	doneHalf := int64(5)
	eng.emit(EngineEvent{Event: "send", ID: sentID, State: "sending", Done: &doneHalf, Total: &total})
	snap = mod.Snapshot(context.Background())
	if snap.Transfers[0].Status != "transferring" || snap.Transfers[0].Progress != 50 {
		t.Fatalf("expected transferring at 50%%, got %#v", snap.Transfers[0])
	}

	eng.emit(EngineEvent{Event: "send", ID: sentID, State: "sent", Done: &total, Total: &total})
	snap = mod.Snapshot(context.Background())
	if snap.Transfers[0].Status != "completed" || snap.Transfers[0].Progress != 100 {
		t.Fatalf("expected completed at 100%%, got %#v", snap.Transfers[0])
	}

	// Simulate incoming AirDrop offer -> accept -> completed
	eng.emit(EngineEvent{
		Event:  "asked",
		ID:     "r1",
		Sender: "Boyji iPhone",
		Peer:   "fe80::1234",
		Files:  []EngineFileMeta{{Name: "IMG_0001.HEIC", Size: &total}},
		Total:  &total,
		Waits:  true,
	})
	if _, err := mod.decideReceive("r1", "accept"); err != nil {
		t.Fatalf("decideReceive failed: %v", err)
	}
	eng.emit(EngineEvent{Event: "incoming", ID: "r1", Done: &doneHalf, Total: &total})
	eng.emit(EngineEvent{Event: "stored", ID: "r1", Names: []string{"IMG_0001.HEIC"}})

	snap = mod.Snapshot(context.Background())
	if snap.Transfers[0].ID != "r1" || snap.Transfers[0].Status != "completed" || snap.Transfers[0].SavedName != "IMG_0001.HEIC" {
		t.Fatalf("expected completed incoming transfer, got %#v", snap.Transfers[0])
	}

	// Disable stops engine & restores OEM driver
	if err := mod.SetEnabled(context.Background(), false); err != nil {
		t.Fatalf("SetEnabled(false) failed: %v", err)
	}
	if eng.Running() || eng.stopped == 0 || restorer.calls == 0 {
		t.Fatalf("expected engine stopped and restorer called on disable, running=%v stopped=%d calls=%d", eng.Running(), eng.stopped, restorer.calls)
	}
}

func TestResolveEngineReceiveDirRelativeToAbsolute(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)

	resolved, err := resolveEngineReceiveDir("data/received")
	if err != nil {
		t.Fatalf("resolveEngineReceiveDir failed: %v", err)
	}
	if !filepath.IsAbs(resolved) {
		t.Fatalf("expected absolute path, got %q", resolved)
	}
	expected := filepath.Join(tmp, "data", "received")
	if resolved != expected {
		t.Fatalf("expected %q, got %q", expected, resolved)
	}
	info, statErr := os.Stat(resolved)
	if statErr != nil || !info.IsDir() {
		t.Fatalf("expected directory %q to exist, statErr=%v", resolved, statErr)
	}

	empty, err := resolveEngineReceiveDir("   ")
	if err != nil || empty != "" {
		t.Fatalf("expected empty string and nil err for whitespace input, got %q, %v", empty, err)
	}
}

func TestSanitizeEngineDeviceName(t *testing.T) {
	if got := sanitizeEngineDeviceName(""); got != "Windows PC" {
		t.Fatalf("expected fallback for empty name, got %q", got)
	}
	if got := sanitizeEngineDeviceName(`/\<>:"|?*` + "\x00\x1f\u202e"); got != "Windows PC" {
		t.Fatalf("expected fallback for all-unsafe name, got %q", got)
	}
	if got := sanitizeEngineDeviceName("My:PC/Desk\nTop\u202e"); got != "MyPCDeskTop" {
		t.Fatalf("expected stripped unsafe chars, got %q", got)
	}
	longName := strings.Repeat("测", 70)
	gotLong := sanitizeEngineDeviceName(longName)
	if len([]rune(gotLong)) != 63 {
		t.Fatalf("expected truncated length 63 runes, got %d", len([]rune(gotLong)))
	}
}

func TestSanitizeEngineStderrLineRedactsDrivePaths(t *testing.T) {
	raw := "engine.py: error: --outdir:\nD:\\Tools\\nekodrop\\airdrop\\data\\received is not an existing directory; alt C:/Users/alice/test.txt"
	got := sanitizeEngineStderrLine(raw)
	if strings.Contains(got, `D:\`) || strings.Contains(got, `C:/`) || strings.Contains(got, "\n") {
		t.Fatalf("expected drive paths and newlines redacted, got %q", got)
	}
	if !strings.Contains(got, "<path> is not an existing directory") || !strings.Contains(got, "alt <path>") {
		t.Fatalf("expected <path> placeholder in sanitized stderr, got %q", got)
	}
}

func TestModuleNormalizesRelativeReceiveDirAndSurfacesEngineExitNotice(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)

	runtimeRoot := t.TempDir()
	for _, sub := range []string{"python", "airdrop"} {
		if err := os.MkdirAll(filepath.Join(runtimeRoot, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{
		"NekoDropService.exe",
		filepath.Join("python", "python.exe"),
		filepath.Join("airdrop", "engine.py"),
	} {
		if err := os.WriteFile(filepath.Join(runtimeRoot, rel), []byte("stub"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	pipe := &mockPipeClient{
		available: true,
		status: PipeStatus{
			Connected: true,
			Radio:     "off",
			Mode:      "ondemand",
			Card:      "Intel Wi-Fi 6 AX201",
		},
	}
	eng := &mockEngineRunner{}
	cfg := DefaultPluginConfig()
	cfg.RuntimeDir = runtimeRoot

	// Start with Enabled=true in constructor without calling SetEnabled first so serviceConnected starts false,
	// simulating switching to discoverable right after service comes online.
	mod := New(Options{
		Enabled:    true,
		Config:     cfg,
		ReceiveDir: "data/received",
		DeviceName: "Win/PC:01",
		Pipe:       pipe,
		Restorer:   &spyRestorer{},
		Engine:     eng,
	}, nil)

	if err := mod.setDiscoverable(context.Background(), "everyone", 600); err != nil {
		t.Fatalf("setDiscoverable failed: %v", err)
	}

	eng.mu.Lock()
	started := eng.started
	opts := eng.lastOpts
	eng.mu.Unlock()
	if started != 1 {
		t.Fatalf("expected engine started once via setDiscoverable, got %d", started)
	}
	expectedDir := filepath.Join(tmp, "data", "received")
	if !filepath.IsAbs(opts.ReceiveDir) || opts.ReceiveDir != expectedDir {
		t.Fatalf("expected normalized absolute ReceiveDir %q, got %q", expectedDir, opts.ReceiveDir)
	}

	eng.exit(errors.New("exit status 2 (engine.py: error: invalid argument)"))

	snap := mod.Snapshot(context.Background())
	if !strings.Contains(snap.Notice, "AirDrop 引擎意外退出") || !strings.Contains(snap.Notice, "exit status 2") {
		t.Fatalf("expected exit notice in snapshot, got %q", snap.Notice)
	}
}

func TestAlwaysListeningAndPauseBehaviorByMode(t *testing.T) {
	// 1. On-demand: SetEnabled(true) auto-starts continuous listening (no expiry); pausing restores NIC
	pipeOnDemand := &mockPipeClient{
		available: true,
		status:    PipeStatus{Connected: true, Radio: "off", Mode: "ondemand"},
	}
	restorerOnDemand := &spyRestorer{}
	engOnDemand := &mockEngineRunner{}
	modOnDemand := New(Options{
		ReceiveDir: t.TempDir(),
		Pipe:       pipeOnDemand,
		Restorer:   restorerOnDemand,
		Engine:     engOnDemand,
	}, nil)

	if err := modOnDemand.SetEnabled(context.Background(), true); err != nil {
		t.Fatalf("SetEnabled(true) failed: %v", err)
	}
	snap := modOnDemand.Snapshot(context.Background())
	if snap.Discoverable != "everyone" || snap.DiscoverableUntil != nil || snap.DiscoverableRemainingSeconds != 0 {
		t.Fatalf("expected continuous listening without timeout, got discoverable=%q until=%v rem=%d",
			snap.Discoverable, snap.DiscoverableUntil, snap.DiscoverableRemainingSeconds)
	}
	if err := modOnDemand.setDiscoverable(context.Background(), "off", 0); err != nil {
		t.Fatalf("pause in ondemand failed: %v", err)
	}
	if restorerOnDemand.calls != 1 || !pipeOnDemand.stopReached {
		t.Fatalf("expected ondemand pause to stop and return NIC, calls=%d stopReached=%v", restorerOnDemand.calls, pipeOnDemand.stopReached)
	}

	// 2. Concurrent: pausing listening must keep concurrent Wi-Fi connected (no NIC reset / pipe.Stop)
	pipeConcurrent := &mockPipeClient{
		available: true,
		status: PipeStatus{
			Connected:     true,
			Radio:         "on",
			Mode:          "concurrent",
			EffectiveMode: "concurrent",
			WiFi:          "connected",
			SSID:          "Office-5G",
		},
	}
	restorerConcurrent := &spyRestorer{}
	engConcurrent := &mockEngineRunner{}
	cfg := DefaultPluginConfig()
	cfg.Mode = "concurrent"
	modConcurrent := New(Options{
		Config:     cfg,
		ReceiveDir: t.TempDir(),
		Pipe:       pipeConcurrent,
		Restorer:   restorerConcurrent,
		Engine:     engConcurrent,
	}, nil)

	if err := modConcurrent.SetEnabled(context.Background(), true); err != nil {
		t.Fatalf("concurrent SetEnabled(true) failed: %v", err)
	}
	if err := modConcurrent.setDiscoverable(context.Background(), "off", 0); err != nil {
		t.Fatalf("pause in concurrent failed: %v", err)
	}
	if restorerConcurrent.calls != 0 || pipeConcurrent.stopReached {
		t.Fatalf("expected concurrent pause to keep Wi-Fi/radio alive, restorerCalls=%d stopReached=%v", restorerConcurrent.calls, pipeConcurrent.stopReached)
	}
	snapConc := modConcurrent.Snapshot(context.Background())
	if snapConc.Discoverable != "off" || snapConc.WiFiSSID != "Office-5G" || snapConc.WiFiState != "connected" {
		t.Fatalf("expected paused discovery with preserved Wi-Fi, got %#v", snapConc)
	}
}

func TestInferDeviceTypeFiveCategories(t *testing.T) {
	cases := []struct {
		model string
		name  string
		want  string
	}{
		{"iPhone16,2", "My iPhone", "iphone"},
		{"", "Mac's iPhone", "iphone"},
		{"iPad14,5", "Studio iPad", "ipad"},
		{"MacBookPro18,1", "Work Mac", "mac"},
		{"", "Living Room iMac", "mac"},
		{"SM-S928B", "Galaxy S24", "android"},
		{"Pixel 9 Pro", "Google Pixel", "android"},
		{"23116PN5BC", "Xiaomi 14", "android"},
		{"UnknownModel", "Mystery Device", "other"},
	}
	for _, tc := range cases {
		if got := inferDeviceType(tc.model, tc.name); got != tc.want {
			t.Fatalf("inferDeviceType(%q, %q) = %q, want %q", tc.model, tc.name, got, tc.want)
		}
	}
}

func TestConcurrentWiFiEndpointsValidationAndSecurity(t *testing.T) {
	pipe := &mockPipeClient{
		available: true,
		status: PipeStatus{
			Connected:     true,
			Radio:         "on",
			Mode:          "concurrent",
			EffectiveMode: "concurrent",
			WiFi:          "disconnected",
			Networks: []PipeWiFiNetwork{
				{SSID: "Studio-5G", Channel: 149, DBM: -52, Security: "WPA2", Saved: false},
			},
			KnownNetworks: []PipeKnownNetwork{
				{SSID: "HomeNet", Auto: true},
			},
		},
	}
	cfg := DefaultPluginConfig()
	cfg.Mode = "concurrent"
	mod := New(Options{
		Enabled:    true,
		Config:     cfg,
		ReceiveDir: t.TempDir(),
		Pipe:       pipe,
		Restorer:   &spyRestorer{},
	}, nil)

	mux := http.NewServeMux()
	mod.Routes(mux)

	// Non-loopback rejected
	nonLocal := httptest.NewRequest(http.MethodPost, "/api/v1/airdrop/wifi/scan", nil)
	nonLocal.RemoteAddr = "192.168.1.50:9999"
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, nonLocal)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback wifi scan, got %d", rr.Code)
	}

	// Scan
	scanReq := httptest.NewRequest(http.MethodPost, "/api/v1/airdrop/wifi/scan", nil)
	scanReq.RemoteAddr = "127.0.0.1:5000"
	scanRR := httptest.NewRecorder()
	mux.ServeHTTP(scanRR, scanReq)
	if scanRR.Code != http.StatusOK {
		t.Fatalf("expected 200 on wifi scan, got %d: %s", scanRR.Code, scanRR.Body.String())
	}

	// Connect rejects empty SSID
	badConn := httptest.NewRequest(http.MethodPost, "/api/v1/airdrop/wifi/connect", bytes.NewBufferString(`{"ssid":"   ","password":"secret"}`))
	badConn.RemoteAddr = "127.0.0.1:5000"
	badRR := httptest.NewRecorder()
	mux.ServeHTTP(badRR, badConn)
	if badRR.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for blank ssid, got %d", badRR.Code)
	}

	// Connect forwards password to pipe and never echoes password in HTTP response
	secretPass := "SuperSecretPassphrase987!"
	connBody, _ := json.Marshal(map[string]any{
		"ssid":     "Studio-5G",
		"password": secretPass,
		"auto":     true,
		"hidden":   false,
	})
	connReq := httptest.NewRequest(http.MethodPost, "/api/v1/airdrop/wifi/connect", bytes.NewReader(connBody))
	connReq.RemoteAddr = "127.0.0.1:5000"
	connRR := httptest.NewRecorder()
	mux.ServeHTTP(connRR, connReq)
	if connRR.Code != http.StatusOK {
		t.Fatalf("expected 200 on wifi connect, got %d: %s", connRR.Code, connRR.Body.String())
	}
	if pipe.wifiPassSeen != secretPass {
		t.Fatalf("expected password forwarded to pipe, got %q", pipe.wifiPassSeen)
	}
	if strings.Contains(connRR.Body.String(), secretPass) {
		t.Fatalf("response must NEVER echo Wi-Fi password: %s", connRR.Body.String())
	}
	if !strings.Contains(connRR.Body.String(), `"wifi_ssid":"Studio-5G"`) {
		t.Fatalf("expected updated wifi_ssid in response: %s", connRR.Body.String())
	}

	// Auto toggle, forget, disconnect
	for _, tc := range []struct {
		path string
		body string
	}{
		{"/api/v1/airdrop/wifi/auto", `{"ssid":"Studio-5G","on":false}`},
		{"/api/v1/airdrop/wifi/forget", `{"ssid":"Studio-5G"}`},
		{"/api/v1/airdrop/wifi/disconnect", ``},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewBufferString(tc.body))
		req.RemoteAddr = "127.0.0.1:5000"
		resp := httptest.NewRecorder()
		mux.ServeHTTP(resp, req)
		if resp.Code != http.StatusOK {
			t.Fatalf("%s returned %d: %s", tc.path, resp.Code, resp.Body.String())
		}
	}

	// Rejected in ondemand mode
	mod.ApplyConfig(map[string]any{"mode": "ondemand"})
	ondemandReq := httptest.NewRequest(http.MethodPost, "/api/v1/airdrop/wifi/scan", nil)
	ondemandReq.RemoteAddr = "127.0.0.1:5000"
	ondemandRR := httptest.NewRecorder()
	mux.ServeHTTP(ondemandRR, ondemandReq)
	if ondemandRR.Code != http.StatusConflict {
		t.Fatalf("expected 409 conflict in ondemand mode, got %d: %s", ondemandRR.Code, ondemandRR.Body.String())
	}
}

func TestFriendlyAppleModelMapping(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"iPhone18,2", "iPhone 17 Pro Max"},
		{"iPhone16,2", "iPhone 15 Pro Max"},
		{"CustomApple99,1", "CustomApple99,1"},
		{"   ", ""},
	}
	for _, tc := range cases {
		if got := friendlyAppleModel(tc.raw); got != tc.want {
			t.Fatalf("friendlyAppleModel(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func newTestEngineModule(t *testing.T, storePath string) (*Module, *mockEngineRunner) {
	t.Helper()
	root := t.TempDir()
	for _, sub := range []string{"python", "airdrop"} {
		if err := os.MkdirAll(filepath.Join(root, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{
		"NekoDropService.exe",
		"restore.ps1",
		filepath.Join("python", "python.exe"),
		filepath.Join("airdrop", "engine.py"),
	} {
		if err := os.WriteFile(filepath.Join(root, rel), []byte("stub"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := DefaultPluginConfig()
	cfg.RuntimeDir = root
	eng := &mockEngineRunner{}
	mod := New(Options{
		Enabled:       true,
		Config:        cfg,
		ReceiveDir:    t.TempDir(),
		PeerStorePath: storePath,
		Engine:        eng,
		Pipe: &mockPipeClient{
			available: true,
			status:    PipeStatus{Connected: true, Mode: "ondemand"},
		},
		Restorer: &spyRestorer{},
	}, nil)
	if err := mod.SetEnabled(context.Background(), true); err != nil {
		t.Fatalf("SetEnabled(true) failed: %v", err)
	}
	return mod, eng
}

func TestPeerProfileCustomPersistenceAndReconnect(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "airdrop_peers.json")
	mod1, eng1 := newTestEngineModule(t, storePath)

	eng1.emit(EngineEvent{
		Event:   "peer",
		ID:      "session-a",
		Name:    "99",
		Model:   "",
		Address: "fe80::1",
	})
	if snap := mod1.Snapshot(context.Background()); len(snap.Peers) != 1 || snap.Peers[0].DeviceType != "other" {
		t.Fatalf("expected fallback 'other' before customization, got %#v", snap.Peers)
	}

	mux1 := http.NewServeMux()
	mod1.Routes(mux1)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/airdrop/peer/profile", bytes.NewBufferString(`{"peer_id":"session-a","name":"99","device_type":"iphone"}`))
	req.RemoteAddr = "127.0.0.1:4100"
	rr := httptest.NewRecorder()
	mux1.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/airdrop/peer/profile = %d: %s", rr.Code, rr.Body.String())
	}
	var updated StatusSnapshot
	if err := json.Unmarshal(rr.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(updated.Peers) != 1 || updated.Peers[0].DeviceType != "iphone" || updated.Peers[0].DeviceTypeSource != "custom" {
		t.Fatalf("expected updated custom iphone peer, got %#v", updated.Peers)
	}

	// Simulate app restart & rotating mDNS peer ID
	mod2, eng2 := newTestEngineModule(t, storePath)
	eng2.emit(EngineEvent{
		Event:   "peer",
		ID:      "session-b-rotated",
		Name:    "99",
		Model:   "",
		Address: "fe80::2",
	})
	snap2 := mod2.Snapshot(context.Background())
	if len(snap2.Peers) != 1 || snap2.Peers[0].DeviceType != "iphone" || snap2.Peers[0].DeviceTypeSource != "custom" {
		t.Fatalf("expected persisted custom iphone after restart/reconnect, got %#v", snap2.Peers)
	}

	// Reset back to auto
	mux2 := http.NewServeMux()
	mod2.Routes(mux2)
	resetReq := httptest.NewRequest(http.MethodPost, "/api/v1/airdrop/peer/profile", bytes.NewBufferString(`{"peer_id":"session-b-rotated","name":"99","device_type":"auto"}`))
	resetReq.RemoteAddr = "127.0.0.1:4100"
	resetRR := httptest.NewRecorder()
	mux2.ServeHTTP(resetRR, resetReq)
	if resetRR.Code != http.StatusOK {
		t.Fatalf("reset POST = %d: %s", resetRR.Code, resetRR.Body.String())
	}
	snapReset := mod2.Snapshot(context.Background())
	if len(snapReset.Peers) != 1 || snapReset.Peers[0].DeviceType != "other" || snapReset.Peers[0].DeviceTypeSource != "" {
		t.Fatalf("expected fallback 'other' after auto reset, got %#v", snapReset.Peers)
	}
}

func TestPeerProfileAutoLearnFromAskedEvent(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "airdrop_peers.json")
	mod1, eng1 := newTestEngineModule(t, storePath)

	eng1.emit(EngineEvent{Event: "peer", ID: "p1", Name: "99", Model: ""})
	eng1.emit(EngineEvent{
		Event:  "asked",
		ID:     "r1",
		Sender: "99",
		Model:  "iPhone18,2",
		Peer:   "fe80::1",
		Files:  []EngineFileMeta{{Name: "photo.jpg", Size: int64Ptr(1024)}},
		Total:  int64Ptr(1024),
	})

	snap := mod1.Snapshot(context.Background())
	if len(snap.Peers) != 1 || snap.Peers[0].DeviceType != "iphone" || snap.Peers[0].Model != "iPhone 17 Pro Max" {
		t.Fatalf("expected live auto-learned iPhone 17 Pro Max, got %#v", snap.Peers)
	}

	// Verify auto-learned profile survives restart when model is again omitted on /Discover
	mod2, eng2 := newTestEngineModule(t, storePath)
	eng2.emit(EngineEvent{Event: "peer", ID: "p2", Name: "99", Model: ""})
	snap2 := mod2.Snapshot(context.Background())
	if len(snap2.Peers) != 1 || snap2.Peers[0].DeviceType != "iphone" || snap2.Peers[0].Model != "iPhone 17 Pro Max" || snap2.Peers[0].DeviceTypeSource != "auto" {
		t.Fatalf("expected persisted auto-learned model across restart, got %#v", snap2.Peers)
	}

	// Ensure a custom override (e.g. ipad) is NOT overwritten by subsequent asked model events
	mux2 := http.NewServeMux()
	mod2.Routes(mux2)
	customReq := httptest.NewRequest(http.MethodPost, "/api/v1/airdrop/peer/profile", bytes.NewBufferString(`{"peer_id":"p2","name":"99","device_type":"ipad"}`))
	customReq.RemoteAddr = "127.0.0.1:4100"
	customRR := httptest.NewRecorder()
	mux2.ServeHTTP(customRR, customReq)
	if customRR.Code != http.StatusOK {
		t.Fatalf("custom POST = %d: %s", customRR.Code, customRR.Body.String())
	}
	eng2.emit(EngineEvent{
		Event:  "asked",
		ID:     "r2",
		Sender: "99",
		Model:  "iPhone18,2",
		Peer:   "fe80::1",
		Files:  []EngineFileMeta{{Name: "photo2.jpg", Size: int64Ptr(512)}},
		Total:  int64Ptr(512),
	})
	snapCustom := mod2.Snapshot(context.Background())
	if snapCustom.Peers[0].DeviceType != "ipad" || snapCustom.Peers[0].DeviceTypeSource != "custom" {
		t.Fatalf("expected custom override preserved over asked model, got %#v", snapCustom.Peers[0])
	}
}

func TestPeerProfileEndpointValidation(t *testing.T) {
	mod := New(Options{
		Enabled:  true,
		Pipe:     &mockPipeClient{available: true, status: PipeStatus{Connected: true}},
		Restorer: &spyRestorer{},
	}, nil)
	mux := http.NewServeMux()
	mod.Routes(mux)

	for _, tc := range []struct {
		name       string
		body       string
		remoteAddr string
		wantCode   int
	}{
		{"invalid_device_type", `{"name":"99","device_type":"toaster"}`, "127.0.0.1:5000", http.StatusBadRequest},
		{"missing_name", `{"name":"  ","device_type":"iphone"}`, "127.0.0.1:5000", http.StatusBadRequest},
		{"generic_name", `{"name":"Apple Device","device_type":"iphone"}`, "127.0.0.1:5000", http.StatusBadRequest},
		{"non_loopback_forbidden", `{"name":"99","device_type":"iphone"}`, "192.168.1.50:5000", http.StatusForbidden},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/airdrop/peer/profile", bytes.NewBufferString(tc.body))
		req.RemoteAddr = tc.remoteAddr
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		if rr.Code != tc.wantCode {
			t.Fatalf("%s: status = %d, want %d (%s)", tc.name, rr.Code, tc.wantCode, rr.Body.String())
		}
	}
}

func int64Ptr(v int64) *int64 { return &v }

func TestModeToggleAndIdentityEndpointsRestartEngine(t *testing.T) {
	root := t.TempDir()
	for _, sub := range []string{"python", "airdrop"} {
		if err := os.MkdirAll(filepath.Join(root, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{
		"NekoDropService.exe",
		filepath.Join("python", "python.exe"),
		filepath.Join("airdrop", "engine.py"),
	} {
		if err := os.WriteFile(filepath.Join(root, rel), []byte("stub"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	pipe := &mockPipeClient{
		available: true,
		status:    PipeStatus{Connected: true, Radio: "on", Mode: "ondemand", EffectiveMode: "ondemand"},
	}
	eng := &mockEngineRunner{}
	appleMgr := NewAppleIDManagerAt(filepath.Join(t.TempDir(), "appleid"), "", nil)
	var savedPatches []map[string]any

	cfg := DefaultPluginConfig()
	cfg.RuntimeDir = root
	var mod *Module
	mod = New(Options{
		Enabled:    true,
		Config:     cfg,
		ReceiveDir: t.TempDir(),
		Pipe:       pipe,
		Restorer:   &spyRestorer{},
		Engine:     eng,
		AppleID:    appleMgr,
		ConfigSaver: func(patch map[string]any) error {
			savedPatches = append(savedPatches, patch)
			next := mod.cfg
			if m, ok := patch["mode"].(string); ok {
				next.Mode = m
			}
			if v, ok := patch["apple_id_enabled"].(bool); ok {
				next.AppleIDEnabled = v
			}
			if r, ok := patch["receive_mode"].(string); ok {
				next.ReceiveMode = r
			}
			mod.applyParsedConfig(next)
			return nil
		},
	}, nil)

	if err := mod.SetEnabled(context.Background(), true); err != nil {
		t.Fatalf("SetEnabled failed: %v", err)
	}

	mux := http.NewServeMux()
	mod.Routes(mux)

	// 1. Non-loopback rejected on new endpoints
	for _, path := range []string{
		"/api/v1/airdrop/mode",
		"/api/v1/airdrop/identity/mode",
		"/api/v1/airdrop/identity/import-mac",
		"/api/v1/airdrop/identity/import-contacts",
		"/api/v1/airdrop/identity/signout",
	} {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{}`))
		req.RemoteAddr = "192.168.1.42:9000"
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("%s non-loopback: status=%d, want 403", path, rr.Code)
		}
	}

	// 2. Toggle mode concurrent <-> ondemand
	modeReq := httptest.NewRequest(http.MethodPost, "/api/v1/airdrop/mode", bytes.NewBufferString(`{"mode":"concurrent"}`))
	modeReq.RemoteAddr = "127.0.0.1:4100"
	modeRR := httptest.NewRecorder()
	mux.ServeHTTP(modeRR, modeReq)
	if modeRR.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/airdrop/mode = %d: %s", modeRR.Code, modeRR.Body.String())
	}
	if pipe.modeSet != "concurrent" || len(savedPatches) != 1 || savedPatches[0]["mode"] != "concurrent" {
		t.Fatalf("expected concurrent mode persisted and applied, pipe=%q patches=%#v", pipe.modeSet, savedPatches)
	}

	// 3. Enabling Apple ID mode without certificate returns 409 identity_not_configured
	idFailReq := httptest.NewRequest(http.MethodPost, "/api/v1/airdrop/identity/mode", bytes.NewBufferString(`{"apple_id_enabled":true,"receive_mode":"contacts"}`))
	idFailReq.RemoteAddr = "127.0.0.1:4100"
	idFailRR := httptest.NewRecorder()
	mux.ServeHTTP(idFailRR, idFailReq)
	if idFailRR.Code != http.StatusConflict || !strings.Contains(idFailRR.Body.String(), "identity_not_configured") {
		t.Fatalf("expected 409 identity_not_configured, got %d: %s", idFailRR.Code, idFailRR.Body.String())
	}

	// 4. Import Mac cert via multipart upload
	bundle := generateTestCertBundle(t, time.Now().Add(60*24*time.Hour))
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	fwCert, _ := mw.CreateFormFile("certificate", "certificate.pem")
	_, _ = fwCert.Write(bundle.certPEM)
	fwKey, _ := mw.CreateFormFile("key", "key.pem")
	_, _ = fwKey.Write(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(bundle.leafKey)}))
	fwRec, _ := mw.CreateFormFile("record", "validation_record.cms")
	_, _ = fwRec.Write(bundle.recordCMS)
	_ = mw.Close()

	impReq := httptest.NewRequest(http.MethodPost, "/api/v1/airdrop/identity/import-mac", &mpBuf)
	impReq.Header.Set("Content-Type", mw.FormDataContentType())
	impReq.RemoteAddr = "127.0.0.1:4100"
	impRR := httptest.NewRecorder()
	mux.ServeHTTP(impRR, impReq)
	if impRR.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/airdrop/identity/import-mac = %d: %s", impRR.Code, impRR.Body.String())
	}

	// 5. Enable Apple ID + Contacts Only -> restarts engine preserving looking + injects IdentityDir/ReceiveMode
	eng.mu.Lock()
	startsBefore := eng.started
	eng.mu.Unlock()

	idOnReq := httptest.NewRequest(http.MethodPost, "/api/v1/airdrop/identity/mode", bytes.NewBufferString(`{"apple_id_enabled":true,"receive_mode":"contacts"}`))
	idOnReq.RemoteAddr = "127.0.0.1:4100"
	idOnRR := httptest.NewRecorder()
	mux.ServeHTTP(idOnRR, idOnReq)
	if idOnRR.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/airdrop/identity/mode enable = %d: %s", idOnRR.Code, idOnRR.Body.String())
	}
	eng.mu.Lock()
	startsAfter := eng.started
	lastOpts := eng.lastOpts
	lastLook := len(eng.lookHist) > 0 && eng.lookHist[len(eng.lookHist)-1]
	eng.mu.Unlock()
	if startsAfter != startsBefore+1 {
		t.Fatalf("expected engine restarted on identity mode change, before=%d after=%d", startsBefore, startsAfter)
	}
	if lastOpts.IdentityDir != appleMgr.IdentityDir() || lastOpts.ReceiveMode != "contacts" || !lastLook {
		t.Fatalf("expected IdentityDir + contacts + Look(true), got %#v look=%v", lastOpts, lastLook)
	}

	// 6. Import .vcf contacts via multipart upload
	var vcfBuf bytes.Buffer
	vw := multipart.NewWriter(&vcfBuf)
	fwVcf, _ := vw.CreateFormFile("file", "friends.vcf")
	_, _ = fwVcf.Write([]byte("BEGIN:VCARD\nEMAIL:Peer@Example.com\nEND:VCARD\n"))
	_ = vw.Close()
	vcfReq := httptest.NewRequest(http.MethodPost, "/api/v1/airdrop/identity/import-contacts", &vcfBuf)
	vcfReq.Header.Set("Content-Type", vw.FormDataContentType())
	vcfReq.RemoteAddr = "127.0.0.1:4100"
	vcfRR := httptest.NewRecorder()
	mux.ServeHTTP(vcfRR, vcfReq)
	if vcfRR.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/airdrop/identity/import-contacts = %d: %s", vcfRR.Code, vcfRR.Body.String())
	}
	var vcfSnap StatusSnapshot
	_ = json.Unmarshal(vcfRR.Body.Bytes(), &vcfSnap)
	if vcfSnap.AppleIdentity.ContactCount != 2 {
		t.Fatalf("expected 2 contact hashes after VCF import, got %d", vcfSnap.AppleIdentity.ContactCount)
	}

	// 7. Turn off Apple ID mode -> restores anonymous Everyone mode & restarts engine without IdentityDir
	idOffReq := httptest.NewRequest(http.MethodPost, "/api/v1/airdrop/identity/mode", bytes.NewBufferString(`{"apple_id_enabled":false}`))
	idOffReq.RemoteAddr = "127.0.0.1:4100"
	idOffRR := httptest.NewRecorder()
	mux.ServeHTTP(idOffRR, idOffReq)
	if idOffRR.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/airdrop/identity/mode off = %d: %s", idOffRR.Code, idOffRR.Body.String())
	}
	eng.mu.Lock()
	offOpts := eng.lastOpts
	eng.mu.Unlock()
	if offOpts.IdentityDir != "" || offOpts.ReceiveMode != "" {
		t.Fatalf("expected anonymous mode (empty IdentityDir/ReceiveMode), got %#v", offOpts)
	}

	// 8. ValidateConfigMap checks apple_id_enabled & receive_mode
	if _, err := ValidateConfigMap(map[string]any{"receive_mode": "invalid"}); err == nil {
		t.Fatal("expected invalid receive_mode to be rejected")
	}
	if _, err := ValidateConfigMap(map[string]any{"apple_id_enabled": "yes"}); err == nil {
		t.Fatal("expected non-bool apple_id_enabled to be rejected")
	}

	// 9. Toggling Apple ID mode without changing radio mode must NOT redundantly call pipe.SetMode
	pipe.modeSet = ""
	idOnAgainReq := httptest.NewRequest(http.MethodPost, "/api/v1/airdrop/identity/mode", bytes.NewBufferString(`{"apple_id_enabled":true,"receive_mode":"everyone"}`))
	idOnAgainReq.RemoteAddr = "127.0.0.1:4100"
	idOnAgainRR := httptest.NewRecorder()
	mux.ServeHTTP(idOnAgainRR, idOnAgainReq)
	if idOnAgainRR.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/airdrop/identity/mode re-enable = %d: %s", idOnAgainRR.Code, idOnAgainRR.Body.String())
	}
	if pipe.modeSet != "" {
		t.Fatalf("expected pipe.SetMode NOT called when mode unchanged, got %q", pipe.modeSet)
	}
}
