//go:build windows

package engine

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/config"
	"golang.org/x/sys/windows"
)

const (
	winDivertLayerNetwork = 0
	winDivertShutdownBoth = 3
	winDivertFlagOutbound = 0x01
	winDivertFlagLoopback = 0x02
	winDivertFlagImpostor = 0x04
	winDivertFlagIPv6     = 0x08
)

// winDivertAddress mirrors WINDIVERT_ADDRESS (80 bytes on WinDivert 2.2 x64).
type winDivertAddress struct {
	Timestamp int64
	Layer     uint8
	Event     uint8
	Flags     uint8 // bit0=Sniffed, bit1=Outbound, bit2=Loopback, bit3=Impostor, bit4=IPv6...
	Reserved1 uint8
	Reserved2 uint32
	Data      [64]byte // union: Network{IfIdx uint32, SubIfIdx uint32}
}

func (a *winDivertAddress) isOutbound() bool { return (a.Flags & 0x02) != 0 }
func (a *winDivertAddress) setOutbound(out bool) {
	if out {
		a.Flags |= 0x02
	} else {
		a.Flags &^= 0x02
	}
}
func (a *winDivertAddress) isIPv6() bool { return (a.Flags & 0x10) != 0 }

type DriverStatus struct {
	Available bool   `json:"available"`
	DLLFound  bool   `json:"dll_found"`
	SYSFound  bool   `json:"sys_found"`
	Elevated  bool   `json:"elevated"`
	Detail    string `json:"detail,omitempty"`
}

func ProbeWinDivertDriver(customDir string) (DriverStatus, string) {
	st := DriverStatus{Elevated: IsElevated()}
	candidates := buildDriverSearchDirs(customDir)
	for _, dir := range candidates {
		dllPath := filepath.Join(dir, "WinDivert.dll")
		sysPath := filepath.Join(dir, "WinDivert64.sys")
		_, dllErr := os.Stat(dllPath)
		_, sysErr := os.Stat(sysPath)
		if dllErr == nil {
			st.DLLFound = true
		}
		if sysErr == nil {
			st.SYSFound = true
		}
		if dllErr == nil && sysErr == nil {
			st.Available = true
			return st, dllPath
		}
	}
	if !st.DLLFound || !st.SYSFound {
		st.Detail = "WinDivert.dll or WinDivert64.sys not found in driver directory"
	}
	return st, ""
}

func buildDriverSearchDirs(customDir string) []string {
	var dirs []string
	if d := strings.TrimSpace(customDir); d != "" {
		dirs = append(dirs, d)
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		dirs = append(dirs, filepath.Join(exeDir, "driver"), exeDir)
	}
	if wd, err := os.Getwd(); err == nil {
		dirs = append(dirs, filepath.Join(wd, "driver"), wd)
	}
	return dirs
}

type winDivertDriver struct {
	dll               *windows.LazyDLL
	procOpen          *windows.LazyProc
	procRecv          *windows.LazyProc
	procSend          *windows.LazyProc
	procShutdown      *windows.LazyProc
	procClose         *windows.LazyProc
	procCalcChecksums *windows.LazyProc
	handle            windows.Handle
	mu                sync.Mutex
	sendMu            sync.Mutex
	stopCh            chan struct{}
	stopOnce          sync.Once
	wg                sync.WaitGroup

	resolver *ProcessResolver
	getState func() (*Matcher, *FakeIPPool, config.EngineConfig)
	tcpRelay *TCPRelay
	udpRelay *UDPRelay
	logger   *slog.Logger

	matchedCount  *atomic.Int64
	bypassedCount *atomic.Int64
	blockedCount  *atomic.Int64
	lastIfIdx     atomic.Uint32
	lastSubIfIdx  atomic.Uint32
}

