package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/brand"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/config"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/credentials"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/diagnostics"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/logger"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/native"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/paths"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/server"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/transport"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/version"
)

const (
	defaultConfigFlagValue       = "configs/config.yaml"
	defaultGoMemLimitBytes int64 = 64 << 20
)

func applyDefaultGoMemLimit(lookupEnv func(string) (string, bool), setMemoryLimit func(int64) int64) bool {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	if setMemoryLimit == nil {
		setMemoryLimit = debug.SetMemoryLimit
	}
	if value, ok := lookupEnv("GOMEMLIMIT"); ok && strings.TrimSpace(value) != "" {
		return false
	}
	setMemoryLimit(defaultGoMemLimitBytes)
	return true
}

func main() {
	applyDefaultGoMemLimit(nil, nil)
	configPath := flag.String("config", defaultConfigFlagValue, "path to YAML configuration")
	showVersion := flag.Bool("version", false, "print version")
	checkConfig := flag.Bool("check-config", false, "validate configuration and print redacted effective values")
	shareFiles := flag.Bool("share", false, "share file arguments through LocalBridge")
	airdropFiles := flag.Bool("airdrop-send", false, "send file arguments through LocalBridge AirDrop")
	supportBundle := flag.String("support-bundle", "", "write a redacted diagnostics ZIP to this path and exit")
	credentialAction := flag.String("credential-action", "", "credential operation: set, delete, or status")
	credentialName := flag.String("credential-name", "", "credential reference name for the operation")
	flag.Parse()
	executable, _ := os.Executable()
	exeDir := ""
	if strings.TrimSpace(executable) != "" {
		exeDir = filepath.Dir(executable)
	}
	// Load decoupled brand configuration from exeDir/brand.json and user profile.
	activeBrand, brandErr := brand.Load(filepath.Join(exeDir, "brand.json"))
	if brandErr == nil {
		activeBrand = brand.SetCurrent(activeBrand)
	} else {
		activeBrand = brand.SetCurrent(brand.Default())
	}
	layout := paths.Resolve(exeDir, activeBrand.DataDirName)
	if userBrand, err := brand.Load(filepath.Join(exeDir, "brand.json"), layout.BrandFile); err == nil {
		activeBrand = brand.SetCurrent(userBrand)
		layout = paths.Resolve(exeDir, activeBrand.DataDirName)
	}

	if *showVersion {
		println(activeBrand.AppName, version.Value)
		return
	}

	configFlagProvided := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "config" {
			configFlagProvided = true
		}
	})
	resolvedConfigPath := resolveStartupConfigPath(*configPath, configFlagProvided, executable, layout, regularFileExists)
	cliLogger := logger.New("info", "pretty", os.Stderr).With("module", "app")

	var cfg config.Config
	var err error
	if *checkConfig {
		cfg, err = config.Load(resolvedConfigPath)
	} else {
		cfg, err = config.LoadOrDefault(resolvedConfigPath)
	}
	if err != nil {
		cliLogger.Error("failed to load configuration", "error", err)
		os.Exit(1)
	}
	if !configFlagProvided {
		paths.ApplyToConfig(&cfg, layout)
		var legacyDirs []string
		if exeDir != "" {
			legacyDirs = append(legacyDirs, filepath.Join(exeDir, "data"))
		}
		if userCfgDir, err := os.UserConfigDir(); err == nil && strings.TrimSpace(userCfgDir) != "" {
			legacyDirs = append(legacyDirs, filepath.Join(userCfgDir, "LocalBridge", "data"))
		}
		if migrated := paths.MigrateLegacyData(legacyDirs, layout); len(migrated) > 0 {
			cliLogger.Info("migrated legacy data files into unified user directory", "count", len(migrated))
		}
	}
	cliLogger = logger.New(cfg.Logging.Level, cfg.Logging.Format, os.Stderr).With("module", "app")
	if *credentialAction != "" {
		code, err := runCredentialOperation(cfg, *credentialAction, *credentialName, credentials.NewPlatformProtector(), func() ([]byte, error) {
			return readSecret(os.Stdin, os.Stderr)
		}, os.Stdout)
		if err != nil {
			cliLogger.Error("credential operation failed", "error", err)
		}
		if code != 0 {
			os.Exit(code)
		}
		return
	}
	if *supportBundle != "" {
		if err := diagnostics.Create(*supportBundle, cfg, version.Value); err != nil {
			cliLogger.Error("failed to create support bundle", "error", err)
			os.Exit(1)
		}
		fmt.Printf("%s support bundle written to %s\n", activeBrand.AppName, *supportBundle)
		return
	}
	if *checkConfig {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(cfg.Diagnostics()); err != nil {
			cliLogger.Error("failed to write configuration diagnostics", "error", err)
			os.Exit(1)
		}
		return
	}
	if *shareFiles && *airdropFiles {
		cliLogger.Error("-share and -airdrop-send cannot be combined")
		os.Exit(2)
	}
	var paths []string
	if *shareFiles || *airdropFiles {
		paths, err = native.ValidateSharePaths(flag.Args())
		if err != nil {
			cliLogger.Error("invalid file selection", "error", err)
			os.Exit(2)
		}
	}
	action := launchNormal
	if *shareFiles {
		action = launchShare
	} else if *airdropFiles {
		action = launchAirDrop
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := runLocalBridgeWithAction(ctx, cfg, resolvedConfigPath, executable, action, paths); err != nil {
		cliLogger.Error("LocalBridge did not start", "error", err)
		os.Exit(1)
	}
}

