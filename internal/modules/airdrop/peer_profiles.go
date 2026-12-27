package airdrop

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// PeerProfile stores a remembered auto-learned or user-customized device classification
// for a nearby AirDrop peer keyed by normalized device name.
type PeerProfile struct {
	Name       string    `json:"name"`
	DeviceType string    `json:"device_type"`
	Model      string    `json:"model,omitempty"`
	Source     string    `json:"source"` // "custom" | "auto"
	UpdatedAt  time.Time `json:"updated_at"`
}

type peerProfileFile struct {
	Version  int                    `json:"version"`
	Profiles map[string]PeerProfile `json:"profiles"`
}

var appleModelDisplayNames = map[string]string{
	// iPhone 17 family
	"iphone18,1": "iPhone 17 Pro",
	"iphone18,2": "iPhone 17 Pro Max",
	"iphone18,3": "iPhone 17",
	"iphone18,4": "iPhone Air",
	// iPhone 16 family
	"iphone17,1": "iPhone 16 Pro",
	"iphone17,2": "iPhone 16 Pro Max",
	"iphone17,3": "iPhone 16",
	"iphone17,4": "iPhone 16 Plus",
	"iphone17,5": "iPhone 16e",
	// iPhone 15 family
	"iphone16,1": "iPhone 15 Pro",
	"iphone16,2": "iPhone 15 Pro Max",
	"iphone15,4": "iPhone 15",
	"iphone15,5": "iPhone 15 Plus",
	// iPhone 14 family
	"iphone15,2": "iPhone 14 Pro",
	"iphone15,3": "iPhone 14 Pro Max",
	"iphone14,7": "iPhone 14",
	"iphone14,8": "iPhone 14 Plus",
	// iPhone 13 / SE 3 family
	"iphone14,2": "iPhone 13 Pro",
	"iphone14,3": "iPhone 13 Pro Max",
	"iphone14,4": "iPhone 13 mini",
	"iphone14,5": "iPhone 13",
	"iphone14,6": "iPhone SE (3rd gen)",
	// Common iPad models
	"ipad16,3":  "iPad Pro 11 (M4)",
	"ipad16,4":  "iPad Pro 11 (M4)",
	"ipad16,5":  "iPad Pro 13 (M4)",
	"ipad16,6":  "iPad Pro 13 (M4)",
	"ipad14,8":  "iPad Air 11 (M2)",
	"ipad14,9":  "iPad Air 11 (M2)",
	"ipad14,10": "iPad Air 13 (M2)",
	"ipad14,11": "iPad Air 13 (M2)",
	"ipad14,3":  "iPad Pro 11 (4th gen)",
	"ipad14,4":  "iPhone / iPad Pro 11",
	"ipad14,5":  "iPad Pro 12.9 (6th gen)",
	"ipad14,6":  "iPad Pro 12.9 (6th gen)",
	"ipad16,1":  "iPad mini (A17 Pro)",
	"ipad16,2":  "iPad mini (A17 Pro)",
	"ipad14,1":  "iPad mini (6th gen)",
	"ipad14,2":  "iPad mini (6th gen)",
	"ipad13,18": "iPad (10th gen)",
	"ipad13,19": "iPad (10th gen)",
	// Common Mac models
	"mac16,1":        "MacBook Pro 14 (M4)",
	"mac16,5":        "MacBook Pro 16 (M4)",
	"mac16,6":        "MacBook Pro 14 (M4 Pro/Max)",
	"mac16,7":        "MacBook Pro 16 (M4 Pro/Max)",
	"mac16,8":        "MacBook Pro 14 (M4 Pro/Max)",
	"mac16,12":       "MacBook Air 13 (M4)",
	"mac16,13":       "MacBook Air 15 (M4)",
	"mac15,3":        "MacBook Pro 14 (M3)",
	"mac15,6":        "MacBook Pro 14 (M3 Pro/Max)",
	"mac15,7":        "MacBook Pro 16 (M3 Pro/Max)",
	"mac15,8":        "MacBook Pro 14 (M3 Pro/Max)",
	"mac15,9":        "MacBook Pro 16 (M3 Pro/Max)",
	"mac15,12":       "MacBook Air 13 (M3)",
	"mac15,13":       "MacBook Air 15 (M3)",
	"mac14,2":        "MacBook Air 13 (M2)",
	"mac14,15":       "MacBook Air 15 (M2)",
	"mac14,5":        "MacBook Pro 14 (M2 Max)",
	"mac14,6":        "MacBook Pro 16 (M2 Max)",
	"mac14,9":        "MacBook Pro 14 (M2 Pro)",
	"mac14,10":       "MacBook Pro 16 (M2 Pro)",
	"macbookpro18,1": "MacBook Pro 16 (M1 Pro)",
	"macbookpro18,2": "MacBook Pro 16 (M1 Max)",
	"macbookpro18,3": "MacBook Pro 14 (M1 Pro)",
	"macbookpro18,4": "MacBook Pro 14 (M1 Max)",
	"macbookair10,1": "MacBook Air (M1)",
}

