package native

import (
	"sync"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/eventbus"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/modules/settings"
)

const defaultTrayReleaseDelay = 60 * time.Second

type trayWindowState int

const (
	trayWindowReleased trayWindowState = iota
	trayWindowVisible
	trayWindowHidden
)

type trayTimer interface {
	Stop() bool
}

type windowBounds struct {
	Left      int32
	Top       int32
	Right     int32
	Bottom    int32
	Maximized bool
	Valid     bool
}

func (b windowBounds) width() int32  { return b.Right - b.Left }
func (b windowBounds) height() int32 { return b.Bottom - b.Top }

func (b windowBounds) hasValidSize() bool {
	return b.Valid && b.width() > 0 && b.height() > 0
}

func shouldInvokeOnClosed(stopping, releasing bool) bool {
	return !stopping && !releasing
}

// trayMemoryManager coordinates WebView2 retention and release when the main
// window is hidden to the system tray.
type trayMemoryManager struct {
	mu            sync.Mutex
	mode          string
	state         trayWindowState
	delay         time.Duration
	scheduleTimer func(time.Duration, func()) trayTimer
	onRelease     func()
	timer         trayTimer
	generation    uint64
	stopped       bool
}

func newTrayMemoryManager(
	mode string,
	delay time.Duration,
	scheduleTimer func(time.Duration, func()) trayTimer,
	onRelease func(),
) *trayMemoryManager {
	normalized, err := settings.NormalizeTrayMemoryMode(mode)
	if err != nil {
		normalized = settings.TrayMemoryModeDelayedRelease
	}
	if delay <= 0 {
		delay = defaultTrayReleaseDelay
	}
	if scheduleTimer == nil {
		scheduleTimer = func(d time.Duration, fn func()) trayTimer {
			return time.AfterFunc(d, fn)
		}
	}
	return &trayMemoryManager{
		mode:          normalized,
		state:         trayWindowReleased,
		delay:         delay,
		scheduleTimer: scheduleTimer,
		onRelease:     onRelease,
	}
}

func (m *trayMemoryManager) Mode() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.mode
}

func (m *trayMemoryManager) State() trayWindowState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

func (m *trayMemoryManager) OnShow() {
	m.mu.Lock()
	m.generation++
	m.stopTimerLocked()
	m.state = trayWindowVisible
	m.mu.Unlock()
}

func (m *trayMemoryManager) OnHide() {
	m.mu.Lock()
	if m.stopped || m.state == trayWindowReleased {
		m.mu.Unlock()
		return
	}
	m.generation++
	m.stopTimerLocked()
	m.state = trayWindowHidden
	releaseNow := m.applyHiddenPolicyLocked()
	onRelease := m.onRelease
	m.mu.Unlock()
	if releaseNow && onRelease != nil {
		onRelease()
	}
}

func (m *trayMemoryManager) OnReleased() {
	m.mu.Lock()
	m.generation++
	m.stopTimerLocked()
	m.state = trayWindowReleased
	m.mu.Unlock()
}

func (m *trayMemoryManager) SetMode(mode string) {
	normalized, err := settings.NormalizeTrayMemoryMode(mode)
	if err != nil {
		normalized = settings.TrayMemoryModeDelayedRelease
	}
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return
	}
	prevMode := m.mode
	m.mode = normalized
	if m.state != trayWindowHidden || normalized == prevMode {
		m.mu.Unlock()
		return
	}
	m.generation++
	m.stopTimerLocked()
	releaseNow := m.applyHiddenPolicyLocked()
	onRelease := m.onRelease
	m.mu.Unlock()
	if releaseNow && onRelease != nil {
		onRelease()
	}
}

func (m *trayMemoryManager) Stop() {
	m.mu.Lock()
	m.stopped = true
	m.generation++
	m.stopTimerLocked()
	m.mu.Unlock()
}

func (m *trayMemoryManager) stopTimerLocked() {
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
}

func (m *trayMemoryManager) applyHiddenPolicyLocked() bool {
	switch m.mode {
	case settings.TrayMemoryModeHide:
		return false
	case settings.TrayMemoryModeImmediateRelease:
		m.state = trayWindowReleased
		return true
	case settings.TrayMemoryModeDelayedRelease:
		gen := m.generation
		m.timer = m.scheduleTimer(m.delay, func() {
			m.fireDelayedRelease(gen)
		})
		return false
	default:
		return false
	}
}

func (m *trayMemoryManager) fireDelayedRelease(gen uint64) {
	m.mu.Lock()
	if m.stopped || m.generation != gen || m.state != trayWindowHidden || m.mode != settings.TrayMemoryModeDelayedRelease {
		m.mu.Unlock()
		return
	}
	m.timer = nil
	m.state = trayWindowReleased
	onRelease := m.onRelease
	m.mu.Unlock()
	if onRelease != nil {
		onRelease()
	}
}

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
