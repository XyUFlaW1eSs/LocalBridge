package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/app"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/config"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/native"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/server"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/transport"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/version"
)

const (
	serviceReadyTimeout = 5 * time.Second
	serviceRetryDelay   = 50 * time.Millisecond
)

type localApplication interface {
	Start(context.Context) error
	Shutdown(context.Context) error
	Logger() *slog.Logger
	ExitRequests() <-chan struct{}
	OpenGUI(string) error
}

type launchAction int

const (
	launchNormal launchAction = iota
	launchShare
	launchAirDrop
)

type launchDependencies struct {
	acquire      func(string) (native.InstanceLease, error)
	build        func(config.Config, app.Options) (localApplication, error)
	probe        func(context.Context, config.Config) (bool, error)
	share        func(context.Context, config.Config, []string, string) (bool, error)
	airdropQueue func(context.Context, config.Config, []string) (bool, error)
	openURL      func(string) error
	now          func() time.Time
	wait         func(context.Context, time.Duration) error
}

func defaultLaunchDependencies() launchDependencies {
	return launchDependencies{
		acquire: native.AcquireInstance,
		build: func(cfg config.Config, options app.Options) (localApplication, error) {
			return app.NewWithOptions(cfg, options)
		},
		probe:        probeRunningServiceWithContext,
		share:        shareViaRunningServiceWithContext,
		airdropQueue: airdropViaRunningServiceWithContext,
		openURL:      native.OpenURL,
		now:          time.Now,
		wait: func(ctx context.Context, delay time.Duration) error {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
				return nil
			}
		},
	}
}

func runLocalBridge(ctx context.Context, cfg config.Config, configPath, executable string, share bool, paths []string) error {
	action := launchNormal
	if share {
		action = launchShare
	}
	return runLocalBridgeActionWithDependencies(ctx, cfg, configPath, executable, action, paths, defaultLaunchDependencies())
}

func runLocalBridgeWithAction(ctx context.Context, cfg config.Config, configPath, executable string, action launchAction, paths []string) error {
	return runLocalBridgeActionWithDependencies(ctx, cfg, configPath, executable, action, paths, defaultLaunchDependencies())
}

func runLocalBridgeWithDependencies(ctx context.Context, cfg config.Config, configPath, executable string, share bool, paths []string, deps launchDependencies) (resultErr error) {
	action := launchNormal
	if share {
		action = launchShare
	}
	return runLocalBridgeActionWithDependencies(ctx, cfg, configPath, executable, action, paths, deps)
}

