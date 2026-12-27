package engine

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/config"
)

func TestTCPRelayEndToEndWithFakeIPAndSNI(t *testing.T) {
	var mu sync.Mutex
	var dialedHosts []string
	socksPort, stopSocks := startMockSOCKS5(t, func(h string, p uint16) {
		mu.Lock()
		dialedHosts = append(dialedHosts, h)
		mu.Unlock()
	})
	defer stopSocks()

	pool, err := NewFakeIPPool(netip.MustParsePrefix("198.19.0.0/16"), 5*time.Second)
	if err != nil {
		t.Fatalf("NewFakeIPPool: %v", err)
	}
	fakeAddr := pool.Allocate("fakeip-target.example.com")

	upstreams := map[string]config.Upstream{
		"mock": {ID: "mock", Name: "Mock", Type: config.UpstreamSOCKS5, Host: "127.0.0.1", Port: socksPort, Enabled: true, IsDefault: true},
	}

	relay := NewTCPRelay(NewSOCKS5Client(2*time.Second), pool, func(id string) (config.Upstream, bool) {
		u, ok := upstreams[id]
		return u, ok
	}, slog.Default())

	if err := relay.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer relay.Stop()

	// Case 1: Domain resolved via FakeIP map
	c1, err := net.Dial("tcp", relay.Addr())
	if err != nil {
		t.Fatalf("dial relay c1: %v", err)
	}
	localPort1 := uint16(c1.LocalAddr().(*net.TCPAddr).Port)
	relay.RegisterNAT(localPort1, NATEntry{
		OrigSrcIP:   netip.MustParseAddr("127.0.0.1"),
		OrigDstIP:   fakeAddr,
		OrigDstPort: 443,
		PID:         1001,
		ProcessName: "curl.exe",
		RuleID:      "r1",
		UpstreamID:  "mock",
		SniffDomain: true,
	})
	if _, err := c1.Write([]byte("hello-fakeip")); err != nil {
		t.Fatalf("write c1: %v", err)
	}
	reply1 := make([]byte, len("hello-fakeip"))
	if _, err := io.ReadFull(c1, reply1); err != nil {
		t.Fatalf("read c1: %v", err)
	}
	_ = c1.Close()
	if string(reply1) != "hello-fakeip" {
		t.Fatalf("unexpected echo: %q", string(reply1))
	}

	// Case 2: Raw IP target with TLS SNI sniffing
	c2, err := net.Dial("tcp", relay.Addr())
	if err != nil {
		t.Fatalf("dial relay c2: %v", err)
	}
	localPort2 := uint16(c2.LocalAddr().(*net.TCPAddr).Port)
	relay.RegisterNAT(localPort2, NATEntry{
		OrigSrcIP:   netip.MustParseAddr("127.0.0.1"),
		OrigDstIP:   netip.MustParseAddr("93.184.216.34"),
		OrigDstPort: 443,
		PID:         1002,
		ProcessName: "app.exe",
		RuleID:      "r2",
		UpstreamID:  "mock",
		SniffDomain: true,
	})
	ch := buildMinimalTLSClientHello("sni-target.example.com")
	if _, err := c2.Write(ch); err != nil {
		t.Fatalf("write c2: %v", err)
	}
	reply2 := make([]byte, len(ch))
	if _, err := io.ReadFull(c2, reply2); err != nil {
		t.Fatalf("read c2: %v", err)
	}
	_ = c2.Close()

	// Wait briefly for connection tracking to settle
	time.Sleep(50 * time.Millisecond)

	mu.Lock()
	hosts := append([]string(nil), dialedHosts...)
	mu.Unlock()
	if len(hosts) != 2 {
		t.Fatalf("expected 2 dialed hosts, got %v", hosts)
	}
	if hosts[0] != "fakeip-target.example.com" {
		t.Fatalf("expected fakeip domain first, got %q", hosts[0])
	}
	if hosts[1] != "sni-target.example.com" {
		t.Fatalf("expected sni domain second, got %q", hosts[1])
	}
	if conns := relay.Connections(); len(conns) < 2 {
		t.Fatalf("expected recorded connections >= 2, got %d", len(conns))
	}
}

func TestEngineManagerDryRunStartReloadStop(t *testing.T) {
	cfg := config.Default()
	cfg.Engine.Mode = config.EngineModeDryRun

	mgr := NewManager(cfg, slog.Default())
	if mgr.Connections() == nil {
		t.Fatal("Connections() must never return nil")
	}

	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start dry_run: %v", err)
	}
	st := mgr.Status()
	if !st.Running || st.Mode != string(config.EngineModeDryRun) {
		t.Fatalf("unexpected status after start: %+v", st)
	}

	cfg.Rules = []config.Rule{
		{
			ID: "r1", Name: "Test", Enabled: true, Priority: 1,
			MatchType: config.MatchProcessName, Pattern: "test.exe",
			Protocol: config.ProtocolBoth, Action: config.ActionProxy, UpstreamID: "clash_rule",
		},
	}
	if err := mgr.Reload(cfg); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if err := mgr.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := mgr.Stop(); err != nil {
		t.Fatalf("second Stop must be idempotent: %v", err)
	}
	if mgr.Status().Running {
		t.Fatal("expected Running=false after Stop")
	}
}
