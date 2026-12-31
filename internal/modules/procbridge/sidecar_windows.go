//go:build windows

package procbridge

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	seeMaskNoCloseProcess   = 0x00000040
	seeMaskNoZoneChecks     = 0x00800000
	coinitApartmentThreaded = 0x2
	coinitDisableOLE1DDE    = 0x4
)

var (
	shell32DLL          = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteExW = shell32DLL.NewProc("ShellExecuteExW")
	ole32DLL            = windows.NewLazySystemDLL("ole32.dll")
	procCoInitializeEx  = ole32DLL.NewProc("CoInitializeEx")
	procCoUninitialize  = ole32DLL.NewProc("CoUninitialize")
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

func resolveSidecarBinary(runtimeDir, hostExecutable string) string {
	candidates := make([]string, 0, 12)
	if d := strings.TrimSpace(runtimeDir); d != "" {
		candidates = append(candidates,
			filepath.Join(d, "prismflow.exe"),
			filepath.Join(d, "procbridge.exe"),
		)
	}
	if exe := strings.TrimSpace(hostExecutable); exe != "" {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(exeDir, "plugins", "prismflow", "prismflow.exe"),
			filepath.Join(exeDir, "plugins", "procbridge", "prismflow.exe"),
			filepath.Join(exeDir, "plugins", "procbridge", "procbridge.exe"),
			filepath.Join(exeDir, "..", "plugins", "ProcBridge", "dist", "PrismFlow", "prismflow.exe"),
			filepath.Join(exeDir, "..", "plugins", "ProcBridge", "dist", "ProcBridge", "procbridge.exe"),
		)
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates,
			filepath.Join(wd, "plugins", "prismflow", "prismflow.exe"),
			filepath.Join(wd, "plugins", "procbridge", "prismflow.exe"),
			filepath.Join(wd, "plugins", "procbridge", "procbridge.exe"),
			filepath.Join(wd, "plugins", "ProcBridge", "dist", "PrismFlow", "prismflow.exe"),
			filepath.Join(wd, "plugins", "ProcBridge", "dist", "ProcBridge", "procbridge.exe"),
		)
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}

func buildSidecarArgs(apiPort int, dataDirName string, autoStartEngine bool) []string {
	args := []string{
		"-headless",
		"-listen", fmt.Sprintf("127.0.0.1:%d", apiPort),
	}
	if name := strings.TrimSpace(dataDirName); name != "" {
		if filepath.IsAbs(name) {
			args = append(args, "-data-dir", name)
		} else if name != "ProcBridge" {
			if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
				args = append(args, "-data-dir", filepath.Join(cfgDir, name))
			}
		}
	}
	if autoStartEngine {
		args = append(args, "-auto-start-engine")
	}
	return args
}

func launchSidecarBinary(binPath string, apiPort int, dataDirName string, elevate bool) error {
	args := buildSidecarArgs(apiPort, dataDirName, elevate)
	if elevate {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded|coinitDisableOLE1DDE)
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
			return fmt.Errorf("failed to launch elevated sidecar: %w", callErr)
		}
		if sei.hProcess != 0 {
			_ = windows.CloseHandle(sei.hProcess)
		}
		return nil
	}

	cmd := exec.Command(binPath, args...)
	cmd.Dir = filepath.Dir(binPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Start()
}
