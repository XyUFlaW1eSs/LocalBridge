package engine

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/config"
)

const (
	defaultTrafficHistoryLimit = 48
	trafficFlushInterval       = 60 * time.Second
)

// ProcessTraffic records cumulative upload/download bytes and connection count for one process in a period.
type ProcessTraffic struct {
	Name        string `json:"name"`
	BytesUp     int64  `json:"bytes_up"`
	BytesDown   int64  `json:"bytes_down"`
	Connections int64  `json:"connections"`
}

// TrafficLogEntry is a single lightweight hourly or daily summary line written to traffic-YYYY-MM.jsonl.
type TrafficLogEntry struct {
	Period      string           `json:"period"`
	Granularity string           `json:"granularity"`
	TotalUp     int64            `json:"total_up"`
	TotalDown   int64            `json:"total_down"`
	TotalBytes  int64            `json:"total_bytes"`
	UpdatedAt   string           `json:"updated_at"`
	Processes   []ProcessTraffic `json:"processes"`
}

// TrafficSummary is returned by the API to inspect current period stats and recent history logs.
type TrafficSummary struct {
	Config          config.TrafficLogConfig `json:"config"`
	EffectiveLogDir string                  `json:"effective_log_dir"`
	CurrentLogFile  string                  `json:"current_log_file"`
	Current         TrafficLogEntry         `json:"current"`
	History         []TrafficLogEntry       `json:"history"`
}

// TrafficTracker aggregates lightweight per-process upload/download statistics by hour or day
// and persists compact JSONL log entries without storing per-packet or per-URL bloat.
type TrafficTracker struct {
	mu         sync.Mutex
	defaultDir string
	cfg        config.TrafficLogConfig
	nowFn      func() time.Time

	period      string
	granularity config.TrafficLogGranularity
	totalUp     int64
	totalDown   int64
	processes   map[string]*ProcessTraffic // key: lowercase process name
	dirty       bool

	stopCh   chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup
}

func NewTrafficTracker(defaultDir string, cfg config.TrafficLogConfig) *TrafficTracker {
	cfg = normalizeTrafficCfg(cfg)
	t := &TrafficTracker{
		defaultDir:  strings.TrimSpace(defaultDir),
		cfg:         cfg,
		nowFn:       time.Now,
		granularity: cfg.Granularity,
		processes:   make(map[string]*ProcessTraffic),
		stopCh:      make(chan struct{}),
	}
	t.period = formatPeriod(t.nowFn(), t.granularity)
	t.loadCurrentPeriodLocked()
	t.wg.Add(1)
	go t.flushLoop()
	return t
}

func normalizeTrafficCfg(cfg config.TrafficLogConfig) config.TrafficLogConfig {
	if cfg.Granularity != config.TrafficLogDaily {
		cfg.Granularity = config.TrafficLogHourly
	}
	cfg.LogDir = strings.TrimSpace(cfg.LogDir)
	return cfg
}

func formatPeriod(now time.Time, g config.TrafficLogGranularity) string {
	if g == config.TrafficLogDaily {
		return now.Format("2006-01-02")
	}
	return now.Format("2006-01-02 15:00")
}

func (t *TrafficTracker) effectiveLogDirLocked() string {
	if t.cfg.LogDir != "" {
		return t.cfg.LogDir
	}
	if t.defaultDir != "" {
		return t.defaultDir
	}
	return "."
}

func (t *TrafficTracker) logFilePathLocked(now time.Time) string {
	return filepath.Join(t.effectiveLogDirLocked(), fmt.Sprintf("traffic-%s.jsonl", now.Format("2006-01")))
}

func (t *TrafficTracker) SetDefaultDir(dir string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.defaultDir = strings.TrimSpace(dir)
}

// Configure updates enabled/granularity/log_dir settings. If dirty, flushes the previous bucket first.
func (t *TrafficTracker) Configure(cfg config.TrafficLogConfig) {
	cfg = normalizeTrafficCfg(cfg)
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.dirty && t.cfg.Enabled {
		_ = t.flushLocked(t.nowFn())
	}
	prevGran := t.granularity
	prevDir := t.effectiveLogDirLocked()
	t.cfg = cfg
	newDir := t.effectiveLogDirLocked()

	if prevGran != cfg.Granularity || prevDir != newDir {
		t.granularity = cfg.Granularity
		t.period = formatPeriod(t.nowFn(), t.granularity)
		t.totalUp = 0
		t.totalDown = 0
		t.processes = make(map[string]*ProcessTraffic)
		t.dirty = false
		t.loadCurrentPeriodLocked()
	}
}

func (t *TrafficTracker) AddBytes(processName string, up, down int64) {
	if up <= 0 && down <= 0 {
		return
	}
	name := strings.TrimSpace(processName)
	if name == "" {
		name = "unknown"
	}
	key := strings.ToLower(name)

	t.mu.Lock()
	defer t.mu.Unlock()
	t.rolloverIfNeededLocked(t.nowFn())

	pt := t.processes[key]
	if pt == nil {
		pt = &ProcessTraffic{Name: name}
		t.processes[key] = pt
	}
	pt.BytesUp += up
	pt.BytesDown += down
	t.totalUp += up
	t.totalDown += down
	t.dirty = true
}

func (t *TrafficTracker) AddConnection(processName string) {
	name := strings.TrimSpace(processName)
	if name == "" {
		name = "unknown"
	}
	key := strings.ToLower(name)

	t.mu.Lock()
	defer t.mu.Unlock()
	t.rolloverIfNeededLocked(t.nowFn())

	pt := t.processes[key]
	if pt == nil {
		pt = &ProcessTraffic{Name: name}
		t.processes[key] = pt
	}
	pt.Connections++
	t.dirty = true
}

