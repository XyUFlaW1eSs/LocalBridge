//go:build windows

package desktop

import (
	"errors"
	"log/slog"
	"os"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

const (
	gwlpWndProc = ^uintptr(3) // -4
	wmClose     = 0x0010
	wmSetIcon   = 0x0080
	iconSmall   = 0
	iconBig     = 1
	swHide      = 0
	swShow      = 5
	swRestore   = 9
)

var (
	user32DLL             = windows.NewLazySystemDLL("user32.dll")
	kernel32DLL           = windows.NewLazySystemDLL("kernel32.dll")
	procSetWindowLongPtrW = user32DLL.NewProc("SetWindowLongPtrW")
	procCallWindowProcW   = user32DLL.NewProc("CallWindowProcW")
	procShowWindow        = user32DLL.NewProc("ShowWindow")
	procIsIconic          = user32DLL.NewProc("IsIconic")
	procSetForegroundWin  = user32DLL.NewProc("SetForegroundWindow")
	procLoadImageW        = user32DLL.NewProc("LoadImageW")
	procSendMessageW      = user32DLL.NewProc("SendMessageW")
	procGetSystemMetrics  = user32DLL.NewProc("GetSystemMetrics")
	procGetModuleHandleW  = kernel32DLL.NewProc("GetModuleHandleW")
)

type Options struct {
	Title          string
	DataDirName    string
	MinimizeToTray func() bool
	OnClosed       func()
	Logger         *slog.Logger
}

// Host manages a native Windows WebView2 desktop window on a dedicated locked OS thread.
type Host struct {
	opts         Options
	logger       *slog.Logger
	mu           sync.Mutex
	callbackOnce sync.Once
	callback     uintptr
	view         webview2.WebView
	hwnd         uintptr
	originalWnd  uintptr
	starting     bool
	stopping     bool
	url          string
	done         chan struct{}
}

func NewHost(opts Options) *Host {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	if opts.Title == "" {
		opts.Title = "ProcBridge"
	}
	return &Host{
		opts:   opts,
		logger: logger,
	}
}

func (h *Host) Open(targetURL string) error {
	h.mu.Lock()
	if h.stopping {
		h.mu.Unlock()
		return errors.New("desktop host is stopping")
	}
	if targetURL != "" {
		h.url = targetURL
	} else {
		targetURL = h.url
	}
	if h.view != nil {
		view := h.view
		hwnd := h.hwnd
		h.mu.Unlock()
		view.Dispatch(func() {
			h.mu.Lock()
			alive := !h.stopping && h.view == view && h.hwnd == hwnd
			h.mu.Unlock()
			if !alive {
				return
			}
			r, _, _ := procIsIconic.Call(hwnd)
			if r != 0 {
				_, _, _ = procShowWindow.Call(hwnd, swRestore)
			} else {
				_, _, _ = procShowWindow.Call(hwnd, swShow)
			}
			_, _, _ = procSetForegroundWin.Call(hwnd)
		})
		return nil
	}
	if h.starting {
		h.mu.Unlock()
		return nil
	}
	h.starting = true
	h.done = make(chan struct{})
	ready := make(chan error, 1)
	h.mu.Unlock()

	go h.run(ready)
	return <-ready
}

func (h *Host) Close() {
	h.mu.Lock()
	h.stopping = true
	view := h.view
	done := h.done
	h.mu.Unlock()
	if view != nil {
		view.Dispatch(func() { view.Destroy() })
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
}

func isElevated() bool {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
		return false
	}
	defer token.Close()
	return token.IsElevated()
}

func (h *Host) createWebViewWithRetry() webview2.WebView {
	primaryPath := ResolveWebViewDataPath(
		os.Getenv("LOCALAPPDATA"),
		os.Getenv("APPDATA"),
		os.TempDir(),
		h.opts.DataDirName,
		isElevated(),
	)
	attempts := []struct {
		path  string
		delay time.Duration
	}{
		{path: primaryPath, delay: 0},
		{path: primaryPath, delay: 250 * time.Millisecond},
		{path: SessionWebViewDataPath(primaryPath, os.Getpid()), delay: 150 * time.Millisecond},
	}

	for i, att := range attempts {
		if att.delay > 0 {
			time.Sleep(att.delay)
		}
		h.mu.Lock()
		stopping := h.stopping
		h.mu.Unlock()
		if stopping {
			return nil
		}
		_ = os.MkdirAll(att.path, 0o700)
		view := webview2.NewWithOptions(webview2.WebViewOptions{
			Debug:     false,
			AutoFocus: true,
			DataPath:  att.path,
			WindowOptions: webview2.WindowOptions{
				Title:  h.opts.Title,
				Width:  1120,
				Height: 760,
				Center: true,
			},
		})
		if view != nil {
			if i > 0 {
				h.logger.Info("ProcBridge WebView2 initialized on retry", "attempt", i+1)
			}
			return view
		}
	}
	return nil
}

func (h *Host) run(ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	view := h.createWebViewWithRetry()
	if view == nil {
		h.mu.Lock()
		h.starting = false
		done := h.done
		h.mu.Unlock()
		if done != nil {
			close(done)
		}
		ready <- errors.New("WebView2 runtime is unavailable or user data folder is locked")
		return
	}

	hwnd := uintptr(view.Window())
	applyWindowIcon(hwnd)
	h.callbackOnce.Do(func() {
		h.callback = syscall.NewCallback(h.wndProc)
	})
	orig, _, _ := procSetWindowLongPtrW.Call(hwnd, gwlpWndProc, h.callback)

	h.mu.Lock()
	h.view = view
	h.hwnd = hwnd
	h.originalWnd = orig
	targetURL := h.url
	stopping := h.stopping
	h.mu.Unlock()

	view.SetSize(820, 560, webview2.HintMin)
	if stopping {
		view.Destroy()
	} else {
		_, _, _ = procShowWindow.Call(hwnd, swShow)
		_, _, _ = procSetForegroundWin.Call(hwnd)
		view.Navigate(targetURL)
	}
	ready <- nil
	view.Run()

	h.mu.Lock()
	wasStopping := h.stopping
	h.view = nil
	h.hwnd = 0
	h.originalWnd = 0
	h.starting = false
	done := h.done
	h.mu.Unlock()
	if done != nil {
		close(done)
	}
	if !wasStopping && h.opts.OnClosed != nil {
		h.opts.OnClosed()
	}
}

func (h *Host) wndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	if msg == wmClose {
		h.mu.Lock()
		stopping := h.stopping
		h.mu.Unlock()
		if !stopping && h.opts.MinimizeToTray != nil && h.opts.MinimizeToTray() {
			_, _, _ = procShowWindow.Call(hwnd, swHide)
			return 0
		}
	}
	h.mu.Lock()
	orig := h.originalWnd
	h.mu.Unlock()
	if orig != 0 {
		ret, _, _ := procCallWindowProcW.Call(orig, hwnd, uintptr(msg), wParam, lParam)
		return ret
	}
	// Keep unsafe imported if needed on 32/64-bit
	_ = unsafe.Sizeof(hwnd)
	return 0
}

func applyWindowIcon(hwnd uintptr) {
	const (
		imageIcon  = 1
		smCxIcon   = 11
		smCyIcon   = 12
		smCxSmIcon = 49
		smCySmIcon = 50
		lrShared   = 0x00008000
	)
	hInst, _, _ := procGetModuleHandleW.Call(0)
	if hInst == 0 || hwnd == 0 {
		return
	}
	cxSm, _, _ := procGetSystemMetrics.Call(smCxSmIcon)
	cySm, _, _ := procGetSystemMetrics.Call(smCySmIcon)
	if hSm, _, _ := procLoadImageW.Call(hInst, 1, imageIcon, cxSm, cySm, lrShared); hSm != 0 {
		_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, iconSmall, hSm)
	}
	cxBig, _, _ := procGetSystemMetrics.Call(smCxIcon)
	cyBig, _, _ := procGetSystemMetrics.Call(smCyIcon)
	if hBig, _, _ := procLoadImageW.Call(hInst, 1, imageIcon, cxBig, cyBig, lrShared); hBig != 0 {
		_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, iconBig, hBig)
	}
}
