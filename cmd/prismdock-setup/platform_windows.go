//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/brand"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/modules/settings"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/native"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/paths"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	setupShell32        = windows.NewLazySystemDLL("shell32.dll")
	procSetupShellExecW = setupShell32.NewProc("ShellExecuteExW")
)

type setupShellExecuteInfo struct {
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

func defaultInstallDir(b brand.Brand) string {
	if localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localApp != "" {
		return filepath.Join(localApp, "Programs", b.DataDirName)
	}
	return filepath.Join(`C:\Program Files`, b.DataDirName)
}

func stopRunningProcesses(names ...string) {
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		cmd := exec.Command("taskkill.exe", "/IM", n, "/F")
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		_ = cmd.Run()
	}
	time.Sleep(250 * time.Millisecond)
}

func syncDesktopIntegrations(b brand.Brand, meta SetupMeta, mainExePath, selfExePath, installDir string, req InstallRequest) error {
	var errs []string

	// 1. Sync HKCU autostart & Explorer context menu using shared native.SyncRegistry.
	sVal := settings.Defaults()
	sVal.AutoStart = req.AutoStart
	sVal.ExplorerContextMenu = req.ExplorerContextMenu
	if err := native.SyncRegistry(native.NewWindowsRegistry(), mainExePath, "", sVal); err != nil {
		errs = append(errs, "同步注册表集成失败: "+err.Error())
	}

	// 2. Write standalone uninstall.exe stub (without ZIP payload) and register Windows Uninstall entry.
	uninstallExe, err := writeUninstallerStub(selfExePath, meta.StubBytes, installDir)
	if err != nil {
		errs = append(errs, "生成卸载程序失败: "+err.Error())
	}
	if err := writeUninstallRegistry(b, meta.Version, installDir, mainExePath, uninstallExe); err != nil {
		errs = append(errs, "写入卸载信息失败: "+err.Error())
	}

	// 3. Create Desktop & Start Menu shortcuts.
	if req.DesktopShortcut {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			desktopLnk := filepath.Join(home, "Desktop", b.AppName+".lnk")
			if err := createWindowsShortcut(desktopLnk, mainExePath, installDir, b.TaglineZH); err != nil {
				errs = append(errs, "创建桌面快捷方式失败: "+err.Error())
			}
		}
	}
	if req.StartMenuShortcut {
		if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
			startDir := filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs", b.AppName)
			_ = os.MkdirAll(startDir, 0o755)
			startLnk := filepath.Join(startDir, b.AppName+".lnk")
			if err := createWindowsShortcut(startLnk, mainExePath, installDir, b.TaglineZH); err != nil {
				errs = append(errs, "创建开始菜单快捷方式失败: "+err.Error())
			}
			if uninstallExe != "" {
				unLnk := filepath.Join(startDir, "卸载 "+b.AppName+".lnk")
				_ = createWindowsShortcutWithArgs(unLnk, uninstallExe, "-uninstall", installDir, "卸载 "+b.AppName)
			}
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

func createWindowsShortcut(lnkPath, targetExe, workDir, desc string) error {
	return createWindowsShortcutWithArgs(lnkPath, targetExe, "", workDir, desc)
}

func createWindowsShortcutWithArgs(lnkPath, targetExe, args, workDir, desc string) error {
	psEsc := func(s string) string {
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	script := fmt.Sprintf(
		`$s = (New-Object -ComObject WScript.Shell).CreateShortcut(%s); $s.TargetPath = %s; $s.Arguments = %s; $s.WorkingDirectory = %s; $s.IconLocation = %s; $s.Description = %s; $s.Save()`,
		psEsc(lnkPath),
		psEsc(targetExe),
		psEsc(args),
		psEsc(workDir),
		psEsc(targetExe+",0"),
		psEsc(desc),
	)
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Run()
}

func writeUninstallRegistry(b brand.Brand, ver, installDir, mainExe, uninstallExe string) error {
	keyPath := `Software\Microsoft\Windows\CurrentVersion\Uninstall\` + b.ID
	k, _, err := registry.CreateKey(registry.CURRENT_USER, keyPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()

	_ = k.SetStringValue("DisplayName", b.AppName)
	_ = k.SetStringValue("DisplayVersion", ver)
	_ = k.SetStringValue("Publisher", b.Publisher)
	_ = k.SetStringValue("InstallLocation", installDir)
	_ = k.SetStringValue("DisplayIcon", mainExe)
	if uninstallExe != "" {
		_ = k.SetStringValue("UninstallString", fmt.Sprintf(`"%s" -uninstall -install-dir "%s"`, uninstallExe, installDir))
	}
	_ = k.SetDWordValue("NoModify", 1)
	_ = k.SetDWordValue("NoRepair", 1)
	return nil
}

func registerPrivilegeService(svcExe, installDir, startupMode string) error {
	args := []string{
		"-install",
		"-startup-mode", startupMode,
		"-allowed-root", installDir,
	}
	brandPath := filepath.Join(installDir, "brand.json")
	if info, err := os.Stat(brandPath); err == nil && !info.IsDir() {
		args = append(args, "-brand-file", brandPath)
	}
	return runElevatedCommand(svcExe, args, installDir)
}

func runElevatedCommand(exePath string, args []string, workDir string) error {
	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(exePath)
	dir, _ := syscall.UTF16PtrFromString(workDir)
	escaped := make([]string, 0, len(args))
	for _, a := range args {
		escaped = append(escaped, syscall.EscapeArg(a))
	}
	params, _ := syscall.UTF16PtrFromString(strings.Join(escaped, " "))
	sei := setupShellExecuteInfo{
		cbSize:       uint32(unsafe.Sizeof(setupShellExecuteInfo{})),
		fMask:        0x00000040, // SEE_MASK_NOCLOSEPROCESS
		lpVerb:       verb,
		lpFile:       file,
		lpParameters: params,
		lpDirectory:  dir,
		nShow:        0, // SW_HIDE
	}
	r, _, callErr := procSetupShellExecW.Call(uintptr(unsafe.Pointer(&sei)))
	if r == 0 {
		return fmt.Errorf("elevation failed or canceled: %w", callErr)
	}
	if sei.hProcess != 0 {
		defer windows.CloseHandle(sei.hProcess)
		_, _ = windows.WaitForSingleObject(sei.hProcess, 25000)
		var code uint32
		if err := windows.GetExitCodeProcess(sei.hProcess, &code); err == nil && code != 0 {
			return fmt.Errorf("command exited with code %d", code)
		}
	}
	return nil
}

func launchInstalledApp(mainExePath string) error {
	cmd := exec.Command(mainExePath)
	cmd.Dir = filepath.Dir(mainExePath)
	return cmd.Start()
}

func executeUninstall(req UninstallRequest) error {
	installDir := strings.TrimSpace(req.InstallDir)
	if installDir == "" {
		if self, err := os.Executable(); err == nil {
			installDir = filepath.Dir(self)
		}
	}
	b, err := brand.Load(filepath.Join(installDir, "brand.json"))
	if err != nil {
		b = brand.Default()
	}
	b = brand.SetCurrent(b)

	stopRunningProcesses("prismdock.exe", "localbridge.exe")

	// Clean HKCU autostart & context menu.
	disabled := settings.Defaults()
	disabled.AutoStart = false
	disabled.ExplorerContextMenu = false
	_ = native.SyncRegistry(native.NewWindowsRegistry(), filepath.Join(installDir, "prismdock.exe"), "", disabled)

	// Uninstall privilege service if binary exists.
	svcExe := filepath.Join(installDir, "prismdock-service.exe")
	if info, err := os.Stat(svcExe); err == nil && !info.IsDir() {
		_ = runElevatedCommand(svcExe, []string{"-uninstall"}, installDir)
	}

	// Remove shortcuts.
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		_ = os.Remove(filepath.Join(home, "Desktop", b.AppName+".lnk"))
	}
	if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
		_ = os.RemoveAll(filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs", b.AppName))
	}

	// Remove Uninstall registry entry.
	_ = registry.DeleteKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Uninstall\`+b.ID)

	// Remove user profile data ONLY if explicitly requested.
	if req.RemoveData {
		layout := paths.Resolve(installDir, b.DataDirName)
		if !layout.Portable && layout.RootDir != "" {
			_ = os.RemoveAll(layout.RootDir)
		}
	}

	// Remove installed files (except uninstall.exe itself if currently running; schedule deferred cleanup).
	entries, _ := os.ReadDir(installDir)
	for _, entry := range entries {
		if strings.EqualFold(entry.Name(), "uninstall.exe") {
			continue
		}
		_ = os.RemoveAll(filepath.Join(installDir, entry.Name()))
	}
	return nil
}