func (t *TrafficTracker) rolloverIfNeededLocked(now time.Time) {
	cur := formatPeriod(now, t.granularity)
	if cur == t.period {
		return
	}
	if t.dirty && t.cfg.Enabled {
		_ = t.flushLocked(now)
	}
	t.period = cur
	t.totalUp = 0
	t.totalDown = 0
	t.processes = make(map[string]*ProcessTraffic)
	t.dirty = false
}

func (t *TrafficTracker) snapshotLocked(now time.Time) TrafficLogEntry {
	procs := make([]ProcessTraffic, 0, len(t.processes))
	for _, pt := range t.processes {
		procs = append(procs, *pt)
	}
	sort.Slice(procs, func(i, j int) bool {
		ti := procs[i].BytesUp + procs[i].BytesDown
		tj := procs[j].BytesUp + procs[j].BytesDown
		if ti != tj {
			return ti > tj
		}
		return strings.ToLower(procs[i].Name) < strings.ToLower(procs[j].Name)
	})
	return TrafficLogEntry{
		Period:      t.period,
		Granularity: string(t.granularity),
		TotalUp:     t.totalUp,
		TotalDown:   t.totalDown,
		TotalBytes:  t.totalUp + t.totalDown,
		UpdatedAt:   now.Format(time.RFC3339),
		Processes:   procs,
	}
}

func (t *TrafficTracker) Flush() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.nowFn()
	t.rolloverIfNeededLocked(now)
	if !t.cfg.Enabled || !t.dirty {
		return nil
	}
	return t.flushLocked(now)
}

func (t *TrafficTracker) flushLocked(now time.Time) error {
	if !t.cfg.Enabled {
		return nil
	}
	if t.totalUp == 0 && t.totalDown == 0 && len(t.processes) == 0 {
		t.dirty = false
		return nil
	}
	dir := t.effectiveLogDirLocked()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	logPath := t.logFilePathLocked(now)
	entry := t.snapshotLocked(now)
	encoded, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	if err := upsertJSONLLine(logPath, entry.Period, entry.Granularity, encoded); err != nil {
		return err
	}
	t.dirty = false
	return nil
}

func (t *TrafficTracker) loadCurrentPeriodLocked() {
	logPath := t.logFilePathLocked(t.nowFn())
	entries, err := readJSONLEntries(logPath)
	if err != nil || len(entries) == 0 {
		return
	}
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if e.Period == t.period && e.Granularity == string(t.granularity) {
			t.totalUp = e.TotalUp
			t.totalDown = e.TotalDown
			for _, pt := range e.Processes {
				cp := pt
				t.processes[strings.ToLower(pt.Name)] = &cp
			}
			return
		}
	}
}

func (t *TrafficTracker) Summary(maxHistory int) TrafficSummary {
	if maxHistory <= 0 {
		maxHistory = defaultTrafficHistoryLimit
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.nowFn()
	t.rolloverIfNeededLocked(now)
	logPath := t.logFilePathLocked(now)
	history, _ := readJSONLEntries(logPath)
	// Return newest first, capped at maxHistory.
	reversed := make([]TrafficLogEntry, 0, minInt(len(history), maxHistory))
	for i := len(history) - 1; i >= 0 && len(reversed) < maxHistory; i-- {
		reversed = append(reversed, history[i])
	}
	return TrafficSummary{
		Config:          t.cfg,
		EffectiveLogDir: t.effectiveLogDirLocked(),
		CurrentLogFile:  logPath,
		Current:         t.snapshotLocked(now),
		History:         reversed,
	}
}

func (t *TrafficTracker) Close() {
	t.stopOnce.Do(func() {
		close(t.stopCh)
	})
	t.wg.Wait()
	_ = t.Flush()
}

func (t *TrafficTracker) flushLoop() {
	defer t.wg.Done()
	ticker := time.NewTicker(trafficFlushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-t.stopCh:
			return
		case <-ticker.C:
			_ = t.Flush()
		}
	}
}

func upsertJSONLLine(path, period, granularity string, newLine []byte) error {
	var lines [][]byte
	if raw, err := os.ReadFile(path); err == nil {
		sc := bufio.NewScanner(strings.NewReader(string(raw)))
		sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for sc.Scan() {
			trimmed := strings.TrimSpace(sc.Text())
			if trimmed != "" {
				lines = append(lines, []byte(trimmed))
			}
		}
	}

	replaced := false
	for i := len(lines) - 1; i >= 0; i-- {
		var meta struct {
			Period      string `json:"period"`
			Granularity string `json:"granularity"`
		}
		if json.Unmarshal(lines[i], &meta) == nil && meta.Period == period && meta.Granularity == granularity {
			lines[i] = newLine
			replaced = true
			break
		}
	}
	if !replaced {
		lines = append(lines, newLine)
	}

	var buf strings.Builder
	for _, line := range lines {
		buf.Write(line)
		buf.WriteByte('\n')
	}

	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".traffic-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.WriteString(buf.String()); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(path)
		if err2 := os.Rename(tmpPath, path); err2 != nil {
			_ = os.Remove(tmpPath)
			return err2
		}
	}
	return nil
}

func readJSONLEntries(path string) ([]TrafficLogEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var out []TrafficLogEntry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var e TrafficLogEntry
		if json.Unmarshal([]byte(line), &e) == nil && e.Period != "" {
			out = append(out, e)
		}
	}
	return out, sc.Err()
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
