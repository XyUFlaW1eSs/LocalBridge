//go:build windows

package airdrop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	windowsServiceName      = "NekoDropService"
	seeMaskNoCloseProcess   = 0x00000040
	seeMaskNoZoneChecks     = 0x00800000
	coinitApartmentThreaded = 0x2
	coinitDisableOLE1DDE    = 0x4
	errElevationCancelledID = 1223
)

// ErrElevationCancelled indicates the user declined the UAC elevation prompt.
var ErrElevationCancelled = errors.New("已取消管理员权限授权")

var (
	modShell32          = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteExW = modShell32.NewProc("ShellExecuteExW")
	modOle32            = windows.NewLazySystemDLL("ole32.dll")
	procCoInitializeEx  = modOle32.NewProc("CoInitializeEx")
	procCoUninitialize  = modOle32.NewProc("CoUninitialize")
)

type shellExecuteInfoW struct {
	cbSize         uint32
	fMask          uint32
	hwnd           windows.Handle
	lpVerb         *uint16
	lpFile         *uint16
	lpParameters   *uint16
	lpDirectory    *uint16
	nShow          int32
	hInstApp       windows.Handle
	lpIDList       uintptr
	lpClass        *uint16
	hkeyClass      windows.Handle
	dwHotKey       uint32
	hIconOrMonitor windows.Handle
	hProcess       windows.Handle
}

// queryServiceState queries the Windows Service Control Manager for NekoDropService
// using the native Win32 SCM API (never spawns sc.exe / console windows).
// Returns "running", "stopped", "not_installed", or "unsupported".
func queryServiceState(ctx context.Context) string {
	if ctx != nil && ctx.Err() != nil {
		return "stopped"
	}
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return "not_installed"
	}
	defer windows.CloseServiceHandle(scm)

	svcNamePtr, err := windows.UTF16PtrFromString(windowsServiceName)
	if err != nil {
		return "not_installed"
	}
	svc, err := windows.OpenService(scm, svcNamePtr, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return "not_installed"
		}
		return "not_installed"
	}
	defer windows.CloseServiceHandle(svc)

	var status windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(svc, &status); err != nil {
		return "stopped"
	}
	switch status.CurrentState {
	case windows.SERVICE_RUNNING, windows.SERVICE_START_PENDING:
		return "running"
	case windows.SERVICE_STOPPED,
		windows.SERVICE_STOP_PENDING,
		windows.SERVICE_PAUSED,
		windows.SERVICE_PAUSE_PENDING,
		windows.SERVICE_CONTINUE_PENDING:
		return "stopped"
	default:
		return "stopped"
	}
}

// queryServiceDetails queries NekoDropService runtime state, binary path, and start type
// using the native Win32 SCM API without spawning any subprocesses.
func queryServiceDetails(ctx context.Context) ServiceDetails {
	state := queryServiceState(ctx)
	details := ServiceDetails{State: state}
	if state == "not_installed" || state == "unsupported" {
		return details
	}
	if binPath, startType, err := queryServiceConfigWin32(); err == nil {
		details.BinaryPath = binPath
		details.StartType = startType
	}
	return details
}

func queryServiceConfigWin32() (string, string, error) {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return "", "", err
	}
	defer windows.CloseServiceHandle(scm)

	svcNamePtr, err := windows.UTF16PtrFromString(windowsServiceName)
	if err != nil {
		return "", "", err
	}
	svc, err := windows.OpenService(scm, svcNamePtr, windows.SERVICE_QUERY_CONFIG)
	if err != nil {
		return "", "", err
	}
	defer windows.CloseServiceHandle(svc)

	var needed uint32
	err = windows.QueryServiceConfig(svc, nil, 0, &needed)
	if needed == 0 {
		return "", "", err
	}
	buf := make([]byte, needed)
	cfg := (*windows.QUERY_SERVICE_CONFIG)(unsafe.Pointer(&buf[0]))
	if err := windows.QueryServiceConfig(svc, cfg, needed, &needed); err != nil {
		return "", "", err
	}
	var binPath string
	if cfg.BinaryPathName != nil {
		binPath = extractServiceExecutablePath(windows.UTF16PtrToString(cfg.BinaryPathName))
	}
	return binPath, serviceStartTypeString(cfg.StartType), nil
}

