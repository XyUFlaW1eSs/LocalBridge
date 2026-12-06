package clipboard

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/config"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/eventbus"
)

type fakePlatform struct {
	writes []string
}

func (f *fakePlatform) ReadText() (string, error) { return "", nil }
func (f *fakePlatform) WriteText(value string) error {
	f.writes = append(f.writes, value)
	return nil
}
func (f *fakePlatform) Watch(context.Context, time.Duration, func(string), func(error)) error {
	return nil
}

func testModule() (*Module, *fakePlatform) {
	fake := &fakePlatform{}
	m := New(config.ClipboardConfig{Enabled: true, MaxTextBytes: 1024, WatchInterval: time.Millisecond}, config.DeviceConfig{ID: "pc"}, eventbus.New(), slog.Default())
	m.platform = fake
	return m, fake
}

func TestPushLatestAndDeduplication(t *testing.T) {
	m, fake := testModule()
	mux := http.NewServeMux()
	m.Routes(mux)

	request := httptest.NewRequest(http.MethodPost, "/api/v1/clipboard", strings.NewReader(`{"content":"hello","device_id":"iphone"}`))
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("push status = %d, body = %s", response.Code, response.Body.String())
	}
	var pushed pushResponse
	if err := json.Unmarshal(response.Body.Bytes(), &pushed); err != nil || !pushed.Accepted {
		t.Fatalf("unexpected push response: %#v, err=%v", pushed, err)
	}
	if len(fake.writes) != 1 || fake.writes[0] != "hello" {
		t.Fatalf("expected one platform write, got %#v", fake.writes)
	}

	request = httptest.NewRequest(http.MethodPost, "/api/v1/clipboard", strings.NewReader(`{"content":"hello"}`))
	response = httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	var duplicate pushResponse
	if err := json.Unmarshal(response.Body.Bytes(), &duplicate); err != nil || duplicate.Accepted {
		t.Fatalf("expected duplicate response, got %#v, err=%v", duplicate, err)
	}
	if len(fake.writes) != 1 {
		t.Fatalf("duplicate should not write platform clipboard: %#v", fake.writes)
	}

	response = httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/clipboard/latest", nil))
	if response.Code != http.StatusOK || !contains(response.Body.String(), `"content":"hello"`) {
		t.Fatalf("unexpected latest response: %d %s", response.Code, response.Body.String())
	}
}

func TestPushRejectsOversize(t *testing.T) {
	m, _ := testModule()
	m.cfg.MaxTextBytes = 3
	mux := http.NewServeMux()
	m.Routes(mux)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/v1/clipboard", strings.NewReader(`{"content":"long"}`)))
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
}

func TestPushAcceptsPlainTextBody(t *testing.T) {
	m, fake := testModule()
	mux := http.NewServeMux()
	m.Routes(mux)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/clipboard", strings.NewReader("plain shortcut content"))
	request.Header.Set("Content-Type", "text/plain; charset=utf-8")
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("plain text push status = %d, body = %s", response.Code, response.Body.String())
	}
	if len(fake.writes) != 1 || fake.writes[0] != "plain shortcut content" {
		t.Fatalf("unexpected plain text write: %#v", fake.writes)
	}
}

func contains(value, fragment string) bool {
	for i := 0; i+len(fragment) <= len(value); i++ {
		if value[i:i+len(fragment)] == fragment {
			return true
		}
	}
	return false
}

type windowsWatcherTester interface {
	watchWithDeps(
		ctx context.Context,
		interval time.Duration,
		onChange func(string),
		onError func(error),
		eventLoop func(context.Context, func()) error,
		getSeq func() uintptr,
		readText func() (string, error),
	) error
}

func TestWindowsClipboardWatchEventDrivenAndDeduplication(t *testing.T) {
	tester, ok := newPlatform().(windowsWatcherTester)
	if !ok {
		t.Skip("Windows clipboard watcher test only applies on Windows")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var seq atomic.Uintptr
	var mu sync.Mutex
	text := ""
	var readErr error
	readCalls := 0
	var changes []string
	var errs []error

	err := tester.watchWithDeps(
		ctx,
		300*time.Millisecond,
		func(value string) {
			mu.Lock()
			changes = append(changes, value)
			mu.Unlock()
		},
		func(err error) {
			mu.Lock()
			errs = append(errs, err)
			mu.Unlock()
		},
		func(loopCtx context.Context, onUpdate func()) error {
			// Sequence 0 should be ignored.
			seq.Store(0)
			onUpdate()

			// Sequence 10 -> first read.
			seq.Store(10)
			mu.Lock()
			text = "alpha"
			readErr = nil
			mu.Unlock()
			onUpdate()

			// Duplicate sequence 10 -> deduplicated without reading clipboard again.
			onUpdate()

			// Sequence 11 -> read error routed to onError.
			seq.Store(11)
			mu.Lock()
			readErr = errors.New("clipboard locked")
			mu.Unlock()
			onUpdate()

			// Sequence 12 -> second read.
			seq.Store(12)
			mu.Lock()
			text = "beta"
			readErr = nil
			mu.Unlock()
			onUpdate()

			cancel()
			<-loopCtx.Done()
			return loopCtx.Err()
		},
		func() uintptr { return seq.Load() },
		func() (string, error) {
			mu.Lock()
			defer mu.Unlock()
			readCalls++
			if readErr != nil {
				return "", readErr
			}
			return text, nil
		},
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("watchWithDeps err=%v, want context.Canceled", err)
	}
	if readCalls != 3 {
		t.Fatalf("readCalls=%d, want 3 (zero and duplicate seq should be skipped)", readCalls)
	}
	if strings.Join(changes, ",") != "alpha,beta" {
		t.Fatalf("changes=%v, want [alpha beta]", changes)
	}
	if len(errs) != 1 || errs[0].Error() != "clipboard locked" {
		t.Fatalf("errs=%v, want [clipboard locked]", errs)
	}
}

func TestWindowsClipboardWatchFallsBackToPollingOnListenerFailure(t *testing.T) {
	tester, ok := newPlatform().(windowsWatcherTester)
	if !ok {
		t.Skip("Windows clipboard watcher test only applies on Windows")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var step atomic.Int32
	var mu sync.Mutex
	var changes []string

	err := tester.watchWithDeps(
		ctx,
		2*time.Millisecond,
		func(value string) {
			mu.Lock()
			changes = append(changes, value)
			count := len(changes)
			mu.Unlock()
			if count >= 2 {
				cancel()
			}
		},
		nil,
		func(context.Context, func()) error {
			return errors.New("AddClipboardFormatListener failed")
		},
		func() uintptr {
			switch step.Add(1) {
			case 1, 2:
				return 1
			default:
				return 2
			}
		},
		func() (string, error) {
			if step.Load() <= 2 {
				return "fallback-1", nil
			}
			return "fallback-2", nil
		},
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("fallback watch err=%v, want context.Canceled", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(changes, ",") != "fallback-1,fallback-2" {
		t.Fatalf("fallback changes=%v, want [fallback-1 fallback-2]", changes)
	}
}

func TestWindowsClipboardWatchRealMessageWindowCleanShutdown(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows message-only clipboard watcher test only applies on Windows")
	}
	platform := newPlatform()
	for cycle := 0; cycle < 2; cycle++ {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- platform.Watch(ctx, 300*time.Millisecond, func(string) {}, func(error) {})
		}()
		time.Sleep(25 * time.Millisecond)
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("cycle %d: Watch returned %v, want context.Canceled", cycle, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("cycle %d: Watch did not exit promptly after context cancellation", cycle)
		}
	}
}
