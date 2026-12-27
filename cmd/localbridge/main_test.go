package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/app"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/config"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/credentials"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/native"
)

type cliTestProtector struct{}

func (cliTestProtector) Name() string    { return "test-protector" }
func (cliTestProtector) Available() bool { return true }
func (cliTestProtector) Protect(purpose string, plaintext []byte) ([]byte, error) {
	return append(append([]byte(purpose), 0), plaintext...), nil
}
func (cliTestProtector) Unprotect(purpose string, ciphertext []byte) ([]byte, error) {
	prefix := append([]byte(purpose), 0)
	if !bytes.HasPrefix(ciphertext, prefix) {
		return nil, errors.New("purpose mismatch")
	}
	return append([]byte(nil), ciphertext[len(prefix):]...), nil
}

func TestCredentialCLISetStatusDeleteWithoutSecretOutput(t *testing.T) {
	cfg := config.Default()
	cfg.Security.CredentialProtection = "required"
	cfg.Security.CredentialStorePath = filepath.Join(t.TempDir(), "credentials.json")
	protector := cliTestProtector{}
	secret := "cli-management-secret"
	var output bytes.Buffer
	code, err := runCredentialOperation(cfg, "set", "management", protector, func() ([]byte, error) { return []byte(secret), nil }, &output)
	if err != nil || code != 0 {
		t.Fatalf("set code=%d err=%v", code, err)
	}
	if strings.Contains(output.String(), secret) {
		t.Fatal("set output exposed the secret")
	}
	data := output.String()
	output.Reset()
	code, err = runCredentialOperation(cfg, "status", "management", protector, nil, &output)
	if err != nil || code != 0 || !strings.Contains(output.String(), "present") || strings.Contains(output.String(), secret) {
		t.Fatalf("status code=%d err=%v output=%q", code, err, output.String())
	}
	output.Reset()
	code, err = runCredentialOperation(cfg, "delete", "management", protector, nil, &output)
	if err != nil || code != 0 || !strings.Contains(output.String(), "deleted") {
		t.Fatalf("delete code=%d err=%v output=%q", code, err, output.String())
	}
	if strings.Contains(data+output.String(), secret) {
		t.Fatal("credential CLI output exposed the secret")
	}
}

func TestCredentialCLIExitCodesAndUnrelatedCredential(t *testing.T) {
	cfg := config.Default()
	cfg.Security.CredentialProtection = "required"
	cfg.Security.CredentialStorePath = filepath.Join(t.TempDir(), "credentials.json")
	protector := cliTestProtector{}
	store, _ := credentials.NewStore(cfg.Security.CredentialStorePath, protector)
	if err := store.Set("pairing", []byte("keep-this")); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if code, _ := runCredentialOperation(cfg, "unknown", "management", protector, nil, &output); code != 2 {
		t.Fatalf("invalid action exit code=%d", code)
	}
	if code, _ := runCredentialOperation(cfg, "status", "../bad", protector, nil, &output); code != 2 {
		t.Fatalf("invalid name exit code=%d", code)
	}
	if code, err := runCredentialOperation(cfg, "delete", "management", protector, nil, &output); code != 0 || err != nil {
		t.Fatalf("delete missing code=%d err=%v", code, err)
	}
	got, err := store.Get("pairing")
	if err != nil || string(got) != "keep-this" {
		t.Fatalf("unrelated credential changed: %q err=%v", got, err)
	}
}

type testLease struct {
	releases int
}

func (l *testLease) Release() error {
	l.releases++
	return nil
}

type testApplication struct {
	started  bool
	startErr error
	shutdown int
	views    []string
	exit     chan struct{}
}

func (a *testApplication) Start(context.Context) error {
	a.started = true
	return a.startErr
}
func (a *testApplication) Shutdown(context.Context) error {
	a.shutdown++
	return nil
}
func (a *testApplication) Logger() *slog.Logger          { return slog.Default() }
func (a *testApplication) ExitRequests() <-chan struct{} { return a.exit }
func (a *testApplication) OpenGUI(view string) error {
	a.views = append(a.views, view)
	return nil
}

