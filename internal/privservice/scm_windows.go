//go:build windows

package privservice

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// Grant SYSTEM full, Administrators full, and Authenticated Users query/start/stop (no config/delete).
const serviceAccessSDDL = "D:(A;;CCLCSWRPWPDTLOCRRC;;;SY)(A;;CCDCLCSWRPWPDTLOCRSDRCWDWO;;;BA)(A;;CCLCSWLOCRRCRPWP;;;AU)"

type InstallOptions struct {
	ServiceName        string
	ServiceDisplayName string
	Description        string
	DataDirName        string
	PipeName           string
	ExecutablePath     string
	BrandFilePath      string
	StartupMode        string
	AllowedRoots       []string
}

// InstallOrUpdateService installs (or updates) the Windows System Service, configures
// secure token/config files in %ProgramData%, applies non-admin start/stop DACL, and starts it.
func InstallOrUpdateService(opts InstallOptions) error {
	mode, err := NormalizeStartupMode(opts.StartupMode)
	if err != nil {
		return err
	}
	exePath, err := filepath.Abs(filepath.Clean(strings.TrimSpace(opts.ExecutablePath)))
	if err != nil || exePath == "" {
		return fmt.Errorf("invalid service executable path: %w", err)
	}
	if info, err := os.Stat(exePath); err != nil || info.IsDir() {
		return fmt.Errorf("service executable not found: %s", exePath)
	}

	// Ensure ProgramData directory, shared IPC token, and trusted roots config exist with tight ACLs.
	progDir := ProgramDataDir(opts.DataDirName)
	if err := os.MkdirAll(progDir, 0o755); err != nil {
		return fmt.Errorf("create program data dir: %w", err)
	}
	tokPath := TokenPath(opts.DataDirName)
	if existing := ReadToken(opts.DataDirName); existing == "" {
		tok, err := GenerateToken()
		if err != nil {
			return fmt.Errorf("generate service token: %w", err)
		}
		if err := os.WriteFile(tokPath, []byte(tok+"\n"), 0o644); err != nil {
			return fmt.Errorf("write service token: %w", err)
		}
	}
	hardenProgramDataACL(progDir)

	roots := dedupeRoots(append([]string{filepath.Dir(exePath)}, opts.AllowedRoots...))
	svcCfg := ServiceConfig{
		ServiceName:  opts.ServiceName,
		PipeName:     opts.PipeName,
		StartupMode:  mode,
		AllowedRoots: roots,
	}
	if err := SaveServiceConfig(opts.DataDirName, svcCfg); err != nil {
		return fmt.Errorf("save service config: %w", err)
	}

	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect Windows Service Control Manager (admin required): %w", err)
	}
	defer m.Disconnect()

	startType := uint32(mgr.StartAutomatic)
	if mode == StartupModeOnDemand {
		startType = uint32(mgr.StartManual)
	}
	args := []string{}
	if bf := strings.TrimSpace(opts.BrandFilePath); bf != "" {
		args = append(args, "-brand-file", bf)
	}
	desc := strings.TrimSpace(opts.Description)
	if desc == "" {
		desc = opts.ServiceDisplayName + " — manages elevated plugin sidecars without repeated UAC prompts."
	}

	s, err := m.OpenService(opts.ServiceName)
	if err == nil {
		// Stop existing service if running, update binary/config, then restart.
		_ = stopServiceWait(s, 8*time.Second)
		cfg, cfgErr := s.Config()
		if cfgErr == nil {
			cfg.BinaryPathName = buildServiceBinaryCmd(exePath, args)
			cfg.DisplayName = opts.ServiceDisplayName
			cfg.Description = desc
			cfg.StartType = startType
			if err := s.UpdateConfig(cfg); err != nil {
				_ = s.Close()
				return fmt.Errorf("update service config: %w", err)
			}
		}
		_ = s.Close()
	} else {
		s, err = m.CreateService(opts.ServiceName, exePath, mgr.Config{
			DisplayName: opts.ServiceDisplayName,
			Description: desc,
			StartType:   startType,
		}, args...)
		if err != nil {
			return fmt.Errorf("create Windows service %q: %w", opts.ServiceName, err)
		}
		_ = s.Close()
	}

	// Grant local Authenticated Users query/start/stop permissions so standard-user app can control on_demand mode without UAC.
	_ = applyServiceDACL(opts.ServiceName)

	// Start the service now.
	if err := StartWindowsService(opts.ServiceName, 10*time.Second); err != nil {
		return fmt.Errorf("start service %q: %w", opts.ServiceName, err)
	}
	return nil
}

// UninstallService stops and removes the Windows System Service.
func UninstallService(serviceName string) error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect SCM (admin required): %w", err)
	}
	defer m.Disconnect()

	s, err := m.OpenService(serviceName)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return nil
		}
		return fmt.Errorf("open service %q: %w", serviceName, err)
	}
	defer s.Close()

	_ = stopServiceWait(s, 8*time.Second)
	if err := s.Delete(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
		return fmt.Errorf("delete service %q: %w", serviceName, err)
	}
	return nil
}

