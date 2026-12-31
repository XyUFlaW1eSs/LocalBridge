package engine

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/config"
)

type StatusSnapshot struct {
	Running           bool         `json:"running"`
	Mode              string       `json:"mode"`
	StartedAt         *time.Time   `json:"started_at,omitempty"`
	UptimeSeconds     int64        `json:"uptime_seconds"`
	RelayPort         uint16       `json:"relay_port"`
	ActiveConnections int          `json:"active_connections"`
	BytesUp           int64        `json:"bytes_up"`
	BytesDown         int64        `json:"bytes_down"`
	MatchedPackets    int64        `json:"matched_packets"`
	BypassedPackets   int64        `json:"bypassed_packets"`
	BlockedPackets    int64        `json:"blocked_packets"`
	RuleCount         int          `json:"rule_count"`
	UpstreamCount     int          `json:"upstream_count"`
	Driver            DriverStatus `json:"driver"`
	LastError         string       `json:"last_error,omitempty"`
}

type Event struct {
	Type string `json:"type"`
}

// Manager orchestrates the Matcher, FakeIPPool, TCP/UDP Relays, and WinDivert driver.
type Manager struct {
	logger   *slog.Logger
	socks    *SOCKS5Client
	resolver *ProcessResolver
	selfPID  uint32
	selfExe  string

	mu        sync.RWMutex
	cfg       config.Config
	matcher   *Matcher
	fakePool  *FakeIPPool
	upMap     map[string]config.Upstream
	defaultUp string
	running   bool
	startedAt time.Time
	lastErr   string

	tcpRelay *TCPRelay
	udpRelay *UDPRelay
	driver   *winDivertDriver
	traffic  *TrafficTracker

	matchedCount  atomic.Int64
	bypassedCount atomic.Int64
	blockedCount  atomic.Int64

	subMu sync.Mutex
	subs  map[chan Event]struct{}
}

func NewManager(cfg config.Config, logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	exe, _ := os.Executable()
	m := &Manager{
		logger:   logger,
		socks:    NewSOCKS5Client(8 * time.Second),
		resolver: NewProcessResolver(),
		selfPID:  uint32(os.Getpid()),
		selfExe:  filepath.Base(exe),
		subs:     make(map[chan Event]struct{}),
		traffic:  NewTrafficTracker("", cfg.TrafficLog),
	}
	m.applyConfigLocked(config.Normalize(cfg))
	return m
}

// SetDefaultDataDir sets the default directory used when traffic_log.log_dir is empty.
func (m *Manager) SetDefaultDataDir(dir string) {
	m.mu.Lock()
	tr := m.traffic
	cfg := m.cfg.TrafficLog
	m.mu.Unlock()
	if tr != nil {
		tr.SetDefaultDir(dir)
		tr.Configure(cfg)
	}
}

func (m *Manager) applyConfigLocked(cfg config.Config) {
	m.cfg = config.Clone(cfg)
	m.upMap = make(map[string]config.Upstream, len(cfg.Upstreams))
	m.defaultUp = ""
	upAddrs := make([]netip.AddrPort, 0, len(cfg.Upstreams))
	for _, u := range cfg.Upstreams {
		m.upMap[u.ID] = u
		if u.Enabled && (u.IsDefault || m.defaultUp == "") {
			m.defaultUp = u.ID
		}
		if ip, err := netip.ParseAddr(u.Host); err == nil {
			upAddrs = append(upAddrs, netip.AddrPortFrom(ip, uint16(u.Port)))
		}
	}
	m.matcher = NewMatcher(cfg.Engine, cfg.Rules, m.selfPID, m.selfExe, upAddrs)

	prefix, err := netip.ParsePrefix(cfg.Engine.FakeIPCIDR)
	if err != nil {
		prefix = netip.MustParsePrefix("198.19.0.0/16")
	}
	if m.fakePool == nil || m.fakePool.prefix != prefix.Masked() {
		if pool, err := NewFakeIPPool(prefix, 5*time.Second); err == nil {
			m.fakePool = pool
		}
	}
	if m.tcpRelay != nil {
		m.tcpRelay.SetFakeIP(m.fakePool)
	}
	if m.traffic != nil {
		m.traffic.Configure(cfg.TrafficLog)
	}
}

