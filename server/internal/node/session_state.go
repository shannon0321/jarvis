package node

import (
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
)

// sessionModelSpec presents a record's stored model for diagnostics and later launches. A pre-migration record can seed
// a launch but has no native confirmation.
func sessionModelSpec(v sessions.Record) assistantwire.ModelSpec {
	origin := "legacy"
	if v.ModelRevision > 0 {
		origin = "native"
	}
	return assistantwire.ModelSpec{Driver: v.ModelDriver, ModelID: v.Model, Effort: v.ModelEffort,
		ProviderVariant: v.Model, Provenance: origin, Revision: v.ModelRevision}
}
