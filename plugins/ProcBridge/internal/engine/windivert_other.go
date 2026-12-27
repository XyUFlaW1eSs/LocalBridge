//go:build !windows

package engine

import (
	"errors"
	"log/slog"
	"net/netip"
	"sync/atomic"

	"github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/config"
)

type DriverStatus struct {
	Available bool   `json:"available"`
	DLLFound  bool   `json:"dll_found"`
	SYSFound  bool   `json:"sys_found"`
	Elevated  bool   `json:"elevated"`
	Detail    string `json:"detail,omitempty"`
}

func ProbeWinDivertDriver(string) (DriverStatus, string) {
	return DriverStatus{Detail: "WinDivert is only available on Windows"}, ""
}

type winDivertDriver struct{}

func newWinDivertDriver(
	string,
	*ProcessResolver,
	func() (*Matcher, *FakeIPPool, config.EngineConfig),
	*TCPRelay,
	*UDPRelay,
	*atomic.Int64, *atomic.Int64, *atomic.Int64,
	*slog.Logger,
) (*winDivertDriver, error) {
	return nil, errors.New("windivert only supported on windows")
}

func (w *winDivertDriver) Start() error                                                    { return errors.New("windivert only supported on windows") }
func (w *winDivertDriver) Stop() error                                                     { return nil }
func (w *winDivertDriver) InjectInboundUDP(netip.Addr, uint16, netip.Addr, uint16, []byte) {}