func TestRunLocalBridgeOwnerWaitsForReadyAndSharesOneBatch(t *testing.T) {
	cfg := config.Default()
	lease := &testLease{}
	runtime := &testApplication{exit: make(chan struct{})}
	close(runtime.exit)
	probeCalls, shareCalls := 0, 0
	var shareKeys []string
	var sharePaths [][]string
	opened := ""
	deps := launchDependencies{
		acquire: func(string) (native.InstanceLease, error) { return lease, nil },
		build:   func(config.Config, app.Options) (localApplication, error) { return runtime, nil },
		probe: func(context.Context, config.Config) (bool, error) {
			probeCalls++
			return probeCalls >= 2, nil
		},
		share: func(_ context.Context, _ config.Config, paths []string, key string) (bool, error) {
			sharePaths = append(sharePaths, append([]string(nil), paths...))
			shareKeys = append(shareKeys, key)
			shareCalls++
			return shareCalls >= 2, nil
		},
		openURL: func(url string) error { opened = url; return nil },
		now:     time.Now,
		wait:    func(context.Context, time.Duration) error { return nil },
	}
	if err := runLocalBridgeWithDependencies(context.Background(), cfg, "config.yaml", "localbridge.exe", true, []string{"one.txt", "二.txt"}, deps); err != nil {
		t.Fatal(err)
	}
	if !runtime.started || runtime.shutdown != 1 || lease.releases != 1 || len(runtime.views) != 1 || runtime.views[0] != "shares" {
		t.Fatalf("owner lifecycle incomplete: started=%v shutdown=%d releases=%d views=%v", runtime.started, runtime.shutdown, lease.releases, runtime.views)
	}
	expectedPaths := []string{"one.txt", "二.txt"}
	if probeCalls != 2 || shareCalls != 2 || opened != "" || len(shareKeys) != 2 || shareKeys[0] == "" || shareKeys[0] != shareKeys[1] || len(sharePaths) != 2 || !reflect.DeepEqual(sharePaths[0], expectedPaths) || !reflect.DeepEqual(sharePaths[1], expectedPaths) {
		t.Fatalf("unexpected owner orchestration: probes=%d shares=%d keys=%v paths=%v opened=%q", probeCalls, shareCalls, shareKeys, sharePaths, opened)
	}
}

func TestRunLocalBridgeContenderWaitsForDelayedService(t *testing.T) {
	cfg := config.Default()
	opened := ""
	clock := time.Unix(0, 0)
	shareCalls := 0
	var shareKeys []string
	var sharePaths [][]string
	deps := launchDependencies{
		acquire: func(string) (native.InstanceLease, error) { return nil, native.ErrInstanceAlreadyRunning },
		build: func(config.Config, app.Options) (localApplication, error) {
			t.Fatal("contender must not build a second app")
			return nil, nil
		},
		probe: func(context.Context, config.Config) (bool, error) { return false, nil },
		share: func(_ context.Context, _ config.Config, paths []string, key string) (bool, error) {
			sharePaths = append(sharePaths, append([]string(nil), paths...))
			shareKeys = append(shareKeys, key)
			shareCalls++
			return shareCalls >= 3, nil
		},
		openURL: func(url string) error { opened = url; return nil },
		now:     func() time.Time { return clock },
		wait:    func(_ context.Context, delay time.Duration) error { clock = clock.Add(delay); return nil },
	}
	if err := runLocalBridgeWithDependencies(context.Background(), cfg, "", "", true, []string{"one.txt", "二.txt"}, deps); err != nil {
		t.Fatal(err)
	}
	expectedPaths := []string{"one.txt", "二.txt"}
	if shareCalls != 3 || len(shareKeys) != 3 || shareKeys[0] == "" || shareKeys[0] != shareKeys[1] || shareKeys[1] != shareKeys[2] || len(sharePaths) != 3 || !reflect.DeepEqual(sharePaths[0], expectedPaths) || !reflect.DeepEqual(sharePaths[1], expectedPaths) || !reflect.DeepEqual(sharePaths[2], expectedPaths) || !strings.HasSuffix(opened, "/app/#shares") {
		t.Fatalf("contender did not wait and hand off: calls=%d keys=%v paths=%v url=%q", shareCalls, shareKeys, sharePaths, opened)
	}
}

