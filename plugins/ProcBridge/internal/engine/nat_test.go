package engine

import (
	"net/netip"
	"testing"
)

func TestRewriteTCPPacketStreamdumpSwapAndReverseNAT(t *testing.T) {
	origSrc := netip.MustParseAddr("192.168.1.50")
	origDst := netip.MustParseAddr("93.184.216.34")
	var clientPort uint16 = 54321
	var origDstPort uint16 = 443
	var relayPort uint16 = 49152

	// Build minimal IPv4+TCP SYN packet (flags=0x02)
	pkt := make([]byte, 40)
	pkt[0] = 0x45
	pkt[9] = 6
	src4 := origSrc.As4()
	dst4 := origDst.As4()
	copy(pkt[12:16], src4[:])
	copy(pkt[16:20], dst4[:])
	pkt[20], pkt[21] = byte(clientPort>>8), byte(clientPort)
	pkt[22], pkt[23] = byte(origDstPort>>8), byte(origDstPort)
	pkt[33] = 0x02 // SYN only

	if !isTCPSYNOnly(pkt, 20) {
		t.Fatal("expected SYN-only packet to be detected")
	}
	pkt[33] = 0x12 // SYN+ACK
	if isTCPSYNOnly(pkt, 20) {
		t.Fatal("SYN+ACK must not be treated as new outbound SYN")
	}
	pkt[33] = 0x02

	// Forward NAT (streamdump swap): srcIP -> origDst, dstIP -> origSrc, dstPort -> relayPort
	applyForwardTCPNAT(pkt, 20, origSrc, origDst, relayPort)
	gotSrc := netip.AddrFrom4([4]byte{pkt[12], pkt[13], pkt[14], pkt[15]})
	gotDst := netip.AddrFrom4([4]byte{pkt[16], pkt[17], pkt[18], pkt[19]})
	gotDstPort := uint16(pkt[22])<<8 | uint16(pkt[23])
	if gotSrc != origDst || gotDst != origSrc || gotDstPort != relayPort {
		t.Fatalf("forward NAT mismatch: src=%v dst=%v dstPort=%d", gotSrc, gotDst, gotDstPort)
	}

	// Build reply from TCPRelay (src=origSrc:relayPort -> dst=origDst:clientPort)
	reply := make([]byte, 40)
	reply[0] = 0x45
	reply[9] = 6
	copy(reply[12:16], src4[:])
	copy(reply[16:20], dst4[:])
	reply[20], reply[21] = byte(relayPort>>8), byte(relayPort)
	reply[22], reply[23] = byte(clientPort>>8), byte(clientPort)

	// Reverse NAT: restore src=origDst:origDstPort -> dst=origSrc:clientPort
	applyReverseTCPNAT(reply, 20, origSrc, origDst, origDstPort)
	rSrc := netip.AddrFrom4([4]byte{reply[12], reply[13], reply[14], reply[15]})
	rDst := netip.AddrFrom4([4]byte{reply[16], reply[17], reply[18], reply[19]})
	rSrcPort := uint16(reply[20])<<8 | uint16(reply[21])
	if rSrc != origDst || rDst != origSrc || rSrcPort != origDstPort {
		t.Fatalf("reverse NAT mismatch: src=%v:%d dst=%v", rSrc, rSrcPort, rDst)
	}
}
