//go:build !windows

package native

import "errors"

func PickFolder(string, string) (string, bool, error) {
	return "", false, errors.New("native folder picker is only supported on windows")
}

func PickSaveFile(string, string, string) (string, bool, error) {
	return "", false, errors.New("native save file dialog is only supported on windows")
}
