package desktop

import (
	"fmt"
	"path/filepath"
	"strings"
)

// ResolveWebViewDataPath returns a brand-decoupled, privilege-isolated WebView2
// UserDataFolder path separating standard user and elevated Admin launches.
func ResolveWebViewDataPath(localAppData, appData, tempDir, dataDirName string, elevated bool) string {
	base := strings.TrimSpace(localAppData)
	if base == "" {
		base = strings.TrimSpace(appData)
	}
	if base == "" {
		base = strings.TrimSpace(tempDir)
	}
	name := strings.TrimSpace(dataDirName)
	if name == "" {
		name = "ProcBridge"
	}
	profile := "user"
	if elevated {
		profile = "elevated"
	}
	return filepath.Join(base, name, "WebView2", profile)
}

// SessionWebViewDataPath returns a PID-scoped fallback UserDataFolder if the primary
// profile directory is temporarily locked.
func SessionWebViewDataPath(primaryPath string, pid int) string {
	return filepath.Join(filepath.Dir(primaryPath), fmt.Sprintf("session-%d", pid))
}