func newWinDivertDriver(
	dllPath string,
	resolver *ProcessResolver,
	getState func() (*Matcher, *FakeIPPool, config.EngineConfig),
	tcpRelay *TCPRelay,
	udpRelay *UDPRelay,
	matched, bypassed, blocked *atomic.Int64,
	logger *slog.Logger,
) (*winDivertDriver, error) {
	dll := windows.NewLazyDLL(dllPath)
	if err := dll.Load(); err != nil {
		return nil, fmt.Errorf("load WinDivert.dll: %w", err)
	}
	return &winDivertDriver{
		dll:               dll,
		procOpen:          dll.NewProc("WinDivertOpen"),
		procRecv:          dll.NewProc("WinDivertRecv"),
		procSend:          dll.NewProc("WinDivertSend"),
		procShutdown:      dll.NewProc("WinDivertShutdown"),
		procClose:         dll.NewProc("WinDivertClose"),
		procCalcChecksums: dll.NewProc("WinDivertHelperCalcChecksums"),
		stopCh:            make(chan struct{}),
		resolver:          resolver,
		getState:          getState,
		tcpRelay:          tcpRelay,
		udpRelay:          udpRelay,
		matchedCount:      matched,
		bypassedCount:     bypassed,
		blockedCount:      blocked,
		logger:            logger,
	}, nil
}

func (w *winDivertDriver) Start() error {
	if !IsElevated() {
		return errors.New("administrator privileges required to open WinDivert driver")
	}
	// Capture outbound IPv4 TCP/UDP + IPv6 outbound (for optional leak-blocking on proxied processes)
	// plus TCP packets coming from our local relay port for reverse NAT.
	relayPort := w.tcpRelay.Port()
	filter := fmt.Sprintf("(!loopback and ((outbound and ip and (tcp or udp)) or (outbound and ipv6 and (tcp or udp)) or (tcp.SrcPort == %d)))", relayPort)
	filterBytes, err := syscall.BytePtrFromString(filter)
	if err != nil {
		return err
	}
	h, _, callErr := w.procOpen.Call(
		uintptr(unsafe.Pointer(filterBytes)),
		winDivertLayerNetwork,
		0, // priority
		0, // flags
	)
	if h == uintptr(windows.InvalidHandle) || h == 0 {
		return fmt.Errorf("WinDivertOpen failed: %w", callErr)
	}
	w.handle = windows.Handle(h)
	w.wg.Add(1)
	go w.packetLoop()
	return nil
}

func (w *winDivertDriver) Stop() error {
	w.stopOnce.Do(func() {
		close(w.stopCh)
		if w.handle != 0 && w.handle != windows.InvalidHandle {
			// Unblock WinDivertRecv first, wait for packetLoop to exit, then synchronize with sendPacket before Close.
			_, _, _ = w.procShutdown.Call(uintptr(w.handle), winDivertShutdownBoth)
		}
	})
	w.wg.Wait()
	w.sendMu.Lock()
	if w.handle != 0 && w.handle != windows.InvalidHandle {
		_, _, _ = w.procClose.Call(uintptr(w.handle))
		w.handle = 0
	}
	w.sendMu.Unlock()
	return nil
}

func (w *winDivertDriver) sendPacket(pkt []byte, addr *winDivertAddress) {
	if len(pkt) == 0 || w.handle == 0 {
		return
	}
	w.sendMu.Lock()
	defer w.sendMu.Unlock()
	if w.handle == 0 {
		return
	}
	var sendLen uint32
	_, _, _ = w.procSend.Call(
		uintptr(w.handle),
		uintptr(unsafe.Pointer(&pkt[0])),
		uintptr(len(pkt)),
		uintptr(unsafe.Pointer(&sendLen)),
		uintptr(unsafe.Pointer(addr)),
	)
}

func (w *winDivertDriver) calcChecksums(pkt []byte, addr *winDivertAddress) {
	if len(pkt) == 0 {
		return
	}
	_, _, _ = w.procCalcChecksums.Call(
		uintptr(unsafe.Pointer(&pkt[0])),
		uintptr(len(pkt)),
		uintptr(unsafe.Pointer(addr)),
		0,
	)
}

func (w *winDivertDriver) InjectInboundUDP(srcIP netip.Addr, srcPort uint16, dstIP netip.Addr, dstPort uint16, payload []byte) {
	pkt := buildIPv4UDPPacket(srcIP.As4(), srcPort, dstIP.As4(), dstPort, payload)
	var addr winDivertAddress
	addr.Layer = winDivertLayerNetwork
	addr.setOutbound(false)
	binary.LittleEndian.PutUint32(addr.Data[0:4], w.lastIfIdx.Load())
	binary.LittleEndian.PutUint32(addr.Data[4:8], w.lastSubIfIdx.Load())
	w.calcChecksums(pkt, &addr)
	w.sendPacket(pkt, &addr)
}

