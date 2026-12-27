package engine

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/config"
)

// SOCKS5Client dials TCP and UDP targets through SOCKS5 (and TCP through HTTP CONNECT) upstreams.
type SOCKS5Client struct {
	Timeout time.Duration
}

func NewSOCKS5Client(timeout time.Duration) *SOCKS5Client {
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	return &SOCKS5Client{Timeout: timeout}
}

func (c *SOCKS5Client) DialTCP(ctx context.Context, upstream config.Upstream, targetHost string, targetPort uint16) (net.Conn, error) {
	if upstream.Type == config.UpstreamHTTP {
		return c.dialHTTPConnect(ctx, upstream, targetHost, targetPort)
	}
	return c.dialSOCKS5TCP(ctx, upstream, targetHost, targetPort)
}

func (c *SOCKS5Client) dialSOCKS5TCP(ctx context.Context, upstream config.Upstream, targetHost string, targetPort uint16) (net.Conn, error) {
	addr := net.JoinHostPort(upstream.Host, strconv.Itoa(upstream.Port))
	dialer := &net.Dialer{Timeout: c.Timeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("dial upstream %s: %w", upstream.ID, err)
	}
	_ = conn.SetDeadline(time.Now().Add(c.Timeout))

	if err := socks5Handshake(conn, upstream.Username, upstream.Password); err != nil {
		_ = conn.Close()
		return nil, err
	}
	req, err := buildSOCKS5Request(0x01, targetHost, targetPort)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if _, err := conn.Write(req); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("write socks5 connect: %w", err)
	}
	if _, _, err := readSOCKS5Reply(conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

func (c *SOCKS5Client) dialHTTPConnect(ctx context.Context, upstream config.Upstream, targetHost string, targetPort uint16) (net.Conn, error) {
	addr := net.JoinHostPort(upstream.Host, strconv.Itoa(upstream.Port))
	dialer := &net.Dialer{Timeout: c.Timeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("dial http upstream %s: %w", upstream.ID, err)
	}
	_ = conn.SetDeadline(time.Now().Add(c.Timeout))

	target := net.JoinHostPort(targetHost, strconv.Itoa(int(targetPort)))
	var sb strings.Builder
	sb.WriteString("CONNECT ")
	sb.WriteString(target)
	sb.WriteString(" HTTP/1.1\r\nHost: ")
	sb.WriteString(target)
	sb.WriteString("\r\n")
	if upstream.Username != "" {
		cred := base64.StdEncoding.EncodeToString([]byte(upstream.Username + ":" + upstream.Password))
		sb.WriteString("Proxy-Authorization: Basic ")
		sb.WriteString(cred)
		sb.WriteString("\r\n")
	}
	sb.WriteString("\r\n")
	if _, err := io.WriteString(conn, sb.String()); err != nil {
		_ = conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("read http connect response: %w", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, fmt.Errorf("http connect rejected: %s", resp.Status)
	}
	_ = conn.SetDeadline(time.Time{})
	if br.Buffered() > 0 {
		return &peekedConn{Conn: conn, r: br}, nil
	}
	return conn, nil
}

// SOCKS5UDPAssoc manages a SOCKS5 UDP ASSOCIATE control TCP session and UDP relay socket.
type SOCKS5UDPAssoc struct {
	ctrlConn  net.Conn
	udpConn   *net.UDPConn
	relayAddr *net.UDPAddr
}

func (c *SOCKS5Client) AssociateUDP(ctx context.Context, upstream config.Upstream) (*SOCKS5UDPAssoc, error) {
	if upstream.Type != config.UpstreamSOCKS5 {
		return nil, errors.New("udp associate requires socks5 upstream")
	}
	addr := net.JoinHostPort(upstream.Host, strconv.Itoa(upstream.Port))
	dialer := &net.Dialer{Timeout: c.Timeout}
	ctrl, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("dial socks5 udp ctrl: %w", err)
	}
	_ = ctrl.SetDeadline(time.Now().Add(c.Timeout))
	if err := socks5Handshake(ctrl, upstream.Username, upstream.Password); err != nil {
		_ = ctrl.Close()
		return nil, err
	}
	req, err := buildSOCKS5Request(0x03, "0.0.0.0", 0)
	if err != nil {
		_ = ctrl.Close()
		return nil, err
	}
	if _, err := ctrl.Write(req); err != nil {
		_ = ctrl.Close()
		return nil, err
	}
	bndHost, bndPort, err := readSOCKS5Reply(ctrl)
	if err != nil {
		_ = ctrl.Close()
		return nil, err
	}
	_ = ctrl.SetDeadline(time.Time{})

	if bndHost == "" || bndHost == "0.0.0.0" || bndHost == "::" {
		bndHost = upstream.Host
	}
	relayAddr, err := net.ResolveUDPAddr("udp", net.JoinHostPort(bndHost, strconv.Itoa(int(bndPort))))
	if err != nil {
		_ = ctrl.Close()
		return nil, err
	}
	udpConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		_ = ctrl.Close()
		return nil, err
	}
	return &SOCKS5UDPAssoc{
		ctrlConn:  ctrl,
		udpConn:   udpConn,
		relayAddr: relayAddr,
	}, nil
}

