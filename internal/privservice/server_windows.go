//go:build windows

package privservice

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

const (
	pipeAccessDuplex       = 0x00000003
	pipeTypeByte           = 0x00000000
	pipeReadModeByte       = 0x00000000
	pipeWait               = 0x00000000
	pipeRejectRemoteClient = 0x00000008
	pipeUnlimitedInstances = 255
	pipeBufferSize         = 65536
	pipeSDDL               = "D:(A;;GA;;;SY)(A;;GA;;;BA)(A;;GRGW;;;AU)"
)

var (
	modKernel32          = windows.NewLazySystemDLL("kernel32.dll")
	procCreateNamedPipeW = modKernel32.NewProc("CreateNamedPipeW")
	procConnectNamedPipe = modKernel32.NewProc("ConnectNamedPipe")
	procDisconnectPipe   = modKernel32.NewProc("DisconnectNamedPipe")
	procFlushFileBuffers = modKernel32.NewProc("FlushFileBuffers")
)

func unsafePointerBytes(b []byte) unsafe.Pointer {
	if len(b) == 0 {
		return nil
	}
	return unsafe.Pointer(&b[0])
}

type managedProc struct {
	info ManagedPlugin
	cmd  *exec.Cmd
}

// Server runs inside prismdock-service.exe (under LocalSystem) and supervises
// allowlisted elevated plugin sidecars over a local Authenticated-User Named Pipe.
type Server struct {
	version      string
	serviceName  string
	dataDirName  string
	pipePath     string
	token        string
	allowedRoots []string
	startedAt    time.Time
	logger       *slog.Logger

	mu      sync.Mutex
	mode    string
	plugins map[string]*managedProc
}

type ServerOptions struct {
	Version      string
	ServiceName  string
	DataDirName  string
	PipePath     string
	StartupMode  string
	AllowedRoots []string
	Logger       *slog.Logger
}

func NewServer(opts ServerOptions) (*Server, error) {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	tok := ReadToken(opts.DataDirName)
	if tok == "" {
		generated, err := GenerateToken()
		if err != nil {
			return nil, fmt.Errorf("generate IPC token: %w", err)
		}
		dir := ProgramDataDir(opts.DataDirName)
		_ = os.MkdirAll(dir, 0o755)
		if err := os.WriteFile(TokenPath(opts.DataDirName), []byte(generated+"\n"), 0o644); err != nil {
			return nil, fmt.Errorf("write IPC token: %w", err)
		}
		hardenProgramDataACL(dir)
		tok = generated
	}
	roots := append([]string(nil), opts.AllowedRoots...)
	cfgMode := ""
	if cfg, err := LoadServiceConfig(opts.DataDirName); err == nil {
		roots = append(roots, cfg.AllowedRoots...)
		cfgMode = strings.TrimSpace(cfg.StartupMode)
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		roots = append(roots, filepath.Dir(exe))
	}
	rawMode := strings.TrimSpace(opts.StartupMode)
	if rawMode == "" && strings.TrimSpace(opts.ServiceName) != "" {
		if installed, _, scmMode, err := QueryWindowsService(opts.ServiceName); err == nil && installed && scmMode != "" {
			rawMode = scmMode
		}
	}
	if rawMode == "" {
		rawMode = cfgMode
	}
	mode, err := NormalizeStartupMode(rawMode)
	if err != nil {
		mode = StartupModeAuto
	}
	return &Server{
		version:      opts.Version,
		serviceName:  opts.ServiceName,
		dataDirName:  opts.DataDirName,
		pipePath:     opts.PipePath,
		token:        tok,
		allowedRoots: dedupeRoots(roots),
		startedAt:    time.Now().UTC(),
		logger:       opts.Logger,
		mode:         mode,
		plugins:      make(map[string]*managedProc),
	}, nil
}

// Run serves IPC requests over the Windows Named Pipe until ctx is canceled.
func (s *Server) Run(ctx context.Context) error {
	sd, err := windows.SecurityDescriptorFromString(pipeSDDL)
	if err != nil {
		return fmt.Errorf("parse pipe SDDL: %w", err)
	}
	sa := &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
		InheritHandle:      0,
	}
	pipeNamePtr, err := windows.UTF16PtrFromString(s.pipePath)
	if err != nil {
		return fmt.Errorf("encode pipe path: %w", err)
	}

	// Unblock blocking ConnectNamedPipe when ctx is canceled by opening a dummy client connection.
	go func() {
		<-ctx.Done()
		s.stopAllPlugins()
		if h, err := windows.CreateFile(pipeNamePtr, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, 0, 0); err == nil {
			_ = windows.CloseHandle(h)
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}

		h, _, callErr := procCreateNamedPipeW.Call(
			uintptr(unsafe.Pointer(pipeNamePtr)),
			pipeAccessDuplex,
			pipeTypeByte|pipeReadModeByte|pipeWait|pipeRejectRemoteClient,
			pipeUnlimitedInstances,
			pipeBufferSize,
			pipeBufferSize,
			0,
			uintptr(unsafe.Pointer(sa)),
		)
		handle := windows.Handle(h)
		if handle == windows.InvalidHandle {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(250 * time.Millisecond):
				s.logger.Warn("CreateNamedPipeW failed", "error", callErr)
				continue
			}
		}

		r, _, connErr := procConnectNamedPipe.Call(uintptr(handle), 0)
		if r == 0 && connErr != windows.ERROR_PIPE_CONNECTED {
			_ = windows.CloseHandle(handle)
			continue
		}
		select {
		case <-ctx.Done():
			_, _, _ = procDisconnectPipe.Call(uintptr(handle))
			_ = windows.CloseHandle(handle)
			return nil
		default:
		}
		go s.handlePipeConn(handle)
	}
}

