//go:build windows

package airdrop

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	kernel32DLL         = syscall.NewLazyDLL("kernel32.dll")
	procGetUserDefaultG = kernel32DLL.NewProc("GetUserDefaultGeoName")
)

func detectCountryCode() string {
	// GetUserDefaultGeoName returns ISO 3166-1 alpha-2 code on Windows 10+ (e.g., "CN", "US")
	if procGetUserDefaultG.Find() == nil {
		buf := make([]uint16, 16)
		r1, _, _ := procGetUserDefaultG.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if r1 > 0 {
			region := strings.ToUpper(strings.TrimSpace(syscall.UTF16ToString(buf)))
			if cc := regionToCallingCode(region); cc != "" {
				return cc
			}
		}
	}
	return "86"
}

func replaceFileAtomic(from, to string) error {
	fromPtr, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	toPtr, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(fromPtr, toPtr, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

func stopAppleIDHelpers(toolDir string) {
	cleanDir := strings.ToLower(filepath.Clean(strings.TrimSpace(toolDir)))
	if cleanDir == "" || cleanDir == "." {
		return
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(snap)

	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(snap, &pe); err != nil {
		return
	}
	for {
		exeName := strings.ToLower(windows.UTF16ToString(pe.ExeFile[:]))
		if exeName == "appleid.exe" || exeName == "appleid-anisette.exe" {
			terminateProcessInDir(pe.ProcessID, cleanDir)
		}
		if err := windows.Process32Next(snap, &pe); err != nil {
			break
		}
	}
}

func terminateProcessInDir(pid uint32, cleanDir string) {
	if pid == 0 {
		return
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return
	}
	defer windows.CloseHandle(handle)

	var buf [windows.MAX_PATH]uint16
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(handle, 0, &buf[0], &size); err != nil {
		return
	}
	fullPath := strings.ToLower(filepath.Clean(windows.UTF16ToString(buf[:size])))
	if strings.HasPrefix(fullPath, cleanDir+string(filepath.Separator)) {
		_ = windows.TerminateProcess(handle, 1)
		_, _ = windows.WaitForSingleObject(handle, 3000)
	}
}

func cleanupWirDropHostState(localAppData string) {
	if localAppData == "" {
		return
	}
	// Remove WirDrop per-PC device registration & CoreADI VirtualStore, while KEEPING %LOCALAPPDATA%\WirDrop\icloud
	_ = os.Remove(filepath.Join(localAppData, "WirDrop", "device.txt"))
	_ = os.RemoveAll(filepath.Join(localAppData, "VirtualStore", "ProgramData", "Apple Computer", "iTunes", "adi"))
	_ = registry.DeleteKey(registry.CURRENT_USER, `Software\WirDrop`)
}

func moveStaleAdiWindows(now time.Time) string {
	progData := strings.TrimSpace(os.Getenv("ProgramData"))
	if progData == "" {
		return ""
	}
	adiDir := filepath.Join(progData, "Apple Computer", "iTunes", "adi")
	return moveStaleAdiInDir(adiDir, now)
}