// SetServiceStartupMode updates the Windows service StartType (auto vs on_demand).
func SetServiceStartupMode(serviceName, mode string) error {
	norm, err := NormalizeStartupMode(mode)
	if err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect SCM: %w", err)
	}
	defer m.Disconnect()

	s, err := m.OpenService(serviceName)
	if err != nil {
		return fmt.Errorf("open service %q: %w", serviceName, err)
	}
	defer s.Close()

	cfg, err := s.Config()
	if err != nil {
		return fmt.Errorf("query service config: %w", err)
	}
	if norm == StartupModeAuto {
		cfg.StartType = mgr.StartAutomatic
	} else {
		cfg.StartType = mgr.StartManual
	}
	return s.UpdateConfig(cfg)
}

// QueryWindowsService inspects a service without requiring Administrator privileges.
func QueryWindowsService(serviceName string) (installed bool, running bool, startupMode string, err error) {
	scmHandle, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return false, false, "", err
	}
	defer windows.CloseServiceHandle(scmHandle)

	namePtr, err := windows.UTF16PtrFromString(serviceName)
	if err != nil {
		return false, false, "", err
	}
	svcHandle, err := windows.OpenService(scmHandle, namePtr, windows.SERVICE_QUERY_STATUS|windows.SERVICE_QUERY_CONFIG)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return false, false, "", nil
		}
		return false, false, "", err
	}
	defer windows.CloseServiceHandle(svcHandle)

	var st windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(svcHandle, &st); err != nil {
		return true, false, "", err
	}
	running = st.CurrentState == windows.SERVICE_RUNNING

	startupMode = StartupModeAuto
	var needed uint32
	_ = windows.QueryServiceConfig(svcHandle, nil, 0, &needed)
	if needed > 0 {
		buf := make([]byte, needed)
		qcfg := (*windows.QUERY_SERVICE_CONFIG)(unsafePointerBytes(buf))
		if err := windows.QueryServiceConfig(svcHandle, qcfg, needed, &needed); err == nil {
			if qcfg.StartType == windows.SERVICE_DEMAND_START {
				startupMode = StartupModeOnDemand
			} else if qcfg.StartType == windows.SERVICE_AUTO_START {
				startupMode = StartupModeAuto
			}
		}
	}
	return true, running, startupMode, nil
}

// StartWindowsService starts an installed Windows service (works without UAC when AU DACL is applied).
func StartWindowsService(serviceName string, timeout time.Duration) error {
	scmHandle, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return err
	}
	defer windows.CloseServiceHandle(scmHandle)

	namePtr, err := windows.UTF16PtrFromString(serviceName)
	if err != nil {
		return err
	}
	svcHandle, err := windows.OpenService(scmHandle, namePtr, windows.SERVICE_START|windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return err
	}
	defer windows.CloseServiceHandle(svcHandle)

	var st windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(svcHandle, &st); err == nil && st.CurrentState == windows.SERVICE_RUNNING {
		return nil
	}
	if err := windows.StartService(svcHandle, 0, nil); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return err
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if err := windows.QueryServiceStatus(svcHandle, &st); err == nil && st.CurrentState == windows.SERVICE_RUNNING {
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return fmt.Errorf("service %q did not reach running state before timeout", serviceName)
}

// StopWindowsService stops an installed Windows service (works without UAC when AU DACL is applied).
func StopWindowsService(serviceName string, timeout time.Duration) error {
	scmHandle, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return err
	}
	defer windows.CloseServiceHandle(scmHandle)

	namePtr, err := windows.UTF16PtrFromString(serviceName)
	if err != nil {
		return err
	}
	svcHandle, err := windows.OpenService(scmHandle, namePtr, windows.SERVICE_STOP|windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return err
	}
	defer windows.CloseServiceHandle(svcHandle)

	var st windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(svcHandle, &st); err == nil && st.CurrentState == windows.SERVICE_STOPPED {
		return nil
	}
	if err := windows.ControlService(svcHandle, windows.SERVICE_CONTROL_STOP, &st); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
		return err
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if err := windows.QueryServiceStatus(svcHandle, &st); err == nil && st.CurrentState == windows.SERVICE_STOPPED {
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return fmt.Errorf("service %q did not stop before timeout", serviceName)
}

func stopServiceWait(s *mgr.Service, timeout time.Duration) error {
	st, err := s.Query()
	if err != nil || st.State == svc.Stopped {
		return nil
	}
	_, _ = s.Control(svc.Stop)
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st, err := s.Query()
		if err != nil || st.State == svc.Stopped {
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return errors.New("service stop timed out")
}

func applyServiceDACL(serviceName string) error {
	cmd := exec.Command("sc.exe", "sdset", serviceName, serviceAccessSDDL)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Run()
}

func hardenProgramDataACL(dir string) {
	// SYSTEM & Administrators full control; Users read-only so standard user PrismDock can read service.token safely.
	cmd := exec.Command("icacls.exe", dir, "/inheritance:r", "/grant:r", "*S-1-5-18:(OI)(CI)F", "*S-1-5-32-544:(OI)(CI)F", "*S-1-5-32-545:(OI)(CI)RX")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Run()
}

func buildServiceBinaryCmd(exePath string, args []string) string {
	parts := []string{syscall.EscapeArg(exePath)}
	for _, a := range args {
		parts = append(parts, syscall.EscapeArg(a))
	}
	return strings.Join(parts, " ")
}

func dedupeRoots(roots []string) []string {
	seen := make(map[string]struct{}, len(roots))
	out := make([]string, 0, len(roots))
	for _, r := range roots {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		abs, err := filepath.Abs(filepath.Clean(r))
		if err != nil {
			continue
		}
		key := strings.ToLower(abs)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, abs)
	}
	return out
}
