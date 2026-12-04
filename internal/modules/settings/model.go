package settings

import "github.com/XyUFlaW1eSs/LocalBridge/internal/network"

const version = 1

type Settings struct {
	Version             int    `json:"version"`
	AutoStart           bool   `json:"auto_start"`
	MinimizeToTray      bool   `json:"minimize_to_tray"`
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
	return Settings{Version: version, NotificationSound: true, SendSound: true, ReceiveSound: true}
}
