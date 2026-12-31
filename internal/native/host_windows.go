//go:build windows

package native

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/brand"
	webview2 "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

const (
	gwlpWndProc = ^uintptr(3) // -4 represented as uintptr

	swHide     = 0
	swShow     = 5
	swMinimize = 6
	swMaximize = 3
	swRestore  = 9

	wmSize          = 0x0005
	wmNCCalcSize    = 0x0083
	wmNCHitTest     = 0x0084
	wmNCLButtonDown = 0x00A1

	swpNoSize       = 0x0001
	swpNoMove       = 0x0002
	swpNoZOrder     = 0x0004
	swpNoActivate   = 0x0010
	swpFrameChanged = 0x0020

	smSwapButton     = 23
	smCxSizeFrame    = 32
	smCySizeFrame    = 33
	smCxPaddedBorder = 92

	dwmwaWindowCornerPreference = 33
	dwmwcpRound                 = 2

	minWindowWidth  = 800
	minWindowHeight = 560
)

const desktopBridgeInitScript = `(() => {
  window.__LOCALBRIDGE_DESKTOP__ = true;
  if (!window.__LOCALBRIDGE_WINDOW_STATE__) {
    window.__LOCALBRIDGE_WINDOW_STATE__ = { maximized: false };
  }
})();`

type rect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type ncCalcSizeParams struct {
	rgrc  [3]rect
	lppos uintptr
}

type dwmMargins struct {
	Left   int32
	Right  int32
	Top    int32
	Bottom int32
}

type windowPlacement struct {
	Length           uint32
	Flags            uint32
	ShowCmd          uint32
	PtMinPosition    point
	PtMaxPosition    point
	RcNormalPosition rect
}

var (
	dwmapi                           = windows.NewLazySystemDLL("dwmapi.dll")
	procSetWindowLongPtrW            = user32.NewProc("SetWindowLongPtrW")
	procSetWindowLongW               = user32.NewProc("SetWindowLongW")
	procCallWindowProcW              = user32.NewProc("CallWindowProcW")
	procShowWindow                   = user32.NewProc("ShowWindow")
	procSetWindowPos                 = user32.NewProc("SetWindowPos")
	procGetWindowRect                = user32.NewProc("GetWindowRect")
	procGetWindowPlacement           = user32.NewProc("GetWindowPlacement")
	procIsZoomed                     = user32.NewProc("IsZoomed")
	procIsIconic                     = user32.NewProc("IsIconic")
	procReleaseCapture               = user32.NewProc("ReleaseCapture")
	procGetAsyncKeyState             = user32.NewProc("GetAsyncKeyState")
	procGetDpiForWindow              = user32.NewProc("GetDpiForWindow")
	procGetSystemMetricsForDpi       = user32.NewProc("GetSystemMetricsForDpi")
	procDwmSetWindowAttribute        = dwmapi.NewProc("DwmSetWindowAttribute")
	procDwmExtendFrameIntoClientArea = dwmapi.NewProc("DwmExtendFrameIntoClientArea")
)

// windowsHost owns the WebView2 window and keeps every WebView call on its
// dedicated locked OS thread. The service and tray remain independent of the
// window lifecycle.
type windowsHost struct {
	logger        *slog.Logger
	settings      func() bool
	trayMemory    *trayMemoryManager
	onClosed      func()
	mu            sync.Mutex
	callbackOnce  sync.Once
	view          webview2.WebView
	hwnd          uintptr
	originalWnd   uintptr
	callback      uintptr
	url           string
	starting      bool
	stopping      bool
	releasing     bool
	lastMaximized bool
	savedBounds   windowBounds
	done          chan struct{}
}

func newWindowsHost(logger *slog.Logger, minimizeToTray func() bool, trayMemory *trayMemoryManager, onClosed func()) *windowsHost {
	return &windowsHost{logger: logger, settings: minimizeToTray, trayMemory: trayMemory, onClosed: onClosed}
}

