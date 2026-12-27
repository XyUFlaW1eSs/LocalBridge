//go:build windows

package airdrop

import (
	"os/exec"
	"testing"

	"golang.org/x/sys/windows"
)

func TestHideCommandWindowSetsNoWindowFlags(t *testing.T) {
	cmd := exec.Command("cmd.exe", "/c", "echo", "ok")
	hideCommandWindow(cmd)
	if cmd.SysProcAttr == nil {
		t.Fatal("expected SysProcAttr to be initialized")
	}
	if !cmd.SysProcAttr.HideWindow {
		t.Fatal("expected HideWindow=true")
	}
	if cmd.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW == 0 {
		t.Fatalf("expected CREATE_NO_WINDOW flag to be set, got 0x%x", cmd.SysProcAttr.CreationFlags)
	}
}