func resolveStartupConfigPath(flagValue string, flagProvided bool, executable string, layout paths.Layout, fileExists func(string) bool) string {
	if flagProvided {
		return flagValue
	}
	if fileExists == nil {
		fileExists = regularFileExists
	}
	if !layout.Portable && strings.TrimSpace(layout.ConfigFile) != "" && fileExists(layout.ConfigFile) {
		return layout.ConfigFile
	}
	return resolveConfigPath(flagValue, false, executable, fileExists)
}

func resolveConfigPath(flagValue string, flagProvided bool, executable string, fileExists func(string) bool) string {
	if flagProvided {
		return flagValue
	}
	if fileExists == nil {
		fileExists = regularFileExists
	}
	candidates := make([]string, 0, 3)
	exeConfig := ""
	if strings.TrimSpace(executable) != "" {
		exeConfig = filepath.Join(filepath.Dir(executable), "config.yaml")
		candidates = append(candidates, exeConfig)
	}
	if exeConfig == "" || !strings.EqualFold(filepath.Clean(exeConfig), "config.yaml") {
		candidates = append(candidates, "config.yaml")
	}
	candidates = append(candidates, defaultConfigFlagValue)
	for _, candidate := range candidates {
		if fileExists(candidate) {
			return candidate
		}
	}
	return defaultConfigFlagValue
}

func regularFileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func runCredentialOperation(cfg config.Config, action, name string, protector credentials.Protector, input func() ([]byte, error), output io.Writer) (int, error) {
	if action != "set" && action != "delete" && action != "status" {
		return 2, fmt.Errorf("credential action must be set, delete, or status")
	}
	if err := credentials.ValidateName(name); err != nil {
		return 2, err
	}
	protection, err := credentials.ResolveProtection(cfg.Security.CredentialProtection, protector)
	if err != nil {
		return 1, err
	}
	if !protection.Enabled {
		return 1, fmt.Errorf("credential operations require protected credential storage")
	}
	store, err := credentials.NewStore(cfg.Security.CredentialStorePath, protection.Protector)
	if err != nil {
		return 1, err
	}
	switch action {
	case "set":
		secret, err := input()
		if err != nil {
			return 1, fmt.Errorf("read credential from terminal or stdin: %w", err)
		}
		defer func() {
			for i := range secret {
				secret[i] = 0
			}
		}()
		if err := store.Set(name, secret); err != nil {
			return 1, err
		}
		fmt.Fprintf(output, "credential %q stored with %s\n", name, protection.Effective)
	case "delete":
		deleted, err := store.Delete(name)
		if err != nil {
			return 1, err
		}
		status := "not present"
		if deleted {
			status = "deleted"
		}
		fmt.Fprintf(output, "credential %q: %s\n", name, status)
	case "status":
		present, err := store.Has(name)
		if err != nil {
			return 1, err
		}
		if !present {
			fmt.Fprintf(output, "credential %q: missing (%s)\n", name, protection.Effective)
			return 0, nil
		}
		secret, err := store.Get(name)
		if err != nil {
			return 1, err
		}
		for i := range secret {
			secret[i] = 0
		}
		fmt.Fprintf(output, "credential %q: present (%s)\n", name, protection.Effective)
	}
	return 0, nil
}

func newShareIdempotencyKey() string {
	return fmt.Sprintf("explorer-%d-%d", os.Getpid(), time.Now().UnixNano())
}

func shareViaRunningService(cfg config.Config, paths []string) (bool, error) {
	return shareViaRunningServiceWithContext(context.Background(), cfg, paths, newShareIdempotencyKey())
}

func shareViaRunningServiceWithKey(cfg config.Config, paths []string, idempotencyKey string) (bool, error) {
	return shareViaRunningServiceWithContext(context.Background(), cfg, paths, idempotencyKey)
}

func shareViaRunningServiceWithContext(ctx context.Context, cfg config.Config, paths []string, idempotencyKey string) (bool, error) {
	files := make([]map[string]string, 0, len(paths))
	for _, path := range paths {
		files = append(files, map[string]string{"path": path})
	}
	body, err := json.Marshal(map[string]any{"files": files})
	if err != nil {
		return false, err
	}
	endpoint := transport.Endpoint{Address: "127.0.0.1", Port: cfg.Server.Port, Secure: cfg.Server.TLSEnabled}
	if cfg.Server.TLSEnabled {
		tlsConfig, err := server.LoadTLSCertificate(cfg.Server.TLSCertFile, cfg.Server.TLSKeyFile)
		if err != nil {
			return false, nil
		}
		endpoint.CertificateSHA256 = tlsConfig.Fingerprint
	}
	client, err := transport.NewClient(2 * time.Second).HTTPClient(endpoint)
	if err != nil {
		return false, nil
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("%s://127.0.0.1:%d/api/v1/files/shares", serverScheme(cfg), cfg.Server.Port), bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	request.Header.Set("Content-Type", "application/json")
	if idempotencyKey == "" {
		return false, errors.New("share idempotency key must not be empty")
	}
	request.Header.Set("Idempotency-Key", idempotencyKey)
	response, err := client.Do(request)
	if err != nil {
		return false, nil
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return true, fmt.Errorf("service returned %s", response.Status)
	}
	return true, nil
}

func airdropViaRunningServiceWithContext(ctx context.Context, cfg config.Config, paths []string) (bool, error) {
	body, err := json.Marshal(map[string]any{"paths": paths})
	if err != nil {
		return false, err
	}
	endpoint := localEndpoint(cfg)
	client, err := transport.NewClient(2 * time.Second).HTTPClient(endpoint)
	if err != nil {
		return false, nil
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("%s://127.0.0.1:%d/api/v1/airdrop/queue", serverScheme(cfg), cfg.Server.Port), bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return false, nil
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return true, fmt.Errorf("service returned %s", response.Status)
	}
	return true, nil
}

func serverScheme(cfg config.Config) string {
	if cfg.Server.TLSEnabled {
		return "https"
	}
	return "http"
}