func runLocalBridgeActionWithDependencies(ctx context.Context, cfg config.Config, configPath, executable string, action launchAction, paths []string, deps launchDependencies) (resultErr error) {
	if deps.acquire == nil || deps.build == nil || deps.probe == nil || deps.share == nil || deps.openURL == nil || deps.now == nil || deps.wait == nil {
		return errors.New("LocalBridge launcher is not fully configured")
	}
	if action == launchAirDrop && deps.airdropQueue == nil {
		return errors.New("LocalBridge AirDrop launcher is not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	guiURL := fmt.Sprintf("%s://127.0.0.1:%d/app/", serverScheme(cfg), cfg.Server.Port)
	idempotencyKey := ""
	if action == launchShare {
		idempotencyKey = newShareIdempotencyKey()
	}
	switch action {
	case launchShare:
		if err := ctx.Err(); err != nil {
			return err
		}
		reached, err := deps.share(ctx, cfg, paths, idempotencyKey)
		if err != nil {
			return err
		}
		if reached {
			return deps.openURL(guiURL + "#shares")
		}
	case launchAirDrop:
		if err := ctx.Err(); err != nil {
			return err
		}
		reached, err := deps.airdropQueue(ctx, cfg, paths)
		if err != nil {
			return err
		}
		if reached {
			return deps.openURL(guiURL + "#airdrop")
		}
	default:
		if err := ctx.Err(); err != nil {
			return err
		}
		reached, err := deps.probe(ctx, cfg)
		if err != nil {
			return err
		}
		if reached {
			return deps.openURL(guiURL)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	lease, err := deps.acquire(native.InstanceName(serverScheme(cfg), cfg.Server.Address()))
	if err != nil {
		if !errors.Is(err, native.ErrInstanceAlreadyRunning) {
			return err
		}
		switch action {
		case launchShare:
			if err := waitForShareService(ctx, cfg, paths, idempotencyKey, deps); err != nil {
				return err
			}
			return deps.openURL(guiURL + "#shares")
		case launchAirDrop:
			if err := waitForAirDropService(ctx, cfg, paths, deps); err != nil {
				return err
			}
			return deps.openURL(guiURL + "#airdrop")
		default:
			if err := waitForService(ctx, cfg, deps); err != nil {
				return err
			}
			return deps.openURL(guiURL)
		}
	}
	defer func() {
		if releaseErr := lease.Release(); resultErr == nil && releaseErr != nil {
			resultErr = fmt.Errorf("release LocalBridge instance: %w", releaseErr)
		}
	}()

	runtime, err := deps.build(cfg, app.Options{ConfigPath: configPath, Executable: executable})
	if err != nil {
		return err
	}
	if err := runtime.Start(ctx); err != nil {
		return err
	}
	runtime.Logger().Debug("LocalBridge modules started", "version", version.Value)
	shutdown := func() error {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return runtime.Shutdown(shutdownCtx)
	}
	shutdownAndLog := func() error {
		shutdownErr := shutdown()
		if shutdownErr == nil {
			runtime.Logger().Info("LocalBridge stopped")
		}
		return shutdownErr
	}
	if err := waitForService(ctx, cfg, deps); err != nil {
		_ = shutdownAndLog()
		return err
	}
	if summarizer, ok := runtime.(interface{ LogStartupSummary(string) }); ok {
		summarizer.LogStartupSummary(version.Value)
	} else {
		runtime.Logger().Info("LocalBridge ready", "version", version.Value)
	}
	if action == launchShare {
		reached, err := deps.share(ctx, cfg, paths, idempotencyKey)
		if err != nil {
			_ = shutdownAndLog()
			return err
		}
		if !reached {
			_ = shutdownAndLog()
			return errors.New("LocalBridge service stopped before the file share was submitted")
		}
	} else if action == launchAirDrop {
		reached, err := deps.airdropQueue(ctx, cfg, paths)
		if err != nil {
			_ = shutdownAndLog()
			return err
		}
		if !reached {
			_ = shutdownAndLog()
			return errors.New("LocalBridge service stopped before AirDrop staging was submitted")
		}
	}
	view := ""
	switch action {
	case launchShare:
		view = "shares"
	case launchAirDrop:
		view = "airdrop"
	}
	if err := runtime.OpenGUI(view); err != nil {
		runtime.Logger().Warn("failed to open GUI", "error", err)
	}
	select {
	case <-ctx.Done():
	case <-runtime.ExitRequests():
	}
	return shutdownAndLog()
}

func waitForAirDropService(ctx context.Context, cfg config.Config, paths []string, deps launchDependencies) error {
	return waitForReady(ctx, serviceReadyTimeout, serviceRetryDelay, deps.now, deps.wait, func() (bool, error) {
		return deps.airdropQueue(ctx, cfg, paths)
	})
}

func waitForShareService(ctx context.Context, cfg config.Config, paths []string, idempotencyKey string, deps launchDependencies) error {
	return waitForReady(ctx, serviceReadyTimeout, serviceRetryDelay, deps.now, deps.wait, func() (bool, error) {
		return deps.share(ctx, cfg, paths, idempotencyKey)
	})
}

func waitForService(ctx context.Context, cfg config.Config, deps launchDependencies) error {
	return waitForReady(ctx, serviceReadyTimeout, serviceRetryDelay, deps.now, deps.wait, func() (bool, error) {
		return deps.probe(ctx, cfg)
	})
}

func waitForReady(ctx context.Context, timeout, retryDelay time.Duration, now func() time.Time, wait func(context.Context, time.Duration) error, probe func() (bool, error)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		return errors.New("LocalBridge service readiness timeout must be positive")
	}
	if retryDelay <= 0 {
		retryDelay = time.Millisecond
	}
	deadline := now().Add(timeout)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		reached, err := probe()
		if err != nil {
			return err
		}
		if reached {
			return nil
		}
		current := now()
		if !current.Before(deadline) {
			return errors.New("LocalBridge service did not become ready before timeout")
		}
		delay := retryDelay
		if remaining := deadline.Sub(current); remaining < delay {
			delay = remaining
		}
		if err := wait(ctx, delay); err != nil {
			return err
		}
	}
}

func probeRunningService(cfg config.Config) (bool, error) {
	return probeRunningServiceWithContext(context.Background(), cfg)
}

func probeRunningServiceWithContext(ctx context.Context, cfg config.Config) (bool, error) {
	endpoint := localEndpoint(cfg)
	client, err := transport.NewClient(2 * time.Second).HTTPClient(endpoint)
	if err != nil {
		return false, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s://127.0.0.1:%d/api/v1/system/health", serverScheme(cfg), cfg.Server.Port), nil)
	if err != nil {
		return false, err
	}
	response, err := client.Do(request)
	if err != nil {
		return false, nil
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return true, fmt.Errorf("listener returned unexpected health status %s", response.Status)
	}
	var health struct {
		Service string `json:"service"`
		Status  string `json:"status"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&health); err != nil {
		return true, errors.New("listener returned an invalid health response")
	}
	if health.Service != "localbridge" || health.Status != "ok" {
		return true, errors.New("listener is not a ready LocalBridge service")
	}
	return true, nil
}

func localEndpoint(cfg config.Config) transport.Endpoint {
	endpoint := transport.Endpoint{Address: "127.0.0.1", Port: cfg.Server.Port, Secure: cfg.Server.TLSEnabled, Scheme: serverScheme(cfg)}
	if cfg.Server.TLSEnabled {
		tlsConfig, err := server.LoadTLSCertificate(cfg.Server.TLSCertFile, cfg.Server.TLSKeyFile)
		if err == nil {
			endpoint.CertificateSHA256 = tlsConfig.Fingerprint
		}
	}
	return endpoint
}
