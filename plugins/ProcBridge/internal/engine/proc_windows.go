//go:build windows

package engine

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	afInet              = 2
	afInet6             = 23
	tcpTableOwnerPIDAll = 5
	udpTableOwnerPID    = 1
	pidCacheTTL         = 5 * time.Second
	tableRefreshMinGap  = 80 * time.Millisecond
)

var (
	modIPHlpAPI             = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetExtendedTcpTable = modIPHlpAPI.NewProc("GetExtendedTcpTable")
	procGetExtendedUdpTable = modIPHlpAPI.NewProc("GetExtendedUdpTable")

	modShell32          = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteExW = modShell32.NewProc("ShellExecuteExW")
)

type ProcessInfo struct {
	PID  uint32 `json:"pid"`
	Name string `json:"name"`
	Path string `json:"path,omitempty"`
}

type cachedProc struct {
	name      string
	path      string
	expiresAt time.Time
}

type ProcessResolver struct {
	mu           sync.RWMutex
	pidCache     map[uint32]cachedProc
	tcpPortPID   map[uint16]uint32
	udpPortPID   map[uint16]uint32
	tcp6PortPID  map[uint16]uint32
	udp6PortPID  map[uint16]uint32
	lastTCPSync  time.Time
	lastUDPSync  time.Time
	lastTCP6Sync time.Time
	lastUDP6Sync time.Time
}

func NewProcessResolver() *ProcessResolver {
	return &ProcessResolver{
		pidCache:    make(map[uint32]cachedProc, 256),
		tcpPortPID:  make(map[uint16]uint32, 256),
		udpPortPID:  make(map[uint16]uint32, 256),
		tcp6PortPID: make(map[uint16]uint32, 128),
		udp6PortPID: make(map[uint16]uint32, 128),
	}
}

func (p *ProcessResolver) LookupTCP(localIP netip.Addr, localPort uint16) (uint32, string, string) {
	pid := p.findTCPPID(localPort, false)
	if pid == 0 {
		pid = p.findTCPPID(localPort, true)
	}
	if pid == 0 {
		return 0, "", ""
	}
	name, path := p.LookupPID(pid)
	return pid, name, path
}

func (p *ProcessResolver) LookupUDP(localIP netip.Addr, localPort uint16) (uint32, string, string) {
	pid := p.findUDPPID(localPort, false)
	if pid == 0 {
		pid = p.findUDPPID(localPort, true)
	}
	if pid == 0 {
		return 0, "", ""
	}
	name, path := p.LookupPID(pid)
	return pid, name, path
}

func (p *ProcessResolver) LookupTCP6(localPort uint16) (uint32, string, string) {
	p.mu.RLock()
	pid := p.tcp6PortPID[localPort]
	stale := time.Since(p.lastTCP6Sync) > tableRefreshMinGap
	p.mu.RUnlock()
	if pid == 0 || stale {
		p.refreshTCP6Table()
		p.mu.RLock()
		pid = p.tcp6PortPID[localPort]
		p.mu.RUnlock()
	}
	if pid == 0 {
		return 0, "", ""
	}
	name, path := p.LookupPID(pid)
	return pid, name, path
}

func (p *ProcessResolver) LookupUDP6(localPort uint16) (uint32, string, string) {
	p.mu.RLock()
	pid := p.udp6PortPID[localPort]
	stale := time.Since(p.lastUDP6Sync) > tableRefreshMinGap
	p.mu.RUnlock()
	if pid == 0 || stale {
		p.refreshUDP6Table()
		p.mu.RLock()
		pid = p.udp6PortPID[localPort]
		p.mu.RUnlock()
	}
	if pid == 0 {
		return 0, "", ""
	}
	name, path := p.LookupPID(pid)
	return pid, name, path
}

func (p *ProcessResolver) refreshTCP6Table() {
	var size uint32
	_, _, _ = procGetExtendedTcpTable.Call(0, uintptr(unsafe.Pointer(&size)), 0, afInet6, tcpTableOwnerPIDAll, 0)
	if size == 0 {
		return
	}
	buf := make([]byte, size+1024)
	size = uint32(len(buf))
	r, _, _ := procGetExtendedTcpTable.Call(
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
		0, afInet6, tcpTableOwnerPIDAll, 0,
	)
	if r != 0 || len(buf) < 4 {
		return
	}
	num := int(binary.LittleEndian.Uint32(buf[0:4]))
	const rowSize = 56
	m := make(map[uint16]uint32, num)
	for i := 0; i < num; i++ {
		off := 4 + i*rowSize
		if off+rowSize > len(buf) {
			break
		}
		portRaw := uint16(binary.LittleEndian.Uint32(buf[off+20 : off+24]))
		localPort := (portRaw<<8)&0xFF00 | (portRaw>>8)&0x00FF
		pid := binary.LittleEndian.Uint32(buf[off+52 : off+56])
		if localPort != 0 && pid != 0 {
			m[localPort] = pid
		}
	}
	p.mu.Lock()
	p.tcp6PortPID = m
	p.lastTCP6Sync = time.Now()
	p.mu.Unlock()
}

