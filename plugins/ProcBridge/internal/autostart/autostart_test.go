package autostart

import (
	"strings"
	"testing"
)

func TestAutoStartCommandEscaping(t *testing.T) {
	cmd := BuildRunCommand(`C:\Program Files\My Tools\我的代理\procbridge.exe`, []string{"-auto-start-engine", "-data-dir", `C:\Users\Test User\Proc Bridge`})
	if !strings.HasPrefix(cmd, `"C:\Program Files\My Tools\我的代理\procbridge.exe"`) {
		t.Fatalf("expected quoted executable path, got %q", cmd)
	}
	if !strings.Contains(cmd, `-auto-start-engine`) {
		t.Fatalf("expected -auto-start-engine flag, got %q", cmd)
	}
	if !strings.Contains(cmd, `"C:\Users\Test User\Proc Bridge"`) {
		t.Fatalf("expected quoted spaced data-dir path, got %q", cmd)
	}

	taskName := TaskName("ProcBridge")
	if taskName != "ProcBridge-AutoStart" {
		t.Fatalf("unexpected task name %q", taskName)
	}
}
