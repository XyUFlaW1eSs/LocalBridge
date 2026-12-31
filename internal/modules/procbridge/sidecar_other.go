//go:build !windows

package procbridge

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

func resolveSidecarBinary(string, string) string { return "" }

func buildSidecarArgs(apiPort int, dataDirName string, autoStartEngine bool) []string {
	args := []string{
		"-headless",
		"-listen", fmt.Sprintf("127.0.0.1:%d", apiPort),
	}
	if name := strings.TrimSpace(dataDirName); name != "" && filepath.IsAbs(name) {
		args = append(args, "-data-dir", name)
	}
	if autoStartEngine {
		args = append(args, "-auto-start-engine")
	}
	return args
}

func launchSidecarBinary(string, int, string, bool) error {
	return errors.New("procbridge sidecar launch is only supported on windows")
}
