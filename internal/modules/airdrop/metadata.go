package airdrop

import "github.com/XyUFlaW1eSs/LocalBridge/internal/module"

var _ module.MetadataProvider = (*Module)(nil)

// Metadata declares capabilities and local-management routes for the AirDrop plugin.
func (m *Module) Metadata() module.Metadata {
	return module.Metadata{
		Capabilities: []string{
			"airdrop.transfer",
		},
		LocalManagementPaths: []string{
			"/api/v1/airdrop/status",
			"/api/v1/airdrop/cards",
			"/api/v1/airdrop/events",
			"/api/v1/airdrop/discoverable",
			"/api/v1/airdrop/send",
			"/api/v1/airdrop/queue",
			"/api/v1/airdrop/refresh",
			"/api/v1/airdrop/reset",
		},
		LocalManagementPrefixes: []string{
			"/api/v1/airdrop/",
		},
		QuietGetPaths: []string{
			"/api/v1/airdrop/status",
			"/api/v1/airdrop/cards",
			"/api/v1/airdrop/events",
		},
	}
}