func (w *winDivertDriver) packetLoop() {
	defer w.wg.Done()
	buf := make([]byte, 65535)
	relayPort := w.tcpRelay.Port()

	for {
		var recvLen uint32
		var addr winDivertAddress
		r, _, _ := w.procRecv.Call(
			uintptr(w.handle),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
			uintptr(unsafe.Pointer(&recvLen)),
			uintptr(unsafe.Pointer(&addr)),
		)
		if r == 0 || recvLen == 0 {
			select {
			case <-w.stopCh:
				return
			default:
				continue
			}
		}

		pkt := buf[:recvLen]
		ifIdx := binary.LittleEndian.Uint32(addr.Data[0:4])
		subIfIdx := binary.LittleEndian.Uint32(addr.Data[4:8])
		if ifIdx != 0 {
			w.lastIfIdx.Store(ifIdx)
			w.lastSubIfIdx.Store(subIfIdx)
		}

		matcher, fakePool, engCfg := w.getState()

		// Handle IPv6 leak blocking for matched proxied processes
		if addr.isIPv6() || (len(pkt) > 0 && pkt[0]>>4 == 6) {
			if w.shouldDropIPv6(pkt, matcher, engCfg) {
				w.blockedCount.Add(1)
				continue
			}
			w.bypassedCount.Add(1)
			w.sendPacket(pkt, &addr)
			continue
		}

		if len(pkt) < 20 || pkt[0]>>4 != 4 {
			w.sendPacket(pkt, &addr)
			continue
		}
		ihl := int(pkt[0]&0x0F) * 4
		if ihl < 20 || len(pkt) < ihl {
			w.sendPacket(pkt, &addr)
			continue
		}
		proto := pkt[9]
		srcIP := netip.AddrFrom4([4]byte{pkt[12], pkt[13], pkt[14], pkt[15]})
		dstIP := netip.AddrFrom4([4]byte{pkt[16], pkt[17], pkt[18], pkt[19]})

		switch proto {
		case 6: // TCP
			if len(pkt) < ihl+20 {
				w.sendPacket(pkt, &addr)
				continue
			}
			srcPort := binary.BigEndian.Uint16(pkt[ihl : ihl+2])
			dstPort := binary.BigEndian.Uint16(pkt[ihl+2 : ihl+4])

			// Reverse NAT for outbound packets returning from our local TCP relay (src=origSrc:relayPort -> dst=origDst:clientPort)
			if srcPort == relayPort {
				if entry, ok := w.tcpRelay.LookupNAT(dstPort); ok {
					applyReverseTCPNAT(pkt, ihl, entry.OrigSrcIP, entry.OrigDstIP, entry.OrigDstPort)
					addr.setOutbound(false)
					w.calcChecksums(pkt, &addr)
					w.sendPacket(pkt, &addr)
					continue
				}
				w.sendPacket(pkt, &addr)
				continue
			}

			if !addr.isOutbound() {
				w.sendPacket(pkt, &addr)
				continue
			}

			// Fast-path existing NAT connection
			if entry, exists := w.tcpRelay.LookupNAT(srcPort); exists {
				applyForwardTCPNAT(pkt, ihl, entry.OrigSrcIP, entry.OrigDstIP, relayPort)
				addr.setOutbound(false)
				w.calcChecksums(pkt, &addr)
				w.sendPacket(pkt, &addr)
				continue
			}

			// Only create new TCP NAT sessions on outbound SYN (SYN=1, ACK=0) to avoid corrupting pre-existing connections.
			if !isTCPSYNOnly(pkt, ihl) {
				w.bypassedCount.Add(1)
				w.sendPacket(pkt, &addr)
				continue
			}

			pid, procName, procPath := w.resolver.LookupTCP(srcIP, srcPort)
			dec := matcher.Match(FlowMeta{
				PID:         pid,
				ProcessName: procName,
				ProcessPath: procPath,
				Protocol:    config.ProtocolTCP,
				DstIP:       dstIP,
				DstPort:     dstPort,
			})
			switch dec.Action {
			case DecisionBlock:
				w.blockedCount.Add(1)
				continue
			case DecisionProxy:
				w.matchedCount.Add(1)
				w.tcpRelay.RegisterNAT(srcPort, NATEntry{
					OrigSrcIP:   srcIP,
					OrigSrcPort: srcPort,
					OrigDstIP:   dstIP,
					OrigDstPort: dstPort,
					PID:         pid,
					ProcessName: procName,
					RuleID:      dec.RuleID,
					RuleName:    dec.RuleName,
					UpstreamID:  dec.UpstreamID,
					SniffDomain: dec.SniffDomain,
				})
				applyForwardTCPNAT(pkt, ihl, srcIP, dstIP, relayPort)
				addr.setOutbound(false)
				w.calcChecksums(pkt, &addr)
				w.sendPacket(pkt, &addr)
			default:
				w.bypassedCount.Add(1)
				w.sendPacket(pkt, &addr)
			}

		case 17: // UDP
			if !addr.isOutbound() || len(pkt) < ihl+8 {
				w.sendPacket(pkt, &addr)
				continue
			}
			srcPort := binary.BigEndian.Uint16(pkt[ihl : ihl+2])
			dstPort := binary.BigEndian.Uint16(pkt[ihl+2 : ihl+4])
			udpPayload := pkt[ihl+8:]

			pid, procName, procPath := w.resolver.LookupUDP(srcIP, srcPort)

			// Per-process Fake-IP DNS interception (only for matched proxy processes!)
			if dstPort == 53 && engCfg.InterceptDNS && fakePool != nil && matcher.MatchesProxyProcess(pid, procName, procPath) {
				if respDNS, _, handled := fakePool.BuildDNSResponse(udpPayload); handled {
					respPkt := buildIPv4UDPPacket(dstIP.As4(), 53, srcIP.As4(), srcPort, respDNS)
					respAddr := addr
					respAddr.setOutbound(false)
					w.calcChecksums(respPkt, &respAddr)
					w.sendPacket(respPkt, &respAddr)
					w.matchedCount.Add(1)
					continue
				}
			}

			dec := matcher.Match(FlowMeta{
				PID:         pid,
				ProcessName: procName,
				ProcessPath: procPath,
				Protocol:    config.ProtocolUDP,
				DstIP:       dstIP,
				DstPort:     dstPort,
			})
			switch dec.Action {
			case DecisionBlock:
				w.blockedCount.Add(1)
				continue
			case DecisionProxy:
				if engCfg.UDPEnabled && w.udpRelay != nil {
					w.matchedCount.Add(1)
					payloadCopy := append([]byte(nil), udpPayload...)
					go func() {
						if err := w.udpRelay.Forward(srcIP, srcPort, dstIP, dstPort, dec.UpstreamID, payloadCopy); err != nil {
							w.logger.Debug("udp socks5 forward failed", "proc", procName, "err", err)
						}
					}()
					continue
				}
				w.bypassedCount.Add(1)
				w.sendPacket(pkt, &addr)
			default:
				w.bypassedCount.Add(1)
				w.sendPacket(pkt, &addr)
			}

		default:
			w.sendPacket(pkt, &addr)
		}
	}
}