func (h *windowsHost) Open(url string) error {
	for {
		h.mu.Lock()
		if h.stopping {
			h.mu.Unlock()
			return errors.New("WebView2 host is stopping")
		}
		if url != "" {
			h.url = url
		} else {
			url = h.url
		}
		if h.releasing {
			done := h.done
			h.mu.Unlock()
			if done != nil {
				<-done
			}
			continue
		}
		if h.view != nil {
			view := h.view
			hwnd := h.hwnd
			h.mu.Unlock()
			if h.trayMemory != nil {
				h.trayMemory.OnShow()
			}
			view.Dispatch(func() {
				h.mu.Lock()
				alive := !h.stopping && !h.releasing && h.view == view && h.hwnd == hwnd
				h.mu.Unlock()
				if !alive {
					return
				}
				view.Navigate(url)
				if isWindowMinimized(hwnd) {
					_, _, _ = procShowWindow.Call(hwnd, swRestore)
				} else {
					_, _, _ = procShowWindow.Call(hwnd, swShow)
				}
				_, _, _ = procSetForegroundWindow.Call(hwnd)
				h.syncWindowState(view, isWindowMaximized(hwnd))
			})
			return nil
		}
		if h.starting {
			h.mu.Unlock()
			if h.trayMemory != nil {
				h.trayMemory.OnShow()
			}
			return nil
		}
		h.starting = true
		h.stopping = false
		h.done = make(chan struct{})
		ready := make(chan error, 1)
		h.mu.Unlock()
		if h.trayMemory != nil {
			h.trayMemory.OnShow()
		}
		go h.run(ready)
		return <-ready
	}
}

// Release destroys the active WebView2 instance to free memory while keeping
// the service and tray alive; it never invokes onClosed.
func (h *windowsHost) Release() {
	h.mu.Lock()
	if h.stopping || (!h.starting && h.view == nil) {
		h.mu.Unlock()
		return
	}
	h.releasing = true
	view := h.view
	hwnd := h.hwnd
	h.mu.Unlock()
	if view != nil {
		view.Dispatch(func() {
			h.mu.Lock()
			stillTarget := h.view == view && h.hwnd == hwnd
			if stillTarget {
				h.captureWindowStateLocked(hwnd)
			}
			h.mu.Unlock()
			if stillTarget {
				view.Destroy()
			}
		})
	}
}

func (h *windowsHost) RequestStop() {
	h.mu.Lock()
	h.stopping = true
	view := h.view
	h.mu.Unlock()
	if view != nil {
		view.Dispatch(func() { view.Destroy() })
	}
}

func (h *windowsHost) Stop(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	h.RequestStop()
	h.mu.Lock()
	done := h.done
	starting := h.starting
	h.mu.Unlock()
	if !starting || done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func isCurrentProcessElevated() bool {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
		return false
	}
	defer token.Close()
	return token.IsElevated()
}

func (h *windowsHost) createWebViewWithRetry() webview2.WebView {
	primaryPath := resolveWebViewDataPath(
		os.Getenv("LOCALAPPDATA"),
		os.Getenv("APPDATA"),
		os.TempDir(),
		isCurrentProcessElevated(),
	)
	attempts := []struct {
		path  string
		delay time.Duration
	}{
		{path: primaryPath, delay: 0},
		{path: primaryPath, delay: 250 * time.Millisecond},
		{path: sessionWebViewDataPath(primaryPath, os.Getpid()), delay: 150 * time.Millisecond},
	}

	for i, att := range attempts {
		if att.delay > 0 {
			time.Sleep(att.delay)
		}
		h.mu.Lock()
		aborted := h.stopping || h.releasing
		h.mu.Unlock()
		if aborted {
			return nil
		}
		if err := os.MkdirAll(att.path, 0o700); err != nil && h.logger != nil {
			h.logger.Warn("prepare WebView2 data dir failed", "attempt", i+1, "error", err)
		}
		view := webview2.NewWithOptions(webview2.WebViewOptions{
			Debug:     false,
			AutoFocus: true,
			DataPath:  att.path,
			WindowOptions: webview2.WindowOptions{
				Title:  brand.Current().AppName,
				Width:  1320,
				Height: 840,
				IconId: appIconResourceID,
				Center: true,
			},
		})
		if view != nil {
			if i > 0 && h.logger != nil {
				h.logger.Info("WebView2 initialized on retry", "attempt", i+1)
			}
			return view
		}
	}
	return nil
}

