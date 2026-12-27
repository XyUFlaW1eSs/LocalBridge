//go:build windows

package airdrop

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	pipeReadMaxBytes = 256 * 1024
	pipeDialTimeout  = 1500 * time.Millisecond
)

var (
	modKernel32       = windows.NewLazySystemDLL("kernel32.dll")
	procWaitNamedPipe = modKernel32.NewProc("WaitNamedPipeW")
)

// WindowsPipeClient communicates with \\.\pipe\nekodrop using Windows Named Pipes.
type WindowsPipeClient struct {
	pipePath string
}

// NewPipeClient creates the platform default NekoDropService pipe client.
func NewPipeClient() PipeClient {
	return &WindowsPipeClient{pipePath: defaultPipePath}
}

func (c *WindowsPipeClient) Available(ctx context.Context) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	waitCtx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	defer cancel()
	conn, err := c.dial(waitCtx)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func (c *WindowsPipeClient) Status(ctx context.Context) (PipeStatus, error) {
	conn, reader, err := c.openAndReadInitial(ctx)
	if err != nil {
		return PipeStatus{}, err
	}
	defer conn.Close()

	if err := writePipeCommand(conn, map[string]any{"do": "status"}); err != nil {
		return PipeStatus{}, err
	}
	obj, err := readEventLine(reader, "state", 1500*time.Millisecond)
	if err != nil {
		return PipeStatus{}, err
	}
	return parsePipeStatus(obj), nil
}

func (c *WindowsPipeClient) Cards(ctx context.Context) (PipeCards, error) {
	conn, reader, err := c.openAndReadInitial(ctx)
	if err != nil {
		return PipeCards{}, err
	}
	defer conn.Close()

	if err := writePipeCommand(conn, map[string]any{"do": "cards"}); err != nil {
		return PipeCards{}, err
	}
	obj, err := readEventLine(reader, "cards", 1500*time.Millisecond)
	if err != nil {
		return PipeCards{}, err
	}
	raw, err := json.Marshal(obj)
	if err != nil {
		return PipeCards{}, err
	}
	var out PipeCards
	if err := json.Unmarshal(raw, &out); err != nil {
		return PipeCards{}, err
	}
	return out, nil
}

func (c *WindowsPipeClient) SetMode(ctx context.Context, mode string) error {
	return c.sendFireAndForget(ctx, map[string]any{"do": "mode", "mode": mode})
}

func (c *WindowsPipeClient) Wake(ctx context.Context) error {
	return c.sendFireAndForget(ctx, map[string]any{"do": "wake", "retry": false, "fromBle": false})
}

func (c *WindowsPipeClient) Stop(ctx context.Context) error {
	return c.sendFireAndForget(ctx, map[string]any{"do": "stop"})
}

func (c *WindowsPipeClient) ClientOpen(ctx context.Context) error {
	return c.sendFireAndForget(ctx, map[string]any{"do": "client-open"})
}

func (c *WindowsPipeClient) ClientQuit(ctx context.Context) error {
	return c.sendFireAndForget(ctx, map[string]any{"do": "client-quit"})
}

func (c *WindowsPipeClient) WifiScan(ctx context.Context, ssid string) error {
	cmd := map[string]any{"do": "wifi-scan"}
	if trimmed := strings.TrimSpace(ssid); trimmed != "" {
		cmd["ssid"] = trimmed
	}
	return c.sendFireAndForget(ctx, cmd)
}