func (w *winDivertDriver) shouldDropIPv6(pkt []byte, matcher *Matcher, cfg config.EngineConfig) bool {
	if !cfg.BlockIPv6ForProxied || len(pkt) < 48 {
		return false
	}
	nextHdr := pkt[6]
	var srcPort uint16
	if nextHdr == 6 || nextHdr == 17 {
		srcPort = binary.BigEndian.Uint16(pkt[40:42])
	} else {
		return false
	}
	var pid uint32
	var procName, procPath string
	if nextHdr == 6 {
		pid, procName, procPath = w.resolver.LookupTCP6(srcPort)
	} else {
		pid, procName, procPath = w.resolver.LookupUDP6(srcPort)
	}
	if pid == 0 {
		return false
	}
	return matcher.MatchesProxyProcess(pid, procName, procPath)
}

func buildIPv4UDPPacket(srcIP [4]byte, srcPort uint16, dstIP [4]byte, dstPort uint16, payload []byte) []byte {
	totalLen := 20 + 8 + len(payload)
	pkt := make([]byte, totalLen)
	pkt[0] = 0x45 // IPv4, IHL=5
	binary.BigEndian.PutUint16(pkt[2:4], uint16(totalLen))
	pkt[8] = 64 // TTL
	pkt[9] = 17 // UDP
	copy(pkt[12:16], srcIP[:])
	copy(pkt[16:20], dstIP[:])
	binary.BigEndian.PutUint16(pkt[20:22], srcPort)
	binary.BigEndian.PutUint16(pkt[22:24], dstPort)
	binary.BigEndian.PutUint16(pkt[24:26], uint16(8+len(payload)))
	copy(pkt[28:], payload)
	return pkt
}
