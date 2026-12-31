package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/brand"
)

const CurrentVersion = 1

type MatchType string

const (
	MatchProcessName MatchType = "process_name"
	MatchProcessPath MatchType = "process_path"
)

type Protocol string

const (
	ProtocolTCP  Protocol = "tcp"
	ProtocolUDP  Protocol = "udp"
	ProtocolBoth Protocol = "both"
)

type Action string

const (
	ActionProxy  Action = "proxy"
	ActionDirect Action = "direct"
	ActionBlock  Action = "block"
)

type UpstreamType string

const (
	UpstreamSOCKS5 UpstreamType = "socks5"
	UpstreamHTTP   UpstreamType = "http"
)

type EngineMode string

const (
	EngineModeWinDivert EngineMode = "windivert"
	EngineModeDryRun    EngineMode = "dry_run"
)

type AutoStartMode string

const (
	AutoStartHKCURun      AutoStartMode = "hkcu_run"
	AutoStartElevatedTask AutoStartMode = "elevated_task"
)

type TrafficLogGranularity string

const (
	TrafficLogHourly TrafficLogGranularity = "hourly"
	TrafficLogDaily  TrafficLogGranularity = "daily"
)

type TrafficLogConfig struct {
	Enabled     bool                  `json:"enabled"`
	Granularity TrafficLogGranularity `json:"granularity"`
	LogDir      string                `json:"log_dir"`
}

type APIConfig struct {
	Listen                string `json:"listen"`
	DisableAuthOnLoopback bool   `json:"disable_auth_on_loopback"`
}

type EngineConfig struct {
	Mode                EngineMode `json:"mode"`
	AutoStartEngine     bool       `json:"auto_start_engine"`
	BypassLAN           bool       `json:"bypass_lan"`
	InterceptDNS        bool       `json:"intercept_dns"`
	FakeIPCIDR          string     `json:"fake_ip_cidr"`
	BlockIPv6ForProxied bool       `json:"block_ipv6_for_proxied"`
	SniffDomain         bool       `json:"sniff_domain"`
	UDPEnabled          bool       `json:"udp_enabled"`
	WinDivertDir        string     `json:"windivert_dir"`
	ExcludedProcesses   []string   `json:"excluded_processes"`
}

type AutoStartConfig struct {
	Enabled        bool          `json:"enabled"`
	Mode           AutoStartMode `json:"mode"`
	MinimizeToTray bool          `json:"minimize_to_tray"`
}

type Upstream struct {
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	Type      UpstreamType `json:"type"`
	Host      string       `json:"host"`
	Port      int          `json:"port"`
	Username  string       `json:"username,omitempty"`
	Password  string       `json:"password,omitempty"`
	Enabled   bool         `json:"enabled"`
	IsDefault bool         `json:"is_default"`
}

type Rule struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Enabled     bool      `json:"enabled"`
	Priority    int       `json:"priority"`
	MatchType   MatchType `json:"match_type"`
	Pattern     string    `json:"pattern"`
	Protocol    Protocol  `json:"protocol"`
	RemotePort  string    `json:"remote_port,omitempty"`
	Action      Action    `json:"action"`
	UpstreamID  string    `json:"upstream_id,omitempty"`
	SniffDomain bool      `json:"sniff_domain"`
	Note        string    `json:"note,omitempty"`
}

type Config struct {
	Version    int              `json:"version"`
	Brand      brand.Brand      `json:"brand"`
	API        APIConfig        `json:"api"`
	Engine     EngineConfig     `json:"engine"`
	AutoStart  AutoStartConfig  `json:"autostart"`
	TrafficLog TrafficLogConfig `json:"traffic_log"`
	Upstreams  []Upstream       `json:"upstreams"`
	Rules      []Rule           `json:"rules"`
}

