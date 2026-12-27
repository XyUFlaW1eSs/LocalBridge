package plugins

import "github.com/XyUFlaW1eSs/LocalBridge/internal/module"

var _ module.MetadataProvider = (*Module)(nil)

// Metadata declares capabilities and local-management route rules for the
// plugins module so loopback WebView requests work smoothly while LAN access is gated.
func (m *Module) Metadata() module.Metadata {
	return module.Metadata{
		Capabilities: []string{
			"plugins.manage",
		},
		LocalManagementPaths: []string{
			"/api/v1/plugins",
			"/api/v1/plugins/order",
		},
		LocalManagementPrefixes: []string{
			"/api/v1/plugins/",
		},
		QuietGetPaths: []string{
			"/api/v1/plugins",
		},
		QuietGetPrefixes: []string{
			"/api/v1/plugins/",
		},
	}
}
