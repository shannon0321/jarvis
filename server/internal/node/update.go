package node

import (
	"context"
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/node/machine"
	"github.com/shannon0321/jarvis/server/internal/node/reload"
	"github.com/shannon0321/jarvis/server/internal/nodeupdate"
)

// SetUpdater is used by the resident's Node factory, never by a stdio node.
func (n *Node) SetUpdater(updater *nodeupdate.Manager) { n.updater = updater }

func (n *Node) handleUpdate(ctx context.Context, method string, params json.RawMessage) (any, error) {
	return machine.UpdateRPC(ctx, n.updater, ResidentHandoverSupported, n.hostBusyForUpdate, n.reload.SetGrace, method, params)
}

func (n *Node) hostBusyForUpdate() bool {
	return reload.HostWork(AssistantsBusy() || n.runtimeHost.CompanionsBusy() || n.switches().underway(), n.starts.listed(nil))
}
