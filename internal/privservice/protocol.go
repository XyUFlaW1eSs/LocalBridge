package privservice

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	StartupModeAuto     = "auto"
	StartupModeOnDemand = "on_demand"

	ActionPing           = "ping"
	ActionStatus         = "status"
	ActionStartPlugin    = "start_plugin"
	ActionStopPlugin     = "stop_plugin"
	ActionPluginStatus   = "plugin_status"
	ActionServiceControl = "service_control"
	ActionSetStartupMode = "set_startup_mode"
	ActionRunScript      = "run_script"
)

var (
	pluginIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

	// Allowlisted Windows services that plugins may control via PrismDockService.
	allowedControlledServices = map[string]struct{}{
		"nekodropservice": {},
	}

	// Allowlisted maintenance scripts that plugins may run elevated via PrismDockService.
	allowedScriptsByPlugin = map[string]map[string]struct{}{
		"airdrop": {
			"install-airdrop.ps1":   {},
			"uninstall-airdrop.ps1": {},
		},
	}

	// Allowlisted CLI flags per plugin maintenance script.
	allowedScriptValueFlags = map[string]map[string]struct{}{
		"airdrop": {
			"-TargetDir": {},
			"-StageDir":  {},
		},
	}
	allowedScriptBoolFlags = map[string]map[string]struct{}{
		"airdrop": {
			"-RepairOnly":    {},
			"-ForceTakeover": {},
			"-DeleteFiles":   {},
			"-Force":         {},
		},
	}
)

// ServiceConfig is persisted under %ProgramData%\<DataDirName>\service.json by the elevated installer.
type ServiceConfig struct {
	ServiceName  string   `json:"service_name"`
	PipeName     string   `json:"pipe_name"`
	StartupMode  string   `json:"startup_mode"`
	AllowedRoots []string `json:"allowed_roots"`
}

// ManagedPlugin describes a child plugin process supervised by PrismDockService.
type ManagedPlugin struct {
	PluginID  string    `json:"plugin_id"`
	Running   bool      `json:"running"`
	PID       int       `json:"pid,omitempty"`
	StartedAt time.Time `json:"started_at,omitempty"`
	LastError string    `json:"last_error,omitempty"`
}

// ServiceStatus is the sanitized status snapshot exposed to the desktop GUI and HTTP API.
type ServiceStatus struct {
	Supported       bool            `json:"supported"`
	BinaryAvailable bool            `json:"binary_available"`
	Installed       bool            `json:"installed"`
	Running         bool            `json:"running"`
	Connected       bool            `json:"connected"`
	ServiceName     string          `json:"service_name"`
	StartupMode     string          `json:"startup_mode"`
	Version         string          `json:"version,omitempty"`
	PID             int             `json:"pid,omitempty"`
	UptimeSeconds   int64           `json:"uptime_seconds,omitempty"`
	ManagedPlugins  []ManagedPlugin `json:"managed_plugins"`
	LastError       string          `json:"last_error,omitempty"`
}

