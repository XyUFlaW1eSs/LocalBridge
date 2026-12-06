package clipboard

import "github.com/XyUFlaW1eSs/LocalBridge/internal/module"

var _ module.MetadataProvider = (*Module)(nil)

func (m *Module) Metadata() module.Metadata {
	return module.Metadata{
		Capabilities: []string{
			"clipboard.text.push",
			"clipboard.text.pull",
		},
		// Security boundary: only /api/v1/clipboard/status is loopback-exempt.
		// /api/v1/clipboard/latest and POST /api/v1/clipboard must remain protected.
		LocalManagementPaths: []string{
			"/api/v1/clipboard/status",
		},
		QuietGetPaths: []string{
			"/api/v1/clipboard/status",
		},
	}
}
