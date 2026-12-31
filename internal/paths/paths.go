package paths

import (
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/config"
)

// Layout describes the resolved user-profile (or portable) directory structure
// for application configuration, persistent state, plugin data, and default receives.
type Layout struct {
	RootDir           string
	DataDir           string
	ConfigFile        string
	BrandFile         string
	PluginsDataDir    string
	DefaultReceiveDir string
	Portable          bool
}

// Resolve determines the unified directory layout for the application:
//  1. PRISMDOCK_DATA_DIR / LOCALBRIDGE_DATA_DIR environment override (if set)
//  2. Portable mode when <exeDir>/portable.flag exists
//  3. User profile config dir (<UserConfigDir>/<dataDirName>, e.g. %APPDATA%\PrismDock)
func Resolve(exeDir, dataDirName string) Layout {
	return resolveWithEnv(exeDir, dataDirName, os.Getenv, os.UserConfigDir, os.UserHomeDir)
}

func resolveWithEnv(
	exeDir, dataDirName string,
	getenv func(string) string,
	userConfigDir func() (string, error),
	userHomeDir func() (string, error),
) Layout {
	name := strings.TrimSpace(dataDirName)
	if name == "" {
		name = "PrismDock"
	}
	exeDir = strings.TrimSpace(exeDir)

	if envDir := strings.TrimSpace(getenv("PRISMDOCK_DATA_DIR")); envDir != "" {
		root := filepath.Clean(envDir)
		return Layout{
			RootDir:           root,
			DataDir:           filepath.Join(root, "data"),
			ConfigFile:        filepath.Join(root, "config.yaml"),
			BrandFile:         filepath.Join(root, "brand.json"),
			PluginsDataDir:    filepath.Join(root, "plugins"),
			DefaultReceiveDir: filepath.Join(root, "received"),
			Portable:          false,
		}
	}
	if envDir := strings.TrimSpace(getenv("LOCALBRIDGE_DATA_DIR")); envDir != "" {
		root := filepath.Clean(envDir)
		return Layout{
			RootDir:           root,
			DataDir:           filepath.Join(root, "data"),
			ConfigFile:        filepath.Join(root, "config.yaml"),
			BrandFile:         filepath.Join(root, "brand.json"),
			PluginsDataDir:    filepath.Join(root, "plugins"),
			DefaultReceiveDir: filepath.Join(root, "received"),
			Portable:          false,
		}
	}

	if exeDir != "" {
		if _, err := os.Stat(filepath.Join(exeDir, "portable.flag")); err == nil {
			root := filepath.Clean(exeDir)
			dataDir := filepath.Join(root, "data")
			return Layout{
				RootDir:           root,
				DataDir:           dataDir,
				ConfigFile:        filepath.Join(root, "config.yaml"),
				BrandFile:         filepath.Join(root, "brand.json"),
				PluginsDataDir:    filepath.Join(dataDir, "plugins"),
				DefaultReceiveDir: filepath.Join(dataDir, "received"),
				Portable:          true,
			}
		}
	}

	var root string
	if cfgDir, err := userConfigDir(); err == nil && strings.TrimSpace(cfgDir) != "" {
		root = filepath.Join(filepath.Clean(cfgDir), name)
	} else if exeDir != "" {
		root = filepath.Join(filepath.Clean(exeDir), "data")
	} else {
		root = filepath.Clean("data")
	}

	dataDir := filepath.Join(root, "data")
	receiveDir := filepath.Join(dataDir, "received")
	if home, err := userHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		receiveDir = filepath.Join(filepath.Clean(home), "Downloads", name)
	}

	return Layout{
		RootDir:           root,
		DataDir:           dataDir,
		ConfigFile:        filepath.Join(root, "config.yaml"),
		BrandFile:         filepath.Join(root, "brand.json"),
		PluginsDataDir:    filepath.Join(root, "plugins"),
		DefaultReceiveDir: receiveDir,
		Portable:          false,
	}
}

// PluginDataDir returns the unified per-plugin configuration directory inside the user profile.
func (l Layout) PluginDataDir(pluginID string) string {
	id := strings.TrimSpace(pluginID)
	if id == "" {
		return l.PluginsDataDir
	}
	return filepath.Join(l.PluginsDataDir, id)
}

