package engine

import (
	"encoding/binary"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func buildTestDNSQuery(id uint16, domain string, qtype uint16) []byte {
	var pkt []byte
	hdr := make([]byte, 12)
	binary.BigEndian.PutUint16(hdr[0:2], id)
	binary.BigEndian.PutUint16(hdr[2:4], 0x0100) // RD=1
	binary.BigEndian.PutUint16(hdr[4:6], 1)      // QDCOUNT=1
	pkt = append(pkt, hdr...)
	for _, label := range strings.Split(strings.TrimSuffix(domain, "."), ".") {
		pkt = append(pkt, byte(len(label)))
		pkt = append(pkt, []byte(label)...)
	}
	pkt = append(pkt, 0) // root
	qtail := make([]byte, 4)
	binary.BigEndian.PutUint16(qtail[0:2], qtype)
	binary.BigEndian.PutUint16(qtail[2:4], 1) // IN
	pkt = append(pkt, qtail...)
	return pkt
}

func TestFakeIPAllocateAndDNSResponse(t *testing.T) {
	pool, err := NewFakeIPPool(netip.MustParsePrefix("198.19.0.0/16"), 5*time.Second)
	if err != nil {
		t.Fatalf("NewFakeIPPool: %v", err)
	}

	// A query
	qA := buildTestDNSQuery(0x1234, "api.openai.com", 1)
	respA, domain, ok := pool.BuildDNSResponse(qA)
	if !ok || domain != "api.openai.com" {
		t.Fatalf("expected handled A query for api.openai.com, ok=%v domain=%q", ok, domain)
	}
	if binary.BigEndian.Uint16(respA[0:2]) != 0x1234 {
		t.Fatalf("txid mismatch")
	}
	if binary.BigEndian.Uint16(respA[6:8]) != 1 {
		t.Fatalf("expected ANCOUNT=1 for A query, got %d", binary.BigEndian.Uint16(respA[6:8]))
	}
	ipBytes := respA[len(respA)-4:]
	addr := netip.AddrFrom4([4]byte{ipBytes[0], ipBytes[1], ipBytes[2], ipBytes[3]})
	if !pool.Contains(addr) {
		t.Fatalf("allocated IP %v outside fake-ip prefix", addr)
	}
	lookedUp, found := pool.Lookup(addr)
	if !found || lookedUp != "api.openai.com" {
		t.Fatalf("Lookup(%v) = (%q, %v), want (api.openai.com, true)", addr, lookedUp, found)
	}

	// AAAA query must return empty NOERROR (ANCOUNT=0, RCODE=0) to prevent IPv6 leaks
	qAAAA := buildTestDNSQuery(0x5678, "api.openai.com", 28)
	respAAAA, domainAAAA, okAAAA := pool.BuildDNSResponse(qAAAA)
	if !okAAAA || domainAAAA != "api.openai.com" {
		t.Fatalf("expected handled AAAA query, ok=%v domain=%q", okAAAA, domainAAAA)
	}
	if binary.BigEndian.Uint16(respAAAA[6:8]) != 0 {
		t.Fatalf("expected ANCOUNT=0 for AAAA query, got %d", binary.BigEndian.Uint16(respAAAA[6:8]))
	}
	if respAAAA[3]&0x0F != 0 {
		t.Fatalf("expected RCODE=0 (NOERROR), got %d", respAAAA[3]&0x0F)
	}
}
