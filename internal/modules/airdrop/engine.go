package airdrop

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// EngineFileMeta describes a file metadata entry inside an "asked" event from engine.py.
type EngineFileMeta struct {
	Name string `json:"name"`
	Size *int64 `json:"size"`
	Type string `json:"type"`
}

// EngineEvent represents a decoded JSON line written to stdout by nekodrop's engine.py.
type EngineEvent struct {
	Event   string           `json:"event"`
	ID      string           `json:"id"`
	Name    string           `json:"name"`
	Model   string           `json:"model"`
	Address string           `json:"address"`
	Sender  string           `json:"sender"`
	Peer    string           `json:"peer"`
	Files   []EngineFileMeta `json:"files"`
	Total   *int64           `json:"total"`
	Done    *int64           `json:"done"`
	Waits   bool             `json:"waits"`
	State   string           `json:"state"`
	Reason  string           `json:"reason"`
	Detail  string           `json:"detail"`
	On      bool             `json:"on"`
	Up      bool             `json:"up"`
	Beacon  bool             `json:"beacon"`
	Why     string           `json:"why"`
	Port    int              `json:"port"`
	Folder  string           `json:"folder"`
	Names   []string         `json:"names"`
}

// EngineStartOptions configures how ProcessEngine spawns airdrop/engine.py.
type EngineStartOptions struct {
	PythonExe    string
	EngineScript string
	OpenSSLDir   string
	DeviceName   string
	ReceiveDir   string
	ServiceID    string
	Ask          bool
	IdentityDir  string
	ReceiveMode  string
}

// EngineRunner manages the long-running AirDrop engine process and JSON-line protocol.
type EngineRunner interface {
	Start(opts EngineStartOptions, onEvent func(EngineEvent), onExit func(error)) error
	Running() bool
	Look(on bool) error
	SendFiles(id, peer string, files []string) error
	Answer(id string, accept bool) error
	Cancel(id string) error
	UpdateSettings(name, folder string, ask bool) error
	Stop() error
}

// ProcessEngine runs nekodrop's Python AirDrop engine (engine.py) over stdin/stdout JSON lines.
type ProcessEngine struct {
	logger *slog.Logger

	mu      sync.Mutex
	writeMu sync.Mutex
	running bool
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	doneCh  chan struct{}
}

// NewProcessEngine creates an EngineRunner backed by an external Python process.
func NewProcessEngine(logger *slog.Logger) EngineRunner {
	if logger == nil {
		logger = slog.Default()
	}
	return &ProcessEngine{logger: logger}
}