// ApplyToConfig rebases relative default data/... paths in cfg onto layout.DataDir
// (and default receive_dir onto layout.DefaultReceiveDir) while preserving explicit absolute paths.
func ApplyToConfig(cfg *config.Config, layout Layout) {
	if cfg == nil || strings.TrimSpace(layout.DataDir) == "" {
		return
	}
	cfg.Device.RegistryPath = rebaseDataPath(cfg.Device.RegistryPath, layout.DataDir)
	cfg.Security.CredentialStorePath = rebaseDataPath(cfg.Security.CredentialStorePath, layout.DataDir)
	cfg.Sync.StorePath = rebaseDataPath(cfg.Sync.StorePath, layout.DataDir)
	cfg.Files.StorePath = rebaseDataPath(cfg.Files.StorePath, layout.DataDir)
	cfg.Files.ShareDir = rebaseDataPath(cfg.Files.ShareDir, layout.DataDir)
	if isDefaultReceiveDir(cfg.Files.ReceiveDir) && strings.TrimSpace(layout.DefaultReceiveDir) != "" {
		cfg.Files.ReceiveDir = layout.DefaultReceiveDir
	} else {
		cfg.Files.ReceiveDir = rebaseDataPath(cfg.Files.ReceiveDir, layout.DataDir)
	}
	cfg.Settings.StorePath = rebaseDataPath(cfg.Settings.StorePath, layout.DataDir)
}

func isDefaultReceiveDir(p string) bool {
	norm := strings.ToLower(strings.TrimSpace(filepath.ToSlash(p)))
	return norm == "data/received" || norm == "./data/received"
}

func rebaseDataPath(p, dataDir string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" || filepath.IsAbs(trimmed) {
		return trimmed
	}
	slash := filepath.ToSlash(filepath.Clean(trimmed))
	if slash == "data" {
		return dataDir
	}
	if strings.HasPrefix(slash, "data/") {
		rel := strings.TrimPrefix(slash, "data/")
		return filepath.Join(dataDir, filepath.FromSlash(rel))
	}
	return filepath.Join(dataDir, filepath.FromSlash(slash))
}

var coreStateFiles = []string{
	"settings.json",
	"plugins.json",
	"files.json",
	"devices.json",
	"credentials.json",
	"sync-jobs.json",
}

// MigrateLegacyData non-destructively copies core JSON state files from legacy data directories
// (such as <exeDir>/data or %APPDATA%\LocalBridge\data) into target.DataDir if missing.
func MigrateLegacyData(legacyDataDirs []string, target Layout) []string {
	if strings.TrimSpace(target.DataDir) == "" {
		return nil
	}
	if err := os.MkdirAll(target.DataDir, 0o700); err != nil {
		return nil
	}
	targetClean := filepath.Clean(target.DataDir)
	var migrated []string
	for _, legacyDir := range legacyDataDirs {
		legacyDir = strings.TrimSpace(legacyDir)
		if legacyDir == "" {
			continue
		}
		legacyClean := filepath.Clean(legacyDir)
		if strings.EqualFold(legacyClean, targetClean) {
			continue
		}
		info, err := os.Stat(legacyClean)
		if err != nil || !info.IsDir() {
			continue
		}
		for _, name := range coreStateFiles {
			src := filepath.Join(legacyClean, name)
			dst := filepath.Join(targetClean, name)
			if _, err := os.Stat(dst); err == nil {
				continue
			}
			if copyFileIfRegular(src, dst) {
				migrated = append(migrated, name)
			}
		}
	}
	return migrated
}

// MigratePluginFiles non-destructively copies named files from a legacy plugin config dir
// (e.g. %APPDATA%\ProcBridge) into the unified plugin dir (e.g. %APPDATA%\PrismDock\plugins\procbridge)
// when the marker file (such as config.json) is not yet present in targetDir.
func MigratePluginFiles(legacyDir, targetDir, markerFile string, fileNames []string) bool {
	legacyDir = strings.TrimSpace(legacyDir)
	targetDir = strings.TrimSpace(targetDir)
	if legacyDir == "" || targetDir == "" || strings.EqualFold(filepath.Clean(legacyDir), filepath.Clean(targetDir)) {
		return false
	}
	if markerFile != "" {
		if _, err := os.Stat(filepath.Join(targetDir, markerFile)); err == nil {
			return false
		}
	}
	info, err := os.Stat(legacyDir)
	if err != nil || !info.IsDir() {
		return false
	}
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		return false
	}
	copiedAny := false
	for _, name := range fileNames {
		src := filepath.Join(legacyDir, name)
		dst := filepath.Join(targetDir, name)
		if _, err := os.Stat(dst); err == nil {
			continue
		}
		if copyFileIfRegular(src, dst) {
			copiedAny = true
		}
	}
	return copiedAny
}

func copyFileIfRegular(src, dst string) bool {
	info, err := os.Lstat(src)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	in, err := os.Open(src)
	if err != nil {
		return false
	}
	defer in.Close()

	tmp := dst + ".migrate.tmp"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return false
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(tmp)
		return false
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return false
	}
	return true
}
