//go:build windows

package native

import (
	"errors"
	"fmt"
	"sync"

	"golang.org/x/sys/windows"
)

type windowsInstanceLease struct {
	mu     sync.Mutex
	handle windows.Handle
}

func AcquireInstance(name string) (InstanceLease, error) {
	if name == "" {
		return nil, errors.New("instance name must not be empty")
	}
	mutexName, err := windows.UTF16PtrFromString("Local\\" + name)
	if err != nil {
		return nil, fmt.Errorf("encode instance name: %w", err)
	}
	// Do not request initial ownership: mutex ownership is thread-affine on
	// Windows, while the lease may be released by a different goroutine.
	// Holding the named-object handle is the lifetime marker for this lease.
	handle, err := windows.CreateMutex(nil, false, mutexName)
	if err != nil {
		if err == windows.ERROR_ALREADY_EXISTS {
			_ = windows.CloseHandle(handle)
			return nil, ErrInstanceAlreadyRunning
		}
		return nil, fmt.Errorf("create instance mutex: %w", err)
	}
	return &windowsInstanceLease{handle: handle}, nil
}

func (l *windowsInstanceLease) Release() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.handle == 0 {
		return nil
	}
	handle := l.handle
	l.handle = 0
	// Closing the handle removes this process's claim without ReleaseMutex,
	// avoiding any dependency on the goroutine that acquired the object.
	return windows.CloseHandle(handle)
}
