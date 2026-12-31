package engine

import (
	"net/netip"
	"testing"

	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/config"
)

func TestMatcherPriorityAndGlobMatch(t *testing.T) {
	cfg := config.Default().Engine
	rules := []config.Rule{
		{
			ID: "r-low", Name: "All Python", Enabled: true, Priority: 50,
			MatchType: config.MatchProcessName, Pattern: "python*.exe",
			Protocol: config.ProtocolBoth, Action: config.ActionProxy, UpstreamID: "clash_rule", SniffDomain: true,
		},
		{
			ID: "r-high", Name: "Cursor Specific", Enabled: true, Priority: 10,
			MatchType: config.MatchProcessName, Pattern: "cursor.exe",
			Protocol: config.ProtocolTCP, Action: config.ActionProxy, UpstreamID: "clash_airport_b", SniffDomain: true,
		},
		{
			ID: "r-disabled", Name: "Disabled", Enabled: false, Priority: 1,
			MatchType: config.MatchProcessName, Pattern: "cursor.exe",
			Protocol: config.ProtocolBoth, Action: config.ActionBlock,
		},
	}
	m := NewMatcher(cfg, rules, 9999, "procbridge.exe", []netip.AddrPort{
		netip.MustParseAddrPort("127.0.0.1:39132"),
		netip.MustParseAddrPort("127.0.0.1:39133"),
	})

	dec := m.Match(FlowMeta{
		PID: 1234, ProcessName: "Cursor.EXE", ProcessPath: `C:\Apps\Cursor\Cursor.EXE`,
		Protocol: config.ProtocolTCP, DstIP: netip.MustParseAddr("1.1.1.1"), DstPort: 443,
	})
	if dec.Action != DecisionProxy || dec.RuleID != "r-high" || dec.UpstreamID != "clash_airport_b" {
		t.Fatalf("unexpected Cursor TCP decision: %+v", dec)
	}

	// Cursor UDP should NOT match TCP-only rule
	decUDP := m.Match(FlowMeta{
		PID: 1234, ProcessName: "Cursor.EXE",
		Protocol: config.ProtocolUDP, DstIP: netip.MustParseAddr("1.1.1.1"), DstPort: 443,
	})
	if decUDP.Action != DecisionBypass {
		t.Fatalf("expected Cursor UDP to bypass, got %+v", decUDP)
	}

	// Wildcard python3.12.exe match
	decPy := m.Match(FlowMeta{
		PID: 5678, ProcessName: "python3.12.exe",
		Protocol: config.ProtocolTCP, DstIP: netip.MustParseAddr("8.8.8.8"), DstPort: 443,
	})
	if decPy.Action != DecisionProxy || decPy.RuleID != "r-low" {
		t.Fatalf("expected python wildcard match, got %+v", decPy)
	}
}

func TestMatcherLoopPreventionAlwaysWins(t *testing.T) {
	cfg := config.Default().Engine
	rules := []config.Rule{
		{
			ID: "r-all", Name: "Wildcard Everything", Enabled: true, Priority: 1,
			MatchType: config.MatchProcessName, Pattern: "*.exe",
			Protocol: config.ProtocolBoth, Action: config.ActionProxy, UpstreamID: "clash_rule",
		},
	}
	m := NewMatcher(cfg, rules, 4242, "procbridge.exe", []netip.AddrPort{
		netip.MustParseAddrPort("127.0.0.1:39132"),
	})

	mustBypass := []FlowMeta{
		{PID: 4242, ProcessName: "anything.exe", Protocol: config.ProtocolTCP, DstIP: netip.MustParseAddr("1.1.1.1"), DstPort: 443},
		{PID: 100, ProcessName: "procbridge.exe", Protocol: config.ProtocolTCP, DstIP: netip.MustParseAddr("1.1.1.1"), DstPort: 443},
		{PID: 101, ProcessName: "verge-mihomo.exe", Protocol: config.ProtocolTCP, DstIP: netip.MustParseAddr("1.1.1.1"), DstPort: 443},
		{PID: 102, ProcessName: "clash-verge.exe", Protocol: config.ProtocolTCP, DstIP: netip.MustParseAddr("1.1.1.1"), DstPort: 443},
		{PID: 103, ProcessName: "localbridge.exe", Protocol: config.ProtocolTCP, DstIP: netip.MustParseAddr("1.1.1.1"), DstPort: 443},
		{PID: 104, ProcessName: "app.exe", Protocol: config.ProtocolTCP, DstIP: netip.MustParseAddr("127.0.0.1"), DstPort: 39132},
		{PID: 105, ProcessName: "app.exe", Protocol: config.ProtocolTCP, DstIP: netip.MustParseAddr("127.0.0.1"), DstPort: 8080},
	}
	for i, fm := range mustBypass {
		if dec := m.Match(fm); dec.Action != DecisionBypass {
			t.Fatalf("case %d (%+v): expected DecisionBypass, got %+v", i, fm, dec)
		}
	}
}

func TestMatcherDoesNotBypassFakeIPRange(t *testing.T) {
	cfg := config.Default().Engine
	cfg.BypassLAN = true
	cfg.FakeIPCIDR = "198.19.0.0/16"
	rules := []config.Rule{
		{
			ID: "r1", Name: "Curl", Enabled: true, Priority: 1,
			MatchType: config.MatchProcessName, Pattern: "curl.exe",
			Protocol: config.ProtocolBoth, Action: config.ActionProxy, UpstreamID: "clash_rule",
		},
	}
	m := NewMatcher(cfg, rules, 1, "procbridge.exe", nil)

	// Private LAN IP must be bypassed
	if dec := m.Match(FlowMeta{PID: 200, ProcessName: "curl.exe", Protocol: config.ProtocolTCP, DstIP: netip.MustParseAddr("192.168.1.5"), DstPort: 80}); dec.Action != DecisionBypass {
		t.Fatalf("expected LAN IP to bypass, got %+v", dec)
	}
	// Fake-IP address 198.19.0.10 must NOT be bypassed
	if dec := m.Match(FlowMeta{PID: 200, ProcessName: "curl.exe", Protocol: config.ProtocolTCP, DstIP: netip.MustParseAddr("198.19.0.10"), DstPort: 443}); dec.Action != DecisionProxy {
		t.Fatalf("expected FakeIP address to match proxy rule, got %+v", dec)
	}
}
