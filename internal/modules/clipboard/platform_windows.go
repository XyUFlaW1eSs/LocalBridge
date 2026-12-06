//go:build windows

package clipboard

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	cfUnicodeText = 13
	gmemeMoveable = 0x0002

	hwndMessage       = ^uintptr(2) // HWND_MESSAGE = (HWND)-3
	wmDestroy         = 0x0002
	wmClose           = 0x0010
	wmClipboardUpdate = 0x031D

	defaultWatchPollInterval = 300 * time.Millisecond
)

type point struct{ X, Y int32 }

type wndClassEx struct {
	CbSize     uint32
	Style      uint32
	WndProc    uintptr
	CbClsExtra int32
	CbWndExtra int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSmall  uintptr
}

type windowMessage struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

var (
	user32                            = windows.NewLazySystemDLL("user32.dll")
	kernel32                          = windows.NewLazySystemDLL("kernel32.dll")
	procOpenClipboard                 = user32.NewProc("OpenClipboard")
	procCloseClipboard                = user32.NewProc("CloseClipboard")
	procEmptyClipboard                = user32.NewProc("EmptyClipboard")
	procGetClipboardData              = user32.NewProc("GetClipboardData")
	procSetClipboardData              = user32.NewProc("SetClipboardData")
	procIsClipboardFormat             = user32.NewProc("IsClipboardFormatAvailable")
	procGetSequence                   = user32.NewProc("GetClipboardSequenceNumber")
	procRegisterClassExW              = user32.NewProc("RegisterClassExW")
	procCreateWindowExW               = user32.NewProc("CreateWindowExW")
	procDestroyWindow                 = user32.NewProc("DestroyWindow")
	procDefWindowProcW                = user32.NewProc("DefWindowProcW")
	procGetMessageW                   = user32.NewProc("GetMessageW")
	procTranslateMessage              = user32.NewProc("TranslateMessage")
	procDispatchMessageW              = user32.NewProc("DispatchMessageW")
	procPostMessageW                  = user32.NewProc("PostMessageW")
	procPostQuitMessage               = user32.NewProc("PostQuitMessage")
	procAddClipboardFormatListener    = user32.NewProc("AddClipboardFormatListener")
	procRemoveClipboardFormatListener = user32.NewProc("RemoveClipboardFormatListener")
	procGlobalAlloc                   = kernel32.NewProc("GlobalAlloc")
	procGlobalLock                    = kernel32.NewProc("GlobalLock")
	procGlobalUnlock                  = kernel32.NewProc("GlobalUnlock")
	procGlobalFree                    = kernel32.NewProc("GlobalFree")
	procGetModuleHandleW              = kernel32.NewProc("GetModuleHandleW")
)

var (
	clipboardWndProcOnce sync.Once
	clipboardWndProcPtr  uintptr
	clipboardWatchers    sync.Map
)

type clipboardWindowState struct {
	hwnd            uintptr
	onUpdate        func()
	mu              sync.Mutex
	closed          bool
	listenerRemoved bool
	destroyed       bool
}

func (s *clipboardWindowState) markClosed() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
}

func (s *clipboardWindowState) removeListener() {
	s.mu.Lock()
	if s.listenerRemoved {
		s.mu.Unlock()
		return
	}
	s.listenerRemoved = true
	s.mu.Unlock()
	_, _, _ = procRemoveClipboardFormatListener.Call(s.hwnd)
}

func (s *clipboardWindowState) destroy() {
	s.mu.Lock()
	if s.destroyed {
		s.mu.Unlock()
		return
	}
	s.destroyed = true
	s.mu.Unlock()
	_, _, _ = procDestroyWindow.Call(s.hwnd)
}

func (s *clipboardWindowState) markDestroyed() {
	s.mu.Lock()
	s.destroyed = true
	s.mu.Unlock()
}

func getClipboardWndProc() uintptr {
	clipboardWndProcOnce.Do(func() {
		clipboardWndProcPtr = windows.NewCallback(clipboardWndProc)
	})
	return clipboardWndProcPtr
}

func clipboardWndProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	switch uint32(msg) {
	case wmClipboardUpdate:
		if raw, ok := clipboardWatchers.Load(hwnd); ok {
			state := raw.(*clipboardWindowState)
			if state.onUpdate != nil {
				state.onUpdate()
			}
		}
		return 0
	case wmClose:
		if raw, ok := clipboardWatchers.Load(hwnd); ok {
			state := raw.(*clipboardWindowState)
			state.markClosed()
			state.removeListener()
			state.destroy()
		} else {
			_, _, _ = procDestroyWindow.Call(hwnd)
		}
		return 0
	case wmDestroy:
		if raw, ok := clipboardWatchers.Load(hwnd); ok {
			state := raw.(*clipboardWindowState)
			state.markClosed()
			state.removeListener()
			state.markDestroyed()
		}
		clipboardWatchers.Delete(hwnd)
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, msg, wparam, lparam)
	return ret
}

func getClipboardSequenceNumber() uintptr {
	sequence, _, _ := procGetSequence.Call()
	return sequence
}

