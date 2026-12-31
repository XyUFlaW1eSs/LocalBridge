package engine

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/config"
)

func startMockSOCKS5(t *testing.T, onConnect func(host string, port uint16)) (int, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock socks5: %v", err)
	}
	udpConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		ln.Close()
		t.Fatalf("listen mock udp: %v", err)
	}
	udpPort := udpConn.LocalAddr().(*net.UDPAddr).Port

	go func() {
		buf := make([]byte, 4096)
		for {
			n, addr, err := udpConn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			// Echo back the SOCKS5 UDP packet unchanged
			_, _ = udpConn.WriteToUDP(buf[:n], addr)
		}
	}()

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				// Greeting
				hdr := make([]byte, 2)
				if _, err := io.ReadFull(conn, hdr); err != nil {
					return
				}
				methods := make([]byte, hdr[1])
				if _, err := io.ReadFull(conn, methods); err != nil {
					return
				}
				_, _ = conn.Write([]byte{0x05, 0x00})

				// Request
				req := make([]byte, 4)
				if _, err := io.ReadFull(conn, req); err != nil {
					return
				}
				cmd := req[1]
				atyp := req[3]
				var host string
				switch atyp {
				case 0x01:
					ip := make([]byte, 4)
					_, _ = io.ReadFull(conn, ip)
					host = net.IP(ip).String()
				case 0x03:
					l := make([]byte, 1)
					_, _ = io.ReadFull(conn, l)
					d := make([]byte, l[0])
					_, _ = io.ReadFull(conn, d)
					host = string(d)
				}
				pb := make([]byte, 2)
				_, _ = io.ReadFull(conn, pb)
				port := binary.BigEndian.Uint16(pb)

				if cmd == 0x03 { // UDP ASSOCIATE
					resp := []byte{0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, byte(udpPort >> 8), byte(udpPort)}
					_, _ = conn.Write(resp)
					_, _ = io.Copy(io.Discard, conn)
					return
				}
				if onConnect != nil {
					onConnect(host, port)
				}
				_, _ = conn.Write([]byte{0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, 0, 0})
				_, _ = io.Copy(conn, conn) // echo TCP payload
			}(c)
		}
	}()

	return ln.Addr().(*net.TCPAddr).Port, func() {
		_ = ln.Close()
		_ = udpConn.Close()
	}
}

func TestSOCKS5ClientTCPDomainAndUDPAssoc(t *testing.T) {
	var seenHost string
	var seenPort uint16
	port, stop := startMockSOCKS5(t, func(h string, p uint16) {
		seenHost = h
		seenPort = p
	})
	defer stop()

	up := config.Upstream{
		ID: "test", Type: config.UpstreamSOCKS5, Host: "127.0.0.1", Port: port, Enabled: true,
	}
	client := NewSOCKS5Client(2 * time.Second)

	conn, err := client.DialTCP(context.Background(), up, "api.github.com", 443)
	if err != nil {
		t.Fatalf("DialTCP: %v", err)
	}
	defer conn.Close()
	if seenHost != "api.github.com" || seenPort != 443 {
		t.Fatalf("mock saw (%q, %d), want (api.github.com, 443)", seenHost, seenPort)
	}
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(buf) != "ping" {
		t.Fatalf("expected ping, got %q", string(buf))
	}

	// Test UDP ASSOCIATE framing/unframing
	assoc, err := client.AssociateUDP(context.Background(), up)
	if err != nil {
		t.Fatalf("AssociateUDP: %v", err)
	}
	defer assoc.Close()
	if err := assoc.Send("dns.google", 53, []byte("hello-udp")); err != nil {
		t.Fatalf("Send UDP: %v", err)
	}
	dstHost, dstPort, payload, err := assoc.Recv(time.Second)
	if err != nil {
		t.Fatalf("Recv UDP: %v", err)
	}
	if dstHost != "dns.google" || dstPort != 53 || string(payload) != "hello-udp" {
		t.Fatalf("unexpected UDP echo: (%q, %d, %q)", dstHost, dstPort, string(payload))
	}

	// TestUpstream connectivity check
	if _, err := client.TestUpstream(context.Background(), up); err != nil {
		t.Fatalf("TestUpstream: %v", err)
	}

	// Keep netip import used
	_ = netip.MustParseAddr("127.0.0.1")
}
