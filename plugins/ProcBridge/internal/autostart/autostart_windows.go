//go:build windows

package autostart

import (
	"fmt"
	"os/exec"
	"strings"

	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/config"
	"golang.org/x/sys/windows/registry"
)

const runKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`

// Sync applies or removes Windows auto-start registration based on cfg.
func Sync(autostartKey string, exePath string, dataDir string, cfg config.AutoStartConfig, autoStartEngine bool) error {
	keyName := strings.TrimSpace(autostartKey)
	if keyName == "" {
		keyName = "ProcBridge"
	}
	taskName := TaskName(keyName)

	// Always clear both mechanisms first when disabling or switching modes.
	removeHKCURun(keyName)
	removeScheduledTask(taskName)

	if !cfg.Enabled {
		return nil
	}

	args := make([]string, 0, 5)
	if cfg.MinimizeToTray {
		args = append(args, "-minimized")
	}
	if autoStartEngine {
		args = append(args, "-auto-start-engine")
	}
	if strings.TrimSpace(dataDir) != "" {
		args = append(args, "-data-dir", dataDir)
	}

	if cfg.Mode == config.AutoStartElevatedTask {
		cmdLine := BuildRunCommand(exePath, args)
		cmd := exec.Command("schtasks.exe",
			"/Create", "/F",
			"/TN", taskName,
			"/TR", cmdLine,
			"/SC", "ONLOGON",
			"/RL", "HIGHEST",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("create elevated scheduled task (requires admin): %s (%w)", strings.TrimSpace(string(out)), err)
		}
		return nil
	}

	// Default HKCU Run registry entry (non-elevated)
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open HKCU Run key: %w", err)
	}
	defer k.Close()
	if err := k.SetStringValue(keyName, BuildRunCommand(exePath, args)); err != nil {
		return fmt.Errorf("write HKCU Run value: %w", err)
	}
	return nil
}

func removeHKCURun(keyName string) {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	_ = k.DeleteValue(keyName)
}

func removeScheduledTask(taskName string) {
	_ = exec.Command("schtasks.exe", "/Delete", "/F", "/TN", taskName).Run()
}
