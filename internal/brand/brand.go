package brand

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
)

//go:embed default_brand.json
var defaultBrandJSON []byte

// Compile-time ldflags overrides for build-time rebranding.
var (
	BuildID            string
	BuildAppName       string
	BuildDisplayNameZH string
	BuildDisplayNameEN string
	BuildDataDirName   string
	BuildServiceName   string
)

// Brand holds decoupled product naming, Windows integration identifiers,
// and user-facing display metadata. Changing brand.json (or build ldflags)
// rebrands the desktop app, tray, Explorer menu, data folder, service, and installer.
type Brand struct {
	ID                 string `json:"id"`
	AppName            string `json:"app_name"`
	DisplayNameZH      string `json:"display_name_zh"`
	DisplayNameEN      string `json:"display_name_en"`
	TaglineZH          string `json:"tagline_zh"`
	TaglineEN          string `json:"tagline_en"`
	DataDirName        string `json:"data_dir_name"`
	AutostartKey       string `json:"autostart_key"`
	ContextMenuKey     string `json:"context_menu_key"`
	ServiceName        string `json:"service_name"`
	ServiceDisplayName string `json:"service_display_name"`
	ServicePipeName    string `json:"service_pipe_name"`
	Publisher          string `json:"publisher"`
}

var (
	currentMu  sync.RWMutex
	currentVal Brand
	currentSet bool
)

// Default returns the embedded default brand merged with compile-time ldflags overrides.
func Default() Brand {
	var b Brand
	if err := json.Unmarshal(defaultBrandJSON, &b); err != nil {
		b = Brand{
			ID:                 "prismdock",
			AppName:            "PrismDock",
			DisplayNameZH:      "PrismDock",
			DisplayNameEN:      "PrismDock",
			TaglineZH:          "局域网高效协同与传输工作台",
			TaglineEN:          "Local-First LAN Collaboration Hub",
			DataDirName:        "PrismDock",
			AutostartKey:       "PrismDock",
			ContextMenuKey:     "PrismDockShare",
			ServiceName:        "PrismDockService",
			ServiceDisplayName: "PrismDock Privilege Service",
			ServicePipeName:    "prismdock-service",
			Publisher:          "PrismDock",
		}
	}
	b = Merge(b, Brand{
		ID:            BuildID,
		AppName:       BuildAppName,
		DisplayNameZH: BuildDisplayNameZH,
		DisplayNameEN: BuildDisplayNameEN,
		DataDirName:   BuildDataDirName,
		ServiceName:   BuildServiceName,
	})
	return Normalize(b)
}

// Current returns the active process brand (initialized to Default until SetCurrent is called).
func Current() Brand {
	currentMu.RLock()
	if currentSet {
		b := currentVal
		currentMu.RUnlock()
		return b
	}
	currentMu.RUnlock()
	return Default()
}

// SetCurrent sets the active process brand.
func SetCurrent(b Brand) Brand {
	norm := Normalize(b)
	currentMu.Lock()
	currentVal = norm
	currentSet = true
	currentMu.Unlock()
	return norm
}

// Merge overlays non-empty fields from override onto base.
func Merge(base, override Brand) Brand {
	out := base
	if v := strings.TrimSpace(override.ID); v != "" {
		out.ID = v
	}
	if v := strings.TrimSpace(override.AppName); v != "" {
		out.AppName = v
	}
	if v := strings.TrimSpace(override.DisplayNameZH); v != "" {
		out.DisplayNameZH = v
	}
	if v := strings.TrimSpace(override.DisplayNameEN); v != "" {
		out.DisplayNameEN = v
	}
	if v := strings.TrimSpace(override.TaglineZH); v != "" {
		out.TaglineZH = v
	}
	if v := strings.TrimSpace(override.TaglineEN); v != "" {
		out.TaglineEN = v
	}
	if v := strings.TrimSpace(override.DataDirName); v != "" {
		out.DataDirName = v
	}
	if v := strings.TrimSpace(override.AutostartKey); v != "" {
		out.AutostartKey = v
	}
	if v := strings.TrimSpace(override.ContextMenuKey); v != "" {
		out.ContextMenuKey = v
	}
	if v := strings.TrimSpace(override.ServiceName); v != "" {
		out.ServiceName = v
	}
	if v := strings.TrimSpace(override.ServiceDisplayName); v != "" {
		out.ServiceDisplayName = v
	}
	if v := strings.TrimSpace(override.ServicePipeName); v != "" {
		out.ServicePipeName = v
	}
	if v := strings.TrimSpace(override.Publisher); v != "" {
		out.Publisher = v
	}
	return Normalize(out)
}

