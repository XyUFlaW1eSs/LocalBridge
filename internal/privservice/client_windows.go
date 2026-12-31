//go:build windows

package privservice

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/brand"
	"golang.org/x/sys/windows"
)

// pipeHandleRW reads and writes directly on a Win32 named pipe handle without
// wrapping it in os.NewFile (which attaches a GC finalizer that can close a
// recycled handle number during long-running IPC calls).
type pipeHandleRW struct {
	h windows.Handle
}

func (p pipeHandleRW) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	var n uint32
	err := windows.ReadFile(p.h, b, &n, nil)
	if err != nil {
		if errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_HANDLE_EOF) {
			return int(n), io.EOF
		}
		return int(n), err
	}
	if n == 0 {
		return 0, io.EOF
	}
	return int(n), nil
}

func (p pipeHandleRW) Write(b []byte) (int, error) {
	total := 0
	for total < len(b) {
		var n uint32
		err := windows.WriteFile(p.h, b[total:], &n, nil)
		total += int(n)
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, io.ErrShortWrite
		}
	}
	return total, nil
}

const (
	seeMaskNoCloseProcess = 0x00000040
	seeMaskNoZoneChecks   = 0x00800000
	coinitApartmentThread = 0x2
	coinitDisableOLE1DDE  = 0x4
)

var (
	modShell32          = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteExW = modShell32.NewProc("ShellExecuteExW")
	modOle32            = windows.NewLazySystemDLL("ole32.dll")
	procCoInitializeEx  = modOle32.NewProc("CoInitializeEx")
	procCoUninitialize  = modOle32.NewProc("CoUninitialize")
)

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

// Client communicates with PrismDockService over Windows SCM and Named Pipe IPC.
type Client struct {
	hostExecutable string
}

func NewClient(hostExecutable string) *Client {
	return &Client{hostExecutable: strings.TrimSpace(hostExecutable)}
}

// ResolveServiceBinary finds prismdock-service.exe next to the host binary.
func (c *Client) ResolveServiceBinary() string {
	candidates := make([]string, 0, 4)
	if c.hostExecutable != "" {
		dir := filepath.Dir(c.hostExecutable)
		candidates = append(candidates,
			filepath.Join(dir, "prismdock-service.exe"),
			filepath.Join(dir, "localbridge-service.exe"),
		)
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates,
			filepath.Join(wd, "dist", "prismdock-service.exe"),
			filepath.Join(wd, "prismdock-service.exe"),
		)
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}

func (c *Client) Status(ctx context.Context) ServiceStatus {
	b := brand.Current()
	bin := c.ResolveServiceBinary()
	st := ServiceStatus{
		Supported:       true,
		BinaryAvailable: bin != "",
		ServiceName:     b.ServiceName,
		StartupMode:     StartupModeAuto,
		ManagedPlugins:  []ManagedPlugin{},
	}
	installed, running, mode, err := QueryWindowsService(b.ServiceName)
	if err != nil {
		st.LastError = err.Error()
		return st
	}
	st.Installed = installed
	st.Running = running
	if mode != "" {
		st.StartupMode = mode
	}
	if running {
		resp, err := c.send(ctx, Request{Action: ActionStatus})
		if err == nil && resp.OK {
			st.Connected = true
			st.Version = resp.Version
			st.PID = resp.PID
			st.UptimeSeconds = resp.UptimeSeconds
			if mode == "" && resp.StartupMode != "" {
				st.StartupMode = resp.StartupMode
			}
			if resp.ManagedPlugins != nil {
				st.ManagedPlugins = resp.ManagedPlugins
			}
		} else if err != nil {
			st.LastError = err.Error()
		}
	}
	return st
}

func (c *Client) IsInstalled() bool {
	b := brand.Current()
	installed, _, _, err := QueryWindowsService(b.ServiceName)
	return err == nil && installed
}

