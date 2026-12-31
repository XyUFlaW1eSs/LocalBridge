//go:build !windows

package privservice

import (
	"context"
	"errors"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/brand"
)

type Client struct {
	hostExecutable string
}

func NewClient(hostExecutable string) *Client {
	return &Client{hostExecutable: hostExecutable}
}

func (c *Client) ResolveServiceBinary() string { return "" }

func (c *Client) Status(context.Context) ServiceStatus {
	return ServiceStatus{
		Supported:      false,
		ServiceName:    brand.Current().ServiceName,
		StartupMode:    StartupModeAuto,
		ManagedPlugins: []ManagedPlugin{},
	}
}

func (c *Client) IsInstalled() bool { return false }

func (c *Client) EnsureRunning(context.Context) error {
	return errors.New("privilege service is only supported on windows")
}

func (c *Client) StartPlugin(context.Context, string, string, []string, string) (ManagedPlugin, error) {
	return ManagedPlugin{}, errors.New("privilege service is only supported on windows")
}

func (c *Client) StopPlugin(context.Context, string) error {
	return errors.New("privilege service is only supported on windows")
}

func (c *Client) ControlService(context.Context, string, string) error {
	return errors.New("privilege service is only supported on windows")
}

func (c *Client) RunScript(context.Context, string, string, []string) error {
	return errors.New("privilege service is only supported on windows")
}

func (c *Client) SetStartupMode(context.Context, string) error {
	return errors.New("privilege service is only supported on windows")
}

func (c *Client) StartService(context.Context) error {
	return errors.New("privilege service is only supported on windows")
}

func (c *Client) StopService(context.Context) error {
	return errors.New("privilege service is only supported on windows")
}

func (c *Client) InstallElevated(string) error {
	return errors.New("privilege service is only supported on windows")
}

func (c *Client) UninstallElevated() error {
	return errors.New("privilege service is only supported on windows")
}
