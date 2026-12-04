package logger

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNewFormatsAndLevels(t *testing.T) {
	t.Run("pretty default omits debug and formats module", func(t *testing.T) {
		var buf bytes.Buffer
		log := New("INFO", "pretty", &buf).With("module", "http")
		log.Debug("ignored debug")
		log.Info("GET /api/v1/clipboard/latest", "status", 200, "duration", 1540*time.Microsecond, "certificate_sha256", "")
		log.Warn("rate warning", "code", 429)
		log.Error("request failed", "error", errors.New("boom boom"))

		output := buf.String()
		if strings.Contains(output, "ignored debug") {
			t.Fatalf("debug message leaked into info logger: %s", output)
		}
		if strings.Contains(output, "\x1b[") {
			t.Fatalf("non-tty buffer must not contain ANSI escapes: %q", output)
		}
		if strings.Contains(output, "module=http") {
			t.Fatalf("module attr duplicated in trailing key-values: %s", output)
		}
		if strings.Contains(output, "certificate_sha256") {
			t.Fatalf("empty string attr should be skipped: %s", output)
		}
		for _, want := range []string{
			"INF",
			"[http]",
			"GET /api/v1/clipboard/latest",
			"status=200",
			"duration=1.5ms",
			"WRN",
			"ERR",
			`error="boom boom"`,
		} {
			if !strings.Contains(output, want) {
				t.Fatalf("pretty output missing %q:\n%s", want, output)
			}
		}
	})

	t.Run("text format preserves logfmt", func(t *testing.T) {
		var buf bytes.Buffer
		log := New("warn", "text", &buf)
		log.Info("skip info")
		log.Warn("kept warn", "count", 3)
		output := buf.String()
		if strings.Contains(output, "skip info") {
			t.Fatalf("info leaked into warn logger: %s", output)
		}
		if !strings.Contains(output, "level=WARN") || !strings.Contains(output, `msg="kept warn"`) {
			t.Fatalf("text format unexpected: %s", output)
		}
	})

	t.Run("json format outputs valid json", func(t *testing.T) {
		var buf bytes.Buffer
		log := New("debug", "json", &buf).With("module", "sync")
		log.Debug("trace", "ok", true)
		var decoded map[string]any
		if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
			t.Fatalf("invalid json output %q: %v", buf.String(), err)
		}
		if decoded["msg"] != "trace" || decoded["module"] != "sync" {
			t.Fatalf("unexpected json payload: %#v", decoded)
		}
	})
}

func TestPrettyHandlerGroupsColorAndConcurrency(t *testing.T) {
	t.Run("with group and record module override", func(t *testing.T) {
		var buf bytes.Buffer
		log := slog.New(newPrettyHandler(&buf, slog.LevelDebug, false))
		grouped := log.WithGroup("req").With("id", "abc")
		grouped.Info("handled", "path", "/app/", slog.Group("meta", slog.Int("bytes", 42)))

		output := buf.String()
		for _, want := range []string{"req.id=abc", "req.path=/app/", "req.meta.bytes=42"} {
			if !strings.Contains(output, want) {
				t.Fatalf("missing grouped attr %q in %s", want, output)
			}
		}

		buf.Reset()
		log.Info("ready", "module", "app", "gui", "http://127.0.0.1:38899/app/")
		if !strings.Contains(buf.String(), "[app]") || strings.Contains(buf.String(), "module=app") {
			t.Fatalf("record module extraction failed: %s", buf.String())
		}
	})

	t.Run("color toggle and NO_COLOR", func(t *testing.T) {
		var colored bytes.Buffer
		clog := slog.New(newPrettyHandler(&colored, slog.LevelInfo, true)).With("module", "app")
		clog.Error("failed", "error", errors.New("oops"))
		if !strings.Contains(colored.String(), "\x1b[") {
			t.Fatalf("expected ANSI escape sequences when color enabled: %q", colored.String())
		}

		t.Setenv("NO_COLOR", "1")
		if enableColorForWriter(&colored) {
			t.Fatal("NO_COLOR should disable color")
		}
	})

	t.Run("concurrent writes keep intact lines", func(t *testing.T) {
		var buf bytes.Buffer
		log := New("info", "pretty", &buf).With("module", "files")
		var wg sync.WaitGroup
		for i := 0; i < 20; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				log.Info("share created", "worker", idx)
			}(i)
		}
		wg.Wait()
		lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
		if len(lines) != 20 {
			t.Fatalf("expected 20 intact lines, got %d:\n%s", len(lines), buf.String())
		}
		for i, line := range lines {
			if !strings.Contains(line, "[files]") || !strings.Contains(line, "share created") {
				t.Fatalf("corrupted line %d: %q", i, line)
			}
		}
	})
}

func TestFormatDuration(t *testing.T) {
	cases := map[time.Duration]string{
		500 * time.Nanosecond:   "1µs",
		180 * time.Microsecond:  "180µs",
		1540 * time.Microsecond: "1.5ms",
		2345 * time.Millisecond: "2.35s",
		-5 * time.Millisecond:   "-5ms",
	}
	for input, want := range cases {
		if got := formatDuration(input); got != want {
			t.Fatalf("formatDuration(%v) = %q, want %q (all=%v)", input, got, want, fmt.Sprint(cases))
		}
	}
}
