//go:build !windows

package plugins

import "os"

func replacePluginsFile(from, to string) error {
	return os.Rename(from, to)
}
