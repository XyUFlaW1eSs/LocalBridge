package native

import (
	"errors"
	"fmt"
	"strings"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/modules/settings"
)

const (
	autoStartKey              = `Software\Microsoft\Windows\CurrentVersion\Run`
	explorerKey               = `Software\Classes\*\shell\LocalBridgeShare\command`
	explorerMenuKey           = `Software\Classes\*\shell\LocalBridgeShare`
	explorerShellKey          = `Software\Classes\*\shell\LocalBridgeShare\shell`
	explorerShareKey          = `Software\Classes\*\shell\LocalBridgeShare\shell\01_FileTransfer`
	explorerShareCommandKey   = `Software\Classes\*\shell\LocalBridgeShare\shell\01_FileTransfer\command`
	explorerAirDropKey        = `Software\Classes\*\shell\LocalBridgeShare\shell\02_AirDrop`
	explorerAirDropCommandKey = `Software\Classes\*\shell\LocalBridgeShare\shell\02_AirDrop\command`
	registryValue             = "LocalBridge"
	explorerLabel             = "使用 LocalBridge 发送"
	explorerShareLabel        = "局域网文件传输"
	explorerAirDropLabel      = "AirDrop 隔空投送"
)

type Registry interface {
	SetString(key, name, value string) error
	DeleteValue(key, name string) error
	DeleteKey(key string) error
}

func SyncRegistry(reg Registry, executable, configPath string, value settings.Settings) error {
	if reg == nil {
		return errors.New("registry backend is nil")
	}
	if strings.TrimSpace(executable) == "" {
		return errors.New("native executable path is empty")
	}
	autoCommand, err := windowsCommand(executable, configPath, "")
	if err != nil {
		return err
	}
	if value.AutoStart {
		if err := reg.SetString(autoStartKey, registryValue, autoCommand); err != nil {
			return fmt.Errorf("enable auto-start: %w", err)
		}
	} else if err := reg.DeleteValue(autoStartKey, registryValue); err != nil && !errors.Is(err, ErrRegistryNotFound) {
		return fmt.Errorf("disable auto-start: %w", err)
	}
	shareCommand, err := windowsCommand(executable, configPath, "-share %*")
	if err != nil {
		return err
	}
	airDropCommand, err := windowsCommand(executable, configPath, "-airdrop-send %*")
	if err != nil {
		return err
	}
	if value.ExplorerContextMenu {
		// Remove legacy flat menu default value and direct command subkey so Windows displays cascading SubCommands.
		if err := reg.DeleteValue(explorerMenuKey, ""); err != nil && !errors.Is(err, ErrRegistryNotFound) {
			return fmt.Errorf("clean legacy Explorer context-menu label: %w", err)
		}
		if err := reg.DeleteKey(explorerKey); err != nil && !errors.Is(err, ErrRegistryNotFound) {
			return fmt.Errorf("clean legacy Explorer context-menu command: %w", err)
		}
		if err := reg.SetString(explorerMenuKey, "MUIVerb", explorerLabel); err != nil {
			return fmt.Errorf("set Explorer context-menu label: %w", err)
		}
		if err := reg.SetString(explorerMenuKey, "Icon", executable); err != nil {
			return fmt.Errorf("set Explorer context-menu icon: %w", err)
		}
		if err := reg.SetString(explorerMenuKey, "SubCommands", ""); err != nil {
			return fmt.Errorf("enable Explorer cascading submenu: %w", err)
		}
		if err := reg.SetString(explorerMenuKey, "MultiSelectModel", "Player"); err != nil {
			return fmt.Errorf("set Explorer multi-select mode: %w", err)
		}
		subEntries := []struct {
			menuKey    string
			commandKey string
			label      string
			command    string
		}{
			{explorerShareKey, explorerShareCommandKey, explorerShareLabel, shareCommand},
			{explorerAirDropKey, explorerAirDropCommandKey, explorerAirDropLabel, airDropCommand},
		}
		for _, entry := range subEntries {
			if err := reg.SetString(entry.menuKey, "MUIVerb", entry.label); err != nil {
				return fmt.Errorf("set Explorer submenu label: %w", err)
			}
			if err := reg.SetString(entry.menuKey, "Icon", executable); err != nil {
				return fmt.Errorf("set Explorer submenu icon: %w", err)
			}
			if err := reg.SetString(entry.menuKey, "MultiSelectModel", "Player"); err != nil {
				return fmt.Errorf("set Explorer submenu multi-select mode: %w", err)
			}
			if err := reg.SetString(entry.commandKey, "", entry.command); err != nil {
				return fmt.Errorf("set Explorer submenu command: %w", err)
			}
		}
	} else {
		// Delete keys leaf-to-root because Windows RegDeleteKey requires empty keys.
		for _, key := range []string{
			explorerShareCommandKey,
			explorerShareKey,
			explorerAirDropCommandKey,
			explorerAirDropKey,
			explorerShellKey,
			explorerKey,
			explorerMenuKey,
		} {
			if err := reg.DeleteKey(key); err != nil && !errors.Is(err, ErrRegistryNotFound) {
				return fmt.Errorf("disable Explorer context menu (%s): %w", key, err)
			}
		}
	}
	return nil
}

var ErrRegistryNotFound = errors.New("registry value not found")

func windowsCommand(executable, configPath, suffix string) (string, error) {
	command, err := quoteWindowsArg(executable)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(configPath) != "" {
		quoted, err := quoteWindowsArg(configPath)
		if err != nil {
			return "", err
		}
		command += " -config " + quoted
	}
	if suffix != "" {
		command += " " + suffix
	}
	return command, nil
}

func quoteWindowsArg(value string) (string, error) {
	if value == "" {
		return `""`, nil
	}
	if strings.IndexAny(value, "\r\n") >= 0 {
		return "", errors.New("command argument contains a newline")
	}
	quoted := `"`
	backslashes := 0
	for _, char := range value {
		switch char {
		case '\\':
			backslashes++
		case '"':
			quoted += strings.Repeat("\\", backslashes*2+1) + `"`
			backslashes = 0
		default:
			if backslashes > 0 {
				quoted += strings.Repeat("\\", backslashes)
				backslashes = 0
			}
			quoted += string(char)
		}
	}
	if backslashes > 0 {
		quoted += strings.Repeat("\\", backslashes*2)
	}
	return quoted + `"`, nil
}