func (e *ProcessEngine) Start(opts EngineStartOptions, onEvent func(EngineEvent), onExit func(error)) error {
	if strings.TrimSpace(opts.PythonExe) == "" || strings.TrimSpace(opts.EngineScript) == "" {
		return errors.New("python executable or engine script path is missing")
	}

	e.mu.Lock()
	if e.running {
		e.mu.Unlock()
		return nil
	}

	receiveDir, err := resolveEngineReceiveDir(opts.ReceiveDir)
	if err != nil {
		e.mu.Unlock()
		return fmt.Errorf("create AirDrop receive directory: %w", err)
	}

	args := []string{"-u", opts.EngineScript}
	if strings.TrimSpace(opts.DeviceName) != "" {
		args = append(args, "--name", sanitizeEngineDeviceName(opts.DeviceName))
	}
	if receiveDir != "" {
		args = append(args, "--outdir", receiveDir)
	}
	if !opts.Ask {
		args = append(args, "--take-all")
	}

	cmd := exec.Command(opts.PythonExe, args...)
	cmd.Dir = filepath.Dir(opts.EngineScript)
	hideCommandWindow(cmd)

	env := os.Environ()
	env = append(env, "PYTHONIOENCODING=utf-8")
	if strings.TrimSpace(opts.ServiceID) != "" {
		env = append(env, "NEKODROP_SERVICE_ID="+strings.TrimSpace(opts.ServiceID))
	}
	if strings.TrimSpace(opts.OpenSSLDir) != "" {
		env = prependPathEnv(env, opts.OpenSSLDir)
	}
	if strings.TrimSpace(opts.IdentityDir) != "" {
		env = append(env, "NEKODROP_IDENTITY="+strings.TrimSpace(opts.IdentityDir))
		recvMode := "everyone"
		if strings.EqualFold(strings.TrimSpace(opts.ReceiveMode), "contacts") {
			recvMode = "contacts"
		}
		env = append(env, "NEKODROP_RECEIVE="+recvMode)
	}
	cmd.Env = env

	stdin, err := cmd.StdinPipe()
	if err != nil {
		e.mu.Unlock()
		return fmt.Errorf("open engine stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		e.mu.Unlock()
		return fmt.Errorf("open engine stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		e.mu.Unlock()
		return fmt.Errorf("open engine stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		e.mu.Unlock()
		return fmt.Errorf("start AirDrop Python engine: %w", err)
	}

	doneCh := make(chan struct{})
	e.running = true
	e.cmd = cmd
	e.stdin = stdin
	e.doneCh = doneCh
	e.mu.Unlock()

	var ioWG sync.WaitGroup
	ioWG.Add(2)

	go func() {
		defer ioWG.Done()
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var ev EngineEvent
			if err := json.Unmarshal([]byte(line), &ev); err != nil {
				e.logger.Debug("airdrop engine non-json output", "line", line)
				continue
			}
			if onEvent != nil {
				onEvent(ev)
			}
		}
		if err := scanner.Err(); err != nil {
			e.logger.Debug("airdrop engine stdout scanner error", "error", err)
		}
	}()

	var stderrMu sync.Mutex
	stderrLines := make([]string, 0, 3)

	go func() {
		defer ioWG.Done()
		scanner := bufio.NewScanner(stderr)
		scanner.Buffer(make([]byte, 0, 16*1024), 256*1024)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			sanitized := sanitizeEngineStderrLine(line)
			e.logger.Debug("airdrop engine stderr", "line", sanitized)
			stderrMu.Lock()
			if len(stderrLines) >= 3 {
				copy(stderrLines, stderrLines[1:])
				stderrLines[len(stderrLines)-1] = sanitized
			} else {
				stderrLines = append(stderrLines, sanitized)
			}
			stderrMu.Unlock()
		}
	}()

	go func() {
		ioWG.Wait()
		waitErr := cmd.Wait()
		if waitErr != nil {
			stderrMu.Lock()
			var lastLine string
			if len(stderrLines) > 0 {
				lastLine = stderrLines[len(stderrLines)-1]
			}
			stderrMu.Unlock()
			if lastLine != "" {
				waitErr = fmt.Errorf("%w (%s)", waitErr, lastLine)
			}
		}

		e.mu.Lock()
		if e.cmd == cmd {
			e.running = false
			e.cmd = nil
			e.stdin = nil
			e.doneCh = nil
		}
		e.mu.Unlock()
		close(doneCh)

		if onExit != nil {
			onExit(waitErr)
		}
	}()

	return nil
}

func (e *ProcessEngine) Running() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.running
}

func (e *ProcessEngine) Look(on bool) error {
	return e.writeCommand(map[string]any{
		"do": "look",
		"on": on,
	})
}

func (e *ProcessEngine) SendFiles(id, peer string, files []string) error {
	return e.writeCommand(map[string]any{
		"do":    "send",
		"id":    id,
		"peer":  peer,
		"files": files,
	})
}

func (e *ProcessEngine) Answer(id string, accept bool) error {
	return e.writeCommand(map[string]any{
		"do":     "answer",
		"id":     id,
		"accept": accept,
	})
}