func (m *Manager) lookupUpstream(id string) (config.Upstream, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if id == "" {
		id = m.defaultUp
	}
	u, ok := m.upMap[id]
	if ok && u.Enabled {
		return u, true
	}
	if m.defaultUp != "" {
		if def, ok := m.upMap[m.defaultUp]; ok && def.Enabled {
			return def, true
		}
	}
	return config.Upstream{}, false
}

func (m *Manager) Start(ctx context.Context) error {
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return nil
	}
	cfg := config.Clone(m.cfg)
	pool := m.fakePool
	m.mu.Unlock()

	tcpRelay := NewTCPRelay(m.socks, pool, m.lookupUpstream, m.logger)
	tcpRelay.SetTrafficTracker(m.traffic)
	tcpRelay.SetOnChange(func() { m.broadcast(Event{Type: "connections"}) })

	listenAddr := "127.0.0.1:0"
	if cfg.Engine.Mode == config.EngineModeWinDivert {
		listenAddr = "0.0.0.0:0"
	}
	if err := tcpRelay.Start(listenAddr); err != nil {
		m.setLastError(err.Error())
		return err
	}

	var drv *winDivertDriver
	var udpRelay *UDPRelay
	if cfg.Engine.Mode == config.EngineModeWinDivert {
		st, dllPath := ProbeWinDivertDriver(cfg.Engine.WinDivertDir)
		if !st.Available {
			tcpRelay.Stop()
			err := fmt.Errorf("windivert driver unavailable: %s", st.Detail)
			m.setLastError(err.Error())
			return err
		}
		var injectRef *winDivertDriver
		udpRelay = NewUDPRelay(m.socks, pool, m.lookupUpstream, func(srcIP netip.Addr, srcPort uint16, dstIP netip.Addr, dstPort uint16, payload []byte) {
			if injectRef != nil {
				injectRef.InjectInboundUDP(srcIP, srcPort, dstIP, dstPort, payload)
			}
		}, m.logger)

		var err error
		drv, err = newWinDivertDriver(
			dllPath,
			m.resolver,
			func() (*Matcher, *FakeIPPool, config.EngineConfig) {
				m.mu.RLock()
				defer m.mu.RUnlock()
				return m.matcher, m.fakePool, m.cfg.Engine
			},
			tcpRelay,
			udpRelay,
			&m.matchedCount,
			&m.bypassedCount,
			&m.blockedCount,
			m.logger,
		)
		if err != nil {
			udpRelay.Stop()
			tcpRelay.Stop()
			m.setLastError(err.Error())
			return err
		}
		injectRef = drv
		if err := drv.Start(); err != nil {
			udpRelay.Stop()
			tcpRelay.Stop()
			m.setLastError(err.Error())
			return err
		}
	}

	m.mu.Lock()
	m.tcpRelay = tcpRelay
	m.udpRelay = udpRelay
	m.driver = drv
	m.running = true
	m.startedAt = time.Now().UTC()
	m.lastErr = ""
	m.mu.Unlock()

	m.broadcast(Event{Type: "status"})
	return nil
}

func (m *Manager) Stop() error {
	m.mu.Lock()
	if !m.running {
		m.mu.Unlock()
		return nil
	}
	drv := m.driver
	tcpRelay := m.tcpRelay
	udpRelay := m.udpRelay
	m.driver = nil
	m.tcpRelay = nil
	m.udpRelay = nil
	m.running = false
	m.mu.Unlock()

	if drv != nil {
		_ = drv.Stop()
	}
	if udpRelay != nil {
		udpRelay.Stop()
	}
	if tcpRelay != nil {
		tcpRelay.Stop()
	}
	if m.traffic != nil {
		_ = m.traffic.Flush()
	}
	m.broadcast(Event{Type: "status"})
	return nil
}

