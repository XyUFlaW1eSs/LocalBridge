package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const maxConfigBytes = 2 * 1024 * 1024

// Store handles thread-safe atomic persistence and corruption recovery for Config.
type Store struct {
	path      string
	mu        sync.RWMutex
	cfg       Config
	recovered bool
	reason    string
}

// NewStore opens or initializes a config store at path.
func NewStore(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("config path must not be empty")
	}
	s := &Store{
		path: path,
		cfg:  Default(),
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) Path() string {
	return s.path
}

func (s *Store) Recovered() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.recovered
}

func (s *Store) RecoveryReason() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.reason
}

func (s *Store) Get() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return Clone(s.cfg)
}

func (s *Store) Save(cfg Config) error {
	normalized := Normalize(cfg)
	if err := Validate(normalized); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := writeAtomic(s.path, normalized); err != nil {
		return err
	}
	s.cfg = Clone(normalized)
	return nil
}

func (s *Store) load() error {
	info, err := os.Stat(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return writeAtomic(s.path, s.cfg)
		}
		return fmt.Errorf("stat config: %w", err)
	}
	if info.Size() > maxConfigBytes {
		return s.recoverCorrupt("config exceeds maximum allowed size")
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	var parsed Config
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return s.recoverCorrupt(fmt.Sprintf("invalid json: %v", err))
	}
	parsed = Normalize(parsed)
	if err := Validate(parsed); err != nil {
		return s.recoverCorrupt(fmt.Sprintf("invalid config: %v", err))
	}
	s.cfg = parsed
	return nil
}

func (s *Store) recoverCorrupt(reason string) error {
	backupPath := fmt.Sprintf("%s.corrupt-%s", s.path, time.Now().UTC().Format("20060102-150405"))
	if raw, err := os.ReadFile(s.path); err == nil {
		_ = os.WriteFile(backupPath, raw, 0o600)
	}
	s.cfg = Default()
	s.recovered = true
	s.reason = reason
	return writeAtomic(s.path, s.cfg)
}

func writeAtomic(path string, cfg Config) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("chmod temp config: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("sync temp config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close temp config: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		// On Windows, os.Rename may fail if destination exists on older semantics or locks; remove fallback.
		_ = os.Remove(path)
		if err2 := os.Rename(tmpPath, path); err2 != nil {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("replace config: %w", err2)
		}
	}
	return nil
}
