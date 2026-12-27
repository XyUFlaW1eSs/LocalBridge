package engine

import (
	"net/netip"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/config"
)

type DecisionAction string

const (
	DecisionBypass DecisionAction = "bypass"
	DecisionProxy  DecisionAction = "proxy"
	DecisionBlock  DecisionAction = "block"
)

type FlowMeta struct {
	PID         uint32
	ProcessName string
	ProcessPath string
	Protocol    config.Protocol
	DstIP       netip.Addr
	DstPort     uint16
}

type MatchDecision struct {
	Action      DecisionAction
	RuleID      string
	RuleName    string
	UpstreamID  string
	SniffDomain bool
	Reason      string
}

var builtinExcludedProcesses = map[string]struct{}{
	"verge-mihomo.exe":       {},
	"verge-mihomo-alpha.exe": {},
	"clash-verge.exe":        {},
	"mihomo.exe":             {},
	"clash.exe":              {},
	"localbridge.exe":        {},
}

var lanPrefixes = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("ff00::/8"),
}

// Matcher evaluates outbound flows against loop-prevention invariants and ordered user rules.
type Matcher struct {
	cfg             config.EngineConfig
	rules           []config.Rule
	selfPID         uint32
	selfExeLower    string
	excluded        map[string]struct{}
	upstreamTargets map[netip.AddrPort]struct{}
	fakeIPPrefix    netip.Prefix
	hasFakeIP       bool
}

func NewMatcher(
	cfg config.EngineConfig,
	rules []config.Rule,
	selfPID uint32,
	selfExe string,
	upstreamAddrs []netip.AddrPort,
) *Matcher {
	excl := make(map[string]struct{}, len(builtinExcludedProcesses)+len(cfg.ExcludedProcesses)+1)
	for k := range builtinExcludedProcesses {
		excl[k] = struct{}{}
	}
	for _, p := range cfg.ExcludedProcesses {
		if n := strings.ToLower(strings.TrimSpace(filepath.Base(p))); n != "" {
			excl[n] = struct{}{}
		}
	}
	selfLower := strings.ToLower(strings.TrimSpace(filepath.Base(selfExe)))
	if selfLower != "" {
		excl[selfLower] = struct{}{}
	}

	ups := make(map[netip.AddrPort]struct{}, len(upstreamAddrs))
	for _, ap := range upstreamAddrs {
		if ap.IsValid() {
			ups[ap] = struct{}{}
		}
	}

	sorted := make([]config.Rule, 0, len(rules))
	for _, r := range rules {
		if r.Enabled {
			sorted = append(sorted, r)
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].Priority < sorted[j].Priority
	})

	var fakePrefix netip.Prefix
	var hasFake bool
	if p, err := netip.ParsePrefix(strings.TrimSpace(cfg.FakeIPCIDR)); err == nil {
		fakePrefix = p
		hasFake = true
	}

	return &Matcher{
		cfg:             cfg,
		rules:           sorted,
		selfPID:         selfPID,
		selfExeLower:    selfLower,
		excluded:        excl,
		upstreamTargets: ups,
		fakeIPPrefix:    fakePrefix,
		hasFakeIP:       hasFake,
	}
}