// Default returns a ready-to-use default configuration tailored for Clash Verge dual-port routing.
func Default() Config {
	return Config{
		Version: CurrentVersion,
		Brand:   brand.Default(),
		API: APIConfig{
			Listen:                "127.0.0.1:39200",
			DisableAuthOnLoopback: false,
		},
		Engine: EngineConfig{
			Mode:                EngineModeWinDivert,
			AutoStartEngine:     false,
			BypassLAN:           true,
			InterceptDNS:        true,
			FakeIPCIDR:          "198.19.0.0/16",
			BlockIPv6ForProxied: true,
			SniffDomain:         true,
			UDPEnabled:          true,
			WinDivertDir:        "",
			ExcludedProcesses: []string{
				"verge-mihomo.exe",
				"verge-mihomo-alpha.exe",
				"clash-verge.exe",
				"mihomo.exe",
				"clash.exe",
				"localbridge.exe",
			},
		},
		AutoStart: AutoStartConfig{
			Enabled:        false,
			Mode:           AutoStartElevatedTask,
			MinimizeToTray: true,
		},
		TrafficLog: TrafficLogConfig{
			Enabled:     true,
			Granularity: TrafficLogHourly,
			LogDir:      "",
		},
		Upstreams: []Upstream{
			{
				ID:        "clash_rule",
				Name:      "Clash 规则分流 (39132)",
				Type:      UpstreamSOCKS5,
				Host:      "127.0.0.1",
				Port:      39132,
				Enabled:   true,
				IsDefault: true,
			},
			{
				ID:        "clash_airport_b",
				Name:      "机场 B 专用入口 (39133)",
				Type:      UpstreamSOCKS5,
				Host:      "127.0.0.1",
				Port:      39133,
				Enabled:   true,
				IsDefault: false,
			},
		},
		Rules: []Rule{},
	}
}

// Normalize fills missing defaults and ensures all slices are non-nil for clean JSON output.
func Normalize(cfg Config) Config {
	def := Default()
	if cfg.Version == 0 {
		cfg.Version = CurrentVersion
	}
	cfg.Brand = brand.Merge(def.Brand, cfg.Brand)
	if strings.TrimSpace(cfg.API.Listen) == "" {
		cfg.API.Listen = def.API.Listen
	}
	if cfg.Engine.Mode == "" {
		cfg.Engine.Mode = def.Engine.Mode
	}
	if strings.TrimSpace(cfg.Engine.FakeIPCIDR) == "" {
		cfg.Engine.FakeIPCIDR = def.Engine.FakeIPCIDR
	}
	if cfg.Engine.ExcludedProcesses == nil {
		cfg.Engine.ExcludedProcesses = append([]string{}, def.Engine.ExcludedProcesses...)
	}
	if cfg.AutoStart.Mode == "" {
		cfg.AutoStart.Mode = def.AutoStart.Mode
	}
	if cfg.TrafficLog.Granularity == "" {
		cfg.TrafficLog.Granularity = def.TrafficLog.Granularity
	}
	cfg.TrafficLog.LogDir = strings.TrimSpace(cfg.TrafficLog.LogDir)
	if cfg.Upstreams == nil {
		cfg.Upstreams = []Upstream{}
	}
	if cfg.Rules == nil {
		cfg.Rules = []Rule{}
	}
	for i := range cfg.Rules {
		if cfg.Rules[i].MatchType == "" {
			cfg.Rules[i].MatchType = MatchProcessName
		}
		if cfg.Rules[i].Protocol == "" {
			cfg.Rules[i].Protocol = ProtocolBoth
		}
		if cfg.Rules[i].Action == "" {
			cfg.Rules[i].Action = ActionProxy
		}
	}
	return cfg
}

