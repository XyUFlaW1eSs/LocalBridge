//go:build !windows

package main

import (
	"os"
	"path/filepath"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/brand"
)

func defaultInstallDir(b brand.Brand) string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, b.DataDirName)
}

func stopRunningProcesses(...string) {}

func syncDesktopIntegrations(brand.Brand, SetupMeta, string, string, string, InstallRequest) error {
	return nil
}

func registerPrivilegeService(string, string, string) error { return nil }
func launchInstalledApp(string) error                       { return nil }
func executeUninstall(UninstallRequest) error               { return nil }
