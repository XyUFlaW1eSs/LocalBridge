package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/api"
	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/brand"
	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/config"
	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/engine"
	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/tray"
	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/webui"
)

var Version = "0.1.0"

func main() {
	if strings.TrimSpace(os.Getenv("GOMEMLIMIT")) == "" {
		debug.SetMemoryLimit(48 << 20) // 48 MiB ultra-lightweight footprint
	}

	var (
		flagConfig          = flag.String("config", "", "explicit path to config.json")
		flagBrand           = flag.String("brand", "", "optional external brand.json override")
		flagDataDir         = flag.String("data-dir", "", "data directory for config.json and api.token")
		flagListen          = flag.String("listen", "", "override API listen address (e.g. 127.0.0.1:39200)")
		flagHeadless        = flag.Bool("headless", false, "run without system tray icon (sidecar mode)")
		flagNoTray          = flag.Bool("no-tray", false, "disable system tray icon")
		flagAutoStartEngine = flag.Bool("auto-start-engine", false, "immediately start proxy engine on startup")
		flagSelfTest        = flag.Bool("self-test", false, "verify brand, config, and driver probe then exit")
		flagVersion         = flag.Bool("version", false, "print version and exit")
	)
	flag.Parse()

	exePath, _ := os.Executable()
	exeDir := filepath.Dir(exePath)

	loadedBrand, err := brand.Load(filepath.Join(exeDir, "brand.json"), *flagBrand)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load brand: %v\n", err)
		os.Exit(1)
	}

	if *flagVersion {
		fmt.Printf("%s v%s\n", loadedBrand.AppName, Version)
		return
	}

	dataDir := config.ResolveDataDir(*flagDataDir, exeDir, loadedBrand.DataDirName)
	// Also apply brand.json inside dataDir if present
	if dataBrand, err := brand.Load(filepath.Join(exeDir, "brand.json"), filepath.Join(dataDir, "brand.json"), *flagBrand); err == nil {
		loadedBrand = dataBrand
	}

	cfgPath := strings.TrimSpace(*flagConfig)
	if cfgPath == "" {
		cfgPath = filepath.Join(dataDir, "config.json")
	}

	store, err := config.NewStore(cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "init config store: %v\n", err)
		os.Exit(1)
	}

	// Merge external brand overrides cleanly into stored config if user changed brand.json
	cfg := store.Get()
	if *flagBrand != "" {
		cfg.Brand = brand.Merge(cfg.Brand, loadedBrand)
		_ = store.Save(cfg)
		cfg = store.Get()
	}

	if *flagSelfTest {
		drv, _ := engine.ProbeWinDivertDriver(cfg.Engine.WinDivertDir)
		out := map[string]any{
			"ok":      true,
			"version": Version,
			"brand":   cfg.Brand,
			"listen":  cfg.API.Listen,
			"driver":  drv,
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
		return
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	tokenPath := filepath.Join(dataDir, "api.token")
	tok, err := api.EnsureToken(tokenPath)
	if err != nil {
		logger.Error("init api token failed", "err", err)
		os.Exit(1)
	}

	mgr := engine.NewManager(cfg, logger)

	listenAddr := cfg.API.Listen
	if strings.TrimSpace(*flagListen) != "" {
		listenAddr = strings.TrimSpace(*flagListen)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	var httpServer *http.Server
	var trayCtrl *tray.Controller

	triggerShutdown := func() {
		cancel()
		if trayCtrl != nil {
			trayCtrl.Close()
		}
	}

	apiSrv := api.NewServer(api.ServerOptions{
		Store:      store,
		Engine:     mgr,
		TokenPath:  tokenPath,
		Token:      tok,
		DataDir:    dataDir,
		Version:    Version,
		Logger:     logger,
		UIHandler:  webui.Handler(),
		OnShutdown: triggerShutdown,
		OnElevate: func() error {
			args := []string{"-auto-start-engine", "-data-dir", dataDir, "-listen", listenAddr}
			if *flagHeadless || *flagNoTray {
				args = append(args, "-headless")
			}
			if err := engine.RelaunchElevated(args); err != nil {
				return err
			}
			go func() {
				time.Sleep(300 * time.Millisecond)
				triggerShutdown()
			}()
			return nil
		},
	})

	httpServer = &http.Server{
		Addr:              listenAddr,
		Handler:           apiSrv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		logger.Info("api server listening", "brand", cfg.Brand.AppName, "addr", listenAddr)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("http server error", "err", err)
			cancel()
		}
	}()

	if *flagAutoStartEngine || cfg.Engine.AutoStartEngine {
		if err := mgr.Start(ctx); err != nil {
			logger.Warn("auto-start engine deferred", "err", err)
		}
	}

	useTray := !*flagHeadless && !*flagNoTray
	if useTray {
		consoleURL := "http://" + listenAddr + "/"
		trayReady := make(chan *tray.Controller, 1)
		go tray.Run(tray.Callbacks{
			Tooltip:    cfg.Brand.DisplayNameZH,
			ConsoleURL: consoleURL,
			IsRunning:  func() bool { return mgr.Status().Running },
			OnToggleProxy: func() {
				if mgr.Status().Running {
					_ = mgr.Stop()
				} else {
					_ = mgr.Start(context.Background())
				}
			},
			OnQuit: triggerShutdown,
		}, func(c *tray.Controller) {
			trayReady <- c
		})
		trayCtrl = <-trayReady
	}

	<-ctx.Done()
	logger.Info("shutting down gracefully", "brand", cfg.Brand.AppName)
	_ = mgr.Stop()
	if trayCtrl != nil {
		trayCtrl.Close()
	}
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer shutCancel()
	_ = httpServer.Shutdown(shutCtx)
}
