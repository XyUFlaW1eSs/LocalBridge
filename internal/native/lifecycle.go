package native

import (
	"sync"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/eventbus"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/modules/settings"
)

const (
	appIconResourceID       uint   = 1
	trayCommandOpenShare    uint32 = 41001
	trayCommandOpenReceive  uint32 = 41002
	trayCommandOpenSettings uint32 = 41003
	trayCommandExit         uint32 = 41004

	htClient      uintptr = 1
	htCaption     uintptr = 2
	htLeft        uintptr = 10
	htRight       uintptr = 11
	htTop         uintptr = 12
	htTopLeft     uintptr = 13
	htTopRight    uintptr = 14
	htBottom      uintptr = 15
	htBottomLeft  uintptr = 16
	htBottomRight uintptr = 17

	vkLButton uintptr = 0x01
	vkRButton uintptr = 0x02
)

// packScreenPoints packs signed screen coordinates (including negative values
// on monitors positioned left or above the primary display) into a Win32 LPARAM
// POINTS payload.
func packScreenPoints(x, y int32) uintptr {
	return uintptr(uint16(int16(x))) | (uintptr(uint16(int16(y))) << 16)
}

// primaryMouseButtonVK returns the physical virtual-key code corresponding to
// the logical primary mouse button, accounting for Windows' SM_SWAPBUTTON
// left-handed mouse setting.
func primaryMouseButtonVK(swapped bool) uintptr {
	if swapped {
		return vkRButton
	}
	return vkLButton
}

// windowResizeHitTest maps a frontend resize edge identifier to its Win32
// non-client hit-test code. Unknown values are rejected.
func windowResizeHitTest(edge string) (uintptr, bool) {
	switch edge {
	case "n":
		return htTop, true
	case "s":
		return htBottom, true
	case "e":
		return htRight, true
	case "w":
		return htLeft, true
	case "ne":
		return htTopRight, true
	case "nw":
		return htTopLeft, true
	case "se":
		return htBottomRight, true
	case "sw":
		return htBottomLeft, true
	default:
		return 0, false
	}
}

// framelessCalcClientTop computes the top coordinate of the client rect during
// WM_NCCALCSIZE. Restored windows extend to the top window edge to remove the
// native caption bar; maximized windows inset by frameY so content stays inside
// the monitor work area.
func framelessCalcClientTop(origTop, frameY int32, maximized bool) int32 {
	if maximized {
		if frameY < 0 {
			frameY = 0
		}
		return origTop + frameY
	}
	return origTop
}

// framelessHitTest resolves resize edge/corner hit-test codes for a frameless
// window in screen coordinates. Maximized windows always report HTCLIENT so
// controls flush with the screen edges remain clickable (Fitts's Law).
func framelessHitTest(x, y, left, top, right, bottom, borderX, borderY int32, maximized bool) uintptr {
	if maximized {
		return htClient
	}
	if borderX < 1 {
		borderX = 1
	}
	if borderY < 1 {
		borderY = 1
	}
	onLeft := x >= left && x < left+borderX
	onRight := x < right && x >= right-borderX
	onTop := y >= top && y < top+borderY
	onBottom := y < bottom && y >= bottom-borderY

	switch {
	case onTop && onLeft:
		return htTopLeft
	case onTop && onRight:
		return htTopRight
	case onBottom && onLeft:
		return htBottomLeft
	case onBottom && onRight:
		return htBottomRight
	case onTop:
		return htTop
	case onBottom:
		return htBottom
	case onLeft:
		return htLeft
	case onRight:
		return htRight
	default:
		return htClient
	}
}

// handleWindowClose applies the platform-independent close policy. It returns
// true when the native close message must be consumed because the window was
// hidden to the tray.
func handleWindowClose(minimizeToTray bool, hide func(), requestExit func()) bool {
	if minimizeToTray {
		if hide != nil {
			hide()
		}
		return true
	}
	if requestExit != nil {
		requestExit()
	}
	return false
}

// routeTrayCommand keeps tray routing testable without creating a native
// window. It returns false for commands that do not belong to LocalBridge.
func routeTrayCommand(command uint32, open func(string), requestExit func()) bool {
	switch command {
	case trayCommandOpenShare:
		if open != nil {
			open("shares")
		}
	case trayCommandOpenReceive:
		if open != nil {
			open("receives")
		}
	case trayCommandOpenSettings:
		if open != nil {
			open("settings")
		}
	case trayCommandExit:
		if requestExit != nil {
			requestExit()
		}
	default:
		return false
	}
	return true
}

func onceCallback(callback func()) func() {
	if callback == nil {
		return nil
	}
	var once sync.Once
	return func() { once.Do(callback) }
}

func notificationSpec(eventType string, value settings.Settings) (string, bool) {
	switch eventType {
	case eventbus.FileSent:
		return "文件下载完成", value.NotificationSound && value.SendSound
	case eventbus.FileReceived:
		return "文件接收完成", value.NotificationSound && value.ReceiveSound
	case eventbus.FileReceiveRequested:
		return "有文件等待接收确认", false
	default:
		return "", false
	}
}
