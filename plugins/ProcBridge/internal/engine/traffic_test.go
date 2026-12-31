package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/config"
)

func TestTrafficTrackerHourlyUpsertAndRollover(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 27, 22, 15, 0, 0, time.Local)

	tr := NewTrafficTracker(dir, config.TrafficLogConfig{
		Enabled:     true,
		Granularity: config.TrafficLogHourly,
		LogDir:      "",
	})
	tr.mu.Lock()
	tr.nowFn = func() time.Time { return now }
	tr.period = formatPeriod(now, config.TrafficLogHourly)
	tr.mu.Unlock()
	defer tr.Close()

	tr.AddConnection("ChatGPT.exe")
	tr.AddBytes("ChatGPT.exe", 1000, 2000)
	tr.AddBytes("codex.exe", 500, 4500)
	if err := tr.Flush(); err != nil {
		t.Fatalf("first flush failed: %v", err)
	}

	// Second update in the same hour should upsert instead of duplicating lines.
	tr.AddBytes("chatgpt.exe", 200, 300)
	if err := tr.Flush(); err != nil {
		t.Fatalf("second flush failed: %v", err)
	}

	logPath := filepath.Join(dir, "traffic-2026-12.jsonl")
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected 1 upserted line for same hour, got %d: %s", len(lines), string(raw))
	}

	sum := tr.Summary(10)
	if sum.EffectiveLogDir != dir {
		t.Fatalf("expected default log dir %q, got %q", dir, sum.EffectiveLogDir)
	}
	if sum.Current.TotalUp != 1700 || sum.Current.TotalDown != 6800 {
		t.Fatalf("unexpected totals: up=%d down=%d", sum.Current.TotalUp, sum.Current.TotalDown)
	}
	if len(sum.Current.Processes) != 2 || sum.Current.Processes[0].Name != "codex.exe" {
		t.Fatalf("expected codex.exe sorted first by total bytes, got %+v", sum.Current.Processes)
	}

	// Advance clock to next hour -> rolls over and appends a second line.
	now = now.Add(time.Hour)
	tr.AddBytes("ChatGPT.exe", 100, 200)
	if err := tr.Flush(); err != nil {
		t.Fatalf("rollover flush failed: %v", err)
	}
	raw, err = os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read log file after rollover: %v", err)
	}
	lines = strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 lines after hourly rollover, got %d", len(lines))
	}
}

func TestTrafficTrackerCustomDirAndDailyMode(t *testing.T) {
	defaultDir := t.TempDir()
	customDir := t.TempDir()

	tr := NewTrafficTracker(defaultDir, config.TrafficLogConfig{
		Enabled:     true,
		Granularity: config.TrafficLogDaily,
		LogDir:      customDir,
	})
	defer tr.Close()

	tr.AddBytes("cursor.exe", 4096, 8192)
	if err := tr.Flush(); err != nil {
		t.Fatalf("flush failed: %v", err)
	}

	sum := tr.Summary(10)
	if sum.EffectiveLogDir != customDir {
		t.Fatalf("expected custom log dir %q, got %q", customDir, sum.EffectiveLogDir)
	}
	if sum.Current.Granularity != "daily" {
		t.Fatalf("expected daily granularity, got %q", sum.Current.Granularity)
	}
	if _, err := os.Stat(sum.CurrentLogFile); err != nil {
		t.Fatalf("expected daily log file at %q: %v", sum.CurrentLogFile, err)
	}
}
