package brand

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

//go:embed default_brand.json
var defaultBrandJSON []byte

// Compile-time ldflags overrides for build-time rebranding.
var (
	BuildAppName       string
	BuildDisplayNameZH string
	BuildDisplayNameEN string
)

// Brand holds decoupled product naming and display metadata.
type Brand struct {
	ID            string `json:"id"`
	AppName       string `json:"app_name"`
	DisplayNameZH string `json:"display_name_zh"`
	DisplayNameEN string `json:"display_name_en"`
	DescriptionZH string `json:"description_zh"`
	DescriptionEN string `json:"description_en"`
	AutostartKey  string `json:"autostart_key"`
	DataDirName   string `json:"data_dir_name"`
}

// Default returns the embedded default brand merged with any compile-time ldflags overrides.
func Default() Brand {
	var b Brand
	if err := json.Unmarshal(defaultBrandJSON, &b); err != nil {
		b = Brand{
			ID:            "procbridge",
			AppName:       "ProcBridge",
			DisplayNameZH: "ProcBridge 进程代理",
			DisplayNameEN: "ProcBridge Process Proxy",
			DescriptionZH: "轻量级 Windows 进程级透明代理工具",
			DescriptionEN: "Lightweight Windows per-process transparent proxy",
			AutostartKey:  "ProcBridge",
			DataDirName:   "ProcBridge",
		}
	}
	b = Merge(b, Brand{
		AppName:       BuildAppName,
		DisplayNameZH: BuildDisplayNameZH,
		DisplayNameEN: BuildDisplayNameEN,
	})
	return Normalize(b)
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
	if v := strings.TrimSpace(override.DescriptionZH); v != "" {
		out.DescriptionZH = v
	}
	if v := strings.TrimSpace(override.DescriptionEN); v != "" {
		out.DescriptionEN = v
	}
	if v := strings.TrimSpace(override.AutostartKey); v != "" {
		out.AutostartKey = v
	}
	if v := strings.TrimSpace(override.DataDirName); v != "" {
		out.DataDirName = v
	}
	return Normalize(out)
}

// Normalize ensures derived fallback fields are populated when omitted.
func Normalize(b Brand) Brand {
	if strings.TrimSpace(b.ID) == "" {
		b.ID = "procbridge"
	}
	if strings.TrimSpace(b.AppName) == "" {
		b.AppName = "ProcBridge"
	}
	if strings.TrimSpace(b.DisplayNameZH) == "" {
		b.DisplayNameZH = b.AppName
	}
	if strings.TrimSpace(b.DisplayNameEN) == "" {
		b.DisplayNameEN = b.AppName
	}
	if strings.TrimSpace(b.AutostartKey) == "" {
		b.AutostartKey = b.AppName
	}
	if strings.TrimSpace(b.DataDirName) == "" {
		b.DataDirName = b.AppName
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