func (h *windowsHost) run(ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	view := h.createWebViewWithRetry()
	if view == nil {
		if h.trayMemory != nil {
			h.trayMemory.OnReleased()
		}
		h.finishStart(errors.New("WebView2 runtime is unavailable or user data folder is locked"), ready)
		return
	}
	hwnd := uintptr(view.Window())
	h.callbackOnce.Do(func() {
		h.callback = windows.NewCallback(h.windowProc)
	})
	callback := h.callback
	original, callErr := setWindowLongPtr(hwnd, gwlpWndProc, callback)
	if original == 0 {
		view.Destroy()
		view.Run()
		if h.trayMemory != nil {
			h.trayMemory.OnReleased()
		}
		err := errors.New("subclass WebView2 window failed")
		if callErr != syscall.Errno(0) {
			err = callErr
		}
		h.finishStart(err, ready)
		return
	}

	h.mu.Lock()
	h.view = view
	h.hwnd = hwnd
	h.originalWnd = original
	savedBounds := h.savedBounds
	url := h.url
	stopping := h.stopping
	releasing := h.releasing
	h.mu.Unlock()

	view.SetSize(minWindowWidth, minWindowHeight, webview2.HintMin)
	applyWindowIcons(hwnd)
	applyFramelessDWM(hwnd)
	h.bindDesktopBridge(view, hwnd)

	if stopping || releasing {
		view.Destroy()
	} else {
		if savedBounds.hasValidSize() {
			_, _, _ = procSetWindowPos.Call(
				hwnd,
				0,
				uintptr(savedBounds.Left),
				uintptr(savedBounds.Top),
				uintptr(savedBounds.width()),
				uintptr(savedBounds.height()),
				swpNoZOrder|swpNoActivate,
			)
		}
		if savedBounds.Maximized {
			_, _, _ = procShowWindow.Call(hwnd, swMaximize)
		} else {
			_, _, _ = procShowWindow.Call(hwnd, swShow)
		}
		_, _, _ = procSetForegroundWindow.Call(hwnd)
		maximized := isWindowMaximized(hwnd)
		h.mu.Lock()
		h.lastMaximized = maximized
		h.mu.Unlock()
		h.syncWindowState(view, maximized)
		view.Navigate(url)
	}
	ready <- nil
	view.Run()

	h.mu.Lock()
	wasStopping := h.stopping
	wasReleasing := h.releasing
	h.releasing = false
	h.view = nil
	h.hwnd = 0
	h.originalWnd = 0
	h.lastMaximized = false
	h.starting = false
	done := h.done
	h.mu.Unlock()
	if done != nil {
		close(done)
	}
	if !wasReleasing && h.trayMemory != nil {
		h.trayMemory.OnReleased()
	}
	if shouldInvokeOnClosed(wasStopping, wasReleasing) && h.onClosed != nil {
		h.onClosed()
	}
}

func (h *windowsHost) bindDesktopBridge(view webview2.WebView, hwnd uintptr) {
	view.Init(desktopBridgeInitScript)

	_ = view.Bind("__localbridgeWindowMinimize", func() {
		view.Dispatch(func() {
			_, _, _ = procShowWindow.Call(hwnd, swMinimize)
		})
	})

	_ = view.Bind("__localbridgeWindowToggleMaximize", func() bool {
		wasMaximized := isWindowMaximized(hwnd)
		nextMaximized := !wasMaximized
		view.Dispatch(func() {
			if wasMaximized {
				_, _, _ = procShowWindow.Call(hwnd, swRestore)
			} else {
				_, _, _ = procShowWindow.Call(hwnd, swMaximize)
			}
		})
		return nextMaximized
	})

	_ = view.Bind("__localbridgeWindowClose", func() {
		_, _, _ = procPostMessageW.Call(hwnd, wmClose, 0, 0)
	})

	_ = view.Bind("__localbridgeWindowIsMaximized", func() bool {
		return isWindowMaximized(hwnd)
	})

	_ = view.Bind("__localbridgeWindowStartDrag", func() {
		view.Dispatch(func() {
			if !isPrimaryMouseButtonDown() {
				return
			}
			_, _, _ = procReleaseCapture.Call()
			_, _, _ = procSendMessageW.Call(hwnd, wmNCLButtonDown, htCaption, cursorScreenLParam())
		})
	})

	_ = view.Bind("__localbridgeWindowStartResize", func(edge string) {
		ht, ok := windowResizeHitTest(edge)
		if !ok {
			return
		}
		view.Dispatch(func() {
			if !isPrimaryMouseButtonDown() || isWindowMaximized(hwnd) {
				return
			}
			_, _, _ = procReleaseCapture.Call()
			_, _, _ = procSendMessageW.Call(hwnd, wmNCLButtonDown, ht, cursorScreenLParam())
		})
	})
}

