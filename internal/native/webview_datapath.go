package native

import (
	"fmt"
	"path/filepath"
	"strings"
)

// resolveWebViewDataPath returns a permission-isolated WebView2 UserDataFolder path
// separating standard user and elevated Administrator launches to prevent 0x80070005
// ACCESS_DENIED fallback to the external system browser.
func resolveWebViewDataPath(localAppData, appData, tempDir string, elevated bool) string {
	base := strings.TrimSpace(localAppData)
	if base == "" {
		base = strings.TrimSpace(appData)
	}
	if base == "" {
		base = strings.TrimSpace(tempDir)
	}
	profile := "user"
	if elevated {
		profile = "elevated"
	}
	return filepath.Join(base, "LocalBridge", "WebView2", profile)
}

// sessionWebViewDataPath returns a PID-scoped sibling UserDataFolder used as a
// fallback if the primary WebView2 data directory is temporarily locked by a
// lingering msedgewebview2 process.
func sessionWebViewDataPath(primaryPath string, pid int) string {
	parent := filepath.Dir(primaryPath)
	return filepath.Join(parent, fmt.Sprintf("session-%d", pid))
}