func (a *SOCKS5UDPAssoc) Send(dstHost string, dstPort uint16, payload []byte) error {
	pkt, err := encodeSOCKS5UDP(dstHost, dstPort, payload)
	if err != nil {
		return err
	}
	_, err = a.udpConn.WriteToUDP(pkt, a.relayAddr)
	return err
}

func (a *SOCKS5UDPAssoc) Recv(timeout time.Duration) (string, uint16, []byte, error) {
	if timeout > 0 {
		_ = a.udpConn.SetReadDeadline(time.Now().Add(timeout))
	}
	buf := make([]byte, 65535)
	n, _, err := a.udpConn.ReadFromUDP(buf)
	if err != nil {
		return "", 0, nil, err
	}
	return decodeSOCKS5UDP(buf[:n])
}

func (a *SOCKS5UDPAssoc) Close() error {
	if a == nil {
		return nil
	}
	var err1, err2 error
	if a.udpConn != nil {
		err1 = a.udpConn.Close()
	}
	if a.ctrlConn != nil {
		err2 = a.ctrlConn.Close()
	}
	if err1 != nil {
		return err1
	}
	return err2
}

// TestUpstream verifies TCP reachability and protocol handshake with the upstream proxy.
func (c *SOCKS5Client) TestUpstream(ctx context.Context, upstream config.Upstream) (time.Duration, error) {
	start := time.Now()
	addr := net.JoinHostPort(upstream.Host, strconv.Itoa(upstream.Port))
	dialer := &net.Dialer{Timeout: c.Timeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return 0, fmt.Errorf("connect upstream %s: %w", upstream.ID, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(c.Timeout))

	if upstream.Type == config.UpstreamSOCKS5 {
		if err := socks5Handshake(conn, upstream.Username, upstream.Password); err != nil {
			return 0, err
		}
	}
	return time.Since(start), nil
}

func socks5Handshake(conn net.Conn, user, pass string) error {
	methods := []byte{0x00}
	if user != "" {
		methods = append(methods, 0x02)
	}
	greeting := append([]byte{0x05, byte(len(methods))}, methods...)
	if _, err := conn.Write(greeting); err != nil {
		return fmt.Errorf("socks5 greeting write: %w", err)
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(conn, reply); err != nil {
		return fmt.Errorf("socks5 greeting read: %w", err)
	}
	if reply[0] != 0x05 {
		return fmt.Errorf("unexpected socks version %d", reply[0])
	}
	switch reply[1] {
	case 0x00:
		return nil
	case 0x02:
		if len(user) > 255 || len(pass) > 255 {
			return errors.New("socks5 credentials too long")
		}
		auth := make([]byte, 0, 3+len(user)+len(pass))
		auth = append(auth, 0x01, byte(len(user)))
		auth = append(auth, []byte(user)...)
		auth = append(auth, byte(len(pass)))
		auth = append(auth, []byte(pass)...)
		if _, err := conn.Write(auth); err != nil {
			return err
		}
		resp := make([]byte, 2)
		if _, err := io.ReadFull(conn, resp); err != nil {
			return err
		}
		if resp[1] != 0x00 {
			return errors.New("socks5 username/password authentication failed")
		}
		return nil
	default:
		return fmt.Errorf("socks5 server rejected auth methods (0x%02x)", reply[1])
	}
}

func buildSOCKS5Request(cmd byte, host string, port uint16) ([]byte, error) {
	req := []byte{0x05, cmd, 0x00}
	addrBytes, err := encodeSOCKS5Addr(host, port)
	if err != nil {
		return nil, err
	}
	return append(req, addrBytes...), nil
}

func encodeSOCKS5Addr(host string, port uint16) ([]byte, error) {
	var out []byte
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			out = append(out, 0x01)
			out = append(out, ip4...)
		} else {
			out = append(out, 0x04)
			out = append(out, ip.To16()...)
		}
	} else {
		if len(host) == 0 || len(host) > 255 {
			return nil, fmt.Errorf("invalid target host %q", host)
		}
		out = append(out, 0x03, byte(len(host)))
		out = append(out, []byte(host)...)
	}
	out = binary.BigEndian.AppendUint16(out, port)
	return out, nil
}