func (p *ProcessResolver) refreshUDP6Table() {
	var size uint32
	_, _, _ = procGetExtendedUdpTable.Call(0, uintptr(unsafe.Pointer(&size)), 0, afInet6, udpTableOwnerPID, 0)
	if size == 0 {
		return
	}
	buf := make([]byte, size+1024)
	size = uint32(len(buf))
	r, _, _ := procGetExtendedUdpTable.Call(
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
		0, afInet6, udpTableOwnerPID, 0,
	)
	if r != 0 || len(buf) < 4 {
		return
	}
	num := int(binary.LittleEndian.Uint32(buf[0:4]))
	const rowSize = 28
	m := make(map[uint16]uint32, num)
	for i := 0; i < num; i++ {
		off := 4 + i*rowSize
		if off+rowSize > len(buf) {
			break
		}
		portRaw := uint16(binary.LittleEndian.Uint32(buf[off+20 : off+24]))
		localPort := (portRaw<<8)&0xFF00 | (portRaw>>8)&0x00FF
		pid := binary.LittleEndian.Uint32(buf[off+24 : off+28])
		if localPort != 0 && pid != 0 {
			m[localPort] = pid
		}
	}
	p.mu.Lock()
	p.udp6PortPID = m
	p.lastUDP6Sync = time.Now()
	p.mu.Unlock()
}

func (p *ProcessResolver) findTCPPID(localPort uint16, force bool) uint32 {
	p.mu.RLock()
	pid := p.tcpPortPID[localPort]
	stale := time.Since(p.lastTCPSync) > tableRefreshMinGap
	p.mu.RUnlock()
	if pid != 0 && !force && !stale {
		return pid
	}
	if force || stale {
		p.refreshTCPTable()
		p.mu.RLock()
		pid = p.tcpPortPID[localPort]
		p.mu.RUnlock()
	}
	return pid
}

func (p *ProcessResolver) findUDPPID(localPort uint16, force bool) uint32 {
	p.mu.RLock()
	pid := p.udpPortPID[localPort]
	stale := time.Since(p.lastUDPSync) > tableRefreshMinGap
	p.mu.RUnlock()
	if pid != 0 && !force && !stale {
		return pid
	}
	if force || stale {
		p.refreshUDPTable()
		p.mu.RLock()
		pid = p.udpPortPID[localPort]
		p.mu.RUnlock()
	}
	return pid
}

func (p *ProcessResolver) refreshTCPTable() {
	var size uint32
	_, _, _ = procGetExtendedTcpTable.Call(0, uintptr(unsafe.Pointer(&size)), 0, afInet, tcpTableOwnerPIDAll, 0)
	if size == 0 {
		return
	}
	buf := make([]byte, size+1024)
	size = uint32(len(buf))
	r, _, _ := procGetExtendedTcpTable.Call(
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
		0, afInet, tcpTableOwnerPIDAll, 0,
	)
	if r != 0 || len(buf) < 4 {
		return
	}
	num := int(binary.LittleEndian.Uint32(buf[0:4]))
	// MIB_TCPROW_OWNER_PID: 6 x uint32 = 24 bytes: state, localAddr, localPort(be16 in low16), remoteAddr, remotePort, owningPid
	const rowSize = 24
	m := make(map[uint16]uint32, num)
	for i := 0; i < num; i++ {
		off := 4 + i*rowSize
		if off+rowSize > len(buf) {
			break
		}
		portRaw := uint16(binary.LittleEndian.Uint32(buf[off+8 : off+12]))
		localPort := (portRaw<<8)&0xFF00 | (portRaw>>8)&0x00FF
		pid := binary.LittleEndian.Uint32(buf[off+20 : off+24])
		if localPort != 0 && pid != 0 {
			m[localPort] = pid
		}
	}
	p.mu.Lock()
	p.tcpPortPID = m
	p.lastTCPSync = time.Now()
	p.mu.Unlock()
}

