package native

import (
	"sync"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/eventbus"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/modules/settings"
)

const (
	trayCommandOpenShare    uint32 = 41001
	trayCommandOpenReceive  uint32 = 41002
	trayCommandOpenSettings uint32 = 41003
	trayCommandExit         uint32 = 41004
)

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
