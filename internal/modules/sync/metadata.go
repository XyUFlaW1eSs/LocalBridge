package sync

import "github.com/XyUFlaW1eSs/LocalBridge/internal/module"

var _ module.MetadataProvider = (*Module)(nil)

func (m *Module) Metadata() module.Metadata {
	return module.Metadata{
		Capabilities: []string{
			"sync.jobs",
		},
	}
}
