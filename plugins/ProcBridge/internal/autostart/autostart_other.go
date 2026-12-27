//go:build !windows

package autostart

import "github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/config"

func Sync(string, string, string, config.AutoStartConfig, bool) error {
	return nil
}
