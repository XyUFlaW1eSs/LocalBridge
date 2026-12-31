package engine

import (
	"encoding/binary"
	"net/netip"
)

// isTCPSYNOnly reports whether the IPv4+TCP packet has SYN=1 and ACK=0 (a brand-new connection).
func isTCPSYNOnly(pkt []byte, ihl int) bool {
	if len(pkt) < ihl+14 {
		return false
	}
	flags := pkt[ihl+13]
	return (flags & 0x12) == 0x02
}

// applyForwardTCPNAT applies the WinDivert streamdump swap on an outbound client packet:
// rewrites srcIP -> origDstIP, dstIP -> origSrcIP, dstPort -> relayPort (to be injected Inbound).
// Because TCPRelay then replies to origDstIP:clientSrcPort, Windows routes replies outbound via the
// physical NIC (!loopback), where reverse NAT intercepts tcp.SrcPort == relayPort cleanly.
func applyForwardTCPNAT(pkt []byte, ihl int, origSrc, origDst netip.Addr, relayPort uint16) {
	src4 := origSrc.As4()
	dst4 := origDst.As4()
	copy(pkt[12:16], dst4[:])
	copy(pkt[16:20], src4[:])
	binary.BigEndian.PutUint16(pkt[ihl+2:ihl+4], relayPort)
}

// applyReverseTCPNAT restores an outbound reply from TCPRelay (src=origSrc:relayPort -> dst=origDst:clientPort)
// back into an inbound packet appearing to come from origDst:origDstPort -> origSrc:clientPort.
func applyReverseTCPNAT(pkt []byte, ihl int, origSrc, origDst netip.Addr, origDstPort uint16) {
	src4 := origSrc.As4()
	dst4 := origDst.As4()
	copy(pkt[12:16], dst4[:])
	copy(pkt[16:20], src4[:])
	binary.BigEndian.PutUint16(pkt[ihl:ihl+2], origDstPort)
}
