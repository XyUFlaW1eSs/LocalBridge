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
	reg := newFakeRegistry()
	value := settings.Defaults()
	value.AutoStart = true
	value.ExplorerContextMenu = true
	if err := SyncRegistry(reg, `C:\Program Files\LocalBridge\localbridge.exe`, `C:\Users\me\Local Bridge\config.yaml`, value); err != nil {
		t.Fatal(err)
	}
	auto := reg.values[autoStartKey][registryValue]
	if !strings.Contains(auto, `"C:\Program Files\LocalBridge\localbridge.exe"`) || !strings.Contains(auto, `-config "C:\Users\me\Local Bridge\config.yaml"`) {
		t.Fatalf("unsafe or incomplete auto-start command: %q", auto)
	}
	command := reg.values[explorerKey][""]
	if !strings.Contains(command, "-share %*") {
		t.Fatalf("Explorer command does not preserve multi-selection: %q", command)
	}
	if reg.values[explorerMenuKey][""] != explorerLabel || reg.values[explorerMenuKey]["MultiSelectModel"] != "Player" {
		t.Fatalf("Explorer menu metadata is incomplete: %#v", reg.values[explorerMenuKey])
	}

	value.AutoStart = false
	value.ExplorerContextMenu = false
	if err := SyncRegistry(reg, `C:\Program Files\LocalBridge\localbridge.exe`, "", value); err != nil {
		t.Fatal(err)
	}
	if _, ok := reg.values[autoStartKey][registryValue]; ok {
		t.Fatal("auto-start value survived disable")
	}
	if _, ok := reg.values[explorerKey]; ok {
		t.Fatal("Explorer command key survived disable")
	}
	if _, ok := reg.values[explorerMenuKey]; ok {
		t.Fatal("Explorer menu key survived disable")
	}
}

func TestNativeSettingsApplierRollsBackPartialRegistryUpdate(t *testing.T) {
	store, err := settings.NewStore(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	reg := newFakeRegistry()
	backend := &registrySettingsBackend{registry: reg, executable: `C:\Program Files\LocalBridge\localbridge.exe`, configPath: `C:\Users\me\config.json`}
	module := newModule(store, nil, nil, backend)
	value := settings.Defaults()
	value.AutoStart = true
	value.ExplorerContextMenu = true
	reg.failKey = explorerMenuKey
	reg.failName = "Icon"
	reg.failOnce = true
	if _, err := store.Set(value); err == nil {
		t.Fatal("partial registry update unexpectedly succeeded")
	}
	if store.Get() != settings.Defaults() || len(reg.values[autoStartKey]) != 0 || len(reg.values[explorerKey]) != 0 || len(reg.values[explorerMenuKey]) != 0 {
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
	backend := &registrySettingsBackend{registry: reg, executable: `C:\Program Files\LocalBridge\localbridge.exe`, configPath: `C:\Users\me\config.json`}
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
	if _, ok := reg.values[autoStartKey][registryValue]; !ok {
		t.Fatal("runtime apply did not write auto-start registry value")
	}
	if _, ok := reg.values[explorerKey][""]; !ok {
		t.Fatal("runtime apply did not write Explorer registry command")
	}

	if err := module.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if store.HasUnsavedChanges() {
		t.Fatal("unsaved runtime state survived graceful shutdown")
	}
	if _, ok := reg.values[autoStartKey][registryValue]; ok {
		t.Fatal("shutdown did not revert unsaved auto-start registry value")
	}
	if _, ok := reg.values[explorerKey]; ok {
		t.Fatal("shutdown did not revert unsaved Explorer registry command")
	}
	if _, ok := reg.values[explorerMenuKey]; ok {
		t.Fatal("shutdown did not revert unsaved Explorer menu registry key")
	}
}

var _ backend = (*lifecycleBackend)(nil)