func (c *WindowsPipeClient) WifiConnect(ctx context.Context, ssid, password string, auto, hidden bool) error {
	conn, reader, err := c.openAndReadInitial(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	cmd := map[string]any{
		"do":     "wifi-connect",
		"ssid":   ssid,
		"auto":   auto,
		"hidden": hidden,
	}
	if password != "" {
		cmd["password"] = password
	}
	if err := writePipeCommand(conn, cmd); err != nil {
		return err
	}

	waitTimeout := 5 * time.Second
	if ctx != nil {
		if d, ok := ctx.Deadline(); ok {
			if rem := time.Until(d); rem > 0 && rem < waitTimeout {
				waitTimeout = rem
			}
		}
	}
	obj, err := readEventLine(reader, "wifi-connect", waitTimeout)
	if err != nil {
		return err
	}
	if errMsg, _ := obj["error"].(string); strings.TrimSpace(errMsg) != "" {
		return errors.New(strings.TrimSpace(errMsg))
	}
	return nil
}

func (c *WindowsPipeClient) WifiDisconnect(ctx context.Context) error {
	return c.sendFireAndForget(ctx, map[string]any{"do": "wifi-disconnect"})
}

func (c *WindowsPipeClient) WifiForget(ctx context.Context, ssid string) error {
	return c.sendFireAndForget(ctx, map[string]any{"do": "wifi-forget", "ssid": ssid})
}

func (c *WindowsPipeClient) WifiAuto(ctx context.Context, ssid string, on bool) error {
	return c.sendFireAndForget(ctx, map[string]any{"do": "wifi-auto", "ssid": ssid, "on": on})
}

func (c *WindowsPipeClient) sendFireAndForget(ctx context.Context, cmd map[string]any) error {
	conn, _, err := c.openAndReadInitial(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return writePipeCommand(conn, cmd)
}

func (c *WindowsPipeClient) openAndReadInitial(ctx context.Context) (*os.File, *bufio.Reader, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	conn, err := c.dial(ctx)
	if err != nil {
		return nil, nil, err
	}
	reader := bufio.NewReaderSize(conn, 8192)
	// NekoDropService always pushes an initial "state" snapshot on connect; drain it best-effort
	// with a tight deadline so subsequent command responses match cleanly.
	_, _ = readEventLine(reader, "state", 400*time.Millisecond)
	return conn, reader, nil
}

func (c *WindowsPipeClient) dial(ctx context.Context) (*os.File, error) {
	pathPtr, err := windows.UTF16PtrFromString(c.pipePath)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(pipeDialTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}

	for {
		handle, err := windows.CreateFile(
			pathPtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_ATTRIBUTE_NORMAL,
			0,
		)
		if err == nil {
			return os.NewFile(uintptr(handle), c.pipePath), nil
		}
		if errors.Is(err, windows.ERROR_PIPE_BUSY) {
			remaining := time.Until(deadline)
			if remaining <= 0 || ctx.Err() != nil {
				return nil, fmt.Errorf("%w: pipe busy timeout", ErrPipeUnavailable)
			}
			waitMs := uint32(remaining.Milliseconds())
			if waitMs > 500 {
				waitMs = 500
			}
			_, _, _ = procWaitNamedPipe.Call(uintptr(unsafe.Pointer(pathPtr)), uintptr(waitMs))
			continue
		}
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, syscall.ENOENT) {
			return nil, ErrPipeUnavailable
		}
		return nil, fmt.Errorf("%w: %v", ErrPipeUnavailable, err)
	}
}

func writePipeCommand(w io.Writer, cmd map[string]any) error {
	payload, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	_, err = w.Write(payload)
	return err
}

func readEventLine(reader *bufio.Reader, wantEvent string, timeout time.Duration) (map[string]any, error) {
	type readResult struct {
		obj map[string]any
		err error
	}
	ch := make(chan readResult, 1)
	go func() {
		for {
			line, err := reader.ReadSlice('\n')
			if len(line) > pipeReadMaxBytes {
				ch <- readResult{err: errors.New("pipe response exceeded maximum size")}
				return
			}
			if err != nil {
				if errors.Is(err, io.EOF) && len(line) > 0 {
					// Parse trailing line if valid JSON
				} else {
					ch <- readResult{err: err}
					return
				}
			}
			trimmed := strings.TrimSpace(string(line))
			if trimmed == "" {
				continue
			}
			var obj map[string]any
			if unmarshalErr := json.Unmarshal([]byte(trimmed), &obj); unmarshalErr != nil {
				continue
			}
			if wantEvent == "" {
				ch <- readResult{obj: obj}
				return
			}
			ev, _ := obj["event"].(string)
			if ev == wantEvent {
				ch <- readResult{obj: obj}
				return
			}
		}
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case res := <-ch:
		return res.obj, res.err
	case <-timer.C:
		return nil, fmt.Errorf("%w: timed out waiting for %s event", ErrPipeUnavailable, wantEvent)
	}
}

func parsePipeStatus(obj map[string]any) PipeStatus {
	str := func(key string) string {
		v, _ := obj[key].(string)
		return v
	}
	num := func(key string) int {
		v, _ := obj[key].(float64)
		return int(v)
	}
	boolVal := func(key string) bool {
		v, _ := obj[key].(bool)
		return v
	}

	var networks []PipeWiFiNetwork
	if rawNets, ok := obj["networks"]; ok && rawNets != nil {
		if rawBytes, err := json.Marshal(rawNets); err == nil {
			_ = json.Unmarshal(rawBytes, &networks)
		}
	}
	var known []PipeKnownNetwork
	if rawKnown, ok := obj["known"]; ok && rawKnown != nil {
		if rawBytes, err := json.Marshal(rawKnown); err == nil {
			_ = json.Unmarshal(rawBytes, &known)
		}
	}

	return PipeStatus{
		Connected:       true,
		Radio:           strings.ToLower(str("radio")),
		Mode:            strings.ToLower(str("mode")),
		EffectiveMode:   strings.ToLower(str("effectiveMode")),
		Card:            str("card"),
		WiFi:            str("wifi"),
		Detail:          str("detail"),
		Channel:         num("channel"),
		ConcurrentError: str("concurrentFallback"),
		SSID:            str("ssid"),
		Scanning:        boolVal("scanning"),
		WiFiError:       str("wifiError"),
		Networks:        networks,
		KnownNetworks:   known,
	}
}