func (e *ProcessEngine) Cancel(id string) error {
	return e.writeCommand(map[string]any{
		"do": "cancel",
		"id": id,
	})
}

func (e *ProcessEngine) UpdateSettings(name, folder string, ask bool) error {
	payload := map[string]any{
		"do":  "set",
		"ask": ask,
	}
	if strings.TrimSpace(name) != "" {
		payload["name"] = sanitizeEngineDeviceName(name)
	}
	if strings.TrimSpace(folder) != "" {
		resolvedFolder, err := resolveEngineReceiveDir(folder)
		if err != nil {
			return fmt.Errorf("create AirDrop receive directory: %w", err)
		}
		if resolvedFolder != "" {
			payload["folder"] = resolvedFolder
		}
	}
	return e.writeCommand(payload)
}

func (e *ProcessEngine) Stop() error {
	e.mu.Lock()
	if !e.running || e.cmd == nil {
		e.mu.Unlock()
		return nil
	}
	cmd := e.cmd
	doneCh := e.doneCh
	e.mu.Unlock()

	_ = e.writeCommand(map[string]any{"do": "quit"})

	select {
	case <-doneCh:
		return nil
	case <-time.After(2500 * time.Millisecond):
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-doneCh
		return nil
	}
}

func (e *ProcessEngine) writeCommand(cmdObj map[string]any) error {
	e.mu.Lock()
	running := e.running
	stdin := e.stdin
	e.mu.Unlock()

	if !running || stdin == nil {
		return errors.New("airdrop engine is not running")
	}

	raw, err := json.Marshal(cmdObj)
	if err != nil {
		return err
	}

	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	if _, err := stdin.Write(append(raw, '\n')); err != nil {
		return err
	}
	return nil
}

func prependPathEnv(env []string, dir string) []string {
	out := make([]string, 0, len(env)+1)
	found := false
	for _, entry := range env {
		if len(entry) >= 5 && strings.EqualFold(entry[:5], "PATH=") {
			val := entry[5:]
			out = append(out, "PATH="+dir+string(os.PathListSeparator)+val)
			found = true
			continue
		}
		out = append(out, entry)
	}
	if !found {
		out = append(out, "PATH="+dir)
	}
	return out
}

const (
	maxEngineNameRunes   = 63
	maxEngineStderrRunes = 240
)

var windowsDrivePathPattern = regexp.MustCompile(`[A-Za-z]:[\\/][^\s'":<>|*?\r\n]*`)

func resolveEngineReceiveDir(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	absDir, err := filepath.Abs(filepath.Clean(trimmed))
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return "", err
	}
	return absDir, nil
}

func sanitizeEngineDeviceName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "Windows PC"
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for _, r := range trimmed {
		if isUnsafeEngineNameRune(r) {
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.TrimSpace(b.String())
	if cleaned == "" {
		return "Windows PC"
	}
	if utf8.RuneCountInString(cleaned) > maxEngineNameRunes {
		runes := []rune(cleaned)
		cleaned = strings.TrimSpace(string(runes[:maxEngineNameRunes]))
		if cleaned == "" {
			return "Windows PC"
		}
	}
	return cleaned
}

func isUnsafeEngineNameRune(r rune) bool {
	if r < 32 || (r >= 0x7f && r <= 0x9f) {
		return true
	}
	if (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) || (r >= 0x200b && r <= 0x200f) || r == 0xfeff {
		return true
	}
	return strings.ContainsRune("/\\<>:\"|?*", r)
}

func sanitizeEngineStderrLine(line string) string {
	collapsed := strings.Join(strings.Fields(line), " ")
	if collapsed == "" {
		return ""
	}
	redacted := windowsDrivePathPattern.ReplaceAllString(collapsed, "<path>")
	if utf8.RuneCountInString(redacted) <= maxEngineStderrRunes {
		return redacted
	}
	runes := []rune(redacted)
	return string(runes[:maxEngineStderrRunes-3]) + "..."
}