func readSOCKS5Reply(conn net.Conn) (string, uint16, error) {
	hdr := make([]byte, 4)
	if _, err := io.ReadFull(conn, hdr); err != nil {
		return "", 0, fmt.Errorf("read socks5 reply header: %w", err)
	}
	if hdr[0] != 0x05 {
		return "", 0, fmt.Errorf("invalid socks5 reply version %d", hdr[0])
	}
	if hdr[1] != 0x00 {
		return "", 0, fmt.Errorf("socks5 request failed with code 0x%02x", hdr[1])
	}
	var host string
	switch hdr[3] {
	case 0x01:
		ip := make([]byte, 4)
		if _, err := io.ReadFull(conn, ip); err != nil {
			return "", 0, err
		}
		host = net.IP(ip).String()
	case 0x03:
		l := make([]byte, 1)
		if _, err := io.ReadFull(conn, l); err != nil {
			return "", 0, err
		}
		d := make([]byte, l[0])
		if _, err := io.ReadFull(conn, d); err != nil {
			return "", 0, err
		}
		host = string(d)
	case 0x04:
		ip := make([]byte, 16)
		if _, err := io.ReadFull(conn, ip); err != nil {
			return "", 0, err
		}
		host = net.IP(ip).String()
	default:
		return "", 0, fmt.Errorf("unsupported socks5 atyp 0x%02x", hdr[3])
	}
	pb := make([]byte, 2)
	if _, err := io.ReadFull(conn, pb); err != nil {
		return "", 0, err
	}
	return host, binary.BigEndian.Uint16(pb), nil
}

func encodeSOCKS5UDP(dstHost string, dstPort uint16, payload []byte) ([]byte, error) {
	addrBytes, err := encodeSOCKS5Addr(dstHost, dstPort)
	if err != nil {
		return nil, err
	}
	pkt := make([]byte, 0, 3+len(addrBytes)+len(payload))
	pkt = append(pkt, 0x00, 0x00, 0x00) // RSV + FRAG=0
	pkt = append(pkt, addrBytes...)
	pkt = append(pkt, payload...)
	return pkt, nil
}

func decodeSOCKS5UDP(pkt []byte) (string, uint16, []byte, error) {
	if len(pkt) < 10 {
		return "", 0, nil, errors.New("socks5 udp packet too short")
	}
	if pkt[2] != 0x00 {
		return "", 0, nil, errors.New("fragmented socks5 udp packets not supported")
	}
	atyp := pkt[3]
	pos := 4
	var host string
	switch atyp {
	case 0x01:
		if len(pkt) < pos+4+2 {
			return "", 0, nil, errors.New("truncated ipv4 udp header")
		}
		host = net.IP(pkt[pos : pos+4]).String()
		pos += 4
	case 0x03:
		l := int(pkt[pos])
		pos++
		if len(pkt) < pos+l+2 {
			return "", 0, nil, errors.New("truncated domain udp header")
		}
		host = string(pkt[pos : pos+l])
		pos += l
	case 0x04:
		if len(pkt) < pos+16+2 {
			return "", 0, nil, errors.New("truncated ipv6 udp header")
		}
		host = net.IP(pkt[pos : pos+16]).String()
		pos += 16
	default:
		return "", 0, nil, fmt.Errorf("unsupported socks5 udp atyp 0x%02x", atyp)
	}
	port := binary.BigEndian.Uint16(pkt[pos : pos+2])
	pos += 2
	return host, port, append([]byte(nil), pkt[pos:]...), nil
}
