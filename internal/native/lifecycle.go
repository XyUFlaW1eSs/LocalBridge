package native

import "sync"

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