func serviceStartTypeString(startType uint32) string {
	switch startType {
	case windows.SERVICE_BOOT_START:
		return "BOOT_START"
	case windows.SERVICE_SYSTEM_START:
		return "SYSTEM_START"
	case windows.SERVICE_AUTO_START:
		return "AUTO_START"
	case windows.SERVICE_DEMAND_START:
		return "DEMAND_START"
	case windows.SERVICE_DISABLED:
		return "DISABLED"
	default:
		return ""
	}
}

// detectStandaloneNekoDropClient reports whether a standalone nekodrop.exe GUI process is running.
func detectStandaloneNekoDropClient(ctx context.Context) bool {
	if ctx != nil && ctx.Err() != nil {
		return false
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return false
	}
	for {
		if ctx != nil && ctx.Err() != nil {
			return false
		}
		exeName := windows.UTF16ToString(entry.ExeFile[:])
		if strings.EqualFold(exeName, "nekodrop.exe") {
			return true
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return false
}

// RunElevatedPowerShellScript executes a local PowerShell script elevated via UAC
// (with COM STA init and SEE_MASK_NOZONECHECKS). Used as fallback when PrismDockService
// is not installed or unavailable.
func RunElevatedPowerShellScript(ctx context.Context, scriptPath string, args []string, errorFile string) error {
	return runElevatedPowerShellScript(ctx, scriptPath, args, errorFile)
}

// runElevatedPowerShellScript executes a PowerShell script elevated via UAC (ShellExecuteExW "runas").
func runElevatedPowerShellScript(ctx context.Context, scriptPath string, args []string, errorFile string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(scriptPath) == "" {
		return errors.New("script path is required")
	}
	if errorFile != "" {
		_ = os.Remove(errorFile)
	}
	// Clear Mark-of-the-Web (Zone.Identifier ADS) on the local script best-effort
	// before invoking elevated PowerShell so Attachment Manager never blocks it.
	_ = os.Remove(scriptPath + ":Zone.Identifier")

	psExe := "powershell.exe"
	if sysRoot := strings.TrimSpace(os.Getenv("SystemRoot")); sysRoot != "" {
		cand := filepath.Join(sysRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		if isRegularFile(cand) {
			psExe = cand
		}
	}

	paramParts := []string{
		"-NoProfile",
		"-ExecutionPolicy", "Bypass",
		"-WindowStyle", "Hidden",
		"-File", syscall.EscapeArg(scriptPath),
	}
	for _, a := range args {
		paramParts = append(paramParts, syscall.EscapeArg(a))
	}
	params := strings.Join(paramParts, " ")
	return runElevatedExecutable(ctx, psExe, params, filepath.Dir(scriptPath), errorFile)
}

func runElevatedExecutable(ctx context.Context, exePath string, params string, workDir string, errorFile string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded|coinitDisableOLE1DDE)
	if int32(hr) == 0 || int32(hr) == 1 {
		defer procCoUninitialize.Call()
	}

	verbPtr, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	filePtr, err := windows.UTF16PtrFromString(exePath)
	if err != nil {
		return err
	}
	paramsPtr, err := windows.UTF16PtrFromString(params)
	if err != nil {
		return err
	}
	var dirPtr *uint16
	if strings.TrimSpace(workDir) != "" {
		dirPtr, err = windows.UTF16PtrFromString(workDir)
		if err != nil {
			return err
		}
	}

	sei := shellExecuteInfoW{
		cbSize:       uint32(unsafe.Sizeof(shellExecuteInfoW{})),
		fMask:        seeMaskNoCloseProcess | seeMaskNoZoneChecks,
		lpVerb:       verbPtr,
		lpFile:       filePtr,
		lpParameters: paramsPtr,
		lpDirectory:  dirPtr,
		nShow:        windows.SW_HIDE,
	}

	r1, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
	if r1 == 0 {
		if errors.Is(callErr, windows.ERROR_CANCELLED) || errors.Is(callErr, syscall.Errno(errElevationCancelledID)) {
			return ErrElevationCancelled
		}
		if callErr != nil && callErr != syscall.Errno(0) {
			return fmt.Errorf("请求管理员权限失败: %s", sanitizeDiagnosticText(callErr.Error()))
		}
		return errors.New("请求管理员权限失败")
	}
	if sei.hProcess == 0 {
		return errors.New("无法获取管理员进程句柄")
	}
	defer windows.CloseHandle(sei.hProcess)

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		waitRes, waitErr := windows.WaitForSingleObject(sei.hProcess, 200)
		if waitRes == windows.WAIT_OBJECT_0 {
			break
		}
		if waitRes == uint32(windows.WAIT_TIMEOUT) {
			continue
		}
		if waitErr != nil {
			return fmt.Errorf("等待管理员操作退出失败: %s", sanitizeDiagnosticText(waitErr.Error()))
		}
		return errors.New("等待管理员操作退出失败")
	}

	var exitCode uint32
	if err := windows.GetExitCodeProcess(sei.hProcess, &exitCode); err != nil {
		return fmt.Errorf("读取管理员操作退出码失败: %s", sanitizeDiagnosticText(err.Error()))
	}
	if exitCode == 0 {
		return nil
	}

	if errorFile != "" {
		if msg := readSanitizedErrorFile(errorFile); msg != "" {
			return fmt.Errorf("权限操作执行失败 (exit=%d): %s", exitCode, msg)
		}
	}
	return fmt.Errorf("权限操作执行失败 (exit=%d)", exitCode)
}

func waitServiceRunning(ctx context.Context, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if queryServiceState(ctx) == "running" {
			return true
		}
		if time.Now().After(deadline) || (ctx != nil && ctx.Err() != nil) {
			return false
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// startServiceElevated starts NekoDropService, trying non-elevated first and falling back to UAC elevation.
func startServiceElevated(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if queryServiceState(ctx) == "running" {
		return nil
	}
	if err := tryStartService(ctx); err == nil {
		if waitServiceRunning(ctx, 3*time.Second) {
			return nil
		}
	}

	psExe := "powershell.exe"
	if sysRoot := strings.TrimSpace(os.Getenv("SystemRoot")); sysRoot != "" {
		cand := filepath.Join(sysRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		if isRegularFile(cand) {
			psExe = cand
		}
	}

	cmdText := fmt.Sprintf(
		"$svc = Get-Service -Name '%s' -ErrorAction Stop; "+
			"if ($svc.StartType -eq 'Disabled') { throw 'NekoDropService 已被禁用，请在 Windows 服务中将其设为手动或自动后再启动' }; "+
			"if ($svc.Status -ne 'Running') { Start-Service -Name '%s' -ErrorAction Stop }",
		windowsServiceName, windowsServiceName,
	)
	params := strings.Join([]string{
		"-NoProfile",
		"-ExecutionPolicy", "Bypass",
		"-WindowStyle", "Hidden",
		"-Command", syscall.EscapeArg(cmdText),
	}, " ")

	if err := runElevatedExecutable(ctx, psExe, params, "", ""); err != nil {
		return err
	}
	if !waitServiceRunning(ctx, 4*time.Second) {
		return errors.New("NekoDropService 启动后未进入运行状态，请检查 Windows 服务日志")
	}
	return nil
}

func readSanitizedErrorFile(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 8*1024))
	if err != nil {
		return ""
	}
	// Strip UTF-8 BOM if emitted by PowerShell 5.1.
	text := strings.TrimPrefix(string(data), "\uFEFF")
	return sanitizeDiagnosticText(text)
}

func isRemovableDrive(dir string) bool {
	cleaned := filepath.Clean(strings.TrimSpace(dir))
	if cleaned == "" {
		return false
	}
	vol := filepath.VolumeName(cleaned)
	if len(vol) < 2 || vol[1] != ':' {
		return false
	}
	rootPtr, err := windows.UTF16PtrFromString(vol + `\`)
	if err != nil {
		return false
	}
	return windows.GetDriveType(rootPtr) == windows.DRIVE_REMOVABLE
}

func isReparsePoint(path string) bool {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil || attrs == windows.INVALID_FILE_ATTRIBUTES {
		return false
	}
	return attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

// tryStartService makes a best-effort attempt to start an installed stopped NekoDropService.
func tryStartService(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	startCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	cmd := exec.CommandContext(startCtx, "sc.exe", "start", windowsServiceName)
	hideCommandWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	}
	return nil
}