func (p *ProcessResolver) refreshUDPTable() {
	var size uint32
	_, _, _ = procGetExtendedUdpTable.Call(0, uintptr(unsafe.Pointer(&size)), 0, afInet, udpTableOwnerPID, 0)
	if size == 0 {
		return
	}
	buf := make([]byte, size+1024)
	size = uint32(len(buf))
	r, _, _ := procGetExtendedUdpTable.Call(
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
		0, afInet, udpTableOwnerPID, 0,
	)
	if r != 0 || len(buf) < 4 {
		return
	}
	num := int(binary.LittleEndian.Uint32(buf[0:4]))
	// MIB_UDPROW_OWNER_PID: 3 x uint32 = 12 bytes: localAddr, localPort(be16 in low16), owningPid
	const rowSize = 12
	m := make(map[uint16]uint32, num)
	for i := 0; i < num; i++ {
		off := 4 + i*rowSize
		if off+rowSize > len(buf) {
			break
		}
		portRaw := uint16(binary.LittleEndian.Uint32(buf[off+4 : off+8]))
		localPort := (portRaw<<8)&0xFF00 | (portRaw>>8)&0x00FF
		pid := binary.LittleEndian.Uint32(buf[off+8 : off+12])
		if localPort != 0 && pid != 0 {
			m[localPort] = pid
		}
	}
	p.mu.Lock()
	p.udpPortPID = m
	p.lastUDPSync = time.Now()
	p.mu.Unlock()
}

func (p *ProcessResolver) LookupPID(pid uint32) (string, string) {
	now := time.Now()
	p.mu.RLock()
	if c, ok := p.pidCache[pid]; ok && now.Before(c.expiresAt) {
		p.mu.RUnlock()
		return c.name, c.path
	}
	p.mu.RUnlock()

	path := queryProcessImagePath(pid)
	name := ""
	if path != "" {
		name = filepath.Base(path)
	}
	p.mu.Lock()
	p.pidCache[pid] = cachedProc{name: name, path: path, expiresAt: now.Add(pidCacheTTL)}
	p.mu.Unlock()
	return name, path
}

func queryProcessImagePath(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:size])
}

// EnumerateProcesses returns a deduplicated sorted list of currently running Windows processes.
func EnumerateProcesses() ([]ProcessInfo, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("snapshot processes: %w", err)
	}
	defer windows.CloseHandle(snap)

	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(snap, &pe); err != nil {
		return nil, fmt.Errorf("process32first: %w", err)
	}

	seen := make(map[string]ProcessInfo, 128)
	for {
		name := windows.UTF16ToString(pe.ExeFile[:])
		if name != "" && pe.ProcessID > 4 {
			key := strings.ToLower(name)
			if _, ok := seen[key]; !ok {
				seen[key] = ProcessInfo{
					PID:  pe.ProcessID,
					Name: name,
					Path: queryProcessImagePath(pe.ProcessID),
				}
			}
		}
		if err := windows.Process32Next(snap, &pe); err != nil {
			break
		}
	}

	out := make([]ProcessInfo, 0, len(seen))
	for _, info := range seen {
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

// IsElevated reports whether the current process holds Administrator privileges.
func IsElevated() bool {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
		return false
	}
	defer token.Close()
	return token.IsElevated()
}

type shellExecuteInfoW struct {
	cbSize       uint32
	fMask        uint32
	hwnd         uintptr
	lpVerb       *uint16
	lpFile       *uint16
	lpParameters *uint16
	lpDirectory  *uint16
	nShow        int32
	hInstApp     uintptr
	lpIDList     uintptr
	lpClass      *uint16
	hkeyClass    uintptr
	dwHotKey     uint32
	hIcon        uintptr
	hProcess     windows.Handle
}

// RelaunchElevated starts the current executable with UAC elevation ("runas").
func RelaunchElevated(extraArgs []string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(exe)
	dir, _ := syscall.UTF16PtrFromString(filepath.Dir(exe))
	quoted := make([]string, 0, len(extraArgs))
	for _, a := range extraArgs {
		quoted = append(quoted, syscall.EscapeArg(a))
	}
	params, _ := syscall.UTF16PtrFromString(strings.Join(quoted, " "))

	sei := shellExecuteInfoW{
		cbSize:       uint32(unsafe.Sizeof(shellExecuteInfoW{})),
		fMask:        0x00000040, // SEE_MASK_NOCLOSEPROCESS
		lpVerb:       verb,
		lpFile:       file,
		lpParameters: params,
		lpDirectory:  dir,
		nShow:        0, // SW_HIDE
	}
	r, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
	if r == 0 {
		return fmt.Errorf("uac elevation failed: %w", callErr)
	}
	if sei.hProcess != 0 {
		_ = windows.CloseHandle(sei.hProcess)
	}
	return nil
}