func TestRunLocalBridgeContenderTimeoutDoesNotStartSecondApp(t *testing.T) {
	cfg := config.Default()
	clock := time.Unix(0, 0)
	buildCalls := 0
	deps := launchDependencies{
		acquire: func(string) (native.InstanceLease, error) { return nil, native.ErrInstanceAlreadyRunning },
		build: func(config.Config, app.Options) (localApplication, error) {
			buildCalls++
			return nil, nil
		},
		probe:   func(context.Context, config.Config) (bool, error) { return false, nil },
		share:   func(context.Context, config.Config, []string, string) (bool, error) { return false, nil },
		openURL: func(string) error { t.Fatal("timed out contender opened GUI"); return nil },
		now:     func() time.Time { return clock },
		wait:    func(_ context.Context, delay time.Duration) error { clock = clock.Add(delay); return nil },
	}
	err := runLocalBridgeWithDependencies(context.Background(), cfg, "", "", true, []string{"one.txt"}, deps)
	if err == nil || !strings.Contains(err.Error(), "did not become ready before timeout") {
		t.Fatalf("unexpected contender timeout error: %v", err)
	}
	if buildCalls != 0 {
		t.Fatalf("contender started a second app %d times", buildCalls)
	}
}

func TestRunLocalBridgeDuplicateOpensExistingGUIWithoutStarting(t *testing.T) {
	cfg := config.Default()
	opened := ""
	deps := launchDependencies{
		acquire: func(string) (native.InstanceLease, error) {
			t.Fatal("duplicate launch must not acquire a new owner")
			return nil, nil
		},
		build: func(config.Config, app.Options) (localApplication, error) {
			t.Fatal("duplicate launch must not build a second app")
			return nil, nil
		},
		probe: func(context.Context, config.Config) (bool, error) { return true, nil },
		share: func(context.Context, config.Config, []string, string) (bool, error) {
			t.Fatal("normal launch must not submit a share")
			return false, nil
		},
		openURL: func(url string) error { opened = url; return nil },
		now:     time.Now,
		wait:    func(context.Context, time.Duration) error { return nil },
	}
	if err := runLocalBridgeWithDependencies(context.Background(), cfg, "", "", false, nil, deps); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(opened, "/app/") {
		t.Fatalf("duplicate launch opened unexpected URL: %q", opened)
	}
}

func TestRunLocalBridgeInitializationFailureReleasesOwner(t *testing.T) {
	cfg := config.Default()
	lease := &testLease{}
	deps := launchDependencies{
		acquire: func(string) (native.InstanceLease, error) { return lease, nil },
		build: func(config.Config, app.Options) (localApplication, error) {
			return nil, errors.New("injected initialization failure")
		},
		probe:   func(context.Context, config.Config) (bool, error) { return false, nil },
		share:   func(context.Context, config.Config, []string, string) (bool, error) { return false, nil },
		openURL: func(string) error { return nil },
		now:     time.Now,
		wait:    func(context.Context, time.Duration) error { return nil },
	}
	if err := runLocalBridgeWithDependencies(context.Background(), cfg, "", "", false, nil, deps); err == nil {
		t.Fatal("initialization failure was swallowed")
	}
	if lease.releases != 1 {
		t.Fatalf("owner lease was not released after initialization failure: %d", lease.releases)
	}
}

