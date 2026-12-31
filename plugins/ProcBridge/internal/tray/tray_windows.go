//go:build windows

package tray

import (
	"os/exec"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmUser          = 0x0400
	wmTrayCallback  = wmUser + 1
	wmCommand       = 0x0111
	wmDestroy       = 0x0002
	wmRButtonUp     = 0x0205
	wmLButtonDblClk = 0x0203

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString    = 0x00000000
	mfSeparator = 0x00000800
	tpmBottom   = 0x0020
	tpmRightBtn = 0x0002

	cmdOpenWindow  = 1001
	cmdOpenBrowser = 1002
	cmdToggle      = 1003
	cmdQuit        = 1004
)

var (
	user32               = windows.NewLazySystemDLL("user32.dll")
	shell32              = windows.NewLazySystemDLL("shell32.dll")
	kernel32             = windows.NewLazySystemDLL("kernel32.dll")
	procRegisterClassExW = user32.NewProc("RegisterClassExW")
	procCreateWindowExW  = user32.NewProc("CreateWindowExW")
	procDefWindowProcW   = user32.NewProc("DefWindowProcW")
	procGetMessageW      = user32.NewProc("GetMessageW")
	procTranslateMessage = user32.NewProc("TranslateMessage")
	procDispatchMessageW = user32.NewProc("DispatchMessageW")
	procPostQuitMessage  = user32.NewProc("PostQuitMessage")
	procPostMessageW     = user32.NewProc("PostMessageW")
	procDestroyWindow    = user32.NewProc("DestroyWindow")
	procLoadIconW        = user32.NewProc("LoadIconW")
	procLoadImageW       = user32.NewProc("LoadImageW")
	procGetSystemMetrics = user32.NewProc("GetSystemMetrics")
	procCreatePopupMenu  = user32.NewProc("CreatePopupMenu")
	procAppendMenuW      = user32.NewProc("AppendMenuW")
	procDestroyMenu      = user32.NewProc("DestroyMenu")
	procTrackPopupMenu   = user32.NewProc("TrackPopupMenu")
	procGetCursorPos     = user32.NewProc("GetCursorPos")
	procSetForegroundWin = user32.NewProc("SetForegroundWindow")
	procShellNotifyIconW = shell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type notifyIconDataW struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
}

type point struct{ x, y int32 }

type msg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

type Callbacks struct {
	Tooltip       string
	ConsoleURL    string
	IsRunning     func() bool
	OnOpenWindow  func()
	OnToggleProxy func()
	OnQuit        func()
}

type Controller struct {
	hwnd uintptr
	cb   Callbacks
	nid  notifyIconDataW
}

var activeController *Controller

// Run starts the Windows system tray icon message loop on a locked OS thread.
func Run(cb Callbacks, ready func(*Controller)) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	ctrl := &Controller{cb: cb}
	activeController = ctrl

	hInst, _, _ := procGetModuleHandleW.Call(0)
	clsName, _ := syscall.UTF16PtrFromString("ProcBridgeTrayClass")
	hIcon := loadEmbeddedTrayIcon(hInst)

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   syscall.NewCallback(trayWndProc),
		hInstance:     hInst,
		hIcon:         hIcon,
		lpszClassName: clsName,
	}
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, _ := procCreateWindowExW.Call(
		0, uintptr(unsafe.Pointer(clsName)), uintptr(unsafe.Pointer(clsName)),
		0, 0, 0, 0, 0, 0, 0, hInst, 0,
	)
	if hwnd == 0 {
		if ready != nil {
			ready(nil)
		}
		return
	}
	ctrl.hwnd = hwnd
	ctrl.nid = notifyIconDataW{
		cbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:             hwnd,
		uID:              1,
		uFlags:           nifMessage | nifIcon | nifTip,
		uCallbackMessage: wmTrayCallback,
		hIcon:            hIcon,
	}
	copyUTF16(ctrl.nid.szTip[:], cb.Tooltip)
	_, _, _ = procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&ctrl.nid)))

	if ready != nil {
		ready(ctrl)
	}

	var m msg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&ctrl.nid)))
}

func (c *Controller) Close() {
	if c == nil || c.hwnd == 0 {
		return
	}
	_, _, _ = procPostMessageW.Call(c.hwnd, wmDestroy, 0, 0)
}

