package devices

import (
	"context"
	"errors"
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

// An update goes out at once, whether Agents work on the computer or none does, on the hub's own too: its node takes the
// build while they work. Nobody waits for them, and nothing says so.
func TestAnUpdateAsksNoNodeThatStagesToBeIdle(t *testing.T) {
	for _, kind := range []string{"local", "link", "ssh"} {
		t.Run(kind, func(t *testing.T) {
			_, m, n := hubMachineFixture(t)
			m.cfg.Kind = kind
			n.sessionErr = errors.New("asked whether it is idle")
			run, err := m.startDeployOf(false)
			if err != nil {
				t.Fatal(err)
			}
			m.mu.Lock()
			phase := m.deployPhase
			m.mu.Unlock()
			if phase == "waiting_idle" {
				t.Fatal("the update says that it waits for idle Agents")
			}
			if err := m.waitDeploy(context.Background(), run); err != nil {
				t.Fatal(err)
			}
			if begin, commits := n.counts(); begin != 1 || commits != 1 {
				t.Fatalf("the build was sent %d times, put in place %d times", begin, commits)
			}
		})
	}
}
