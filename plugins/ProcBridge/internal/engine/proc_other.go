//go:build !windows

package engine

import (
	"errors"
	"net/netip"
)

type ProcessInfo struct {
	PID  uint32 `json:"pid"`
	Name string `json:"name"`
	Path string `json:"path,omitempty"`
}

type ProcessResolver struct{}

func NewProcessResolver() *ProcessResolver { return &ProcessResolver{} }

func (p *ProcessResolver) LookupTCP(netip.Addr, uint16) (uint32, string, string) { return 0, "", "" }
func (p *ProcessResolver) LookupUDP(netip.Addr, uint16) (uint32, string, string) { return 0, "", "" }
func (p *ProcessResolver) LookupTCP6(uint16) (uint32, string, string)            { return 0, "", "" }
func (p *ProcessResolver) LookupUDP6(uint16) (uint32, string, string)            { return 0, "", "" }
func (p *ProcessResolver) LookupPID(uint32) (string, string)                     { return "", "" }

func EnumerateProcesses() ([]ProcessInfo, error) { return []ProcessInfo{}, nil }
func IsElevated() bool                           { return false }
func RelaunchElevated([]string) error            { return errors.New("elevation only supported on windows") }