func (s *Server) handlePipeConn(handle windows.Handle) {
	defer func() {
		_, _, _ = procFlushFileBuffers.Call(uintptr(handle))
		_, _, _ = procDisconnectPipe.Call(uintptr(handle))
		_ = windows.CloseHandle(handle)
	}()
	rw := pipeHandleRW{h: handle}
	reader := bufio.NewReader(io.LimitReader(rw, 256*1024))
	line, err := reader.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return
	}
	var req Request
	if err := json.Unmarshal(line, &req); err != nil {
		s.writeResp(rw, Response{OK: false, Error: "invalid request payload"})
		return
	}
	resp := s.dispatch(req)
	s.writeResp(rw, resp)
}

func (s *Server) writeResp(w io.Writer, resp Response) {
	raw, err := json.Marshal(resp)
	if err != nil {
		return
	}
	raw = append(raw, '\n')
	_, _ = w.Write(raw)
}

func (s *Server) dispatch(req Request) Response {
	if !ConstantTimeTokenEqual(req.Token, s.token) {
		return Response{OK: false, Error: "unauthorized"}
	}
	switch req.Action {
	case ActionPing, ActionStatus:
		s.mu.Lock()
		mode := s.mode
		plugins := make([]ManagedPlugin, 0, len(s.plugins))
		for _, mp := range s.plugins {
			plugins = append(plugins, mp.info)
		}
		s.mu.Unlock()
		return Response{
			OK:             true,
			Version:        s.version,
			ServiceName:    s.serviceName,
			StartupMode:    mode,
			PID:            os.Getpid(),
			UptimeSeconds:  int64(time.Since(s.startedAt).Seconds()),
			ManagedPlugins: plugins,
		}

	case ActionStartPlugin:
		return s.handleStartPlugin(req)

	case ActionStopPlugin:
		return s.handleStopPlugin(req.PluginID)

	case ActionPluginStatus:
		if err := ValidatePluginID(req.PluginID); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		s.mu.Lock()
		mp, ok := s.plugins[req.PluginID]
		s.mu.Unlock()
		if !ok {
			p := ManagedPlugin{PluginID: req.PluginID, Running: false}
			return Response{OK: true, Plugin: &p}
		}
		p := mp.info
		return Response{OK: true, Plugin: &p}

	case ActionServiceControl:
		if err := ValidateControlledService(req.TargetService); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		switch strings.ToLower(strings.TrimSpace(req.ServiceAction)) {
		case "start":
			if err := StartWindowsService(req.TargetService, 12*time.Second); err != nil {
				return Response{OK: false, Error: err.Error()}
			}
			return Response{OK: true, ServiceRunning: true}
		case "stop":
			if err := StopWindowsService(req.TargetService, 12*time.Second); err != nil {
				return Response{OK: false, Error: err.Error()}
			}
			return Response{OK: true, ServiceRunning: false}
		case "status":
			_, running, _, err := QueryWindowsService(req.TargetService)
			if err != nil {
				return Response{OK: false, Error: err.Error()}
			}
			return Response{OK: true, ServiceRunning: running}
		default:
			return Response{OK: false, Error: "invalid service_action"}
		}

	case ActionSetStartupMode:
		mode, err := NormalizeStartupMode(req.StartupMode)
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		if err := SetServiceStartupMode(s.serviceName, mode); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		s.mu.Lock()
		s.mode = mode
		s.mu.Unlock()
		if cfg, err := LoadServiceConfig(s.dataDirName); err == nil {
			cfg.StartupMode = mode
			_ = SaveServiceConfig(s.dataDirName, cfg)
		}
		return Response{OK: true, StartupMode: mode}

	case ActionRunScript:
		return s.handleRunScript(req)

	default:
		return Response{OK: false, Error: "unknown action"}
	}
}