func normalizePeerProfileKey(name string) string {
	norm := strings.ToLower(strings.TrimSpace(name))
	if norm == "" || norm == "apple device" {
		return ""
	}
	return norm
}

func normalizeManualDeviceType(raw string) (string, bool) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	switch norm {
	case "", "auto":
		return "auto", true
	case "iphone", "ipad", "mac", "android", "other":
		return norm, true
	default:
		return "", false
	}
}

func friendlyAppleModel(rawModel string) string {
	trimmed := strings.TrimSpace(rawModel)
	if trimmed == "" {
		return ""
	}
	if display, ok := appleModelDisplayNames[strings.ToLower(trimmed)]; ok {
		return display
	}
	return trimmed
}

func loadPeerProfiles(path string, logger *slog.Logger) map[string]PeerProfile {
	profiles := make(map[string]PeerProfile)
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return profiles
	}
	data, err := os.ReadFile(trimmed)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) && logger != nil {
			logger.Warn("failed to read airdrop peer profiles; starting empty", "error", err)
		}
		return profiles
	}
	var payload peerProfileFile
	if err := json.Unmarshal(data, &payload); err != nil {
		if logger != nil {
			logger.Warn("corrupt airdrop peer profiles file ignored", "error", err)
		}
		return profiles
	}
	for k, v := range payload.Profiles {
		key := normalizePeerProfileKey(k)
		if key == "" {
			key = normalizePeerProfileKey(v.Name)
		}
		if key == "" {
			continue
		}
		devType, ok := normalizeManualDeviceType(v.DeviceType)
		if !ok || devType == "auto" {
			continue
		}
		source := strings.ToLower(strings.TrimSpace(v.Source))
		if source != "custom" && source != "auto" {
			source = "custom"
		}
		profiles[key] = PeerProfile{
			Name:       strings.TrimSpace(v.Name),
			DeviceType: devType,
			Model:      strings.TrimSpace(v.Model),
			Source:     source,
			UpdatedAt:  v.UpdatedAt,
		}
	}
	return profiles
}

func savePeerProfilesAtomic(path string, profiles map[string]PeerProfile) error {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil
	}
	dir := filepath.Dir(trimmed)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	payload := peerProfileFile{
		Version:  1,
		Profiles: profiles,
	}
	if payload.Profiles == nil {
		payload.Profiles = map[string]PeerProfile{}
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".localbridge-airdrop-peers-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	var renameErr error
	for attempt := 0; attempt < 6; attempt++ {
		if renameErr = os.Rename(tmpPath, trimmed); renameErr == nil {
			cleanup = false
			return nil
		}
		time.Sleep(time.Duration(attempt+1) * 15 * time.Millisecond)
	}
	return renameErr
}