// Validate checks schema integrity, port bounds, CIDR syntax, and rule references.
func Validate(cfg Config) error {
	if cfg.Version != CurrentVersion {
		return fmt.Errorf("unsupported config version %d", cfg.Version)
	}
	if _, _, err := net.SplitHostPort(strings.TrimSpace(cfg.API.Listen)); err != nil {
		return fmt.Errorf("invalid api.listen %q: %w", cfg.API.Listen, err)
	}
	switch cfg.Engine.Mode {
	case EngineModeWinDivert, EngineModeDryRun:
	default:
		return fmt.Errorf("invalid engine.mode %q", cfg.Engine.Mode)
	}
	prefix, err := netip.ParsePrefix(strings.TrimSpace(cfg.Engine.FakeIPCIDR))
	if err != nil || !prefix.Addr().Is4() || prefix.Bits() > 24 {
		return fmt.Errorf("invalid engine.fake_ip_cidr %q (must be IPv4 prefix <= /24)", cfg.Engine.FakeIPCIDR)
	}
	switch cfg.AutoStart.Mode {
	case AutoStartHKCURun, AutoStartElevatedTask:
	default:
		return fmt.Errorf("invalid autostart.mode %q", cfg.AutoStart.Mode)
	}
	switch cfg.TrafficLog.Granularity {
	case TrafficLogHourly, TrafficLogDaily:
	default:
		return fmt.Errorf("invalid traffic_log.granularity %q", cfg.TrafficLog.Granularity)
	}

	upstreamIDs := make(map[string]struct{}, len(cfg.Upstreams))
	for _, u := range cfg.Upstreams {
		id := strings.TrimSpace(u.ID)
		if id == "" {
			return errors.New("upstream id must not be empty")
		}
		if _, dup := upstreamIDs[id]; dup {
			return fmt.Errorf("duplicate upstream id %q", id)
		}
		upstreamIDs[id] = struct{}{}
		if u.Type != UpstreamSOCKS5 && u.Type != UpstreamHTTP {
			return fmt.Errorf("upstream %q: unsupported type %q", id, u.Type)
		}
		if strings.TrimSpace(u.Host) == "" {
			return fmt.Errorf("upstream %q: host must not be empty", id)
		}
		if u.Port < 1 || u.Port > 65535 {
			return fmt.Errorf("upstream %q: port %d out of range", id, u.Port)
		}
	}

	ruleIDs := make(map[string]struct{}, len(cfg.Rules))
	for _, r := range cfg.Rules {
		id := strings.TrimSpace(r.ID)
		if id == "" {
			return errors.New("rule id must not be empty")
		}
		if _, dup := ruleIDs[id]; dup {
			return fmt.Errorf("duplicate rule id %q", id)
		}
		ruleIDs[id] = struct{}{}
		if r.MatchType != MatchProcessName && r.MatchType != MatchProcessPath {
			return fmt.Errorf("rule %q: invalid match_type %q", id, r.MatchType)
		}
		if strings.TrimSpace(r.Pattern) == "" {
			return fmt.Errorf("rule %q: pattern must not be empty", id)
		}
		if r.Protocol != ProtocolTCP && r.Protocol != ProtocolUDP && r.Protocol != ProtocolBoth {
			return fmt.Errorf("rule %q: invalid protocol %q", id, r.Protocol)
		}
		switch r.Action {
		case ActionProxy:
			if strings.TrimSpace(r.UpstreamID) != "" {
				if _, ok := upstreamIDs[r.UpstreamID]; !ok {
					return fmt.Errorf("rule %q: references unknown upstream_id %q", id, r.UpstreamID)
				}
			}
		case ActionDirect, ActionBlock:
		default:
			return fmt.Errorf("rule %q: invalid action %q", id, r.Action)
		}
	}
	return nil
}

// Clone deep-copies a Config struct so callers cannot mutate store state.
func Clone(cfg Config) Config {
	out := cfg
	out.Engine.ExcludedProcesses = append([]string{}, cfg.Engine.ExcludedProcesses...)
	out.Upstreams = append([]Upstream{}, cfg.Upstreams...)
	out.Rules = append([]Rule{}, cfg.Rules...)
	return out
}

// ResolveDataDir determines where config.json and api.token live:
// 1) explicitDir flag if non-empty
// 2) <exeDir>/data if <exeDir>/portable.flag exists
// 3) UserConfigDir/<dataDirName> (Windows: %APPDATA%\<dataDirName>)
func ResolveDataDir(explicitDir, exeDir, dataDirName string) string {
	if v := strings.TrimSpace(explicitDir); v != "" {
		return v
	}
	if strings.TrimSpace(exeDir) != "" {
		if _, err := os.Stat(filepath.Join(exeDir, "portable.flag")); err == nil {
			return filepath.Join(exeDir, "data")
		}
	}
	name := strings.TrimSpace(dataDirName)
	if name == "" {
		name = "ProcBridge"
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && strings.TrimSpace(cfgDir) != "" {
		return filepath.Join(cfgDir, name)
	}
	if strings.TrimSpace(exeDir) != "" {
		return filepath.Join(exeDir, "data")
	}
	return filepath.Join(".", "data")
}
