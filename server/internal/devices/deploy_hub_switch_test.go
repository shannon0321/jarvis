package devices

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// hubMachineFixture is the hub's own machine with a resident that stages updates while it works, on old-build, and
// the hub's build new-build in the node binary directory.
func hubMachineFixture(t *testing.T) (*Devices, *Machine, *updatingNode) {
	t.Helper()
	d, m, n, _ := linkedDeployFixture(t, "local")
	hubNodeBinary(t, "linux", "amd64", "new-build")
	bin, err := os.ReadFile(filepath.Join(os.Getenv("PERSONA_NODE_BINARIES"), "personad-linux-amd64"))
	if err != nil {
		t.Fatal(err)
	}
	n.expected = bin
	m.info.Protocol, m.info.ProtocolMin = nodeproto.Version, nodeproto.MinManagerVersion
	m.info.Capabilities = []string{nodeproto.NodeUpdate, nodeproto.NodeUpdateStage}
	return d, m, n
}

func (n *updatingNode) counts() (begin, commits int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.begin, n.commits
}

// A hub that comes back on another build has its own machine's resident stage that build: once, only staged (the
// resident activates it at its host's next idle boundary), and not again for the same build.
func TestHubSwitchStagesTheLocalNodeOnce(t *testing.T) {
	d, m, n := hubMachineFixture(t)
	n.committed = make(chan struct{})
	d.hubSwitched(d.deployContext())
	select {
	case <-n.committed:
	case <-time.After(10 * time.Second):
		t.Fatal("the hub's build was not staged on its own machine")
	}
	if run := m.deployRunNow(); run != nil {
		if err := m.waitDeploy(context.Background(), run); err != nil {
			t.Fatalf("staged update: %v", err)
		}
	}
	var record nodeDeployRecord
	if found, err := d.opts.Store.Setting(context.Background(), m.deployRecordKey(), &record); err != nil || !found ||
		record.Target != "new-build" || record.State != "succeeded" {
		t.Fatalf("its record: found %v, %v, %+v", found, err, record)
	}
	n.mu.Lock()
	staged := n.stageWhileBusy
	n.mu.Unlock()
	if !staged {
		t.Fatal("the update was not sent to be staged while the host works")
	}
	m.mu.Lock()
	m.info.Version = "old-build" // the same hub build is seen again (another switch, a reconnect)
	m.mu.Unlock()
	m.updateOnConnect(context.Background()) // what hubSwitched runs for it
	if begin, commits := n.counts(); begin != 1 || commits != 1 {
		t.Fatalf("the same build was staged again: begin %d, commits %d", begin, commits)
	}
}

// With node updates off, or a node that cannot stage while it works, a hub switch leaves the hub machine's node alone.
func TestHubSwitchLeavesTheLocalNodeWhenItMayNotStage(t *testing.T) {
	for name, set := range map[string]func(*Devices, *Machine){
		"updates off": func(d *Devices, _ *Machine) { d.cfg.AutoUpdateNodes = false },
		"no staging":  func(_ *Devices, m *Machine) { m.info.Capabilities = []string{nodeproto.NodeUpdate} },
		"image already installed": func(_ *Devices, m *Machine) {
			m.info.Capabilities = append(m.info.Capabilities, nodeproto.RunnerBuilds)
			m.info.Runners = &proto.RunnerBuilds{Installed: "new-build"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			d, m, n := hubMachineFixture(t)
			set(d, m)
			m.updateOnConnect(context.Background())
			if begin, _ := n.counts(); begin != 0 || m.deployRunNow() != nil {
				t.Fatal("the hub machine's node was updated")
			}
		})
	}
}

// The node's runner report (node.info's runners, then node.runners) is what RunnerSkew reads; a node that does not
// announce it is told nothing about.
func TestRunnerSkewFollowsTheNodesReport(t *testing.T) {
	d, m, _ := hubMachineFixture(t)
	if s := d.RunnerSkew(m.cfg.ID); s != nil {
		t.Fatalf("a node that reports no runners: %+v", s)
	}
	m.mu.Lock()
	m.info.Capabilities = append(m.info.Capabilities, nodeproto.RunnerBuilds)
	m.mu.Unlock()
	raw, _ := json.Marshal(proto.RunnerBuilds{Installed: "old-build", Runners: []proto.RunnerGeneration{
		{Kind: "codex", Gen: "old-build", Current: true, Installed: true}}})
	m.onEvent(nodeproto.EventRunnerBuilds, raw)
	s := d.RunnerSkew(m.cfg.ID)
	if r, behind := s.BehindKind("codex"); !behind || r.Gen != "old-build" || !s.ImageBehind {
		t.Fatalf("skew: %+v", s)
	}
	if _, behind := s.BehindKind("claude"); behind {
		t.Fatal("a kind with no runner was said to be behind")
	}
	m.mu.Lock()
	m.info.Capabilities = slices.DeleteFunc(m.info.Capabilities, func(c string) bool { return c == nodeproto.RunnerBuilds })
	m.mu.Unlock()
	if s := d.RunnerSkew(m.cfg.ID); s != nil {
		t.Fatalf("a node without the capability: %+v", s)
	}
}

func (m *Machine) deployRunNow() *deployRun {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.deployRun
}