func runWindowsClipboardEventLoop(ctx context.Context, onClipboardUpdate func()) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	className, err := windows.UTF16PtrFromString("LocalBridgeClipboardWatcher")
	if err != nil {
		return err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	instance, _, _ := procGetModuleHandleW.Call(0)
	wc := wndClassEx{
		CbSize:    uint32(unsafe.Sizeof(wndClassEx{})),
		WndProc:   getClipboardWndProc(),
		Instance:  instance,
		ClassName: className,
	}
	atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 && callErr != windows.ERROR_CLASS_ALREADY_EXISTS {
		return fmt.Errorf("RegisterClassExW: %w", callErr)
	}

	hwnd, _, callErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(className)),
		0,
		0, 0, 0, 0,
		hwndMessage,
		0,
		instance,
		0,
	)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowExW: %w", callErr)
	}

	state := &clipboardWindowState{
		hwnd:     hwnd,
		onUpdate: onClipboardUpdate,
	}
	clipboardWatchers.Store(hwnd, state)

	defer func() {
		state.markClosed()
		state.removeListener()
		clipboardWatchers.Delete(hwnd)
		state.destroy()
	}()

	if ret, _, callErr := procAddClipboardFormatListener.Call(hwnd); ret == 0 {
		if callErr != syscall.Errno(0) {
			return fmt.Errorf("AddClipboardFormatListener: %w", callErr)
		}
		return fmt.Errorf("AddClipboardFormatListener failed")
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	loopDone := make(chan struct{})
	defer close(loopDone)
	go func() {
		select {
		case <-ctx.Done():
			state.mu.Lock()
			closed := state.closed
			if !closed {
				_, _, _ = procPostMessageW.Call(hwnd, wmClose, 0, 0)
			}
			state.mu.Unlock()
		case <-loopDone:
		}
	}()

	var msg windowMessage
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return nil
}

type platformClipboard struct{}

func pointerFromAddress(address uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&address))
}

func (platformClipboard) ReadText() (string, error) {
	if ret, _, _ := procOpenClipboard.Call(0); ret == 0 {
		return "", fmt.Errorf("OpenClipboard failed")
	}
	defer procCloseClipboard.Call()
	if ret, _, _ := procIsClipboardFormat.Call(cfUnicodeText); ret == 0 {
		return "", fmt.Errorf("clipboard has no Unicode text")
	}
	handle, _, _ := procGetClipboardData.Call(cfUnicodeText)
	if handle == 0 {
		return "", fmt.Errorf("GetClipboardData failed")
	}
	ptr, _, _ := procGlobalLock.Call(handle)
	if ptr == 0 {
		return "", fmt.Errorf("GlobalLock failed")
	}
	defer procGlobalUnlock.Call(handle)
	words := unsafe.Slice((*uint16)(pointerFromAddress(ptr)), 1<<20)
	length := 0
	for length < len(words) && words[length] != 0 {
		length++
	}
	return string(utf16.Decode(words[:length])), nil
}

func (platformClipboard) WriteText(value string) error {
	encoded := utf16.Encode([]rune(value + "\x00"))
	size := uintptr(len(encoded) * 2)
	handle, _, _ := procGlobalAlloc.Call(gmemeMoveable, size)
	if handle == 0 {
		return fmt.Errorf("GlobalAlloc failed")
	}
	ptr, _, _ := procGlobalLock.Call(handle)
	if ptr == 0 {
		procGlobalFree.Call(handle)
		return fmt.Errorf("GlobalLock failed")
	}
	copy(unsafe.Slice((*uint16)(pointerFromAddress(ptr)), len(encoded)), encoded)
	procGlobalUnlock.Call(handle)
	if ret, _, _ := procOpenClipboard.Call(0); ret == 0 {
		procGlobalFree.Call(handle)
		return fmt.Errorf("OpenClipboard failed")
	}
	defer procCloseClipboard.Call()
	if ret, _, _ := procEmptyClipboard.Call(); ret == 0 {
		procGlobalFree.Call(handle)
		return fmt.Errorf("EmptyClipboard failed")
	}
	if ret, _, _ := procSetClipboardData.Call(cfUnicodeText, handle); ret == 0 {
		procGlobalFree.Call(handle)
		return fmt.Errorf("SetClipboardData failed")
	}
	return nil
}

func (p platformClipboard) Watch(ctx context.Context, interval time.Duration, onChange func(string), onError func(error)) error {
	return p.watchWithDeps(ctx, interval, onChange, onError, runWindowsClipboardEventLoop, getClipboardSequenceNumber, p.ReadText)
}

func (p platformClipboard) watchWithDeps(
	ctx context.Context,
	interval time.Duration,
	onChange func(string),
	onError func(error),
	eventLoop func(context.Context, func()) error,
	getSeq func() uintptr,
	readText func() (string, error),
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if getSeq == nil {
		getSeq = getClipboardSequenceNumber
	}
	if readText == nil {
		readText = p.ReadText
	}
	var mu sync.Mutex
	var lastSequence uintptr
	handleChange := func() {
		sequence := getSeq()
		mu.Lock()
		if sequence == 0 || sequence == lastSequence {
			mu.Unlock()
			return
		}
		lastSequence = sequence
		mu.Unlock()
		if value, err := readText(); err == nil {
			if onChange != nil {
				onChange(value)
			}
		} else if onError != nil {
			onError(err)
		}
	}
	if eventLoop != nil {
		err := eventLoop(ctx, handleChange)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			return nil
		}
		// Listener or window registration failed: fall back to polling.
	}
	if interval <= 0 {
		interval = defaultWatchPollInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			handleChange()
		}
	}
}
