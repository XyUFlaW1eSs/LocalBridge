package procbridge

import (
	"fmt"
	"strings"
)

// PluginConfig holds LocalBridge-side hosting and connection configuration for ProcBridge.
// Rules and upstreams remain single-source-of-truth inside ProcBridge's own config.json.
type PluginConfig struct {
	DisplayName      string `json:"display_name"`
	APIPort          int    `json:"api_port"`
	RuntimeDir       string `json:"runtime_dir"`
	AutoStartSidecar bool   `json:"auto_start_sidecar"`
	StopOnDisable    bool   `json:"stop_on_disable"`
	DataDirName      string `json:"data_dir_name"`
}

func DefaultPluginConfig() PluginConfig {
	return PluginConfig{
		DisplayName:      "ProcBridge 进程代理",
		APIPort:          39200,
		RuntimeDir:       "",
		AutoStartSidecar: true,
		StopOnDisable:    true,
		DataDirName:      "ProcBridge",
	}
}

func ParsePluginConfig(raw map[string]any) PluginConfig {
	cfg := DefaultPluginConfig()
	if raw == nil {
		return cfg
	}
	if v, ok := raw["display_name"].(string); ok && strings.TrimSpace(v) != "" {
		cfg.DisplayName = strings.TrimSpace(v)
	}
	if v, ok := asInt(raw["api_port"]); ok && v >= 1024 && v <= 65535 {
		cfg.APIPort = v
	}
	if v, ok := raw["runtime_dir"].(string); ok {
		cfg.RuntimeDir = strings.TrimSpace(v)
	}
	if v, ok := raw["auto_start_sidecar"].(bool); ok {
		cfg.AutoStartSidecar = v
	}
	if v, ok := raw["stop_on_disable"].(bool); ok {
		cfg.StopOnDisable = v
	}
	if v, ok := raw["data_dir_name"].(string); ok && strings.TrimSpace(v) != "" {
		cfg.DataDirName = strings.TrimSpace(v)
	}
	return cfg
}

func ValidateConfigMap(raw map[string]any) (map[string]any, error) {
	cfg := ParsePluginConfig(raw)
	if v, exists := raw["api_port"]; exists {
		port, ok := asInt(v)
		if !ok || port < 1024 || port > 65535 {
			return nil, fmt.Errorf("api_port must be between 1024 and 65535")
		}
		cfg.APIPort = port
	}
	if strings.ContainsRune(cfg.RuntimeDir, 0) || strings.Contains(cfg.RuntimeDir, "..") {
		return nil, fmt.Errorf("invalid runtime_dir")
	}
	return map[string]any{
		"display_name":       cfg.DisplayName,
		"api_port":           cfg.APIPort,
		"runtime_dir":        cfg.RuntimeDir,
		"auto_start_sidecar": cfg.AutoStartSidecar,
		"stop_on_disable":    cfg.StopOnDisable,
		"data_dir_name":      cfg.DataDirName,
	}, nil
}

func asInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	default:
		return 0, false
	}
}
