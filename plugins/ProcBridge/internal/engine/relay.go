package engine

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/config"
)

const (
	maxRecentConnections = 200
	natEntryTTL          = 5 * time.Minute
)

type NATEntry struct {
	OrigSrcIP   netip.Addr
	OrigSrcPort uint16
	OrigDstIP   netip.Addr
	OrigDstPort uint16
	PID         uint32
	ProcessName string
	RuleID      string
	RuleName    string
	UpstreamID  string
	SniffDomain bool
	CreatedAt   time.Time
	ExpiresAt   time.Time
}

type ConnectionSnapshot struct {
	ID          string     `json:"id"`
	Protocol    string     `json:"protocol"`
	PID         uint32     `json:"pid"`
	ProcessName string     `json:"process_name"`
	TargetHost  string     `json:"target_host"`
	TargetPort  uint16     `json:"target_port"`
	OrigDstIP   string     `json:"orig_dst_ip"`
	SniffedBy   string     `json:"sniffed_by,omitempty"`
	RuleID      string     `json:"rule_id"`
	RuleName    string     `json:"rule_name,omitempty"`
	UpstreamID  string     `json:"upstream_id"`
	Active      bool       `json:"active"`
	BytesUp     int64      `json:"bytes_up"`
	BytesDown   int64      `json:"bytes_down"`
	StartedAt   time.Time  `json:"started_at"`
	ClosedAt    *time.Time `json:"closed_at,omitempty"`
	Error       string     `json:"error,omitempty"`
}

type UpstreamLookupFunc func(id string) (config.Upstream, bool)

type countingWriter struct {
	w       io.Writer
	onBytes func(n int64)
}

func (cw *countingWriter) Write(p []byte) (int, error) {
	n, err := cw.w.Write(p)
	if n > 0 && cw.onBytes != nil {
		cw.onBytes(int64(n))
	}
	return n, err
}

// TCPRelay accepts NAT-redirected local TCP streams, resolves Fake-IP / SNI domains,
// and relays traffic to the configured SOCKS5/HTTP upstream.
type TCPRelay struct {
	socks    *SOCKS5Client
	fakeIP   *FakeIPPool
	lookupUp UpstreamLookupFunc
	traffic  *TrafficTracker
	logger   *slog.Logger

	mu         sync.RWMutex
	ln         net.Listener
	listenPort uint16
	nat        map[uint16]NATEntry
	natWait    *sync.Cond

	connMu   sync.RWMutex
	active   map[string]*liveConn
	recent   []ConnectionSnapshot
	seq      atomic.Uint64
	bytesUp  atomic.Int64
	bytesDn  atomic.Int64
	onChange func()
	stopCh   chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup
}

type liveConn struct {
	snap      ConnectionSnapshot
	bytesUp   atomic.Int64
	bytesDown atomic.Int64
}

func NewTCPRelay(socks *SOCKS5Client, fakeIP *FakeIPPool, lookupUp UpstreamLookupFunc, logger *slog.Logger) *TCPRelay {
	if logger == nil {
		logger = slog.Default()
	}
	if socks == nil {
		socks = NewSOCKS5Client(8 * time.Second)
	}
	r := &TCPRelay{
		socks:    socks,
		fakeIP:   fakeIP,
		lookupUp: lookupUp,
		logger:   logger,
		nat:      make(map[uint16]NATEntry, 256),
		active:   make(map[string]*liveConn, 64),
		recent:   make([]ConnectionSnapshot, 0, maxRecentConnections),
		stopCh:   make(chan struct{}),
	}
	r.natWait = sync.NewCond(&r.mu)
	return r
}

func (r *TCPRelay) SetOnChange(fn func()) {
	r.mu.Lock()
	r.onChange = fn
	r.mu.Unlock()
}

func (r *TCPRelay) SetFakeIP(pool *FakeIPPool) {
	r.mu.Lock()
	r.fakeIP = pool
	r.mu.Unlock()
}

func (r *TCPRelay) SetTrafficTracker(tr *TrafficTracker) {
	r.mu.Lock()
	r.traffic = tr
	r.mu.Unlock()
}

func (r *TCPRelay) Start(listenAddr string) error {
	ln, err := net.Listen("tcp4", listenAddr)
	if err != nil {
		return fmt.Errorf("listen tcp relay: %w", err)
	}
	r.mu.Lock()
	r.ln = ln
	r.listenPort = uint16(ln.Addr().(*net.TCPAddr).Port)
	r.mu.Unlock()

	r.wg.Add(2)
	go r.acceptLoop(ln)
	go r.gcLoop()
	return nil
}

