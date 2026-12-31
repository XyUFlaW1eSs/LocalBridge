//go:build windows

package main

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/native"
	webview2 "github.com/jchv/go-webview2"
)

func runWizardWindow(title, url string, onClosed func()) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	dataDir := filepath.Join(os.TempDir(), "PrismDock-Setup-WebView2")
	_ = os.MkdirAll(dataDir, 0o700)

	w := webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:     false,
		AutoFocus: true,
		DataPath:  dataDir,
		WindowOptions: webview2.WindowOptions{
			Title:  title,
			Width:  740,
			Height: 650,
			IconId: 1,
			Center: true,
		},
	})
	if w == nil {
		// Graceful fallback to system browser if WebView2 runtime is missing.
		return native.OpenURL(url)
	}
	defer w.Destroy()
	w.Navigate(url)
	w.Run()
	if onClosed != nil {
		onClosed()
	}
	return nil
}
