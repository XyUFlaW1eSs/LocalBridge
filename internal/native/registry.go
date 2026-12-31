package native

import (
	"errors"
	"fmt"
	"strings"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/brand"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/modules/settings"
)

const (
	autoStartKey         = `Software\Microsoft\Windows\CurrentVersion\Run`
	legacyRegistryValue  = "LocalBridge"
	legacyContextMenuKey = "LocalBridgeShare"
	explorerShareLabel   = "局域网文件传输"
	explorerAirDropLabel = "AirDrop 隔空投送"
)

type explorerMenuPaths struct {
	menuKey           string
	legacyCmdKey      string
	shellKey          string
	shareKey          string
	shareCommandKey   string
	airDropKey        string
	airDropCommandKey string
}

func buildExplorerPaths(contextMenuKey string) explorerMenuPaths {
	menuKey := `Software\Classes\*\shell\` + contextMenuKey
	shellKey := menuKey + `\shell`
	shareKey := shellKey + `\01_FileTransfer`
	airDropKey := shellKey + `\02_AirDrop`
	return explorerMenuPaths{
		menuKey:           menuKey,
		legacyCmdKey:      menuKey + `\command`,
		shellKey:          shellKey,
		shareKey:          shareKey,
		shareCommandKey:   shareKey + `\command`,
		airDropKey:        airDropKey,
		airDropCommandKey: airDropKey + `\command`,
	}
}

func activeRegistryKeys() (runValueName string, paths explorerMenuPaths, label string) {
	b := brand.Current()
	return b.AutostartKey, buildExplorerPaths(b.ContextMenuKey), b.ExplorerLabel()
}

type Registry interface {
	SetString(key, name, value string) error
	DeleteValue(key, name string) error
	DeleteKey(key string) error
}

func deleteExplorerTree(reg Registry, p explorerMenuPaths) error {
	for _, key := range []string{
		p.shareCommandKey,
		p.shareKey,
		p.airDropCommandKey,
		p.airDropKey,
		p.shellKey,
		p.legacyCmdKey,
		p.menuKey,
	} {
		if err := reg.DeleteKey(key); err != nil && !errors.Is(err, ErrRegistryNotFound) {
			return fmt.Errorf("disable Explorer context menu (%s): %w", key, err)
		}
	}
	return nil
}

func SyncRegistry(reg Registry, executable, configPath string, value settings.Settings) error {
	if reg == nil {
		return errors.New("registry backend is nil")
	}
	if strings.TrimSpace(executable) == "" {
		return errors.New("native executable path is empty")
	}
	runValueName, paths, menuLabel := activeRegistryKeys()
	b := brand.Current()

	autoCommand, err := windowsCommand(executable, configPath, "")
	if err != nil {
		return err
	}
	if value.AutoStart {
		if err := reg.SetString(autoStartKey, runValueName, autoCommand); err != nil {
			return fmt.Errorf("enable auto-start: %w", err)
		}
	} else if err := reg.DeleteValue(autoStartKey, runValueName); err != nil && !errors.Is(err, ErrRegistryNotFound) {
		return fmt.Errorf("disable auto-start: %w", err)
	}
	// Clean legacy LocalBridge Run entry when rebranded so only one entry exists.
	if !strings.EqualFold(runValueName, legacyRegistryValue) {
		_ = reg.DeleteValue(autoStartKey, legacyRegistryValue)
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
		if err := reg.DeleteValue(paths.menuKey, ""); err != nil && !errors.Is(err, ErrRegistryNotFound) {
			return fmt.Errorf("clean legacy Explorer context-menu label: %w", err)
		}
		if err := reg.DeleteKey(paths.legacyCmdKey); err != nil && !errors.Is(err, ErrRegistryNotFound) {
			return fmt.Errorf("clean legacy Explorer context-menu command: %w", err)
		}
		if err := reg.SetString(paths.menuKey, "MUIVerb", menuLabel); err != nil {
			return fmt.Errorf("set Explorer context-menu label: %w", err)
		}
		if err := reg.SetString(paths.menuKey, "Icon", executable); err != nil {
			return fmt.Errorf("set Explorer context-menu icon: %w", err)
		}
		if err := reg.SetString(paths.menuKey, "SubCommands", ""); err != nil {
			return fmt.Errorf("enable Explorer cascading submenu: %w", err)
		}
		if err := reg.SetString(paths.menuKey, "MultiSelectModel", "Player"); err != nil {
			return fmt.Errorf("set Explorer multi-select mode: %w", err)
		}
		subEntries := []struct {
			menuKey    string
			commandKey string
			label      string
			command    string
		}{
			{paths.shareKey, paths.shareCommandKey, explorerShareLabel, shareCommand},
			{paths.airDropKey, paths.airDropCommandKey, explorerAirDropLabel, airDropCommand},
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
		if err := deleteExplorerTree(reg, paths); err != nil {
			return err
		}
	}
	// Clean legacy LocalBridgeShare context menu tree when rebranded.
	if !strings.EqualFold(b.ContextMenuKey, legacyContextMenuKey) {
		_ = deleteExplorerTree(reg, buildExplorerPaths(legacyContextMenuKey))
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
