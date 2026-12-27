package engine

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"time"
)

type SniffResult struct {
	Protocol string
	Domain   string
}

type peekedConn struct {
	net.Conn
	r io.Reader
}

func (c *peekedConn) Read(p []byte) (int, error) {
	return c.r.Read(p)
}

// SniffConn peeks the initial bytes of conn within timeout to detect TLS SNI or HTTP Host,
// returning a wrapped net.Conn that replays every peeked byte transparently.
func SniffConn(conn net.Conn, timeout time.Duration) (net.Conn, SniffResult) {
	if conn == nil {
		return nil, SniffResult{}
	}
	if timeout <= 0 {
		timeout = 150 * time.Millisecond
	}
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	buf := make([]byte, 4096)
	n, _ := conn.Read(buf)
	_ = conn.SetReadDeadline(time.Time{})

	if n <= 0 {
		return conn, SniffResult{}
	}
	peeked := append([]byte(nil), buf[:n]...)
	wrapped := &peekedConn{
		Conn: conn,
		r:    io.MultiReader(bytes.NewReader(peeked), conn),
	}

	if sni, ok := extractTLSSNI(peeked); ok {
		return wrapped, SniffResult{Protocol: "tls", Domain: sni}
	}
	if host, ok := extractHTTPHost(peeked); ok {
		return wrapped, SniffResult{Protocol: "http", Domain: host}
	}
	return wrapped, SniffResult{}
}

func extractTLSSNI(data []byte) (string, bool) {
	// TLS Record header: 0x16 (Handshake), version 0x03 0x00..0x04, length (2 bytes)
	if len(data) < 5 || data[0] != 0x16 || data[1] != 0x03 {
		return "", false
	}
	recLen := int(binary.BigEndian.Uint16(data[3:5]))
	end := 5 + recLen
	if end > len(data) {
		end = len(data)
	}
	hs := data[5:end]
	// Handshake header: 0x01 (ClientHello) + 3-byte length
	if len(hs) < 4 || hs[0] != 0x01 {
		return "", false
	}
	pos := 4
	// ClientVersion (2) + Random (32)
	if pos+34 > len(hs) {
		return "", false
	}
	pos += 34
	// SessionID
	if pos+1 > len(hs) {
		return "", false
	}
	sidLen := int(hs[pos])
	pos += 1 + sidLen
	// CipherSuites
	if pos+2 > len(hs) {
		return "", false
	}
	csLen := int(binary.BigEndian.Uint16(hs[pos : pos+2]))
	pos += 2 + csLen
	// CompressionMethods
	if pos+1 > len(hs) {
		return "", false
	}
	cmLen := int(hs[pos])
	pos += 1 + cmLen
	// Extensions
	if pos+2 > len(hs) {
		return "", false
	}
	extTotal := int(binary.BigEndian.Uint16(hs[pos : pos+2]))
	pos += 2
	extEnd := pos + extTotal
	if extEnd > len(hs) {
		extEnd = len(hs)
	}
	for pos+4 <= extEnd {
		extType := binary.BigEndian.Uint16(hs[pos : pos+2])
		extLen := int(binary.BigEndian.Uint16(hs[pos+2 : pos+4]))
		pos += 4
		if pos+extLen > extEnd {
			break
		}
		if extType == 0x0000 { // server_name
			ext := hs[pos : pos+extLen]
			if len(ext) < 5 {
				return "", false
			}
			listLen := int(binary.BigEndian.Uint16(ext[0:2]))
			if 2+listLen > len(ext) {
				listLen = len(ext) - 2
			}
			p := 2
			for p+3 <= 2+listLen {
				nameType := ext[p]
				nameLen := int(binary.BigEndian.Uint16(ext[p+1 : p+3]))
				p += 3
				if p+nameLen > 2+listLen {
					break
				}
				if nameType == 0x00 && nameLen > 0 {
					sni := strings.TrimSpace(string(ext[p : p+nameLen]))
					if isPlausibleHost(sni) {
						return strings.ToLower(sni), true
					}
				}
				p += nameLen
			}
		}
		pos += extLen
	}
	return "", false
}

var httpMethods = [][]byte{
	[]byte("GET "), []byte("POST "), []byte("PUT "), []byte("DELETE "),
	[]byte("HEAD "), []byte("OPTIONS "), []byte("PATCH "), []byte("CONNECT "),
}

func extractHTTPHost(data []byte) (string, bool) {
	matchedMethod := false
	for _, m := range httpMethods {
		if bytes.HasPrefix(data, m) {
			matchedMethod = true
			break
		}
	}
	if !matchedMethod {
		return "", false
	}
	lines := strings.Split(string(data), "\r\n")
	for _, line := range lines[1:] {
		if line == "" {
			break
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(k), "Host") {
			host := strings.TrimSpace(v)
			if h, _, err := net.SplitHostPort(host); err == nil {
				host = h
			}
			host = strings.Trim(host, "[]")
			if isPlausibleHost(host) {
				return strings.ToLower(host), true
			}
		}
	}
	return "", false
}

func isPlausibleHost(h string) bool {
	if len(h) == 0 || len(h) > 255 {
		return false
	}
	if net.ParseIP(h) != nil {
		return false
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return strings.Contains(h, ".")
}