func (m *Matcher) Match(meta FlowMeta) MatchDecision {
	// 1. Absolute loop-prevention invariants (never overrideable by user rules).
	if m.selfPID != 0 && meta.PID == m.selfPID {
		return MatchDecision{Action: DecisionBypass, Reason: "self-pid"}
	}
	procLower := strings.ToLower(strings.TrimSpace(filepath.Base(meta.ProcessName)))
	if procLower != "" {
		if _, ok := m.excluded[procLower]; ok {
			return MatchDecision{Action: DecisionBypass, Reason: "excluded-process"}
		}
	}
	if meta.DstIP.IsValid() {
		if meta.DstIP.IsLoopback() || meta.DstIP.IsUnspecified() || meta.DstIP.IsMulticast() {
			return MatchDecision{Action: DecisionBypass, Reason: "loopback-or-special"}
		}
		if _, isUpstream := m.upstreamTargets[netip.AddrPortFrom(meta.DstIP, meta.DstPort)]; isUpstream {
			return MatchDecision{Action: DecisionBypass, Reason: "upstream-target"}
		}
		isFakeIP := m.hasFakeIP && m.fakeIPPrefix.Contains(meta.DstIP)
		if m.cfg.BypassLAN && !isFakeIP && isLANIP(meta.DstIP) {
			return MatchDecision{Action: DecisionBypass, Reason: "lan-bypass"}
		}
	}

	// 2. Match enabled rules in ascending priority order.
	pathLower := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(meta.ProcessPath), "/", `\`))
	for _, r := range m.rules {
		if !protocolMatches(r.Protocol, meta.Protocol) {
			continue
		}
		if !portMatches(r.RemotePort, meta.DstPort) {
			continue
		}
		if !processMatches(r, procLower, pathLower) {
			continue
		}
		switch r.Action {
		case config.ActionBlock:
			return MatchDecision{
				Action:   DecisionBlock,
				RuleID:   r.ID,
				RuleName: r.Name,
				Reason:   "rule-block",
			}
		case config.ActionDirect:
			return MatchDecision{
				Action:   DecisionBypass,
				RuleID:   r.ID,
				RuleName: r.Name,
				Reason:   "rule-direct",
			}
		case config.ActionProxy:
			return MatchDecision{
				Action:      DecisionProxy,
				RuleID:      r.ID,
				RuleName:    r.Name,
				UpstreamID:  r.UpstreamID,
				SniffDomain: r.SniffDomain && m.cfg.SniffDomain,
				Reason:      "rule-proxy",
			}
		}
	}
	return MatchDecision{Action: DecisionBypass, Reason: "default-direct"}
}

// MatchesProxyProcess checks if a process name/path is targeted by any enabled proxy rule (used for DNS/IPv6 interception).
func (m *Matcher) MatchesProxyProcess(pid uint32, procName, procPath string) bool {
	if m.selfPID != 0 && pid == m.selfPID {
		return false
	}
	procLower := strings.ToLower(strings.TrimSpace(filepath.Base(procName)))
	if procLower != "" {
		if _, ok := m.excluded[procLower]; ok {
			return false
		}
	}
	pathLower := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(procPath), "/", `\`))
	for _, r := range m.rules {
		if !processMatches(r, procLower, pathLower) {
			continue
		}
		// First matching process rule decides whether this process is proxied.
		return r.Action == config.ActionProxy
	}
	return false
}

func protocolMatches(ruleProto, flowProto config.Protocol) bool {
	if ruleProto == config.ProtocolBoth || ruleProto == "" {
		return true
	}
	return ruleProto == flowProto
}

func portMatches(expr string, port uint16) bool {
	expr = strings.TrimSpace(expr)
	if expr == "" || expr == "*" {
		return true
	}
	for _, part := range strings.Split(expr, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if loStr, hiStr, ok := strings.Cut(part, "-"); ok {
			lo, err1 := strconv.Atoi(strings.TrimSpace(loStr))
			hi, err2 := strconv.Atoi(strings.TrimSpace(hiStr))
			if err1 == nil && err2 == nil && int(port) >= lo && int(port) <= hi {
				return true
			}
			continue
		}
		if p, err := strconv.Atoi(part); err == nil && p == int(port) {
			return true
		}
	}
	return false
}

func processMatches(r config.Rule, procLower, pathLower string) bool {
	pat := strings.ToLower(strings.TrimSpace(r.Pattern))
	if pat == "" {
		return false
	}
	switch r.MatchType {
	case config.MatchProcessPath:
		pat = strings.ReplaceAll(pat, "/", `\`)
		if pathLower == "" {
			return false
		}
		if strings.ContainsAny(pat, "*?") {
			return wildcardMatch(pat, pathLower)
		}
		return strings.HasPrefix(pathLower, pat)
	default:
		if procLower == "" {
			return false
		}
		if strings.ContainsAny(pat, "*?") {
			return wildcardMatch(pat, procLower)
		}
		return procLower == pat
	}
}

func wildcardMatch(pattern, s string) bool {
	// Classic glob matching supporting '*' and '?' without OS path separator restrictions.
	pi, si := 0, 0
	starIdx, matchIdx := -1, 0
	for si < len(s) {
		if pi < len(pattern) && (pattern[pi] == '?' || pattern[pi] == s[si]) {
			pi++
			si++
		} else if pi < len(pattern) && pattern[pi] == '*' {
			starIdx = pi
			matchIdx = si
			pi++
		} else if starIdx != -1 {
			pi = starIdx + 1
			matchIdx++
			si = matchIdx
		} else {
			return false
		}
	}
	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}
	return pi == len(pattern)
}

func isLANIP(ip netip.Addr) bool {
	for _, p := range lanPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}
