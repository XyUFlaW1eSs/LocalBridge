package native

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/eventbus"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/modules/settings"
)

type fakeRegistry struct {
	values   map[string]map[string]string
	deleted  []string
	failKey  string
	failName string
	failOnce bool
}

func newFakeRegistry() *fakeRegistry {
	return &fakeRegistry{values: make(map[string]map[string]string)}
}

func (r *fakeRegistry) SetString(key, name, value string) error {
	if r.failOnce && key == r.failKey && name == r.failName {
		r.failOnce = false
		return errors.New("injected registry failure")
	}
	if r.values[key] == nil {
		r.values[key] = make(map[string]string)
	}
	r.values[key][name] = value
	return nil
}

type registrySettingsBackend struct {
	registry   Registry
	executable string
	configPath string
	applyCalls int
}

func (b *registrySettingsBackend) ApplySettings(value settings.Settings) error {
	b.applyCalls++
	return SyncRegistry(b.registry, b.executable, b.configPath, value)
}
func (b *registrySettingsBackend) Start(context.Context) error              { return nil }
func (b *registrySettingsBackend) Stop(context.Context) error               { return nil }
func (b *registrySettingsBackend) Notify(eventbus.Event, settings.Settings) {}
func (b *registrySettingsBackend) OpenGUI(string) error                     { return nil }

func (r *fakeRegistry) DeleteValue(key, name string) error {
	values, ok := r.values[key]
	if !ok {
		return ErrRegistryNotFound
	}
	if _, ok := values[name]; !ok {
		return ErrRegistryNotFound
	}
	delete(values, name)
	r.deleted = append(r.deleted, key+"|"+name)
	return nil
}

func (r *fakeRegistry) DeleteKey(key string) error {
	if _, ok := r.values[key]; !ok {
		return ErrRegistryNotFound
	}
	delete(r.values, key)
	r.deleted = append(r.deleted, key)
	return nil
}

func TestSyncRegistryEnablesAndDisablesNativeIntegrations(t *testing.T) {
	runValueName, paths, menuLabel := activeRegistryKeys()
	legacyPaths := buildExplorerPaths(legacyContextMenuKey)
	reg := newFakeRegistry()
	// Seed legacy flat Explorer command and legacy LocalBridge keys to verify clean migration.
	_ = reg.SetString(autoStartKey, legacyRegistryValue, `"C:\old\localbridge.exe"`)
	_ = reg.SetString(legacyPaths.menuKey, "", "legacy label")
	_ = reg.SetString(legacyPaths.legacyCmdKey, "", "legacy.exe -share %*")
	_ = reg.SetString(paths.menuKey, "", "legacy label")
	_ = reg.SetString(paths.legacyCmdKey, "", "legacy.exe -share %*")

	value := settings.Defaults()
	value.AutoStart = true
	value.ExplorerContextMenu = true
	if err := SyncRegistry(reg, `C:\Program Files\PrismDock\prismdock.exe`, `C:\Users\me\Prism Dock\config.yaml`, value); err != nil {
		t.Fatal(err)
	}
	auto := reg.values[autoStartKey][runValueName]
	if !strings.Contains(auto, `"C:\Program Files\PrismDock\prismdock.exe"`) || !strings.Contains(auto, `-config "C:\Users\me\Prism Dock\config.yaml"`) {
		t.Fatalf("unsafe or incomplete auto-start command: %q", auto)
	}
	if _, legacyAutoExists := reg.values[autoStartKey][legacyRegistryValue]; legacyAutoExists {
		t.Fatal("legacy LocalBridge auto-start value was not cleaned up")
	}
	if _, legacyCmdExists := reg.values[paths.legacyCmdKey]; legacyCmdExists {
		t.Fatal("legacy direct Explorer command key was not cleaned up")
	}
	if _, legacyMenuExists := reg.values[legacyPaths.menuKey]; legacyMenuExists {
		t.Fatal("legacy LocalBridgeShare Explorer menu key was not cleaned up")
	}
	if _, legacyDefaultExists := reg.values[paths.menuKey][""]; legacyDefaultExists {
		t.Fatal("legacy Explorer default label value was not cleaned up")
	}
	if reg.values[paths.menuKey]["MUIVerb"] != menuLabel || reg.values[paths.menuKey]["SubCommands"] != "" || reg.values[paths.menuKey]["MultiSelectModel"] != "Player" {
		t.Fatalf("Explorer cascading parent menu metadata is incomplete: %#v", reg.values[paths.menuKey])
	}
	shareCmd := reg.values[paths.shareCommandKey][""]
	if !strings.Contains(shareCmd, "-share %*") {
		t.Fatalf("Explorer share command does not preserve multi-selection: %q", shareCmd)
	}
	airDropCmd := reg.values[paths.airDropCommandKey][""]
	if !strings.Contains(airDropCmd, "-airdrop-send %*") {
		t.Fatalf("Explorer AirDrop command does not preserve multi-selection: %q", airDropCmd)
	}

	value.AutoStart = false
	value.ExplorerContextMenu = false
	if err := SyncRegistry(reg, `C:\Program Files\PrismDock\prismdock.exe`, "", value); err != nil {
		t.Fatal(err)
	}
	if _, ok := reg.values[autoStartKey][runValueName]; ok {
		t.Fatal("auto-start value survived disable")
	}
	for _, k := range []string{
		paths.shareCommandKey,
		paths.shareKey,
		paths.airDropCommandKey,
		paths.airDropKey,
		paths.shellKey,
		paths.legacyCmdKey,
		paths.menuKey,
	} {
		if _, ok := reg.values[k]; ok {
			t.Fatalf("Explorer menu key %q survived disable", k)
		}
	}
}

