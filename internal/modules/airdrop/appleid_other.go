//go:build !windows

package airdrop

import (
	"os"
	"time"
)

func detectCountryCode() string {
	return "86"
}

func replaceFileAtomic(from, to string) error {
	return os.Rename(from, to)
}

func stopAppleIDHelpers(_ string) {}

func cleanupWirDropHostState(_ string) {}

func moveStaleAdiWindows(_ time.Time) string {
	return ""
}
