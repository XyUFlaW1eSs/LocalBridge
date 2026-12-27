//go:build !windows

package airdrop

import "context"

type unsupportedPipeClient struct{}

// NewPipeClient returns a stub client reporting named pipes as unsupported on non-Windows OSes.
func NewPipeClient() PipeClient {
	return unsupportedPipeClient{}
}

func (unsupportedPipeClient) Available(context.Context) bool { return false }
func (unsupportedPipeClient) Status(context.Context) (PipeStatus, error) {
	return PipeStatus{}, ErrPipeUnsupported
}
func (unsupportedPipeClient) Cards(context.Context) (PipeCards, error) {
	return PipeCards{}, ErrPipeUnsupported
}
func (unsupportedPipeClient) SetMode(context.Context, string) error  { return ErrPipeUnsupported }
func (unsupportedPipeClient) Wake(context.Context) error             { return ErrPipeUnsupported }
func (unsupportedPipeClient) Stop(context.Context) error             { return ErrPipeUnsupported }
func (unsupportedPipeClient) ClientOpen(context.Context) error       { return ErrPipeUnsupported }
func (unsupportedPipeClient) ClientQuit(context.Context) error       { return ErrPipeUnsupported }
func (unsupportedPipeClient) WifiScan(context.Context, string) error { return ErrPipeUnsupported }
func (unsupportedPipeClient) WifiConnect(context.Context, string, string, bool, bool) error {
	return ErrPipeUnsupported
}
func (unsupportedPipeClient) WifiDisconnect(context.Context) error         { return ErrPipeUnsupported }
func (unsupportedPipeClient) WifiForget(context.Context, string) error     { return ErrPipeUnsupported }
func (unsupportedPipeClient) WifiAuto(context.Context, string, bool) error { return ErrPipeUnsupported }