func (r *TCPRelay) Addr() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.ln == nil {
		return ""
	}
	return r.ln.Addr().String()
}

func (r *TCPRelay) Port() uint16 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.listenPort
}

func (r *TCPRelay) Stop() {
	r.stopOnce.Do(func() {
		close(r.stopCh)
		r.mu.Lock()
		if r.ln != nil {
			_ = r.ln.Close()
		}
		r.nat = make(map[uint16]NATEntry)
		r.natWait.Broadcast()
		r.mu.Unlock()
	})
	r.wg.Wait()
}

func (r *TCPRelay) RegisterNAT(srcPort uint16, entry NATEntry) {
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now()
	}
	entry.OrigSrcPort = srcPort
	r.mu.Lock()
	r.nat[srcPort] = entry
	r.natWait.Broadcast()
	r.mu.Unlock()
}

func (r *TCPRelay) LookupNAT(srcPort uint16) (NATEntry, bool) {
	r.mu.RLock()
	entry, ok := r.nat[srcPort]
	r.mu.RUnlock()
	return entry, ok
}

func (r *TCPRelay) waitNAT(srcPort uint16, timeout time.Duration) (NATEntry, bool) {
	deadline := time.Now().Add(timeout)
	for {
		r.mu.RLock()
		entry, ok := r.nat[srcPort]
		r.mu.RUnlock()
		if ok {
			return entry, true
		}
		if time.Now().After(deadline) {
			return NATEntry{}, false
		}
		select {
		case <-r.stopCh:
			return NATEntry{}, false
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func (r *TCPRelay) DeleteNAT(srcPort uint16) {
	r.mu.Lock()
	delete(r.nat, srcPort)
	r.mu.Unlock()
}

// ExpireNAT marks a NAT entry to expire after a short grace period so trailing FIN/ACK packets reverse-NAT cleanly.
func (r *TCPRelay) ExpireNAT(srcPort uint16, grace time.Duration) {
	r.mu.Lock()
	if e, ok := r.nat[srcPort]; ok {
		e.ExpiresAt = time.Now().Add(grace)
		r.nat[srcPort] = e
	}
	r.mu.Unlock()
}

func (r *TCPRelay) Totals() (activeCount int, bytesUp, bytesDown int64) {
	r.connMu.RLock()
	activeCount = len(r.active)
	r.connMu.RUnlock()
	return activeCount, r.bytesUp.Load(), r.bytesDn.Load()
}

func (r *TCPRelay) Connections() []ConnectionSnapshot {
	r.connMu.RLock()
	defer r.connMu.RUnlock()
	out := make([]ConnectionSnapshot, 0, len(r.active)+len(r.recent))
	for _, lc := range r.active {
		s := lc.snap
		s.BytesUp = lc.bytesUp.Load()
		s.BytesDown = lc.bytesDown.Load()
		out = append(out, s)
	}
	out = append(out, r.recent...)
	return out
}

func (r *TCPRelay) acceptLoop(ln net.Listener) {
	defer r.wg.Done()
	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-r.stopCh:
				return
			default:
				continue
			}
		}
		r.wg.Add(1)
		go func(c net.Conn) {
			defer r.wg.Done()
			r.handleConn(c)
		}(conn)
	}
}

