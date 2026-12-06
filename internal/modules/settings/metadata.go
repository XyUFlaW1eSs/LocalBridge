package settings

import "github.com/XyUFlaW1eSs/LocalBridge/internal/module"

var _ module.MetadataProvider = (*Module)(nil)

func (m *Module) Metadata() module.Metadata {
	return module.Metadata{
		LocalManagementPaths: []string{
			"/api/v1/settings",
		},
		LocalManagementPrefixes: []string{
			"/api/v1/settings/",
		},
		QuietGetPaths: []string{
			"/api/v1/settings",
		},
	}
}
