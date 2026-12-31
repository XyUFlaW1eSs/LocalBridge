package api

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// EnsureToken loads an existing API token from tokenPath or generates a new 256-bit hex token with 0600 permissions.
func EnsureToken(tokenPath string) (string, error) {
	if strings.TrimSpace(tokenPath) == "" {
		return "", errors.New("token path must not be empty")
	}
	if raw, err := os.ReadFile(tokenPath); err == nil {
		if tok := strings.TrimSpace(string(raw)); len(tok) >= 32 {
			return tok, nil
		}
	}
	return RotateToken(tokenPath)
}

// RotateToken generates and atomically saves a new 256-bit hex API token.
func RotateToken(tokenPath string) (string, error) {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate api token: %w", err)
	}
	tok := hex.EncodeToString(buf[:])
	dir := filepath.Dir(tokenPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create token dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".token-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create temp token: %w", err)
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if _, err := tmp.WriteString(tok + "\n"); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := os.Rename(tmpPath, tokenPath); err != nil {
		_ = os.Remove(tokenPath)
		if err2 := os.Rename(tmpPath, tokenPath); err2 != nil {
			_ = os.Remove(tmpPath)
			return "", fmt.Errorf("save token: %w", err2)
		}
	}
	return tok, nil
}