func (h *windowsHost) syncWindowState(view webview2.WebView, maximized bool) {
	if view == nil {
		return
	}
	flag := "false"
	if maximized {
		flag = "true"
	}
	view.Eval(`(() => { window.__LOCALBRIDGE_WINDOW_STATE__ = { maximized: ` + flag + ` }; window.dispatchEvent(new CustomEvent('localbridge:window-state', { detail: { maximized: ` + flag + ` } })); })();`)
}

func (h *windowsHost) captureWindowState(hwnd uintptr) {
	h.mu.Lock()
	h.captureWindowStateLocked(hwnd)
	h.mu.Unlock()
}

func (h *windowsHost) captureWindowStateLocked(hwnd uintptr) {
	if hwnd == 0 || isWindowMinimized(hwnd) {
		return
	}
	wp := windowPlacement{Length: uint32(unsafe.Sizeof(windowPlacement{}))}
	if ok, _, _ := procGetWindowPlacement.Call(hwnd, uintptr(unsafe.Pointer(&wp))); ok == 0 {
		return
	}
	bounds := windowBounds{
		Left:      wp.RcNormalPosition.Left,
		Top:       wp.RcNormalPosition.Top,
		Right:     wp.RcNormalPosition.Right,
		Bottom:    wp.RcNormalPosition.Bottom,
		Maximized: isWindowMaximized(hwnd),
		Valid:     true,
	}
	if bounds.hasValidSize() {
		h.savedBounds = bounds
	}
}

func (h *windowsHost) finishStart(err error, ready chan<- error) {
	h.mu.Lock()
	h.starting = false
	h.releasing = false
	done := h.done
	h.mu.Unlock()
	if done != nil {
		close(done)
	}
	ready <- err
}

func (h *windowsHost) windowProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	h.mu.Lock()
	original := h.originalWnd
	stopping := h.stopping
	releasing := h.releasing
	view := h.view
	h.mu.Unlock()

	switch uint32(msg) {
	case wmClose:
		if !stopping && !releasing {
			minimizeToTray := h.settings != nil && h.settings()
			if handleWindowClose(minimizeToTray, func() {
				h.captureWindowState(hwnd)
				_, _, _ = procShowWindow.Call(hwnd, swHide)
				if h.trayMemory != nil {
					h.trayMemory.OnHide()
				}
			}, nil) {
				return 0
			}
		}

	case wmNCCalcSize:
		if wparam != 0 && lparam != 0 {
			params := ncCalcSizeParamsFromLParam(lparam)
			origTop := params.rgrc[0].Top
			origBottom := params.rgrc[0].Bottom
			if original != 0 {
				_, _, _ = procCallWindowProcW.Call(original, hwnd, msg, wparam, lparam)
			} else {
				_ = callDefWindowProc(hwnd, msg, wparam, lparam)
			}
			frameY := origBottom - params.rgrc[0].Bottom
			if frameY <= 0 {
				frameY = windowFrameY(hwnd)
			}
			params.rgrc[0].Top = framelessCalcClientTop(origTop, frameY, isWindowMaximized(hwnd))
			return 0
		}

	case wmNCHitTest:
		var hit uintptr
		if original != 0 {
			hit, _, _ = procCallWindowProcW.Call(original, hwnd, msg, wparam, lparam)
		} else {
			hit = callDefWindowProc(hwnd, msg, wparam, lparam)
		}
		if hit == htClient && !isWindowMaximized(hwnd) {
			var r rect
			if ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r))); ok != 0 {
				x := int32(int16(lparam & 0xffff))
				y := int32(int16((lparam >> 16) & 0xffff))
				return framelessHitTest(x, y, r.Left, r.Top, r.Right, r.Bottom, windowFrameX(hwnd), windowFrameY(hwnd), false)
			}
		}
		return hit

	case wmSize:
		var result uintptr
		if original != 0 {
			result, _, _ = procCallWindowProcW.Call(original, hwnd, msg, wparam, lparam)
		} else {
			result = callDefWindowProc(hwnd, msg, wparam, lparam)
		}
		maximized := isWindowMaximized(hwnd)
		h.mu.Lock()
		changed := maximized != h.lastMaximized
		if changed {
			h.lastMaximized = maximized
		}
		activeView := h.view
		isStopping := h.stopping
		h.mu.Unlock()
		if changed && !isStopping && activeView != nil && activeView == view {
			activeView.Dispatch(func() {
				h.mu.Lock()
				stillActive := !h.stopping && h.view == activeView
				h.mu.Unlock()
				if stillActive {
					h.syncWindowState(activeView, maximized)
				}
			})
		}
		return result
	}

	if original == 0 {
		return callDefWindowProc(hwnd, msg, wparam, lparam)
	}
	result, _, _ := procCallWindowProcW.Call(original, hwnd, msg, wparam, lparam)
	return result
}

