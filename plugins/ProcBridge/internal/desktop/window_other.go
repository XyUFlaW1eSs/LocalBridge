//go:build !windows

package desktop

import (
	"errors"
	"log/slog"
)

type Options struct {
	Title          string
	DataDirName    string
	MinimizeToTray func() bool
	OnClosed       func()
	Logger         *slog.Logger
}

type Host struct{}

func NewHost(Options) *Host     { return &Host{} }
func (*Host) Open(string) error { return errors.New("desktop window only supported on windows") }
func (*Host) Close()            {}
