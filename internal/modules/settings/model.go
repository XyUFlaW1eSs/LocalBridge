package settings

import (
	"fmt"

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
	NotificationSound   bool   `json:"notification_sound"`
	SendSound           bool   `json:"send_sound"`
	ReceiveSound        bool   `json:"receive_sound"`
	LANAddress          string `json:"lan_address"`
}

// SettingsView combines persisted settings with the current, non-persisted
// network candidates used by the desktop GUI.
type SettingsView struct {
	Settings
	HasUnsavedChanges    bool                `json:"has_unsaved_changes"`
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
		Version:           version,
		TrayMemoryMode:    TrayMemoryModeDelayedRelease,
		NotificationSound: true,
		SendSound:         true,
		ReceiveSound:      true,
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
