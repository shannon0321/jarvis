package node

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/shannon0321/jarvis/server/internal/node/machine"
	"github.com/shannon0321/jarvis/server/internal/node/reload"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/nodeupdate"
	"github.com/shannon0321/jarvis/server/internal/update"
)

// SetUpdater is used by the resident's Node factory, never by a stdio node.
func (n *Node) SetUpdater(updater *nodeupdate.Manager) { n.updater = updater }

func (n *Node) handleUpdate(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if method == nodeproto.MethodManagerDrain {
		var w update.ManagerWindow
		if err := json.Unmarshal(params, &w); err != nil {
			return nil, err
		}
		if h := n.managerHost(); n.reload == nil || w.UID == "" || h.UID != w.UID || h.Machine != w.Machine || h.Machine == "" {
			return nil, errors.New("manager drain unavailable for this resident")
		}
		return n.residentProbe(&w), nil
	}
	return machine.UpdateRPC(ctx, n.updater, ResidentHandoverSupported, n.hostBusyForUpdate, n.reload.SetGrace, method, params)
}

func (n *Node) hostBusyForUpdate() bool {
	return reload.HostWork(AssistantsBusy() || n.runtimeHost.CompanionsBusy() || n.switches().underway(), n.starts.listed(nil))
}