func (r *TCPRelay) handleConn(clientConn net.Conn) {
	defer clientConn.Close()
	tcpAddr, ok := clientConn.RemoteAddr().(*net.TCPAddr)
	if !ok {
		return
	}
	srcPort := uint16(tcpAddr.Port)
	entry, found := r.waitNAT(srcPort, 200*time.Millisecond)
	if !found {
		return
	}
	defer r.ExpireNAT(srcPort, 15*time.Second)

	targetHost := entry.OrigDstIP.String()
	sniffedBy := ""

	r.mu.RLock()
	pool := r.fakeIP
	r.mu.RUnlock()
	if pool != nil && entry.OrigDstIP.IsValid() {
		if domain, ok := pool.Lookup(entry.OrigDstIP); ok {
			targetHost = domain
			sniffedBy = "fakeip"
		}
	}

	wrappedClient := clientConn
	if sniffedBy == "" && entry.SniffDomain {
		var res SniffResult
		wrappedClient, res = SniffConn(clientConn, 180*time.Millisecond)
		if res.Domain != "" {
			targetHost = res.Domain
			sniffedBy = res.Protocol
		}
	}

	upstream, ok := r.lookupUp(entry.UpstreamID)
	if !ok {
		return
	}

	connID := fmt.Sprintf("tcp-%d", r.seq.Add(1))
	lc := &liveConn{
		snap: ConnectionSnapshot{
			ID:          connID,
			Protocol:    "tcp",
			PID:         entry.PID,
			ProcessName: entry.ProcessName,
			TargetHost:  targetHost,
			TargetPort:  entry.OrigDstPort,
			OrigDstIP:   entry.OrigDstIP.String(),
			SniffedBy:   sniffedBy,
			RuleID:      entry.RuleID,
			RuleName:    entry.RuleName,
			UpstreamID:  upstream.ID,
			Active:      true,
			StartedAt:   time.Now().UTC(),
		},
	}
	r.trackStart(lc)
	r.mu.RLock()
	tr := r.traffic
	r.mu.RUnlock()
	if tr != nil {
		tr.AddConnection(entry.ProcessName)
	}
	defer func() {
		r.trackEnd(lc)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	upConn, err := r.socks.DialTCP(ctx, upstream, targetHost, entry.OrigDstPort)
	cancel()
	if err != nil {
		lc.snap.Error = err.Error()
		r.logger.Debug("upstream tcp dial failed", "proc", entry.ProcessName, "target", net.JoinHostPort(targetHost, strconv.Itoa(int(entry.OrigDstPort))), "err", err)
		return
	}
	defer upConn.Close()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		cw := &countingWriter{
			w: upConn,
			onBytes: func(n int64) {
				lc.bytesUp.Add(n)
				r.bytesUp.Add(n)
				if tr != nil {
					tr.AddBytes(entry.ProcessName, n, 0)
				}
			},
		}
		_, _ = io.Copy(cw, wrappedClient)
		if tc, ok := upConn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	go func() {
		defer wg.Done()
		cw := &countingWriter{
			w: clientConn,
			onBytes: func(n int64) {
				lc.bytesDown.Add(n)
				r.bytesDn.Add(n)
				if tr != nil {
					tr.AddBytes(entry.ProcessName, 0, n)
				}
			},
		}
		_, _ = io.Copy(cw, upConn)
		if tc, ok := clientConn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	wg.Wait()
}

func (r *TCPRelay) trackStart(lc *liveConn) {
	r.connMu.Lock()
	r.active[lc.snap.ID] = lc
	r.connMu.Unlock()
	r.notifyChange()
}

func (r *TCPRelay) trackEnd(lc *liveConn) {
	now := time.Now().UTC()
	snap := lc.snap
	snap.Active = false
	snap.BytesUp = lc.bytesUp.Load()
	snap.BytesDown = lc.bytesDown.Load()
	snap.ClosedAt = &now

	r.connMu.Lock()
	delete(r.active, lc.snap.ID)
	r.recent = append([]ConnectionSnapshot{snap}, r.recent...)
	if len(r.recent) > maxRecentConnections {
		r.recent = r.recent[:maxRecentConnections]
	}
	r.connMu.Unlock()
	r.notifyChange()
}

func (r *TCPRelay) notifyChange() {
	r.mu.RLock()
	fn := r.onChange
	r.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

func (r *TCPRelay) gcLoop() {
	defer r.wg.Done()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.stopCh:
			return
		case <-ticker.C:
			now := time.Now()
			cutoff := now.Add(-natEntryTTL)
			r.mu.Lock()
			for k, v := range r.nat {
				if (!v.ExpiresAt.IsZero() && now.After(v.ExpiresAt)) || v.CreatedAt.Before(cutoff) {
					delete(r.nat, k)
				}
			}
			r.mu.Unlock()
		}
	}
}

// UDPRelay multiplexes intercepted outbound UDP packets over SOCKS5 UDP ASSOCIATE sessions.
type UDPRelay struct {
	socks    *SOCKS5Client
	fakeIP   *FakeIPPool
	lookupUp UpstreamLookupFunc
	injectFn func(srcIP netip.Addr, srcPort uint16, dstIP netip.Addr, dstPort uint16, payload []byte)
	logger   *slog.Logger

	mu       sync.Mutex
	sessions map[udpKey]*udpSession
	stopCh   chan struct{}
	stopOnce sync.Once
	bytesUp  atomic.Int64
	bytesDn  atomic.Int64
}

type udpKey struct {
	srcIP   netip.Addr
	srcPort uint16
	upID    string
}

type udpSession struct {
	assoc    *SOCKS5UDPAssoc
	lastUsed atomic.Int64
	srcIP    netip.Addr
	srcPort  uint16
	dstMapMu sync.RWMutex
	hostToIP map[string]netip.Addr
}

func NewUDPRelay(
	socks *SOCKS5Client,
	fakeIP *FakeIPPool,
	lookupUp UpstreamLookupFunc,
	injectFn func(srcIP netip.Addr, srcPort uint16, dstIP netip.Addr, dstPort uint16, payload []byte),
	logger *slog.Logger,
) *UDPRelay {
	if logger == nil {
		logger = slog.Default()
	}
	return &UDPRelay{
		socks:    socks,
		fakeIP:   fakeIP,
		lookupUp: lookupUp,
		injectFn: injectFn,
		logger:   logger,
		sessions: make(map[udpKey]*udpSession, 32),
		stopCh:   make(chan struct{}),
	}
}

func (u *UDPRelay) Forward(srcIP netip.Addr, srcPort uint16, dstIP netip.Addr, dstPort uint16, upstreamID string, payload []byte) error {
	up, ok := u.lookupUp(upstreamID)
	if !ok {
		return fmt.Errorf("unknown upstream %q", upstreamID)
	}
	key := udpKey{srcIP: srcIP, srcPort: srcPort, upID: up.ID}

	u.mu.Lock()
	sess, exists := u.sessions[key]
	if !exists {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		assoc, err := u.socks.AssociateUDP(ctx, up)
		cancel()
		if err != nil {
			u.mu.Unlock()
			return err
		}
		sess = &udpSession{
			assoc:    assoc,
			srcIP:    srcIP,
			srcPort:  srcPort,
			hostToIP: make(map[string]netip.Addr, 8),
		}
		sess.lastUsed.Store(time.Now().Unix())
		u.sessions[key] = sess
		go u.readLoop(key, sess)
	}
	u.mu.Unlock()

	sess.lastUsed.Store(time.Now().Unix())
	dstHost := dstIP.String()
	if u.fakeIP != nil {
		if domain, found := u.fakeIP.Lookup(dstIP); found {
			dstHost = domain
			sess.dstMapMu.Lock()
			sess.hostToIP[domain] = dstIP
			sess.dstMapMu.Unlock()
		}
	}
	if err := sess.assoc.Send(dstHost, dstPort, payload); err != nil {
		return err
	}
	u.bytesUp.Add(int64(len(payload)))
	return nil
}

func (u *UDPRelay) readLoop(key udpKey, sess *udpSession) {
	defer func() {
		_ = sess.assoc.Close()
		u.mu.Lock()
		delete(u.sessions, key)
		u.mu.Unlock()
	}()
	for {
		select {
		case <-u.stopCh:
			return
		default:
		}
		host, port, payload, err := sess.assoc.Recv(45 * time.Second)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				if time.Now().Unix()-sess.lastUsed.Load() > 90 {
					return
				}
				continue
			}
			return
		}
		sess.lastUsed.Store(time.Now().Unix())
		u.bytesDn.Add(int64(len(payload)))
		var respSrcIP netip.Addr
		if parsed, err := netip.ParseAddr(host); err == nil && parsed.Is4() {
			respSrcIP = parsed
		} else {
			sess.dstMapMu.RLock()
			respSrcIP = sess.hostToIP[host]
			sess.dstMapMu.RUnlock()
		}
		if respSrcIP.IsValid() && u.injectFn != nil {
			u.injectFn(respSrcIP, port, sess.srcIP, sess.srcPort, payload)
		}
	}
}

func (u *UDPRelay) Stop() {
	u.stopOnce.Do(func() {
		close(u.stopCh)
		u.mu.Lock()
		for k, s := range u.sessions {
			_ = s.assoc.Close()
			delete(u.sessions, k)
		}
		u.mu.Unlock()
	})
}

func (u *UDPRelay) Totals() (bytesUp, bytesDown int64) {
	return u.bytesUp.Load(), u.bytesDn.Load()
}
