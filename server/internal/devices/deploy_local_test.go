package devices

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/nodeproto"
)

// The hub's own machine refuses a redeploy only while its node is not a resident that takes updates: one that does
// activates the hub's build it already runs from disk, so machine_redeploy works there too.
func TestHubsOwnMachineRedeploysThroughItsResident(t *testing.T) {
	d := newTestDevices(t)
	local := newMachine(d, MachineConfig{ID: "hub", Name: "Hub", Kind: "local"})
	local.online = true
	if err := local.canDeployLocked(); err == nil {
		t.Fatal("a hub machine whose node takes no updates was redeployed")
	}
	local.info.NodeUpdate = true
	local.info.Capabilities = append(local.info.Capabilities, nodeproto.NodeUpdate)
	if err := local.canDeployLocked(); err != nil {
		t.Fatalf("a resident on the hub's machine was refused: %v", err)
	}
	if !local.rpcDeploymentLocked() {
		t.Fatal("the hub machine's resident was not updated over its own protocol")
	}
}
