package devices

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/devices/rollout"
	"github.com/shannon0321/jarvis/server/internal/i18n"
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

// The hub's own machine gets the hub's build from the automatic update once that build has stood, staged while its
// host works; a computer that then runs another build again has rolled back, which stops it.
func TestTheHubsOwnMachineStagesTheBuildOnce(t *testing.T) {
	d, m, n := hubMachineFixture(t)
	n.committed = make(chan struct{})
	var told []string
	var mu sync.Mutex
	d.opts.UpdatesStopped = func(_ context.Context, machine, _, why string) error {
		mu.Lock()
		defer mu.Unlock()
		told = append(told, machine+": "+why)
		return nil
	}
	soaked(t, d)
	select {
	case <-n.committed:
	case <-time.After(10 * time.Second):
		t.Fatal("the hub's build was not staged on its own machine")
	}
	var record nodeDeployRecord
	eventually(t, 5*time.Second, "the update confirmed", func() bool {
		found, err := d.opts.Store.Setting(context.Background(), m.deployRecordKey(), &record)
		return err == nil && found && record.State == "succeeded"
	})
	n.mu.Lock()
	staged := n.stageWhileBusy
	n.mu.Unlock()
	if record.Target != "new-build" || !record.Delivered || !staged {
		t.Fatalf("its record: %+v, staged while the host works: %v", record, staged)
	}
	eventually(t, 5*time.Second, "the step done", func() bool { return rolloutStep(t, d) == "" })

	m.mu.Lock()
	m.info.Version = "old-build" // it went back
	m.mu.Unlock()
	d.rollout.Nudge()
	want := "example-node: " + i18n.T(i18n.Default, "devices-deploy.rolled_back")
	eventually(t, 5*time.Second, "stopped at it", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(told) == 1 && told[0] == want
	})
	if begin, commits := n.counts(); begin != 1 || commits != 1 {
		t.Fatalf("the same build was sent again: begin %d, commits %d", begin, commits)
	}
}

// With node updates off, or a node that cannot stage while it works, the hub machine's node is left alone.
func TestTheHubsOwnMachineIsLeftWhenItMayNotStage(t *testing.T) {
	for name, set := range map[string]func(*Devices, *Machine){
		"updates off": func(d *Devices, _ *Machine) { d.cfg.AutoUpdateNodes = false },
		"no staging":  func(_ *Devices, m *Machine) { m.info.Capabilities = []string{nodeproto.NodeUpdate} },
	} {
		t.Run(name, func(t *testing.T) {
			d, m, n := hubMachineFixture(t)
			set(d, m)
			if _, on := (nodeFleet{d}).Release(); on {
				if err := (nodeFleet{d}).Update(context.Background(), m.cfg.ID, "new-build", func() {}); !errors.Is(err, rollout.ErrNotSent) {
					t.Fatal(err)
				}
			}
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
