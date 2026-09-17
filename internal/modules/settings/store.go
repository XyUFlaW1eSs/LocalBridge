package settings

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
)

const maxStoreBytes = 64 * 1024

type RecoveryState struct {
	Recovered bool
	Reason    string
}

// Applier synchronizes an external representation with a settings
// transition. When a transaction must be rolled back, the arguments are
// supplied in reverse order.
type Applier func(previous, next Settings) error

type Store struct {
	path           string
	mu             sync.RWMutex
	value          Settings
	appliers       []Applier
	listeners      []func(Settings)
	recovery       RecoveryState
	recoveryBackup func([]byte) error
	persist        func(Settings) error
	logger         *slog.Logger
}

func NewStore(path string) (*Store, error) {
	return newStore(path, nil)
}

func newStore(path string, recoveryBackup func([]byte) error) (*Store, error) {
	if path == "" {
		return nil, errors.New("settings store path must not be empty")
	}
	s := &Store{path: path, value: Defaults(), recoveryBackup: recoveryBackup, logger: slog.Default()}
	s.persist = s.saveValue
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) Get() Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.value
}

// RecoveryState reports whether the store recovered from invalid persisted
// content during construction. It intentionally contains no filesystem path.
func (s *Store) RecoveryState() RecoveryState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.recovery
}

// AddListener registers a best-effort callback for settings changes. The
// callback runs after the new value has been persisted and is never invoked
// while the store lock is held.
func (s *Store) AddListener(listener func(Settings)) {
	if listener == nil {
		return
	}
	s.mu.Lock()
	s.listeners = append(s.listeners, listener)
	s.mu.Unlock()
}

// AddApplier registers an external settings integration. Appliers run in
// registration order while Set/Reset holds the store transaction lock.
func (s *Store) AddApplier(applier Applier) {
	if applier == nil {
		return
	}
	s.mu.Lock()
	s.appliers = append(s.appliers, applier)
	s.mu.Unlock()
}

// SetLogger supplies the structured logger used for rollback failures. The
// logger receives errors only; settings values and filesystem paths are not
// included by this store.
func (s *Store) SetLogger(logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	s.mu.Lock()
	s.logger = logger
	s.mu.Unlock()
}

func (s *Store) Set(value Settings) (Settings, error) {
	value.Version = version
	s.mu.Lock()
	previous := s.value
	appliers := append([]Applier(nil), s.appliers...)
	listeners := append([]func(Settings){}, s.listeners...)
	applied := make([]Applier, 0, len(appliers))
	for _, applier := range appliers {
		applied = append(applied, applier)
		if err := applier(previous, value); err != nil {
			transactionErr := joinTransactionErrors(err, s.rollbackLocked(applied, value, previous))
			s.mu.Unlock()
			return Settings{}, transactionErr
		}
	}
	if err := s.persistValue(value); err != nil {
		transactionErr := joinTransactionErrors(err, s.rollbackLocked(applied, value, previous))
		s.mu.Unlock()
		return Settings{}, transactionErr
	}
	s.value = value
	s.mu.Unlock()
	for _, listener := range listeners {
		listener(value)
	}
	return value, nil
}

func (s *Store) Reset() (Settings, error) { return s.Set(Defaults()) }

func (s *Store) persistValue(value Settings) error {
	if s.persist == nil {
		return s.saveValue(value)
	}
	return s.persist(value)
}

func (s *Store) rollbackLocked(appliers []Applier, next, previous Settings) error {
	var rollbackErr error
	for index := len(appliers) - 1; index >= 0; index-- {
		if err := appliers[index](next, previous); err != nil {
			rollbackErr = errors.Join(rollbackErr, err)
		}
	}
	if rollbackErr != nil && s.logger != nil {
		s.logger.Error("settings transaction rollback failed", "error", rollbackErr)
	}
	return rollbackErr
}

func joinTransactionErrors(primary, rollback error) error {
	if rollback == nil {
		return primary
	}
	return errors.Join(primary, fmt.Errorf("settings transaction rollback: %w", rollback))
}

func (s *Store) load() error {
	file, err := os.Open(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s.save()
	}
	if err != nil {
		return fmt.Errorf("read settings store: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return fmt.Errorf("stat settings store: %w", err)
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return errors.New("settings store is not a regular file")
	}
	if info.Size() > maxStoreBytes {
		if err := file.Close(); err != nil {
			return fmt.Errorf("close settings store: %w", err)
		}
		return s.recoverInvalid("oversized", nil)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxStoreBytes+1))
	closeErr := file.Close()
	if err != nil {
		return fmt.Errorf("read settings store: %w", err)
	}
	if closeErr != nil {
		return fmt.Errorf("close settings store: %w", closeErr)
	}
	if len(data) > maxStoreBytes {
		return s.recoverInvalid("oversized", nil)
	}
	var value Settings
	if err := json.Unmarshal(data, &value); err != nil {
		return s.recoverInvalid("malformed", data)
	}
	if value.Version != version {
		return s.recoverInvalid("unsupported_version", data)
	}
	s.value = value
	return nil
}

func (s *Store) recoverInvalid(reason string, data []byte) error {
	if err := s.backupInvalid(data); err != nil {
		return fmt.Errorf("recover settings store (%s): preserve original: %w", reason, err)
	}
	defaults := Defaults()
	if err := s.saveValue(defaults); err != nil {
		return fmt.Errorf("recover settings store (%s): persist defaults: %w", reason, err)
	}
	s.mu.Lock()
	s.value = defaults
	s.recovery = RecoveryState{Recovered: true, Reason: reason}
	s.mu.Unlock()
	return nil
}

func (s *Store) backupInvalid(data []byte) error {
	if s.recoveryBackup != nil {
		return s.recoveryBackup(data)
	}
	dir := filepath.Dir(s.path)
	var backup *os.File
	var err error
	for attempt := 0; attempt < 8; attempt++ {
		suffix := make([]byte, 12)
		if _, err := rand.Read(suffix); err != nil {
			return fmt.Errorf("generate recovery name: %w", err)
		}
		name := filepath.Join(dir, ".localbridge-settings-recovery-"+hex.EncodeToString(suffix)+".json")
		backup, err = os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("create recovery backup: %w", err)
		}
		keep := false
		defer func() {
			if backup != nil {
				_ = backup.Close()
			}
			if !keep {
				_ = os.Remove(name)
			}
		}()
		if data != nil {
			_, err = backup.Write(data)
		} else {
			var source *os.File
			source, err = os.Open(s.path)
			if err == nil {
				_, err = io.Copy(backup, source)
				closeErr := source.Close()
				if err == nil {
					err = closeErr
				}
			}
		}
		if err == nil {
			err = backup.Sync()
		}
		closeErr := backup.Close()
		backup = nil
		if err == nil {
			err = closeErr
		}
		if err != nil {
			return fmt.Errorf("write recovery backup: %w", err)
		}
		keep = true
		return nil
	}
	return fmt.Errorf("create recovery backup: name collision")
}

func (s *Store) save() error { s.mu.Lock(); defer s.mu.Unlock(); return s.saveLocked() }

func (s *Store) saveLocked() error {
	return s.persistValue(s.value)
}

func (s *Store) saveValue(value Settings) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create settings directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".localbridge-settings-*")
	if err != nil {
		return fmt.Errorf("create settings temporary file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("protect settings store: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write settings store: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync settings store: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close settings store: %w", err)
	}
	if err := replaceSettingsFile(tmpName, s.path); err != nil {
		return fmt.Errorf("replace settings store: %w", err)
	}
	return nil
}
