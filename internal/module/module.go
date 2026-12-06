package module

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
)

type Module interface {
	Name() string
	Start(context.Context) error
	Stop(context.Context) error
	Routes(*http.ServeMux)
}

type Metadata struct {
	Capabilities            []string
	PublicPathPrefixes      []string
	LocalManagementPaths    []string
	LocalManagementPrefixes []string
	QuietGetPaths           []string
	QuietGetPrefixes        []string
}

type MetadataProvider interface {
	Metadata() Metadata
}

type Manager struct {
	mu      sync.RWMutex
	modules []Module
}

func NewManager() *Manager { return &Manager{} }

func (m *Manager) Register(mod Module) error {
	if mod == nil || mod.Name() == "" {
		return errors.New("module must have a name")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.modules {
		if existing.Name() == mod.Name() {
			return errors.New("module already registered: " + mod.Name())
		}
	}
	m.modules = append(m.modules, mod)
	return nil
}

func (m *Manager) Start(ctx context.Context) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, mod := range m.modules {
		if err := mod.Start(ctx); err != nil {
			return errors.New(mod.Name() + ": " + err.Error())
		}
	}
	return nil
}

func (m *Manager) Stop(ctx context.Context) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var first error
	for i := len(m.modules) - 1; i >= 0; i-- {
		if err := m.modules[i].Stop(ctx); err != nil && first == nil {
			first = errors.New(m.modules[i].Name() + ": " + err.Error())
		}
	}
	return first
}

func (m *Manager) Routes(mux *http.ServeMux) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, mod := range m.modules {
		mod.Routes(mux)
	}
}

func (m *Manager) AggregateMetadata() Metadata {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var result Metadata
	capSeen := make(map[string]struct{})
	publicSeen := make(map[string]struct{})
	localPathSeen := make(map[string]struct{})
	localPrefixSeen := make(map[string]struct{})
	quietPathSeen := make(map[string]struct{})
	quietPrefixSeen := make(map[string]struct{})

	for _, mod := range m.modules {
		provider, ok := mod.(MetadataProvider)
		if !ok {
			continue
		}
		meta := provider.Metadata()
		result.Capabilities = appendUnique(result.Capabilities, capSeen, meta.Capabilities)
		result.PublicPathPrefixes = appendUnique(result.PublicPathPrefixes, publicSeen, meta.PublicPathPrefixes)
		result.LocalManagementPaths = appendUnique(result.LocalManagementPaths, localPathSeen, meta.LocalManagementPaths)
		result.LocalManagementPrefixes = appendUnique(result.LocalManagementPrefixes, localPrefixSeen, meta.LocalManagementPrefixes)
		result.QuietGetPaths = appendUnique(result.QuietGetPaths, quietPathSeen, meta.QuietGetPaths)
		result.QuietGetPrefixes = appendUnique(result.QuietGetPrefixes, quietPrefixSeen, meta.QuietGetPrefixes)
	}
	return result
}

func appendUnique(dst []string, seen map[string]struct{}, values []string) []string {
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		dst = append(dst, value)
	}
	return dst
}