// Normalize fills derived fallback fields from AppName/ID when omitted and sanitizes unsafe characters.
func Normalize(b Brand) Brand {
	b.AppName = sanitizeSingleLine(b.AppName)
	if b.AppName == "" {
		b.AppName = "PrismDock"
	}
	b.ID = sanitizeSlug(b.ID)
	if b.ID == "" {
		b.ID = sanitizeSlug(b.AppName)
	}
	if b.ID == "" {
		b.ID = "prismdock"
	}
	b.DisplayNameZH = sanitizeSingleLine(b.DisplayNameZH)
	if b.DisplayNameZH == "" {
		b.DisplayNameZH = b.AppName
	}
	b.DisplayNameEN = sanitizeSingleLine(b.DisplayNameEN)
	if b.DisplayNameEN == "" {
		b.DisplayNameEN = b.AppName
	}
	b.TaglineZH = sanitizeSingleLine(b.TaglineZH)
	b.TaglineEN = sanitizeSingleLine(b.TaglineEN)
	b.DataDirName = sanitizePathComponent(b.DataDirName)
	if b.DataDirName == "" {
		b.DataDirName = sanitizePathComponent(b.AppName)
	}
	if b.DataDirName == "" {
		b.DataDirName = "PrismDock"
	}
	b.AutostartKey = sanitizePathComponent(b.AutostartKey)
	if b.AutostartKey == "" {
		b.AutostartKey = b.DataDirName
	}
	b.ContextMenuKey = sanitizePathComponent(b.ContextMenuKey)
	if b.ContextMenuKey == "" {
		b.ContextMenuKey = b.DataDirName + "Share"
	}
	b.ServiceName = sanitizePathComponent(b.ServiceName)
	if b.ServiceName == "" {
		b.ServiceName = b.DataDirName + "Service"
	}
	b.ServiceDisplayName = sanitizeSingleLine(b.ServiceDisplayName)
	if b.ServiceDisplayName == "" {
		b.ServiceDisplayName = b.AppName + " Privilege Service"
	}
	b.ServicePipeName = sanitizeSlug(b.ServicePipeName)
	if b.ServicePipeName == "" {
		b.ServicePipeName = b.ID + "-service"
	}
	b.Publisher = sanitizeSingleLine(b.Publisher)
	if b.Publisher == "" {
		b.Publisher = b.AppName
	}
	return b
}

// Load starts from Default() and overlays each existing JSON file in order.
// Missing files are ignored; malformed JSON returns an error.
func Load(overridePaths ...string) (Brand, error) {
	b := Default()
	for _, p := range overridePaths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return b, fmt.Errorf("read brand override: %w", err)
		}
		var over Brand
		if err := json.Unmarshal(raw, &over); err != nil {
			return b, fmt.Errorf("parse brand override: %w", err)
		}
		b = Merge(b, over)
	}
	return b, nil
}

// ExplorerLabel returns the localized Explorer right-click menu title for this brand.
func (b Brand) ExplorerLabel() string {
	name := strings.TrimSpace(b.AppName)
	if name == "" {
		name = "PrismDock"
	}
	return "使用 " + name + " 发送"
}

// PipePath returns the full Windows Named Pipe path for the privilege service.
func (b Brand) PipePath() string {
	name := sanitizeSlug(b.ServicePipeName)
	if name == "" {
		name = "prismdock-service"
	}
	return `\\.\pipe\` + name
}

func sanitizeSingleLine(v string) string {
	v = strings.TrimSpace(v)
	v = strings.ReplaceAll(v, "\r", " ")
	v = strings.ReplaceAll(v, "\n", " ")
	return strings.TrimSpace(v)
}

func sanitizePathComponent(v string) string {
	v = sanitizeSingleLine(v)
	if v == "" {
		return ""
	}
	var sb strings.Builder
	for _, r := range v {
		switch {
		case r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|' || r == 0:
			continue
		default:
			sb.WriteRune(r)
		}
	}
	out := strings.Trim(strings.TrimSpace(sb.String()), ".")
	if out == "" || out == "." || out == ".." {
		return ""
	}
	return out
}

func sanitizeSlug(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	var sb strings.Builder
	for _, r := range v {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			sb.WriteRune(r)
		}
	}
	return strings.Trim(sb.String(), "-_")
}
