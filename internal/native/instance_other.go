//go:build !windows

package native

import (
	"errors"
	"sync"
)

var processInstances = struct {
	sync.Mutex
	owned map[string]struct{}
}{owned: make(map[string]struct{})}

type processInstanceLease struct {
	mu   sync.Mutex
	name string
	done bool
}

func AcquireInstance(name string) (InstanceLease, error) {
	if name == "" {
		return nil, errors.New("instance name must not be empty")
	}
	processInstances.Lock()
	defer processInstances.Unlock()
	if _, exists := processInstances.owned[name]; exists {
		return nil, ErrInstanceAlreadyRunning
	}
	processInstances.owned[name] = struct{}{}
	return &processInstanceLease{name: name}, nil
}

func (l *processInstanceLease) Release() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.done {
		return nil
	}
	l.done = true
	processInstances.Lock()
	delete(processInstances.owned, l.name)
	processInstances.Unlock()
	return nil
}
