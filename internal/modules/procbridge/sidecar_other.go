//go:build !windows

package procbridge

import "errors"

func resolveSidecarBinary(string, string) string { return "" }

func launchSidecarBinary(string, int, string, bool) error {
	return errors.New("procbridge sidecar launch is only supported on windows")
}
