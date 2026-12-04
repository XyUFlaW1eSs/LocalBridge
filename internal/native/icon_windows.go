//go:build windows

package native

const (
	imageIcon  = 1
	lrShared   = 0x00008000
	smCxIcon   = 11
	smCyIcon   = 12
	smCxSmIcon = 49
	smCySmIcon = 50
	wmSetIcon  = 0x0080
	iconSmall  = 0
	iconBig    = 1
)

var (
	procLoadImageW       = user32.NewProc("LoadImageW")
	procGetSystemMetrics = user32.NewProc("GetSystemMetrics")
	procSendMessageW     = user32.NewProc("SendMessageW")
)

// loadAppIcon loads the embedded LocalBridge application icon (RT_GROUP_ICON ID
// 1) at the system small (tray/caption) or big (taskbar/Alt-Tab) metric size,
// falling back to IDI_APPLICATION when running binaries without embedded
// resources (such as `go test` executables). Because LR_SHARED is set, Windows
// caches and owns the returned handle.
func loadAppIcon(small bool) uintptr {
	instance, _, _ := procGetModuleHandleW.Call(0)
	if instance != 0 {
		var cx, cy uintptr
		if small {
			cx, _, _ = procGetSystemMetrics.Call(smCxSmIcon)
			cy, _, _ = procGetSystemMetrics.Call(smCySmIcon)
		} else {
			cx, _, _ = procGetSystemMetrics.Call(smCxIcon)
			cy, _, _ = procGetSystemMetrics.Call(smCyIcon)
		}
		icon, _, _ := procLoadImageW.Call(instance, uintptr(appIconResourceID), imageIcon, cx, cy, lrShared)
		if icon != 0 {
			return icon
		}
	}
	fallback, _, _ := procLoadIconW.Call(0, idiApplication)
	return fallback
}

// applyWindowIcons explicitly assigns both the big (taskbar/Alt-Tab) and small
// icon handles on a top-level Win32 window.
func applyWindowIcons(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	if big := loadAppIcon(false); big != 0 {
		_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, iconBig, big)
	}
	if small := loadAppIcon(true); small != 0 {
		_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, iconSmall, small)
	}
}