// EnsureRunning starts PrismDockService without UAC if it is installed and stopped.
func (c *Client) EnsureRunning(ctx context.Context) error {
	b := brand.Current()
	installed, running, _, err := QueryWindowsService(b.ServiceName)
	if err != nil {
		return err
	}
	if !installed {
		return errors.New("privilege service is not installed")
	}
	if !running {
		if err := StartWindowsService(b.ServiceName, 8*time.Second); err != nil {
			return err
		}
	}
	// Wait briefly for named pipe to accept connections.
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if resp, err := c.send(ctx, Request{Action: ActionPing}); err == nil && resp.OK {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	return errors.New("privilege service pipe did not become ready")
}

func (c *Client) StartPlugin(ctx context.Context, pluginID, exePath string, args []string, workDir string) (ManagedPlugin, error) {
	if err := c.EnsureRunning(ctx); err != nil {
		return ManagedPlugin{}, err
	}
	resp, err := c.send(ctx, Request{
		Action:   ActionStartPlugin,
		PluginID: pluginID,
		ExePath:  exePath,
		Args:     args,
		WorkDir:  workDir,
	})
	if err != nil {
		return ManagedPlugin{}, err
	}
	if !resp.OK {
		return ManagedPlugin{}, errors.New(resp.Error)
	}
	if resp.Plugin != nil {
		return *resp.Plugin, nil
	}
	return ManagedPlugin{PluginID: pluginID, Running: true}, nil
}

func (c *Client) StopPlugin(ctx context.Context, pluginID string) error {
	resp, err := c.send(ctx, Request{
		Action:   ActionStopPlugin,
		PluginID: pluginID,
	})
	if err != nil {
		return err
	}
	if !resp.OK {
		return errors.New(resp.Error)
	}
	return nil
}

func (c *Client) ControlService(ctx context.Context, targetService, action string) error {
	if err := c.EnsureRunning(ctx); err != nil {
		return err
	}
	resp, err := c.send(ctx, Request{
		Action:        ActionServiceControl,
		TargetService: targetService,
		ServiceAction: action,
	})
	if err != nil {
		return err
	}
	if !resp.OK {
		return errors.New(resp.Error)
	}
	return nil
}

// RunScript executes an allowlisted plugin PowerShell script via PrismDockService (LocalSystem).
func (c *Client) RunScript(ctx context.Context, pluginID, scriptPath string, args []string) error {
	if err := c.EnsureRunning(ctx); err != nil {
		return err
	}
	resp, err := c.send(ctx, Request{
		Action:     ActionRunScript,
		PluginID:   pluginID,
		ScriptPath: scriptPath,
		Args:       args,
	})
	if err != nil {
		return err
	}
	if !resp.OK {
		return errors.New(resp.Error)
	}
	return nil
}

func (c *Client) SetStartupMode(ctx context.Context, mode string) error {
	norm, err := NormalizeStartupMode(mode)
	if err != nil {
		return err
	}
	if err := c.EnsureRunning(ctx); err == nil {
		resp, err := c.send(ctx, Request{
			Action:      ActionSetStartupMode,
			StartupMode: norm,
		})
		if err == nil && resp.OK {
			return nil
		}
	}
	// Fallback to elevated service binary when service isn't reachable via IPC.
	return c.InstallElevated(norm)
}

func (c *Client) StartService(ctx context.Context) error {
	return c.EnsureRunning(ctx)
}

func (c *Client) StopService(ctx context.Context) error {
	b := brand.Current()
	return StopWindowsService(b.ServiceName, 8*time.Second)
}

// InstallElevated triggers a one-time UAC elevation to register/update PrismDockService.
func (c *Client) InstallElevated(startupMode string) error {
	norm, err := NormalizeStartupMode(startupMode)
	if err != nil {
		return err
	}
	bin := c.ResolveServiceBinary()
	if bin == "" {
		return errors.New("prismdock-service.exe binary not found alongside application")
	}
	args := []string{"-install", "-startup-mode", norm}
	if c.hostExecutable != "" {
		hostDir := filepath.Dir(c.hostExecutable)
		args = append(args, "-allowed-root", hostDir)
		brandPath := filepath.Join(hostDir, "brand.json")
		if info, err := os.Stat(brandPath); err == nil && !info.IsDir() {
			args = append(args, "-brand-file", brandPath)
		}
	}
	return runElevatedAndWait(bin, args, 25*time.Second)
}

// UninstallElevated triggers a one-time UAC elevation to remove PrismDockService.
func (c *Client) UninstallElevated() error {
	bin := c.ResolveServiceBinary()
	if bin == "" {
		return errors.New("prismdock-service.exe binary not found alongside application")
	}
	args := []string{"-uninstall"}
	if c.hostExecutable != "" {
		brandPath := filepath.Join(filepath.Dir(c.hostExecutable), "brand.json")
		if info, err := os.Stat(brandPath); err == nil && !info.IsDir() {
			args = append(args, "-brand-file", brandPath)
		}
	}
	return runElevatedAndWait(bin, args, 25*time.Second)
}

func (c *Client) send(ctx context.Context, req Request) (Response, error) {
	b := brand.Current()
	tok := ReadToken(b.DataDirName)
	if tok == "" {
		return Response{}, errors.New("service IPC token unavailable")
	}
	req.Token = tok

	pipePtr, err := windows.UTF16PtrFromString(b.PipePath())
	if err != nil {
		return Response{}, err
	}

	var handle windows.Handle
	deadline := time.Now().Add(3 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	for {
		h, openErr := windows.CreateFile(
			pipePtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			0,
			0,
		)
		if openErr == nil {
			handle = h
			break
		}
		if time.Now().After(deadline) {
			return Response{}, fmt.Errorf("connect privilege service pipe: %w", openErr)
		}
		select {
		case <-ctx.Done():
			return Response{}, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	defer windows.CloseHandle(handle)

	rw := pipeHandleRW{h: handle}
	raw, err := json.Marshal(req)
	if err != nil {
		return Response{}, err
	}
	raw = append(raw, '\n')
	if _, err := rw.Write(raw); err != nil {
		return Response{}, fmt.Errorf("write privilege pipe: %w", err)
	}
	line, err := bufio.NewReader(rw).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return Response{}, fmt.Errorf("read privilege pipe: %w", err)
	}
	var resp Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return Response{}, fmt.Errorf("decode privilege response: %w", err)
	}
	return resp, nil
}

func runElevatedAndWait(binPath string, args []string, timeout time.Duration) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThread|coinitDisableOLE1DDE)
	if int32(hr) == 0 || int32(hr) == 1 {
		defer procCoUninitialize.Call()
	}

	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(binPath)
	dir, _ := syscall.UTF16PtrFromString(filepath.Dir(binPath))
	escaped := make([]string, 0, len(args))
	for _, a := range args {
		escaped = append(escaped, syscall.EscapeArg(a))
	}
	params, _ := syscall.UTF16PtrFromString(strings.Join(escaped, " "))
	sei := shellExecuteInfoW{
		cbSize:       uint32(unsafe.Sizeof(shellExecuteInfoW{})),
		fMask:        seeMaskNoCloseProcess | seeMaskNoZoneChecks,
		lpVerb:       verb,
		lpFile:       file,
		lpParameters: params,
		lpDirectory:  dir,
		nShow:        0, // SW_HIDE
	}
	r, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
	if r == 0 {
		return fmt.Errorf("elevation canceled or failed: %w", callErr)
	}
	if sei.hProcess == 0 {
		return nil
	}
	defer windows.CloseHandle(sei.hProcess)
	ms := uint32(timeout.Milliseconds())
	if ms == 0 {
		ms = 20000
	}
	waitRes, err := windows.WaitForSingleObject(sei.hProcess, ms)
	if err != nil {
		return err
	}
	if waitRes == uint32(windows.WAIT_TIMEOUT) {
		return errors.New("elevated service operation timed out")
	}
	var exitCode uint32
	if err := windows.GetExitCodeProcess(sei.hProcess, &exitCode); err == nil && exitCode != 0 {
		return fmt.Errorf("service installer exited with code %d", exitCode)
	}
	return nil
}