func (s *Server) handleRunScript(req Request) Response {
	scriptPath, err := ValidatePluginScript(req.PluginID, req.ScriptPath, s.allowedRoots)
	if err != nil {
		return Response{OK: false, Error: err.Error()}
	}
	if err := ValidateScriptArgs(req.PluginID, req.Args); err != nil {
		return Response{OK: false, Error: err.Error()}
	}

	psExe := "powershell.exe"
	if sysRoot := strings.TrimSpace(os.Getenv("SystemRoot")); sysRoot != "" {
		cand := filepath.Join(sysRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		if info, statErr := os.Stat(cand); statErr == nil && !info.IsDir() {
			psExe = cand
		}
	}

	cmdArgs := []string{
		"-NoProfile",
		"-ExecutionPolicy", "Bypass",
		"-WindowStyle", "Hidden",
		"-File", scriptPath,
	}
	cmdArgs = append(cmdArgs, req.Args...)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	cmd := exec.CommandContext(ctx, psExe, cmdArgs...)
	cmd.Dir = filepath.Dir(scriptPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, runErr := cmd.CombinedOutput()
	outText := strings.TrimSpace(strings.TrimPrefix(string(out), "\uFEFF"))
	if len(outText) > 2000 {
		outText = outText[len(outText)-2000:]
	}
	if runErr != nil {
		exitCode := 1
		if exitErr, ok := runErr.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		}
		errMsg := runErr.Error()
		if outText != "" {
			errMsg = fmt.Sprintf("script exited with code %d: %s", exitCode, outText)
		}
		return Response{
			OK:       false,
			Error:    errMsg,
			ExitCode: exitCode,
			Output:   outText,
		}
	}
	return Response{
		OK:       true,
		ExitCode: 0,
		Output:   outText,
	}
}

func (s *Server) handleStartPlugin(req Request) Response {
	exePath, err := ValidatePluginExecutable(req.PluginID, req.ExePath, s.allowedRoots)
	if err != nil {
		return Response{OK: false, Error: err.Error()}
	}

	s.mu.Lock()
	if existing, ok := s.plugins[req.PluginID]; ok && existing.info.Running {
		p := existing.info
		s.mu.Unlock()
		return Response{OK: true, Plugin: &p}
	}
	s.mu.Unlock()

	workDir := filepath.Dir(exePath)
	if wd := strings.TrimSpace(req.WorkDir); wd != "" {
		if absWD, err := filepath.Abs(filepath.Clean(wd)); err == nil {
			if info, err := os.Stat(absWD); err == nil && info.IsDir() {
				workDir = absWD
			}
		}
	}

	cmd := exec.Command(exePath, req.Args...)
	cmd.Dir = workDir
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if len(req.Env) > 0 {
		env := os.Environ()
		for k, v := range req.Env {
			if strings.TrimSpace(k) != "" {
				env = append(env, k+"="+v)
			}
		}
		cmd.Env = env
	}
	if err := cmd.Start(); err != nil {
		return Response{OK: false, Error: fmt.Sprintf("start plugin %s: %v", req.PluginID, err)}
	}

	mp := &managedProc{
		info: ManagedPlugin{
			PluginID:  req.PluginID,
			Running:   true,
			PID:       cmd.Process.Pid,
			StartedAt: time.Now().UTC(),
		},
		cmd: cmd,
	}
	s.mu.Lock()
	s.plugins[req.PluginID] = mp
	s.mu.Unlock()

	go func(pluginID string, proc *managedProc) {
		waitErr := proc.cmd.Wait()
		s.mu.Lock()
		if cur, ok := s.plugins[pluginID]; ok && cur == proc {
			cur.info.Running = false
			cur.info.PID = 0
			if waitErr != nil {
				cur.info.LastError = waitErr.Error()
			}
		}
		s.mu.Unlock()
	}(req.PluginID, mp)

	p := mp.info
	return Response{OK: true, Plugin: &p}
}

func (s *Server) handleStopPlugin(pluginID string) Response {
	if err := ValidatePluginID(pluginID); err != nil {
		return Response{OK: false, Error: err.Error()}
	}
	s.mu.Lock()
	mp, ok := s.plugins[pluginID]
	s.mu.Unlock()
	if !ok || !mp.info.Running || mp.cmd == nil || mp.cmd.Process == nil {
		p := ManagedPlugin{PluginID: pluginID, Running: false}
		return Response{OK: true, Plugin: &p}
	}
	_ = mp.cmd.Process.Kill()
	p := ManagedPlugin{PluginID: pluginID, Running: false}
	return Response{OK: true, Plugin: &p}
}

func (s *Server) stopAllPlugins() {
	s.mu.Lock()
	procs := make([]*managedProc, 0, len(s.plugins))
	for _, mp := range s.plugins {
		if mp.info.Running && mp.cmd != nil && mp.cmd.Process != nil {
			procs = append(procs, mp)
		}
	}
	s.mu.Unlock()
	for _, mp := range procs {
		_ = mp.cmd.Process.Kill()
	}
}

// Execute implements golang.org/x/sys/windows/svc.Handler for Windows SCM.
func (s *Server) Execute(_ []string, r <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	const accepted = svc.AcceptStop | svc.AcceptShutdown
	changes <- svc.Status{State: svc.StartPending}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = s.Run(ctx)
	}()

	changes <- svc.Status{State: svc.Running, Accepts: accepted}
	for c := range r {
		switch c.Cmd {
		case svc.Interrogate:
			changes <- c.CurrentStatus
		case svc.Stop, svc.Shutdown:
			changes <- svc.Status{State: svc.StopPending}
			cancel()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
			return false, 0
		}
	}
	cancel()
	return false, 0
}
