package airdrop

import (
	"context"
	"errors"
)

const defaultPipePath = `\\.\pipe\nekodrop`

var (
	// ErrPipeUnavailable indicates the NekoDropService named pipe is not listening.
	ErrPipeUnavailable = errors.New("nekodrop control pipe is unavailable")
	// ErrPipeUnsupported indicates named pipe control is unavailable on this OS.
	ErrPipeUnsupported = errors.New("nekodrop control pipe is only supported on Windows")
)

// PipeCardCandidate describes a PCI Wi-Fi adapter detected by NekoDropService.
type PipeCardCandidate struct {
	HardwareID string `json:"hw"`
	Name       string `json:"name"`
	Recognized bool   `json:"recognized"`
}

// PipeWiFiNetwork describes a nearby Wi-Fi network reported by NekoDropService.
type PipeWiFiNetwork struct {
	SSID      string `json:"ssid"`
	BSSID     string `json:"bssid,omitempty"`
	Channel   int    `json:"channel,omitempty"`
	DBM       int    `json:"dbm,omitempty"`
	Security  string `json:"security,omitempty"`
	Saved     bool   `json:"saved,omitempty"`
	Auto      bool   `json:"auto,omitempty"`
	Connected bool   `json:"connected,omitempty"`
}

// PipeKnownNetwork describes a saved Wi-Fi network stored in NekoDropService.
type PipeKnownNetwork struct {
	SSID   string `json:"ssid"`
	Auto   bool   `json:"auto"`
	Hidden bool   `json:"hidden,omitempty"`
}

// PipeStatus represents the parsed status snapshot returned by NekoDropService.
type PipeStatus struct {
	Connected       bool               `json:"connected"`
	Radio           string             `json:"radio"`
	Mode            string             `json:"mode"`
	EffectiveMode   string             `json:"effective_mode"`
	Card            string             `json:"card"`
	WiFi            string             `json:"wifi"`
	Detail          string             `json:"detail"`
	Channel         int                `json:"channel"`
	ConcurrentError string             `json:"concurrent_fallback"`
	SSID            string             `json:"ssid,omitempty"`
	Scanning        bool               `json:"scanning,omitempty"`
	WiFiError       string             `json:"wifi_error,omitempty"`
	Networks        []PipeWiFiNetwork  `json:"networks,omitempty"`
	KnownNetworks   []PipeKnownNetwork `json:"known_networks,omitempty"`
}

// PipeCards represents hardware candidates returned by {"do":"cards"}.
type PipeCards struct {
	Candidates []PipeCardCandidate `json:"candidates"`
}

// PipeClient abstracts communication with \\.\pipe\nekodrop for testability.
type PipeClient interface {
	Available(ctx context.Context) bool
	Status(ctx context.Context) (PipeStatus, error)
	Cards(ctx context.Context) (PipeCards, error)
	SetMode(ctx context.Context, mode string) error
	Wake(ctx context.Context) error
	Stop(ctx context.Context) error
	ClientOpen(ctx context.Context) error
	ClientQuit(ctx context.Context) error
	WifiScan(ctx context.Context, ssid string) error
	WifiConnect(ctx context.Context, ssid, password string, auto, hidden bool) error
	WifiDisconnect(ctx context.Context) error
	WifiForget(ctx context.Context, ssid string) error
	WifiAuto(ctx context.Context, ssid string, on bool) error
}
