package files

import "github.com/XyUFlaW1eSs/LocalBridge/internal/module"

var _ module.MetadataProvider = (*Module)(nil)

func (m *Module) Metadata() module.Metadata {
	return module.Metadata{
		Capabilities: []string{
			"files.share",
			"files.download",
			"files.receive",
			"files.resume",
		},
		PublicPathPrefixes: []string{
			"/share/",
			"/receive/",
		},
		LocalManagementPrefixes: []string{
			"/api/v1/files/",
		},
		QuietGetPaths: []string{
			"/api/v1/files/shares",
			"/api/v1/files/receives",
			"/api/v1/files/receivers/active",
			"/api/v1/files/events",
		},
	}
}