func TestNativeSettingsApplierRollsBackPartialRegistryUpdate(t *testing.T) {
	_, paths, _ := activeRegistryKeys()
	store, err := settings.NewStore(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	reg := newFakeRegistry()
	backend := &registrySettingsBackend{registry: reg, executable: `C:\Program Files\PrismDock\prismdock.exe`, configPath: `C:\Users\me\config.json`}
	module := newModule(store, nil, nil, backend)
	value := settings.Defaults()
	value.AutoStart = true
	value.ExplorerContextMenu = true
	reg.failKey = paths.menuKey
	reg.failName = "Icon"
	reg.failOnce = true
	if _, err := store.Set(value); err == nil {
		t.Fatal("partial registry update unexpectedly succeeded")
	}
	if store.Get() != settings.Defaults() || len(reg.values[autoStartKey]) != 0 || len(reg.values[paths.legacyCmdKey]) != 0 || len(reg.values[paths.menuKey]) != 0 {
		t.Fatalf("registry transaction did not restore old state: settings=%#v registry=%#v", store.Get(), reg.values)
	}
	if err := module.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if backend.applyCalls != 3 {
		t.Fatalf("startup reconciliation did not run after transaction rollback: apply calls=%d", backend.applyCalls)
	}
}

func TestValidateSharePathsRejectsUnsafeSelections(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(file, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	paths, err := ValidateSharePaths([]string{file})
	if err != nil || len(paths) != 1 || !filepath.IsAbs(paths[0]) {
		t.Fatalf("valid file rejected: paths=%#v err=%v", paths, err)
	}
	if _, err := ValidateSharePaths([]string{file, file}); err == nil {
		t.Fatal("duplicate selection was accepted")
	}
	if _, err := ValidateSharePaths([]string{dir}); err == nil {
		t.Fatal("directory selection was accepted")
	}
	if _, err := ValidateSharePaths([]string{filepath.Join(dir, "missing.txt")}); err == nil {
		t.Fatal("missing file was accepted")
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(file, link); err == nil {
		if _, err := ValidateSharePaths([]string{link}); err == nil {
			t.Fatal("symbolic link was accepted")
		}
	} else if !errors.Is(err, os.ErrPermission) {
		t.Logf("symlink test unavailable: %v", err)
	}
}

func TestQuoteWindowsArgRejectsNewlines(t *testing.T) {
	if _, err := quoteWindowsArg("bad\nargument"); err == nil {
		t.Fatal("newline command argument was accepted")
	}
	quoted, err := quoteWindowsArg(`C:\path with space\`)
	if err != nil || quoted != `"C:\path with space\\"` {
		t.Fatalf("unexpected quoted argument %q err=%v", quoted, err)
	}
}

func TestInstanceNameDoesNotExposeIdentity(t *testing.T) {
	name := InstanceName("https", `127.0.0.1:38899`)
	if name == "" || strings.Contains(name, "127.0.0.1") || strings.Contains(name, "38899") {
		t.Fatalf("instance name exposed listener identity: %q", name)
	}
	if name != InstanceName("HTTPS", "127.0.0.1:38899") {
		t.Fatal("instance name is not stable across scheme casing")
	}
	if name == InstanceName("https", "127.0.0.1:8900") {
		t.Fatal("different listener ports share an instance name")
	}
}

func TestInstanceLeaseExcludesContenderAndReleases(t *testing.T) {
	name := InstanceName("http", t.Name())
	owner, err := AcquireInstance(name)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Release()
	if _, err := AcquireInstance(name); !errors.Is(err, ErrInstanceAlreadyRunning) {
		t.Fatalf("contender error=%v", err)
	}
	released := make(chan error, 1)
	go func() { released <- owner.Release() }()
	if err := <-released; err != nil {
		t.Fatal(err)
	}
	reopened, err := AcquireInstance(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.Release(); err != nil {
		t.Fatal(err)
	}
	if err := reopened.Release(); err != nil {
		t.Fatal(err)
	}
}

func TestWindowClosePolicy(t *testing.T) {
	hidden, exits := 0, 0
	if !handleWindowClose(true, func() { hidden++ }, func() { exits++ }) {
		t.Fatal("close-to-tray policy did not consume close")
	}
	if hidden != 1 || exits != 0 {
		t.Fatalf("close-to-tray policy: hidden=%d exits=%d", hidden, exits)
	}
	if handleWindowClose(false, func() { hidden++ }, func() { exits++ }) {
		t.Fatal("normal close policy consumed close")
	}
	if hidden != 1 || exits != 1 {
		t.Fatalf("normal close policy: hidden=%d exits=%d", hidden, exits)
	}
}

func TestWindowResizeHitTestMapping(t *testing.T) {
	cases := map[string]uintptr{
		"n":  htTop,
		"s":  htBottom,
		"e":  htRight,
		"w":  htLeft,
		"ne": htTopRight,
		"nw": htTopLeft,
		"se": htBottomRight,
		"sw": htBottomLeft,
	}
	for edge, want := range cases {
		got, ok := windowResizeHitTest(edge)
		if !ok || got != want {
			t.Fatalf("edge %q: got=(%d, %v), want=(%d, true)", edge, got, ok, want)
		}
	}
	for _, invalid := range []string{"", "N", "top", "center", "nw ", "drop"} {
		if got, ok := windowResizeHitTest(invalid); ok || got != 0 {
			t.Fatalf("invalid edge %q was accepted: (%d, %v)", invalid, got, ok)
		}
	}
}

func TestFramelessCalcClientTop(t *testing.T) {
	if got := framelessCalcClientTop(100, 8, false); got != 100 {
		t.Fatalf("restored client top=%d, want 100", got)
	}
	if got := framelessCalcClientTop(-8, 8, true); got != 0 {
		t.Fatalf("maximized client top=%d, want 0", got)
	}
	if got := framelessCalcClientTop(-12, 12, true); got != 0 {
		t.Fatalf("high-DPI maximized client top=%d, want 0", got)
	}
	if got := framelessCalcClientTop(0, -4, true); got != 0 {
		t.Fatalf("negative frameY should clamp to 0, got %d", got)
	}
}

func TestFramelessHitTestEdgesCornersAndMaximized(t *testing.T) {
	// Include negative coordinates to simulate secondary monitor left of primary.
	left, top, right, bottom := int32(-1200), int32(-200), int32(-20), int32(560)
	bx, by := int32(8), int32(8)

	tests := []struct {
		name string
		x, y int32
		max  bool
		want uintptr
	}{
		{name: "top-left corner", x: -1200, y: -200, want: htTopLeft},
		{name: "top-right corner", x: -21, y: -195, want: htTopRight},
		{name: "bottom-left corner", x: -1195, y: 555, want: htBottomLeft},
		{name: "bottom-right corner", x: -21, y: 559, want: htBottomRight},
		{name: "top edge", x: -600, y: -198, want: htTop},
		{name: "bottom edge", x: -600, y: 556, want: htBottom},
		{name: "left edge", x: -1196, y: 100, want: htLeft},
		{name: "right edge", x: -24, y: 100, want: htRight},
		{name: "interior client", x: -600, y: 100, want: htClient},
		{name: "maximized top-right stays client", x: -21, y: -200, max: true, want: htClient},
		{name: "maximized top edge stays client", x: -600, y: -200, max: true, want: htClient},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := framelessHitTest(tc.x, tc.y, left, top, right, bottom, bx, by, tc.max); got != tc.want {
				t.Fatalf("got=%d, want=%d", got, tc.want)
			}
		})
	}
}

func TestPackScreenPointsAndPrimaryMouseButtonVK(t *testing.T) {
	coords := [][2]int32{
		{0, 0},
		{1920, 42},
		{-600, -198},
		{-1, 1080},
	}
	for _, c := range coords {
		lp := packScreenPoints(c[0], c[1])
		gotX := int32(int16(lp & 0xffff))
		gotY := int32(int16((lp >> 16) & 0xffff))
		if gotX != c[0] || gotY != c[1] {
			t.Fatalf("packScreenPoints(%d, %d) round-tripped to (%d, %d)", c[0], c[1], gotX, gotY)
		}
	}
	if got := primaryMouseButtonVK(false); got != vkLButton {
		t.Fatalf("unswapped primary mouse VK=%#x, want %#x", got, vkLButton)
	}
	if got := primaryMouseButtonVK(true); got != vkRButton {
		t.Fatalf("swapped primary mouse VK=%#x, want %#x", got, vkRButton)
	}
}

func TestTrayCommandRoutingAndExitOnce(t *testing.T) {
	var views []string
	for _, command := range []uint32{trayCommandOpenShare, trayCommandOpenReceive, trayCommandOpenSettings} {
		if !routeTrayCommand(command, func(view string) { views = append(views, view) }, nil) {
			t.Fatalf("tray command %d was not handled", command)
		}
	}
	if strings.Join(views, ",") != "shares,receives,settings" {
		t.Fatalf("unexpected tray navigation: %v", views)
	}
	if routeTrayCommand(99999, func(string) {}, nil) {
		t.Fatal("unknown tray command was handled")
	}
	exits := 0
	exit := onceCallback(func() { exits++ })
	if !routeTrayCommand(trayCommandExit, nil, exit) || !routeTrayCommand(trayCommandExit, nil, exit) {
		t.Fatal("tray exit command was not handled")
	}
	if exits != 1 {
		t.Fatalf("exit callback invoked %d times", exits)
	}
}

func TestNotificationSpecUsesCompletionSemantics(t *testing.T) {
	value := settings.Settings{NotificationSound: true, SendSound: true, ReceiveSound: true}
	if message, sound := notificationSpec(eventbus.FileSent, value); message != "文件下载完成" || !sound {
		t.Fatalf("sent notification spec: message=%q sound=%v", message, sound)
	}
	value.SendSound = false
	if message, sound := notificationSpec(eventbus.FileSent, value); message != "文件下载完成" || sound {
		t.Fatalf("muted sent notification spec: message=%q sound=%v", message, sound)
	}
	if message, sound := notificationSpec(eventbus.FileReceived, value); message != "文件接收完成" || !sound {
		t.Fatalf("receive notification spec: message=%q sound=%v", message, sound)
	}
	if message, sound := notificationSpec(eventbus.FileReceiveRequested, value); message != "有文件等待接收确认" || sound {
		t.Fatalf("receive-request notification spec: message=%q sound=%v", message, sound)
	}
}

type lifecycleBackend struct {
	mu      sync.Mutex
	started bool
	stopped bool
	notices int
	order   []string
}

func (b *lifecycleBackend) ApplySettings(settings.Settings) error {
	b.mu.Lock()
	b.order = append(b.order, "apply")
	b.mu.Unlock()
	return nil
}
func (b *lifecycleBackend) Start(context.Context) error {
	b.mu.Lock()
	b.started = true
	b.order = append(b.order, "start")
	b.mu.Unlock()
	return nil
}
func (b *lifecycleBackend) Stop(context.Context) error {
	b.mu.Lock()
	b.stopped = true
	b.order = append(b.order, "stop")
	b.mu.Unlock()
	return nil
}
func (b *lifecycleBackend) Notify(eventbus.Event, settings.Settings) {
	b.mu.Lock()
	b.notices++
	b.mu.Unlock()
}
func (b *lifecycleBackend) OpenGUI(string) error { return nil }

func (b *lifecycleBackend) snapshot() (bool, bool, int, []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.started, b.stopped, b.notices, append([]string(nil), b.order...)
}

func (b *lifecycleBackend) noticeCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.notices
}

func TestModuleStartStopAndNotificationLifecycle(t *testing.T) {
	store, err := settings.NewStore(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	backend := &lifecycleBackend{}
	module := &Module{backend: backend, settings: store, bus: eventbus.New()}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := module.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := module.Start(ctx); err != nil {
		t.Fatal(err)
	}
	module.bus.Publish(eventbus.Event{Type: eventbus.FileReceived})
	deadline := time.Now().Add(time.Second)
	for backend.noticeCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if backend.noticeCount() != 1 {
		t.Fatalf("notification loop did not deliver event: %d", backend.noticeCount())
	}
	if err := module.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := module.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	before := backend.noticeCount()
	module.bus.Publish(eventbus.Event{Type: eventbus.FileReceived})
	after := backend.noticeCount()
	if before != after {
		t.Fatalf("notification loop remained active after stop: before=%d after=%d", before, after)
	}
	started, stopped, _, order := backend.snapshot()
	if !started || !stopped || strings.Join(order, ",") != "apply,start,stop" {
		t.Fatalf("module lifecycle order: started=%v stopped=%v order=%v", started, stopped, order)
	}
}

func TestModuleStopBeforeStartDoesNotWaitForTray(t *testing.T) {
	store, err := settings.NewStore(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	module, err := New(Config{Settings: store}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := module.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestModuleStopRestoresSavedSettingsWhenUnsaved(t *testing.T) {
	store, err := settings.NewStore(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	reg := newFakeRegistry()
	runValueName, paths, _ := activeRegistryKeys()
	backend := &registrySettingsBackend{registry: reg, executable: `C:\Program Files\PrismDock\prismdock.exe`, configPath: `C:\Users\me\config.json`}
	module := newModule(store, nil, nil, backend)
	if err := module.Start(context.Background()); err != nil {
		t.Fatal(err)
	}

	unsaved := settings.Defaults()
	unsaved.AutoStart = true
	unsaved.ExplorerContextMenu = true
	if _, err := store.Apply(unsaved); err != nil {
		t.Fatal(err)
	}
	if _, ok := reg.values[autoStartKey][runValueName]; !ok {
		t.Fatal("runtime apply did not write auto-start registry value")
	}
	if _, ok := reg.values[paths.shareCommandKey][""]; !ok {
		t.Fatal("runtime apply did not write Explorer share registry command")
	}
	if _, ok := reg.values[paths.airDropCommandKey][""]; !ok {
		t.Fatal("runtime apply did not write Explorer AirDrop registry command")
	}

	if err := module.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if store.HasUnsavedChanges() {
		t.Fatal("unsaved runtime state survived graceful shutdown")
	}
	if _, ok := reg.values[autoStartKey][runValueName]; ok {
		t.Fatal("shutdown did not revert unsaved auto-start registry value")
	}
	if _, ok := reg.values[paths.shareCommandKey]; ok {
		t.Fatal("shutdown did not revert unsaved Explorer share registry command")
	}
	if _, ok := reg.values[paths.airDropCommandKey]; ok {
		t.Fatal("shutdown did not revert unsaved Explorer AirDrop registry command")
	}
	if _, ok := reg.values[paths.menuKey]; ok {
		t.Fatal("shutdown did not revert unsaved Explorer menu registry key")
	}
}

type fakeTrayTimer struct {
	mu      sync.Mutex
	delay   time.Duration
	fn      func()
	stopped bool
	stops   int
}

func (t *fakeTrayTimer) Stop() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stops++
	wasActive := !t.stopped
	t.stopped = true
	return wasActive
}

func (t *fakeTrayTimer) fire() {
	t.mu.Lock()
	fn := t.fn
	t.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func TestTrayMemoryManagerModesAndCancellation(t *testing.T) {
	t.Run("hide mode keeps window without timer or release", func(t *testing.T) {
		var timers []*fakeTrayTimer
		releases := 0
		mgr := newTrayMemoryManager(settings.TrayMemoryModeHide, 0, func(d time.Duration, fn func()) trayTimer {
			ft := &fakeTrayTimer{delay: d, fn: fn}
			timers = append(timers, ft)
			return ft
		}, func() {
			releases++
		})
		mgr.OnShow()
		mgr.OnHide()
		if len(timers) != 0 || releases != 0 || mgr.State() != trayWindowHidden {
			t.Fatalf("hide mode unexpected state: timers=%d releases=%d state=%v", len(timers), releases, mgr.State())
		}
	})

	t.Run("immediate release destroys on hide and supports reopen cycles", func(t *testing.T) {
		var timers []*fakeTrayTimer
		releases := 0
		mgr := newTrayMemoryManager(settings.TrayMemoryModeImmediateRelease, 0, func(d time.Duration, fn func()) trayTimer {
			ft := &fakeTrayTimer{delay: d, fn: fn}
			timers = append(timers, ft)
			return ft
		}, func() {
			releases++
		})
		mgr.OnShow()
		mgr.OnHide()
		if releases != 1 || len(timers) != 0 || mgr.State() != trayWindowReleased {
			t.Fatalf("first immediate release failed: releases=%d timers=%d state=%v", releases, len(timers), mgr.State())
		}
		// Extra OnHide while already released is a no-op.
		mgr.OnHide()
		if releases != 1 {
			t.Fatalf("duplicate release on already-released window: releases=%d", releases)
		}
		// Reopen and hide again.
		mgr.OnShow()
		if mgr.State() != trayWindowVisible {
			t.Fatalf("expected visible state after OnShow, got %v", mgr.State())
		}
		mgr.OnHide()
		if releases != 2 || mgr.State() != trayWindowReleased {
			t.Fatalf("second immediate release failed: releases=%d state=%v", releases, mgr.State())
		}
	})

	t.Run("delayed release uses 60s default and cancels on reopen", func(t *testing.T) {
		var timers []*fakeTrayTimer
		releases := 0
		mgr := newTrayMemoryManager("", 0, func(d time.Duration, fn func()) trayTimer {
			ft := &fakeTrayTimer{delay: d, fn: fn}
			timers = append(timers, ft)
			return ft
		}, func() {
			releases++
		})
		if mgr.Mode() != settings.TrayMemoryModeDelayedRelease {
			t.Fatalf("default mode=%q, want %q", mgr.Mode(), settings.TrayMemoryModeDelayedRelease)
		}
		mgr.OnShow()
		mgr.OnHide()
		if len(timers) != 1 || timers[0].delay != 60*time.Second || releases != 0 {
			t.Fatalf("delayed release schedule mismatch: timers=%d delay=%v releases=%d", len(timers), timers[0].delay, releases)
		}
		// Reopen before 60s elapses: timer stops and stale callback is ignored.
		mgr.OnShow()
		if timers[0].stops != 1 {
			t.Fatalf("timer was not stopped on reopen: stops=%d", timers[0].stops)
		}
		timers[0].fire()
		if releases != 0 || mgr.State() != trayWindowVisible {
			t.Fatalf("stale timer fired release after reopen: releases=%d state=%v", releases, mgr.State())
		}
		// Hide again and let current timer fire.
		mgr.OnHide()
		if len(timers) != 2 {
			t.Fatalf("expected second timer, got %d", len(timers))
		}
		timers[1].fire()
		if releases != 1 || mgr.State() != trayWindowReleased {
			t.Fatalf("delayed release did not fire: releases=%d state=%v", releases, mgr.State())
		}
	})

	t.Run("delayed release with default time.AfterFunc scheduler", func(t *testing.T) {
		released := make(chan struct{}, 1)
		mgr := newTrayMemoryManager(settings.TrayMemoryModeDelayedRelease, 5*time.Millisecond, nil, func() {
			select {
			case released <- struct{}{}:
			default:
			}
		})
		defer mgr.Stop()
		mgr.OnShow()
		mgr.OnHide()
		select {
		case <-released:
			if mgr.State() != trayWindowReleased {
				t.Fatalf("expected released state after timer, got %v", mgr.State())
			}
		case <-time.After(time.Second):
			t.Fatal("default timer did not fire delayed release")
		}
	})
}

func TestTrayMemoryManagerLiveSettingsTransitionsAndStop(t *testing.T) {
	var timers []*fakeTrayTimer
	releases := 0
	mgr := newTrayMemoryManager(settings.TrayMemoryModeDelayedRelease, 10*time.Millisecond, func(d time.Duration, fn func()) trayTimer {
		ft := &fakeTrayTimer{delay: d, fn: fn}
		timers = append(timers, ft)
		return ft
	}, func() {
		releases++
	})

	mgr.OnShow()
	mgr.OnHide()
	if len(timers) != 1 {
		t.Fatalf("expected 1 timer, got %d", len(timers))
	}

	// Unrelated settings update keeping delayed_release should not reset the active timer.
	mgr.SetMode(settings.TrayMemoryModeDelayedRelease)
	if len(timers) != 1 || timers[0].stops != 0 {
		t.Fatalf("same-mode SetMode disrupted active timer: timers=%d stops=%d", len(timers), timers[0].stops)
	}

	// Switching to hide while hidden cancels the pending timer.
	mgr.SetMode(settings.TrayMemoryModeHide)
	if timers[0].stops != 1 {
		t.Fatalf("switching to hide did not stop timer: stops=%d", timers[0].stops)
	}
	timers[0].fire()
	if releases != 0 || mgr.State() != trayWindowHidden {
		t.Fatalf("switching to hide still released window: releases=%d state=%v", releases, mgr.State())
	}

	// Switching from hide to delayed_release while hidden starts a timer.
	mgr.SetMode(settings.TrayMemoryModeDelayedRelease)
	if len(timers) != 2 {
		t.Fatalf("switching hide->delayed_release did not start timer: timers=%d", len(timers))
	}

	// Switching to immediate_release while hidden stops timer and releases immediately.
	mgr.SetMode(settings.TrayMemoryModeImmediateRelease)
	if timers[1].stops != 1 || releases != 1 || mgr.State() != trayWindowReleased {
		t.Fatalf("switching to immediate_release failed: stops=%d releases=%d state=%v", timers[1].stops, releases, mgr.State())
	}

	// Stop cancels pending timer and suppresses late callbacks.
	mgr.SetMode(settings.TrayMemoryModeDelayedRelease)
	mgr.OnShow()
	mgr.OnHide()
	if len(timers) != 3 {
		t.Fatalf("expected 3rd timer, got %d", len(timers))
	}
	mgr.Stop()
	timers[2].fire()
	if timers[2].stops != 1 || releases != 1 {
		t.Fatalf("Stop did not cancel pending release: stops=%d releases=%d", timers[2].stops, releases)
	}
}

func TestReleaseExitGuardAndWindowBoundsValidation(t *testing.T) {
	if !shouldInvokeOnClosed(false, false) {
		t.Fatal("normal user close should invoke onClosed")
	}
	if shouldInvokeOnClosed(true, false) {
		t.Fatal("host stop must not invoke onClosed")
	}
	if shouldInvokeOnClosed(false, true) {
		t.Fatal("tray memory release must not invoke onClosed")
	}
	if !(windowBounds{Left: 10, Top: 20, Right: 810, Bottom: 580, Valid: true}).hasValidSize() {
		t.Fatal("expected valid window bounds")
	}
	if (windowBounds{Left: 100, Top: 100, Right: 100, Bottom: 500, Valid: true}).hasValidSize() {
		t.Fatal("zero-width bounds should not be considered valid")
	}
	if (windowBounds{Left: 0, Top: 0, Right: 800, Bottom: 600, Valid: false}).hasValidSize() {
		t.Fatal("unmarked bounds should not be considered valid")
	}
}

func TestResolveWebViewDataPathIsolation(t *testing.T) {
	userPath := resolveWebViewDataPath(`C:\Users\Alice\AppData\Local`, `C:\Users\Alice\AppData\Roaming`, `C:\Temp`, false)
	adminPath := resolveWebViewDataPath(`C:\Users\Alice\AppData\Local`, `C:\Users\Alice\AppData\Roaming`, `C:\Temp`, true)
	if userPath == adminPath {
		t.Fatalf("standard and elevated WebView2 data paths must be isolated: %q", userPath)
	}
	if !strings.HasSuffix(filepath.ToSlash(userPath), "/PrismDock/WebView2/user") {
		t.Fatalf("unexpected user data path: %q", userPath)
	}
	if !strings.HasSuffix(filepath.ToSlash(adminPath), "/PrismDock/WebView2/elevated") {
		t.Fatalf("unexpected elevated data path: %q", adminPath)
	}

	// Falls back to appData when localAppData is empty
	fallbackPath := resolveWebViewDataPath("", `C:\Users\Alice\AppData\Roaming`, `C:\Temp`, false)
	if !strings.HasSuffix(filepath.ToSlash(fallbackPath), "/PrismDock/WebView2/user") {
		t.Fatalf("unexpected appdata fallback path: %q", fallbackPath)
	}

	// Session fallback creates a PID-scoped sibling directory
	sessPath := sessionWebViewDataPath(userPath, 4242)
	if !strings.HasSuffix(filepath.ToSlash(sessPath), "/PrismDock/WebView2/session-4242") {
		t.Fatalf("unexpected session fallback path: %q", sessPath)
	}
}

var _ backend = (*lifecycleBackend)(nil)
