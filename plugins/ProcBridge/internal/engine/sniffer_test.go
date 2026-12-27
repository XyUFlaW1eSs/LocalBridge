package engine

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
)

func buildMinimalTLSClientHello(sni string) []byte {
	// Server Name extension (0x0000)
	sniBytes := []byte(sni)
	var extData []byte
	listLen := 1 + 2 + len(sniBytes)
	extData = binary.BigEndian.AppendUint16(extData, uint16(listLen))
	extData = append(extData, 0x00) // host_name
	extData = binary.BigEndian.AppendUint16(extData, uint16(len(sniBytes)))
	extData = append(extData, sniBytes...)

	var exts []byte
	exts = binary.BigEndian.AppendUint16(exts, 0x0000) // ext type SNI
	exts = binary.BigEndian.AppendUint16(exts, uint16(len(extData)))
	exts = append(exts, extData...)

	var body []byte
	body = append(body, 0x03, 0x03)              // legacy version TLS 1.2
	body = append(body, make([]byte, 32)...)     // random
	body = append(body, 0x00)                    // session id len
	body = append(body, 0x00, 0x02, 0x13, 0x01)  // cipher suites
	body = append(body, 0x01, 0x00)              // compression methods
	body = binary.BigEndian.AppendUint16(body, uint16(len(exts)))
	body = append(body, exts...)

	var hs []byte
	hs = append(hs, 0x01) // ClientHello
	hs = append(hs, byte(len(body)>>16), byte(len(body)>>8), byte(len(body)))
	hs = append(hs, body...)

	var rec []byte
	rec = append(rec, 0x16, 0x03, 0x01)
	rec = binary.BigEndian.AppendUint16(rec, uint16(len(hs)))
	rec = append(rec, hs...)
	return rec
}

func TestSniffTLSSNIAndHTTPHostPreservesBytes(t *testing.T) {
	t.Run("TLS SNI", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()

		want := buildMinimalTLSClientHello("api.openai.com")
		go func() {
			_, _ = c1.Write(want)
			_ = c1.Close()
		}()

		wrapped, res := SniffConn(c2, time.Second)
		if res.Protocol != "tls" || res.Domain != "api.openai.com" {
			t.Fatalf("expected tls api.openai.com, got %+v", res)
		}
		got, err := io.ReadAll(wrapped)
		if err != nil {
			t.Fatalf("ReadAll: %v", err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("wrapped conn altered payload: got %d bytes, want %d", len(got), len(want))
		}
	})

	t.Run("HTTP Host", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()

		want := []byte("GET /v1/models HTTP/1.1\r\nHost: example.com:8080\r\nUser-Agent: test\r\n\r\n")
		go func() {
			_, _ = c1.Write(want)
			_ = c1.Close()
		}()

		wrapped, res := SniffConn(c2, time.Second)
		if res.Protocol != "http" || res.Domain != "example.com" {
			t.Fatalf("expected http example.com, got %+v", res)
		}
		got, err := io.ReadAll(wrapped)
		if err != nil {
			t.Fatalf("ReadAll: %v", err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("wrapped conn altered payload")
		}
	})
}
