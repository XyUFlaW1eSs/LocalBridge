//go:build windows

package airdrop

import (
	"context"
	"os/exec"
	"time"
)

type defaultRestorer struct{}

// NewRestorer creates the Windows 3-layer NIC OEM driver restorer.
func NewRestorer() Restorer {
	return defaultRestorer{}
}

func (defaultRestorer) ResetAndGiveBack(ctx context.Context, paths RuntimePaths, pipe PipeClient) RestoreResult {
	if ctx == nil {
		ctx = context.Background()
	}

	// Layer 1: Notify NekoDropService via Named Pipe (triggers Supervisor.Stop(..., giveBack: true))
	if pipe != nil && pipe.Available(ctx) {
		pipeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		stopErr := pipe.Stop(pipeCtx)
		quitErr := pipe.ClientQuit(pipeCtx)
		if stopErr == nil {
			off := waitForPipeOff(pipeCtx, pipe, 2200*time.Millisecond)
			cancel()
			if off {
				return RestoreResult{
					Restored:  true,
					Method:    "pipe",
					Message:   "已通过 NekoDropService 停止 AWDL 并立即归还 Windows 原厂网卡驱动",
					DriverOff: true,
				}
			}
			// Pipe acknowledged stop; still allow fallback if service did not report off in time
		} else {
			cancel()
		}
		_ = quitErr
	}

	// Layer 2: NekoDropService.exe --give-back CLI fallback
	if paths.ServiceExe != "" {
		cliCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		cmd := exec.CommandContext(cliCtx, paths.ServiceExe, "--give-back")
		hideCommandWindow(cmd)
		err := cmd.Run()
		cancel()
		if err == nil {
			return RestoreResult{
				Restored:  true,
				Method:    "service_cli",
				Message:   "已通过 NekoDropService --give-back 强制归还 Windows 原厂网卡驱动",
				DriverOff: true,
			}
		}
	}

	// Layer 3: restore.ps1 PowerShell fallback
	if paths.RestoreScript != "" {
		psCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		cmd := exec.CommandContext(psCtx, "powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", paths.RestoreScript)
		hideCommandWindow(cmd)
		err := cmd.Run()
		cancel()
		if err == nil {
			return RestoreResult{
				Restored:  true,
				Method:    "restore_script",
				Message:   "已通过 restore.ps1 应急脚本还原网卡并恢复 Windows WLAN 服务",
				DriverOff: true,
			}
		}
	}

	// If neither pipe nor runtime exists, there is no active AWDL hijack to restore
	if paths.ServiceExe == "" && paths.RestoreScript == "" && (pipe == nil || !pipe.Available(ctx)) {
		return RestoreResult{
			Restored:  true,
			Method:    "noop",
			Message:   "未检测到正在运行的 AWDL 接管服务，当前网卡保持 Windows 原厂驱动",
			DriverOff: true,
		}
	}

	return RestoreResult{
		Restored:  false,
		Method:    "failed",
		Message:   "无法连接驱动恢复通道，请检查 NekoDropService 权限或以管理员身份运行 restore.ps1",
		DriverOff: false,
	}
}
