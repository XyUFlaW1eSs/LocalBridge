//go:build !windows

package airdrop

import (
	"context"
	"errors"
)

// ErrElevationCancelled indicates the user declined the UAC elevation prompt.
var ErrElevationCancelled = errors.New("已取消管理员权限授权")

func queryServiceState(context.Context) string {
	return "unsupported"
}

func queryServiceDetails(context.Context) ServiceDetails {
	return ServiceDetails{State: "unsupported"}
}

func detectStandaloneNekoDropClient(context.Context) bool {
	return false
}

// RunElevatedPowerShellScript is only supported on Windows.
func RunElevatedPowerShellScript(ctx context.Context, scriptPath string, args []string, errorFile string) error {
	return runElevatedPowerShellScript(ctx, scriptPath, args, errorFile)
}

func runElevatedPowerShellScript(context.Context, string, []string, string) error {
	return errors.New("NekoDropService is only supported on Windows")
}

func isRemovableDrive(string) bool {
	return false
}

func isReparsePoint(string) bool {
	return false
}

func tryStartService(context.Context) error {
	return errors.New("NekoDropService is only supported on Windows")
}

func startServiceElevated(context.Context) error {
	return errors.New("NekoDropService is only supported on Windows")
}
