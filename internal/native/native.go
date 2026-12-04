package native

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/eventbus"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/modules/settings"
)

// Config contains the platform integration boundary. The browser GUI remains
// the source of truth; native integrations only apply local OS affordances.
type Config struct {
	GUIURL       string
	Executable   string
	ConfigPath   string
	Settings     *settings.Store
	OnSharePaths func([]string) error
	OnOpenGUI    func(string) error
	OnExit       func()
	Bus          *eventbus.Bus
}

type backend interface {
	ApplySettings(settings.Settings) error
	Start(context.Context) error
	Stop(context.Context) error
	Notify(eventbus.Event, settings.Settings)
	OpenGUI(string) error
}

type Module struct {
	backend    backend
	settings   *settings.Store
	logger     *slog.Logger
	bus        *eventbus.Bus
	lifecycle  sync.Mutex
	mu         sync.Mutex
	started    bool
	cancel     context.CancelFunc
	notifyDone chan struct{}
}

func New(cfg Config, logger *slog.Logger) (*Module, error) {
	if cfg.Settings == nil {
		return nil, errors.New("native integration requires settings store")
	}
	if logger == nil {
		logger = slog.Default()
	}
	impl, err := newBackend(cfg, logger)
	if err != nil {
		return nil, err
	}
	return newModule(cfg.Settings, cfg.Bus, logger, impl), nil
}

func newModule(store *settings.Store, bus *eventbus.Bus, logger *slog.Logger, impl backend) *Module {
	if logger == nil {
		logger = slog.Default()
	}
	m := &Module{backend: impl, settings: store, logger: logger, bus: bus}
	store.AddApplier(func(_, next settings.Settings) error {
		return m.backend.ApplySettings(next)
	})
	return m
}

func (m *Module) Name() string { return "native" }

func (m *Module) Routes(*http.ServeMux) {}

func (m *Module) Start(ctx context.Context) error {
	m.lifecycle.Lock()
	defer m.lifecycle.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	if m.started {
		m.mu.Unlock()
		return nil
	}
	m.mu.Unlock()
	if err := m.backend.ApplySettings(m.settings.Get()); err != nil {
		return err
	}
	runCtx, cancel := context.WithCancel(ctx)
	m.mu.Lock()
	m.cancel = cancel
	m.mu.Unlock()
	if err := m.backend.Start(runCtx); err != nil {
		cancel()
		m.mu.Lock()
		m.cancel = nil
		m.mu.Unlock()
		return err
	}
	if m.bus != nil {
		received := m.bus.Subscribe(runCtx, eventbus.FileReceived, 16)
		sent := m.bus.Subscribe(runCtx, eventbus.FileSent, 16)
		requested := m.bus.Subscribe(runCtx, eventbus.FileReceiveRequested, 16)
		done := make(chan struct{})
		m.mu.Lock()
		m.notifyDone = done
		m.mu.Unlock()
		go func() {
			defer close(done)
			m.notifyLoop(runCtx, received, sent, requested)
		}()
	}
	m.mu.Lock()
	m.started = true
	m.mu.Unlock()
	return nil
}

func (m *Module) Stop(ctx context.Context) error {
	m.lifecycle.Lock()
	defer m.lifecycle.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	if !m.started {
		m.mu.Unlock()
		return nil
	}
	cancel := m.cancel
	m.cancel = nil
	notifyDone := m.notifyDone
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	var first error
	if notifyDone != nil {
		select {
		case <-notifyDone:
		case <-ctx.Done():
			first = ctx.Err()
		}
	}
	if m.settings != nil && m.settings.HasUnsavedChanges() {
		if err := m.settings.RestoreSaved(); err != nil {
			m.logger.Warn("failed to restore saved settings on shutdown", "error", err)
		}
	}
	if err := m.backend.Stop(ctx); err != nil && first == nil {
		first = err
	}
	if first == nil {
		m.mu.Lock()
		m.started = false
		m.notifyDone = nil
		m.mu.Unlock()
	}
	return first
}

func (m *Module) OpenGUI(view string) error { return m.backend.OpenGUI(view) }

func (m *Module) notifyLoop(ctx context.Context, received, sent, requested <-chan eventbus.Event) {
	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-received:
			if ok {
				m.backend.Notify(event, m.settings.Get())
			}
		case event, ok := <-sent:
			if ok {
				m.backend.Notify(event, m.settings.Get())
			}
		case event, ok := <-requested:
			if ok {
				m.backend.Notify(event, m.settings.Get())
			}
		}
	}
}

// ValidateSharePaths is the common validation used by the Explorer command
// entry point. It deliberately returns only normalized paths and never logs
// the original arguments.
func ValidateSharePaths(args []string) ([]string, error) {
	if len(args) == 0 {
		return nil, errors.New("at least one file is required")
	}
	paths := make([]string, 0, len(args))
	seen := make(map[string]struct{}, len(args))
	for _, raw := range args {
		path := strings.TrimSpace(raw)
		if path == "" {
			return nil, errors.New("file path must not be empty")
		}
		absolute, err := filepath.Abs(filepath.Clean(path))
		if err != nil {
			return nil, errors.New("file path is invalid")
		}
		info, err := os.Lstat(absolute)
		if err != nil {
			return nil, errors.New("file does not exist")
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, errors.New("share arguments must be regular files")
		}
		if _, ok := seen[absolute]; ok {
			return nil, errors.New("share arguments contain a duplicate file")
		}
		seen[absolute] = struct{}{}
		paths = append(paths, absolute)
	}
	return paths, nil
}
