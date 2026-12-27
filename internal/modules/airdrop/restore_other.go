//go:build !windows

package airdrop

import "context"

type defaultRestorer struct{}

// NewRestorer creates a non-Windows no-op restorer.
func NewRestorer() Restorer {
	return defaultRestorer{}
}

func (defaultRestorer) ResetAndGiveBack(ctx context.Context, _ RuntimePaths, pipe PipeClient) RestoreResult {
	if pipe != nil && pipe.Available(ctx) {
		_ = pipe.Stop(ctx)
		_ = pipe.ClientQuit(ctx)
	}
	return RestoreResult{
		Restored:  true,
		Method:    "noop",
		Message:   "非 Windows 平台无需归还网卡驱动",
		DriverOff: true,
	}
}