// applyFramelessDWM preserves Windows 11 rounded corners and native DWM drop
// shadow after WM_NCCALCSIZE removes the standard caption bar, then triggers
// SWP_FRAMECHANGED so the new client bounds take effect immediately.
func applyFramelessDWM(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	if procDwmSetWindowAttribute.Find() == nil {
		preference := uint32(dwmwcpRound)
		_, _, _ = procDwmSetWindowAttribute.Call(hwnd, dwmwaWindowCornerPreference, uintptr(unsafe.Pointer(&preference)), unsafe.Sizeof(preference))
	}
	if procDwmExtendFrameIntoClientArea.Find() == nil {
		margins := dwmMargins{Top: 1}
		_, _, _ = procDwmExtendFrameIntoClientArea.Call(hwnd, uintptr(unsafe.Pointer(&margins)))
	}
	_, _, _ = procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoZOrder|swpNoActivate|swpFrameChanged)
}

func isWindowMaximized(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	zoomed, _, _ := procIsZoomed.Call(hwnd)
	return zoomed != 0
}

func isWindowMinimized(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	iconic, _, _ := procIsIconic.Call(hwnd)
	return iconic != 0
}

// setWindowLongPtr calls SetWindowLongPtrW on 64-bit Windows and falls back to
// SetWindowLongW on 32-bit (windows/386), where user32.dll does not export
// SetWindowLongPtrW.
func setWindowLongPtr(hwnd, index, value uintptr) (uintptr, error) {
	if procSetWindowLongPtrW.Find() == nil {
		prev, _, err := procSetWindowLongPtrW.Call(hwnd, index, value)
		return prev, err
	}
	prev, _, err := procSetWindowLongW.Call(hwnd, index, value)
	return prev, err
}

func isPrimaryMouseButtonDown() bool {
	swapped, _, _ := procGetSystemMetrics.Call(smSwapButton)
	state, _, _ := procGetAsyncKeyState.Call(primaryMouseButtonVK(swapped != 0))
	return (uint16(state) & 0x8000) != 0
}

func cursorScreenLParam() uintptr {
	var pt point
	if ok, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); ok == 0 {
		return 0
	}
	return packScreenPoints(pt.X, pt.Y)
}

func windowMetricForDPI(hwnd uintptr, metric uintptr) int32 {
	if procGetDpiForWindow.Find() == nil && procGetSystemMetricsForDpi.Find() == nil {
		dpi, _, _ := procGetDpiForWindow.Call(hwnd)
		if dpi == 0 {
			dpi = 96
		}
		val, _, _ := procGetSystemMetricsForDpi.Call(metric, dpi)
		return int32(val)
	}
	val, _, _ := procGetSystemMetrics.Call(metric)
	return int32(val)
}

func windowFrameX(hwnd uintptr) int32 {
	return windowMetricForDPI(hwnd, smCxSizeFrame) + windowMetricForDPI(hwnd, smCxPaddedBorder)
}

func windowFrameY(hwnd uintptr) int32 {
	return windowMetricForDPI(hwnd, smCySizeFrame) + windowMetricForDPI(hwnd, smCxPaddedBorder)
}

// ncCalcSizeParamsFromLParam converts the OS-owned LPARAM pointer supplied to
// WM_NCCALCSIZE without tripping go vet's unsafeptr check. The pointee lives in
// Win32 native memory for the duration of the message dispatch, never on the Go
// heap.
func ncCalcSizeParamsFromLParam(lparam uintptr) *ncCalcSizeParams {
	return *(**ncCalcSizeParams)(unsafe.Pointer(&lparam))
}