func TestRunLocalBridgeStartFailureReleasesOwnerWithoutShutdownOrGUI(t *testing.T) {
	cfg := config.Default()
	lease := &testLease{}
	runtime := &testApplication{startErr: errors.New("injected start failure"), exit: make(chan struct{})}
	deps := launchDependencies{
		acquire: func(string) (native.InstanceLease, error) { return lease, nil },
		build:   func(config.Config, app.Options) (localApplication, error) { return runtime, nil },
		probe:   func(context.Context, config.Config) (bool, error) { return false, nil },
		share:   func(context.Context, config.Config, []string, string) (bool, error) { return false, nil },
		openURL: func(string) error { return nil },
		now:     time.Now,
		wait:    func(context.Context, time.Duration) error { return nil },
	}
	if err := runLocalBridgeWithDependencies(context.Background(), cfg, "", "", false, nil, deps); err == nil {
		t.Fatal("start failure was swallowed")
	}
	if !runtime.started || runtime.shutdown != 0 || len(runtime.views) != 0 || lease.releases != 1 {
		t.Fatalf("start failure lifecycle incorrect: started=%v shutdown=%d views=%v releases=%d", runtime.started, runtime.shutdown, runtime.views, lease.releases)
	}
}

func TestWaitForReadyStopsPromptlyWhenContextIsCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	probeCalls, waitCalls := 0, 0
	err := waitForReady(ctx, time.Second, time.Millisecond, time.Now, func(context.Context, time.Duration) error {
		waitCalls++
		cancel()
		return nil
	}, func() (bool, error) {
		probeCalls++
		return false, nil
	})
	if !errors.Is(err, context.Canceled) || probeCalls != 1 || waitCalls != 1 {
		t.Fatalf("canceled readiness wait: err=%v probes=%d waits=%d", err, probeCalls, waitCalls)
	}
}

func TestResolveConfigPathProbingOrder(t *testing.T) {
	exe := filepath.Join(`C:\Apps\LocalBridge`, "localbridge.exe")
	exeCfg := filepath.Join(filepath.Dir(exe), "config.yaml")

	t.Run("explicit -config flag always wins", func(t *testing.T) {
		got := resolveConfigPath("custom.yaml", true, exe, func(string) bool { return true })
		if got != "custom.yaml" {
			t.Fatalf("resolveConfigPath = %q, want custom.yaml", got)
		}
	})

	t.Run("prefers config.yaml next to executable", func(t *testing.T) {
		got := resolveConfigPath(defaultConfigFlagValue, false, exe, func(p string) bool {
			return p == exeCfg || p == "config.yaml" || p == defaultConfigFlagValue
		})
		if got != exeCfg {
			t.Fatalf("resolveConfigPath = %q, want %q", got, exeCfg)
		}
	})

	t.Run("falls back to working directory config.yaml", func(t *testing.T) {
		got := resolveConfigPath(defaultConfigFlagValue, false, exe, func(p string) bool {
			return p == "config.yaml" || p == defaultConfigFlagValue
		})
		if got != "config.yaml" {
			t.Fatalf("resolveConfigPath = %q, want config.yaml", got)
		}
	})

	t.Run("falls back to configs/config.yaml when none exist", func(t *testing.T) {
		got := resolveConfigPath(defaultConfigFlagValue, false, exe, func(string) bool { return false })
		if got != defaultConfigFlagValue {
			t.Fatalf("resolveConfigPath = %q, want %q", got, defaultConfigFlagValue)
		}
	})
}

