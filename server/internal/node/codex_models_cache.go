package node

import (
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// codexAppLauncherModels reads the desktop app's own model inventory from disk.
func (n *Node) codexAppLauncherModels() proto.LauncherModels {
	return proto.LauncherModels{
		Agent: "codex", Models: codex.ReadHomeModels(n.codexHome()), SupportsStartEffort: true,
	}
}
