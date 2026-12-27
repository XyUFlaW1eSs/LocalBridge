//go:build !windows

package airdrop

import "os/exec"

func hideCommandWindow(_ *exec.Cmd) {}
