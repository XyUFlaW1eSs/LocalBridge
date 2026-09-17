package native

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
)

var ErrInstanceAlreadyRunning = errors.New("LocalBridge instance is already running")

// InstanceName returns a stable, non-sensitive name for the listener scope.
// The input is deliberately reduced to transport identity and never contains
// a configuration or executable path.
func InstanceName(scheme, address string) string {
	identity := strings.ToLower(strings.TrimSpace(scheme)) + "\x00" + strings.ToLower(strings.TrimSpace(address))
	digest := sha256.Sum256([]byte(identity))
	return "LocalBridge-" + hex.EncodeToString(digest[:])
}

type InstanceLease interface {
	Release() error
}
