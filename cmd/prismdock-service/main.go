//go:build windows

package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/brand"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/privservice"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/version"
	"golang.org/x/sys/windows/svc"
)

func main() {
	installFlag := flag.Bool("install", false, "install or update Windows privilege service")
	uninstallFlag := flag.Bool("uninstall", false, "stop and uninstall Windows privilege service")
	startupMode := flag.String("startup-mode", "", "service startup mode: auto or on_demand (defaults to auto on -install, or persisted SCM/config when running)")
	allowedRoot := flag.String("allowed-root", "", "trusted installation root directory for plugin sidecars")
	brandFile := flag.String("brand-file", "", "optional path to brand.json override")
	runForeground := flag.Bool("run", false, "run service IPC loop in foreground (debug)")
	showVersion := flag.Bool("version", false, "print version")
	flag.Parse()

	exePath, _ := os.Executable()
	exeDir := filepath.Dir(exePath)

	brandCandidates := []string{filepath.Join(exeDir, "brand.json")}
	if bf := strings.TrimSpace(*brandFile); bf != "" {
		brandCandidates = append(brandCandidates, bf)
	}
	b, err := brand.Load(brandCandidates...)
	if err != nil {
		b = brand.Default()
	}
	b = brand.SetCurrent(b)

	if *showVersion {
		fmt.Printf("%s %s\n", b.ServiceName, version.Value)
		return
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	if *installFlag {
		installMode, err := privservice.NormalizeStartupMode(*startupMode)
		if err != nil {
			logger.Error("invalid startup mode", "error", err)
			os.Exit(1)
		}
		roots := []string{exeDir}
		if r := strings.TrimSpace(*allowedRoot); r != "" {
			roots = append(roots, r)
		}
		err = privservice.InstallOrUpdateService(privservice.InstallOptions{
			ServiceName:        b.ServiceName,
			ServiceDisplayName: b.ServiceDisplayName,
			DataDirName:        b.DataDirName,
			PipeName:           b.ServicePipeName,
			ExecutablePath:     exePath,
			BrandFilePath:      strings.TrimSpace(*brandFile),
			StartupMode:        installMode,
			AllowedRoots:       roots,
		})
		if err != nil {
			logger.Error("install privilege service failed", "error", err)
			os.Exit(1)
		}
		fmt.Printf("Installed and started %s (mode=%s)\n", b.ServiceName, installMode)
		return
	}

	if *uninstallFlag {
		if err := privservice.UninstallService(b.ServiceName); err != nil {
			logger.Error("uninstall privilege service failed", "error", err)
			os.Exit(1)
		}
		fmt.Printf("Uninstalled %s\n", b.ServiceName)
		return
	}

	roots := []string{exeDir}
	if r := strings.TrimSpace(*allowedRoot); r != "" {
		roots = append(roots, r)
	}
	srv, err := privservice.NewServer(privservice.ServerOptions{
		Version:      version.Value,
		ServiceName:  b.ServiceName,
		DataDirName:  b.DataDirName,
		PipePath:     b.PipePath(),
		StartupMode:  strings.TrimSpace(*startupMode),
		AllowedRoots: roots,
		Logger:       logger,
	})
	if err != nil {
		logger.Error("initialize privilege service server failed", "error", err)
		os.Exit(1)
	}

	isSvc, err := svc.IsWindowsService()
	if err == nil && isSvc && !*runForeground {
		if err := svc.Run(b.ServiceName, srv); err != nil {
			logger.Error("Windows service run failed", "error", err)
			os.Exit(1)
		}
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := srv.Run(ctx); err != nil {
		logger.Error("foreground privilege service failed", "error", err)
		os.Exit(1)
	}
}
