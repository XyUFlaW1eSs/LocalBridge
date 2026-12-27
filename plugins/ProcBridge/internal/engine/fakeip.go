package engine

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const (
	dnsTypeA    = 1
	dnsTypeAAAA = 28
	dnsClassIN  = 1
)

// FakeIPPool allocates deterministic short-TTL virtual IPv4 addresses for matched proxied processes.
type FakeIPPool struct {
	prefix  netip.Prefix
	base    uint32
	size    uint32
	ttlSecs uint32

	mu          sync.RWMutex
	cursor      uint32
	domainToIP  map[string]netip.Addr
	ipToDomain  map[netip.Addr]string
	ipLastTouch map[netip.Addr]time.Time
}

func NewFakeIPPool(prefix netip.Prefix, ttl time.Duration) (*FakeIPPool, error) {
	if !prefix.IsValid() || !prefix.Addr().Is4() {
		return nil, fmt.Errorf("fake-ip prefix must be valid IPv4 CIDR: %v", prefix)
	}
	bits := prefix.Bits()
	if bits < 8 || bits > 24 {
		return nil, fmt.Errorf("fake-ip prefix length must be between /8 and /24, got /%d", bits)
	}
	masked := prefix.Masked()
	b := masked.Addr().As4()
	base := binary.BigEndian.Uint32(b[:])
	total := uint32(1) << uint32(32-bits)
	if total < 32 {
		return nil, fmt.Errorf("fake-ip pool too small")
	}
	ttlSecs := uint32(ttl.Seconds())
	if ttlSecs == 0 {
		ttlSecs = 5
	}
	return &FakeIPPool{
		prefix:      masked,
		base:        base,
		size:        total - 16, // reserve .0..9 and broadcast tail
		ttlSecs:     ttlSecs,
		cursor:      10,
		domainToIP:  make(map[string]netip.Addr, 512),
		ipToDomain:  make(map[netip.Addr]string, 512),
		ipLastTouch: make(map[netip.Addr]time.Time, 512),
	}, nil
}

func (p *FakeIPPool) Contains(ip netip.Addr) bool {
	if p == nil || !ip.IsValid() {
		return false
	}
	return p.prefix.Contains(ip)
}

func (p *FakeIPPool) Allocate(domain string) netip.Addr {
	norm := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	p.mu.Lock()
	defer p.mu.Unlock()
	if existing, ok := p.domainToIP[norm]; ok {
		p.ipLastTouch[existing] = time.Now()
		return existing
	}

	offset := p.cursor
	p.cursor++
	if p.cursor >= p.size {
		p.cursor = 10
	}
	val := p.base + offset
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], val)
	addr := netip.AddrFrom4(b)

	// Evict previous domain mapped to this slot if pool wrapped.
	if oldDomain, existed := p.ipToDomain[addr]; existed {
		delete(p.domainToIP, oldDomain)
	}
	p.domainToIP[norm] = addr
	p.ipToDomain[addr] = norm
	p.ipLastTouch[addr] = time.Now()
	return addr
}

func (p *FakeIPPool) Lookup(ip netip.Addr) (string, bool) {
	if p == nil || !ip.IsValid() {
		return "", false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	d, ok := p.ipToDomain[ip]
	return d, ok
}

// BuildDNSResponse parses a standard single-question UDP DNS query and synthesizes:
// - For A queries: an answer containing a virtual IP from the Fake-IP pool.
// - For AAAA queries: an empty NOERROR response so proxied apps fall back cleanly to IPv4.
// Returns (responseBytes, domain, handled). Non-A/AAAA or local/malformed queries return handled=false.
func (p *FakeIPPool) BuildDNSResponse(query []byte) ([]byte, string, bool) {
	if len(query) < 17 {
		return nil, "", false
	}
	flags := binary.BigEndian.Uint16(query[2:4])
	// Must be standard query (QR=0, Opcode=0) with QDCOUNT>=1
	if flags&0xF800 != 0 {
		return nil, "", false
	}
	qdCount := binary.BigEndian.Uint16(query[4:6])
	if qdCount == 0 {
		return nil, "", false
	}
	domain, nextOff, ok := parseDNSName(query, 12)
	if !ok || nextOff+4 > len(query) {
		return nil, "", false
	}
	qtype := binary.BigEndian.Uint16(query[nextOff : nextOff+2])
	qclass := binary.BigEndian.Uint16(query[nextOff+2 : nextOff+4])
	if qclass != dnsClassIN {
		return nil, "", false
	}
	if qtype != dnsTypeA && qtype != dnsTypeAAAA {
		return nil, "", false
	}
	lower := strings.ToLower(strings.TrimSuffix(domain, "."))
	if lower == "" || isLocalDomain(lower) {
		return nil, "", false
	}

	questionEnd := nextOff + 4
	resp := make([]byte, 0, questionEnd+16)
	// Header: copy TXID, set QR=1, RD=1, RA=1, RCODE=0
	resp = append(resp, query[0], query[1])
	resp = append(resp, 0x81, 0x80)
	resp = binary.BigEndian.AppendUint16(resp, 1) // QDCOUNT=1
	if qtype == dnsTypeA {
		resp = binary.BigEndian.AppendUint16(resp, 1) // ANCOUNT=1
	} else {
		resp = binary.BigEndian.AppendUint16(resp, 0) // ANCOUNT=0 for AAAA
	}
	resp = binary.BigEndian.AppendUint16(resp, 0) // NSCOUNT=0
	resp = binary.BigEndian.AppendUint16(resp, 0) // ARCOUNT=0
	resp = append(resp, query[12:questionEnd]...)

	if qtype == dnsTypeA {
		ip := p.Allocate(lower).As4()
		resp = append(resp, 0xC0, 0x0C) // name pointer to offset 12
		resp = binary.BigEndian.AppendUint16(resp, dnsTypeA)
		resp = binary.BigEndian.AppendUint16(resp, dnsClassIN)
		resp = binary.BigEndian.AppendUint32(resp, p.ttlSecs)
		resp = binary.BigEndian.AppendUint16(resp, 4)
		resp = append(resp, ip[:]...)
	}
	return resp, lower, true
}

func parseDNSName(msg []byte, offset int) (string, int, bool) {
	var labels []string
	i := offset
	for i < len(msg) {
		l := int(msg[i])
		if l == 0 {
			return strings.Join(labels, "."), i + 1, len(labels) > 0
		}
		// Reject compression pointers in question section
		if l&0xC0 != 0 || i+1+l > len(msg) {
			return "", 0, false
		}
		labels = append(labels, string(msg[i+1:i+1+l]))
		i += 1 + l
		if len(labels) > 127 {
			return "", 0, false
		}
	}
	return "", 0, false
}

func isLocalDomain(domain string) bool {
	if !strings.Contains(domain, ".") {
		return true
	}
	for _, suffix := range []string{".local", ".lan", ".localhost", ".arpa", ".internal", ".home.arpa"} {
		if strings.HasSuffix(domain, suffix) {
			return true
		}
	}
	return false
}