func TestApplyDefaultGoMemLimit(t *testing.T) {
	t.Run("applies 64 MiB when GOMEMLIMIT is unset", func(t *testing.T) {
		var limits []int64
		applied := applyDefaultGoMemLimit(
			func(key string) (string, bool) {
				if key != "GOMEMLIMIT" {
					t.Fatalf("unexpected env lookup key %q", key)
				}
				return "", false
			},
			func(limit int64) int64 {
				limits = append(limits, limit)
				return 0
			},
		)
		if !applied || len(limits) != 1 || limits[0] != 64<<20 {
			t.Fatalf("applied=%v limits=%v, want true and [%d]", applied, limits, 64<<20)
		}
	})

	t.Run("applies 64 MiB when GOMEMLIMIT is empty or whitespace", func(t *testing.T) {
		for _, value := range []string{"", "   "} {
			var limits []int64
			applied := applyDefaultGoMemLimit(
				func(string) (string, bool) { return value, true },
				func(limit int64) int64 {
					limits = append(limits, limit)
					return 0
				},
			)
			if !applied || len(limits) != 1 || limits[0] != 64<<20 {
				t.Fatalf("value %q: applied=%v limits=%v, want true and [%d]", value, applied, limits, 64<<20)
			}
		}
	})

	t.Run("respects explicit GOMEMLIMIT", func(t *testing.T) {
		var limits []int64
		applied := applyDefaultGoMemLimit(
			func(string) (string, bool) { return "128MiB", true },
			func(limit int64) int64 {
				limits = append(limits, limit)
				return 0
			},
		)
		if applied || len(limits) != 0 {
			t.Fatalf("explicit GOMEMLIMIT was overridden: applied=%v limits=%v", applied, limits)
		}
	})
}

func TestRunLocalBridgeAirDropOwnerAndWarmHandoff(t *testing.T) {
	cfg := config.Default()
	lease := &testLease{}
	runtime := &testApplication{exit: make(chan struct{})}
	close(runtime.exit)

	var queuedBatches [][]string
	deps := launchDependencies{
		acquire: func(string) (native.InstanceLease, error) { return lease, nil },
		build:   func(config.Config, app.Options) (localApplication, error) { return runtime, nil },
		probe:   func(context.Context, config.Config) (bool, error) { return true, nil },
		share:   func(context.Context, config.Config, []string, string) (bool, error) { return false, nil },
		airdropQueue: func(_ context.Context, _ config.Config, paths []string) (bool, error) {
			queuedBatches = append(queuedBatches, append([]string(nil), paths...))
			return len(queuedBatches) >= 2, nil
		},
		openURL: func(string) error { return nil },
		now:     time.Now,
		wait:    func(context.Context, time.Duration) error { return nil },
	}
	if err := runLocalBridgeActionWithDependencies(context.Background(), cfg, "", "", launchAirDrop, []string{"photo.jpg"}, deps); err != nil {
		t.Fatalf("cold-start airdrop launch failed: %v", err)
	}
	if len(runtime.views) != 1 || runtime.views[0] != "airdrop" || len(queuedBatches) != 2 {
		t.Fatalf("expected airdrop view + 2 queue attempts, got views=%v batches=%v", runtime.views, queuedBatches)
	}

	// Warm handoff to running instance opens #airdrop directly without building
	opened := ""
	warmDeps := launchDependencies{
		acquire: func(string) (native.InstanceLease, error) {
			t.Fatal("warm airdrop handoff must not acquire owner lock")
			return nil, nil
		},
		build: func(config.Config, app.Options) (localApplication, error) {
			t.Fatal("warm airdrop handoff must not start second app")
			return nil, nil
		},
		probe:        func(context.Context, config.Config) (bool, error) { return true, nil },
		share:        func(context.Context, config.Config, []string, string) (bool, error) { return false, nil },
		airdropQueue: func(context.Context, config.Config, []string) (bool, error) { return true, nil },
		openURL:      func(url string) error { opened = url; return nil },
		now:          time.Now,
		wait:         func(context.Context, time.Duration) error { return nil },
	}
	if err := runLocalBridgeActionWithDependencies(context.Background(), cfg, "", "", launchAirDrop, []string{"photo.jpg"}, warmDeps); err != nil {
		t.Fatalf("warm airdrop handoff failed: %v", err)
	}
	if !strings.HasSuffix(opened, "/app/#airdrop") {
		t.Fatalf("expected #airdrop URL, got %q", opened)
	}
}
