//go:build !windows

package main

import "errors"

func runWizardWindow(string, string, func()) error {
	return errors.New("GUI setup wizard is only supported on Windows")
}