func (m *Manager) Reload(cfg config.Config) error {
	m.mu.Lock()
	wasRunning := m.running
	oldMode := m.cfg.Engine.Mode
	m.applyConfigLocked(config.Normalize(cfg))
	m.mu.Unlock()

	if wasRunning && oldMode != cfg.Engine.Mode {
		_ = m.Stop()
		return m.Start(context.Background())
	}
	m.broadcast(Event{Type: "status"})
	return nil
}

func (m *Manager) setLastError(msg string) {
	m.mu.Lock()
	m.lastErr = msg
	m.mu.Unlock()
}

func (m *Manager) DriverInfo() DriverStatus {
	m.mu.RLock()
	dir := m.cfg.Engine.WinDivertDir
	m.mu.RUnlock()
	st, _ := ProbeWinDivertDriver(dir)
	return st
}

func (m *Manager) Status() StatusSnapshot {
	m.mu.RLock()
	running := m.running
	startedAt := m.startedAt
	mode := string(m.cfg.Engine.Mode)
	ruleCount := len(m.cfg.Rules)
	upCount := len(m.cfg.Upstreams)
	lastErr := m.lastErr
	drvDir := m.cfg.Engine.WinDivertDir
	tcpRelay := m.tcpRelay
	udpRelay := m.udpRelay
	m.mu.RUnlock()

	drvStatus, _ := ProbeWinDivertDriver(drvDir)
	snap := StatusSnapshot{
		Running:         running,
		Mode:            mode,
		MatchedPackets:  m.matchedCount.Load(),
		BypassedPackets: m.bypassedCount.Load(),
		BlockedPackets:  m.blockedCount.Load(),
		RuleCount:       ruleCount,
		UpstreamCount:   upCount,
		Driver:          drvStatus,
		LastError:       lastErr,
	}
	if running {
		t := startedAt
		snap.StartedAt = &t
		snap.UptimeSeconds = int64(time.Since(startedAt).Seconds())
	}
	if tcpRelay != nil {
		snap.RelayPort = tcpRelay.Port()
		active, up, dn := tcpRelay.Totals()
		snap.ActiveConnections = active
		snap.BytesUp += up
		snap.BytesDown += dn
	}
	if udpRelay != nil {
		up, dn := udpRelay.Totals()
		snap.BytesUp += up
		snap.BytesDown += dn
	}
	return snap
}

func (m *Manager) Connections() []ConnectionSnapshot {
	m.mu.RLock()
	relay := m.tcpRelay
	m.mu.RUnlock()
	if relay == nil {
		return []ConnectionSnapshot{}
	}
	conns := relay.Connections()
	if conns == nil {
		return []ConnectionSnapshot{}
	}
	return conns
}

func (m *Manager) TrafficSummary() TrafficSummary {
	m.mu.RLock()
	tr := m.traffic
	m.mu.RUnlock()
	if tr == nil {
		return TrafficSummary{History: []TrafficLogEntry{}}
	}
	return tr.Summary(defaultTrafficHistoryLimit)
}

func (m *Manager) ListProcesses() ([]ProcessInfo, error) {
	list, err := EnumerateProcesses()
	if err != nil {
		return []ProcessInfo{}, err
	}
	if list == nil {
		return []ProcessInfo{}, nil
	}
	return list, nil
}

func (m *Manager) TestUpstream(ctx context.Context, up config.Upstream) (time.Duration, error) {
	return m.socks.TestUpstream(ctx, up)
}

func (m *Manager) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 16)
	m.subMu.Lock()
	m.subs[ch] = struct{}{}
	m.subMu.Unlock()
	return ch, func() {
		m.subMu.Lock()
		delete(m.subs, ch)
		close(ch)
		m.subMu.Unlock()
	}
}

func (m *Manager) broadcast(ev Event) {
	m.subMu.Lock()
	for ch := range m.subs {
		select {
		case ch <- ev:
		default:
		}
	}
	m.subMu.Unlock()
}
