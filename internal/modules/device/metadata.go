package device

import "github.com/XyUFlaW1eSs/LocalBridge/internal/module"

var _ module.MetadataProvider = (*Module)(nil)

func (m *Module) Metadata() module.Metadata {
	return module.Metadata{
		Capabilities: []string{
			"device.registry",
			"device.pairing",
			"device.discovery",
			"device.token.rotate",
		},
	}
}

// SetCapabilities replaces the local advertised capabilities before the module starts.
func (m *Module) SetCapabilities(capabilities []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.capabilities = cleanCapabilities(capabilities)
}
