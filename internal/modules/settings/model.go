package settings

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/network"
)

const version = 1

const (
	TrayMemoryModeHide             = "hide"
	TrayMemoryModeDelayedRelease   = "delayed_release"
	TrayMemoryModeImmediateRelease = "immediate_release"
)

type Settings struct {
	Version             int    `json:"version"`
	AutoStart           bool   `json:"auto_start"`
	MinimizeToTray      bool   `json:"minimize_to_tray"`
	TrayMemoryMode      string `json:"tray_memory_mode"`
	ExplorerContextMenu bool   `json:"explorer_context_menu"`
	AutoAccept          bool   `json:"auto_accept"`
	ReceiveDir          string `json:"receive_dir"`
	AutoSaveReceiveDir  bool   `json:"auto_save_receive_dir"`
	NotificationSound   bool   `json:"notification_sound"`
	SendSound           bool   `json:"send_sound"`
	ReceiveSound        bool   `json:"receive_sound"`
	LANAddress          string `json:"lan_address"`
}

// SettingsView combines persisted settings with the current, non-persisted
// network candidates and resolved directory paths used by the desktop GUI.
type SettingsView struct {
	Settings
	HasUnsavedChanges    bool                `json:"has_unsaved_changes"`
	DefaultReceiveDir    string              `json:"default_receive_dir,omitempty"`
	EffectiveReceiveDir  string              `json:"effective_receive_dir,omitempty"`
	ConfiguredLANAddress string              `json:"configured_lan_address"`
	EffectiveLANAddress  string              `json:"effective_lan_address,omitempty"`
	LANAddressCandidates []network.Candidate `json:"lan_address_candidates"`
	LANAddressAvailable  bool                `json:"lan_address_available"`
	LANAddressValid      bool                `json:"lan_address_valid"`
	LANSelectionState    string              `json:"lan_selection_state"`
	LANBaseURL           string              `json:"lan_base_url,omitempty"`
	LANAddressNotice     string              `json:"lan_address_notice,omitempty"`
}

func Defaults() Settings {
	return Settings{
		Version:            version,
		TrayMemoryMode:     TrayMemoryModeDelayedRelease,
		AutoSaveReceiveDir: true,
		NotificationSound:  true,
		SendSound:          true,
		ReceiveSound:       true,
	}
}

// NormalizeTrayMemoryMode normalizes missing or empty tray_memory_mode values
// to delayed_release and rejects non-empty unknown values.
func NormalizeTrayMemoryMode(mode string) (string, error) {
	if mode == "" {
		return TrayMemoryModeDelayedRelease, nil
	}
	switch mode {
	case TrayMemoryModeHide, TrayMemoryModeDelayedRelease, TrayMemoryModeImmediateRelease:
		return mode, nil
	default:
		return "", fmt.Errorf("invalid tray_memory_mode: %q", mode)
	}
}

// ValidateReceiveDir normalizes and validates a user-configured receive directory.
// Empty string clears the override and reverts to the default receive directory.
func ValidateReceiveDir(dir string) (string, error) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return "", nil
	}
	if strings.ContainsRune(trimmed, 0) {
		return "", errors.New("receive_dir contains null byte")
	}
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, "//") {
		return "", errors.New("receive_dir must be a local path, not a UNC network path")
	}
	cleaned := filepath.Clean(trimmed)
	if !filepath.IsAbs(cleaned) {
		return "", errors.New("receive_dir must be an absolute directory path")
	}
	if info, err := os.Lstat(cleaned); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("receive_dir must not be a symbolic link")
		}
		if !info.IsDir() {
			return "", errors.New("receive_dir points to an existing file, not a directory")
		}
	}
	return cleaned, nil
}