func trayWndProc(hwnd uintptr, umsg uint32, wParam, lParam uintptr) uintptr {
	ctrl := activeController
	switch umsg {
	case wmTrayCallback:
		switch uint32(lParam) {
		case wmLButtonDblClk:
			if ctrl != nil {
				if ctrl.cb.OnOpenWindow != nil {
					go ctrl.cb.OnOpenWindow()
				} else if ctrl.cb.ConsoleURL != "" {
					openBrowser(ctrl.cb.ConsoleURL)
				}
			}
		case wmRButtonUp:
			if ctrl != nil {
				showContextMenu(hwnd, ctrl)
			}
		}
		return 0
	case wmCommand:
		if ctrl != nil {
			switch uint16(wParam & 0xFFFF) {
			case cmdOpenWindow:
				if ctrl.cb.OnOpenWindow != nil {
					go ctrl.cb.OnOpenWindow()
				} else if ctrl.cb.ConsoleURL != "" {
					openBrowser(ctrl.cb.ConsoleURL)
				}
			case cmdOpenBrowser:
				if ctrl.cb.ConsoleURL != "" {
					openBrowser(ctrl.cb.ConsoleURL)
				}
			case cmdToggle:
				if ctrl.cb.OnToggleProxy != nil {
					go ctrl.cb.OnToggleProxy()
				}
			case cmdQuit:
				if ctrl.cb.OnQuit != nil {
					go ctrl.cb.OnQuit()
				}
				_, _, _ = procDestroyWindow.Call(hwnd)
			}
		}
		return 0
	case wmDestroy:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(umsg), wParam, lParam)
	return ret
}

func showContextMenu(hwnd uintptr, ctrl *Controller) {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)

	openWinLabel, _ := syscall.UTF16PtrFromString("打开主窗口 / Open Window")
	openBrowserLabel, _ := syscall.UTF16PtrFromString("在浏览器中打开 / Open in Browser")
	toggleText := "启动代理引擎 / Start Proxy"
	if ctrl.cb.IsRunning != nil && ctrl.cb.IsRunning() {
		toggleText = "停止代理引擎 / Stop Proxy"
	}
	toggleLabel, _ := syscall.UTF16PtrFromString(toggleText)
	quitLabel, _ := syscall.UTF16PtrFromString("退出 / Quit")

	_, _, _ = procAppendMenuW.Call(menu, mfString, cmdOpenWindow, uintptr(unsafe.Pointer(openWinLabel)))
	_, _, _ = procAppendMenuW.Call(menu, mfString, cmdOpenBrowser, uintptr(unsafe.Pointer(openBrowserLabel)))
	_, _, _ = procAppendMenuW.Call(menu, mfString, cmdToggle, uintptr(unsafe.Pointer(toggleLabel)))
	_, _, _ = procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	_, _, _ = procAppendMenuW.Call(menu, mfString, cmdQuit, uintptr(unsafe.Pointer(quitLabel)))

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWin.Call(hwnd)
	_, _, _ = procTrackPopupMenu.Call(menu, tpmBottom|tpmRightBtn, uintptr(pt.x), uintptr(pt.y), 0, hwnd, 0)
}

func openBrowser(url string) {
	_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
}

func loadEmbeddedTrayIcon(hInst uintptr) uintptr {
	const (
		imageIcon  = 1
		smCxSmIcon = 49
		smCySmIcon = 50
		lrShared   = 0x00008000
	)
	cx, _, _ := procGetSystemMetrics.Call(smCxSmIcon)
	cy, _, _ := procGetSystemMetrics.Call(smCySmIcon)
	if cx == 0 {
		cx = 16
	}
	if cy == 0 {
		cy = 16
	}
	// Resource ID 1 matches RT_GROUP_ICON embedded via rsrc_windows_amd64.syso
	hIcon, _, _ := procLoadImageW.Call(hInst, 1, imageIcon, cx, cy, lrShared)
	if hIcon != 0 {
		return hIcon
	}
	hIcon, _, _ = procLoadIconW.Call(0, 32512) // IDI_APPLICATION fallback
	return hIcon
}

func copyUTF16(dst []uint16, s string) {
	u, err := syscall.UTF16FromString(s)
	if err != nil {
		return
	}
	if len(u) > len(dst) {
		u = u[:len(dst)]
		u[len(u)-1] = 0
	}
	copy(dst, u)
}