// Request is a single JSON-line IPC command sent from the desktop app to PrismDockService.
type Request struct {
	Token         string            `json:"token"`
	Action        string            `json:"action"`
	PluginID      string            `json:"plugin_id,omitempty"`
	ExePath       string            `json:"exe_path,omitempty"`
	Args          []string          `json:"args,omitempty"`
	WorkDir       string            `json:"work_dir,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	TargetService string            `json:"target_service,omitempty"`
	ServiceAction string            `json:"service_action,omitempty"`
	StartupMode   string            `json:"startup_mode,omitempty"`
	ScriptPath    string            `json:"script_path,omitempty"`
}

// Response is a single JSON-line IPC response returned by PrismDockService.
type Response struct {
	OK             bool            `json:"ok"`
	Error          string          `json:"error,omitempty"`
	Version        string          `json:"version,omitempty"`
	ServiceName    string          `json:"service_name,omitempty"`
	StartupMode    string          `json:"startup_mode,omitempty"`
	PID            int             `json:"pid,omitempty"`
	UptimeSeconds  int64           `json:"uptime_seconds,omitempty"`
	ManagedPlugins []ManagedPlugin `json:"managed_plugins,omitempty"`
	Plugin         *ManagedPlugin  `json:"plugin,omitempty"`
	ServiceRunning bool            `json:"service_running,omitempty"`
	ExitCode       int             `json:"exit_code,omitempty"`
	Output         string          `json:"output,omitempty"`
}

// NormalizeStartupMode validates and normalizes the service startup mode.
func NormalizeStartupMode(mode string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", StartupModeAuto:
		return StartupModeAuto, nil
	case StartupModeOnDemand, "manual", "follow_app":
		return StartupModeOnDemand, nil
	default:
		return "", fmt.Errorf("invalid startup_mode %q (want %q or %q)", mode, StartupModeAuto, StartupModeOnDemand)
	}
}

// ValidatePluginID ensures plugin identifiers are safe slugs.
func ValidatePluginID(id string) error {
	if !pluginIDPattern.MatchString(strings.TrimSpace(id)) {
		return fmt.Errorf("invalid plugin_id %q", id)
	}
	return nil
}

// ValidateControlledService ensures only allowlisted companion services can be controlled.
func ValidateControlledService(name string) error {
	key := strings.ToLower(strings.TrimSpace(name))
	if _, ok := allowedControlledServices[key]; !ok {
		return fmt.Errorf("service %q is not in the privilege service allowlist", name)
	}
	return nil
}

// ValidatePluginExecutable checks that exePath is a clean, absolute, non-UNC,
// non-symlink executable strictly under one of allowedRoots.
func ValidatePluginExecutable(pluginID, exePath string, allowedRoots []string) (string, error) {
	if err := ValidatePluginID(pluginID); err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(exePath)
	if trimmed == "" {
		return "", errors.New("exe_path must not be empty")
	}
	if strings.ContainsRune(trimmed, 0) {
		return "", errors.New("exe_path contains null byte")
	}
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, "//") {
		return "", errors.New("UNC executable paths are not allowed")
	}
	absExe, err := filepath.Abs(filepath.Clean(trimmed))
	if err != nil {
		return "", fmt.Errorf("resolve exe_path: %w", err)
	}
	if !strings.EqualFold(filepath.Ext(absExe), ".exe") {
		return "", errors.New("plugin executable must have .exe extension")
	}
	info, err := os.Lstat(absExe)
	if err != nil {
		return "", fmt.Errorf("inspect plugin executable: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", errors.New("plugin executable must be a regular non-symlink file")
	}
	for _, root := range allowedRoots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		absRoot, err := filepath.Abs(filepath.Clean(root))
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(absRoot, absExe)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		// Require executable to live under a plugins subdirectory of the trusted root.
		slashRel := strings.ToLower(filepath.ToSlash(rel))
		if strings.HasPrefix(slashRel, "plugins/") {
			return absExe, nil
		}
	}
	return "", errors.New("plugin executable is outside trusted plugin roots")
}

// ValidatePluginScript checks that scriptPath is an allowlisted PowerShell script
// located strictly inside a trusted plugin root (no symlinks, UNC paths, or traversal).
func ValidatePluginScript(pluginID, scriptPath string, allowedRoots []string) (string, error) {
	if err := ValidatePluginID(pluginID); err != nil {
		return "", err
	}
	allowedNames, ok := allowedScriptsByPlugin[pluginID]
	if !ok {
		return "", fmt.Errorf("plugin %q has no allowlisted elevated scripts", pluginID)
	}
	trimmed := strings.TrimSpace(scriptPath)
	if trimmed == "" {
		return "", errors.New("script_path must not be empty")
	}
	if strings.ContainsRune(trimmed, 0) {
		return "", errors.New("script_path contains null byte")
	}
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, "//") {
		return "", errors.New("UNC script paths are not allowed")
	}
	absScript, err := filepath.Abs(filepath.Clean(trimmed))
	if err != nil {
		return "", fmt.Errorf("resolve script_path: %w", err)
	}
	if !strings.EqualFold(filepath.Ext(absScript), ".ps1") {
		return "", errors.New("plugin script must have .ps1 extension")
	}
	baseName := strings.ToLower(filepath.Base(absScript))
	if _, ok := allowedNames[baseName]; !ok {
		return "", fmt.Errorf("script %q is not allowlisted for plugin %q", filepath.Base(absScript), pluginID)
	}
	info, err := os.Lstat(absScript)
	if err != nil {
		return "", fmt.Errorf("inspect plugin script: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", errors.New("plugin script must be a regular non-symlink file")
	}
	for _, root := range allowedRoots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		absRoot, err := filepath.Abs(filepath.Clean(root))
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(absRoot, absScript)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		slashRel := strings.ToLower(filepath.ToSlash(rel))
		if strings.HasPrefix(slashRel, "plugins/") {
			return absScript, nil
		}
	}
	return "", errors.New("plugin script is outside trusted plugin roots")
}

// ValidateScriptArgs ensures only allowlisted flags and safe local directory paths are passed.
func ValidateScriptArgs(pluginID string, args []string) error {
	valFlags := allowedScriptValueFlags[pluginID]
	boolFlags := allowedScriptBoolFlags[pluginID]
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.ContainsRune(arg, 0) {
			return errors.New("script argument contains null byte")
		}
		if _, ok := boolFlags[arg]; ok {
			continue
		}
		if _, ok := valFlags[arg]; ok {
			if i+1 >= len(args) {
				return fmt.Errorf("script flag %q requires a value", arg)
			}
			val := strings.TrimSpace(args[i+1])
			if val == "" || strings.ContainsRune(val, 0) {
				return fmt.Errorf("script flag %q has empty or invalid value", arg)
			}
			if strings.HasPrefix(val, `\\`) || strings.HasPrefix(val, "//") {
				return fmt.Errorf("script flag %q must not use a UNC path", arg)
			}
			for _, seg := range strings.FieldsFunc(val, func(r rune) bool { return r == '/' || r == '\\' }) {
				if seg == ".." {
					return fmt.Errorf("script flag %q must not contain parent directory traversal", arg)
				}
			}
			if !filepath.IsAbs(filepath.Clean(val)) {
				return fmt.Errorf("script flag %q must be an absolute path", arg)
			}
			i++
			continue
		}
		return fmt.Errorf("script argument %q is not allowlisted for plugin %q", arg, pluginID)
	}
	return nil
}

// ConstantTimeTokenEqual compares IPC authentication tokens safely.
func ConstantTimeTokenEqual(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// GenerateToken creates a 256-bit random hex IPC token.
func GenerateToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

// ProgramDataDir returns %ProgramData%\<dataDirName> (or fallback temp dir on non-Windows).
func ProgramDataDir(dataDirName string) string {
	name := strings.TrimSpace(dataDirName)
	if name == "" {
		name = "PrismDock"
	}
	if pd := strings.TrimSpace(os.Getenv("ProgramData")); pd != "" {
		return filepath.Join(pd, name)
	}
	return filepath.Join(os.TempDir(), name)
}

func TokenPath(dataDirName string) string {
	return filepath.Join(ProgramDataDir(dataDirName), "service.token")
}

func ConfigPath(dataDirName string) string {
	return filepath.Join(ProgramDataDir(dataDirName), "service.json")
}

func ReadToken(dataDirName string) string {
	raw, err := os.ReadFile(TokenPath(dataDirName))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func LoadServiceConfig(dataDirName string) (ServiceConfig, error) {
	raw, err := os.ReadFile(ConfigPath(dataDirName))
	if err != nil {
		return ServiceConfig{}, err
	}
	var cfg ServiceConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return ServiceConfig{}, err
	}
	return cfg, nil
}

func SaveServiceConfig(dataDirName string, cfg ServiceConfig) error {
	dir := ProgramDataDir(dataDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := ConfigPath(dataDirName) + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, ConfigPath(dataDirName))
}
