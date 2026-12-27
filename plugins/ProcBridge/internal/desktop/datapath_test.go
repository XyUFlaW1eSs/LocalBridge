package desktop

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveWebViewDataPathDecoupledAndIsolated(t *testing.T) {
	userPath := ResolveWebViewDataPath(`C:\Users\Test\AppData\Local`, `C:\Users\Test\AppData\Roaming`, `C:\Temp`, "MyCustomProxy", false)
	adminPath := ResolveWebViewDataPath(`C:\Users\Test\AppData\Local`, `C:\Users\Test\AppData\Roaming`, `C:\Temp`, "MyCustomProxy", true)
	if userPath == adminPath {
		t.Fatalf("user and elevated WebView2 paths must differ: %q", userPath)
	}
	if !strings.HasSuffix(filepath.ToSlash(userPath), "/MyCustomProxy/WebView2/user") {
		t.Fatalf("unexpected user path: %q", userPath)
	}
	if !strings.HasSuffix(filepath.ToSlash(adminPath), "/MyCustomProxy/WebView2/elevated") {
		t.Fatalf("unexpected elevated path: %q", adminPath)
	}

	sess := SessionWebViewDataPath(adminPath, 8888)
	if !strings.HasSuffix(filepath.ToSlash(sess), "/MyCustomProxy/WebView2/session-8888") {
		t.Fatalf("unexpected session path: %q", sess)
	}
}
