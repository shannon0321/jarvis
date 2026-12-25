package devices

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/devices/rollout"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/update/updatetest"
)

// soaked has the hub's build live longer than the automatic update waits, and runs the rollout until the test ends.
func soaked(t *testing.T, d *Devices) {
	t.Helper()
	if err := d.opts.Store.PutSetting(context.Background(), "node.rollout",
		map[string]any{"version": d.hubVersion(), "since": time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); d.rollout.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
}

// rolloutStep is the machine the rollout is at, "" when none.
func rolloutStep(t *testing.T, d *Devices) string {
	t.Helper()
	var record struct {
		Step *struct {
			Machine string `json:"machine"`
		} `json:"step"`
	}
	if _, err := d.opts.Store.Setting(context.Background(), "node.rollout", &record); err != nil {
		t.Fatal(err)
	}
	if record.Step == nil {
		return ""
	}
	return record.Step.Machine
}

// rolloutFixture is the hub's own machine and a linked computer on old-build, with nodes that take new-build over the
// update protocol and answer the automatic update's questions; log has what each was asked, in order.
func rolloutFixture(t *testing.T) (d *Devices, hub, box *updatingNode, log func() []string) {
	t.Helper()
	var mu sync.Mutex
	var lines []string
	d, m, hub := hubMachineFixture(t)
	// Nodes this manager drives in full, so they are asked everything.
	m.info.Capabilities = append(slices.Clone(nodeproto.Announced), nodeproto.NodeUpdate, nodeproto.NodeUpdateStage)
	box = linkedNode(t, d, "box", hub.expected)
	for id, n := range map[string]*updatingNode{m.cfg.ID: hub, "box": box} {
		n.answer = func(string) error { return nil }
		n.seen = func(method string) {
			mu.Lock()
			defer mu.Unlock()
			lines = append(lines, id+" "+method)
		}
	}
	return d, hub, box, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(lines)
	}
}

// linkedNode adds a linked computer on old-build to d, with a node that takes the build expected.
func linkedNode(t *testing.T, d *Devices, id string, expected []byte) *updatingNode {
	t.Helper()
	m := newMachine(d, MachineConfig{ID: id, Name: id, Kind: kindLink})
	m.deployRetry = 10 * time.Millisecond
	m.online = true
	m.info = proto.NodeInfo{OS: "linux", Arch: "amd64", Version: "old-build", NodeUpdate: true,
		Protocol: nodeproto.Version, ProtocolMin: nodeproto.MinManagerVersion,
		Capabilities: append(slices.Clone(nodeproto.Announced), nodeproto.NodeUpdate, nodeproto.NodeUpdateStage)}
	d.addEntry(m)
	n := &updatingNode{machine: m, expected: expected}
	toNode, nodeIn := io.Pipe()
	toHub, hubIn := io.Pipe()
	m.peer = rpc.New("hub", nodeIn)
	n.peer = rpc.New("node", hubIn)
	m.peer.OnEvent = m.onEvent
	n.peer.OnRequest = n.handle
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); toNode.Close(); toHub.Close() })
	go m.peer.Serve(ctx, toHub)
	go n.peer.Serve(ctx, toNode)
	return n
}

// The hub's own machine is updated first and answers before the other computer is sent anything.
func TestTheRolloutUpdatesTheHubsOwnMachineFirstThenTheNext(t *testing.T) {
	d, hub, box, log := rolloutFixture(t)
	soaked(t, d)
	eventually(t, 10*time.Second, "both updated", func() bool {
		_, a := hub.counts()
		_, b := box.counts()
		return a == 1 && b == 1 && rolloutStep(t, d) == ""
	})
	lines := log()
	at := func(line string, from int) int {
		i := slices.Index(lines[from:], line)
		if i < 0 {
			t.Fatalf("%q not after %d in %q", line, from, lines)
		}
		return from + i
	}
	m := d.machinesNow()[0].cfg.ID // the hub's own (hubMachineFixture)
	sent := at(m+" node.update.begin", 0)
	at(m+" claude.settings", 0) // asked before it was sent the build
	confirmed := at(m+" node.update.confirm", sent)
	answered := at(m+" launchers.list", confirmed) // and again, running it
	at("box node.update.begin", answered)
	if i := slices.Index(lines, "box node.update.begin"); i < answered {
		t.Fatalf("the next computer was sent the build before the first answered: %q", lines)
	}
}

// A computer that refuses the build stops the rollout: the next one is sent nothing, and the one notice says why.
func TestTheRolloutStopsAtARefusedUpdate(t *testing.T) {
	d, hub, box, _ := rolloutFixture(t)
	hub.installErr = errors.New("no space left on device")
	var mu sync.Mutex
	var told []string
	d.opts.UpdatesStopped = func(_ context.Context, machine, name, why string) error {
		mu.Lock()
		defer mu.Unlock()
		told = append(told, name+": "+why)
		return nil
	}
	soaked(t, d)
	eventually(t, 10*time.Second, "stopped", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(told) > 0
	})
	d.rollout.Nudge()
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(told) != 1 || !strings.Contains(told[0], "no space left on device") {
		t.Fatalf("notices %q", told)
	}
	if begin, _ := box.counts(); begin != 0 {
		t.Fatal("went on past the computer that refused")
	}
}

// A connection that breaks before a computer has the build, with the machine not yet seen offline, is no fault: it is
// passed and sent the build again when it is back.
func TestABrokenTransferPassesTheComputer(t *testing.T) {
	d, hub, box, _ := rolloutFixture(t)
	m := d.machinesNow()[0]
	seen := hub.seen
	hub.seen = func(method string) {
		seen(method)
		if method == "node.update.chunk" {
			go m.peer.Close(rpc.ErrClosed)
		}
	}
	var told atomic.Bool
	d.opts.UpdatesStopped = func(context.Context, string, string, string) error { told.Store(true); return nil }
	soaked(t, d)
	eventually(t, 10*time.Second, "the next computer updated", func() bool {
		_, commits := box.counts()
		return commits == 1 && rolloutStep(t, d) == ""
	})
	if _, commits := hub.counts(); commits != 0 || told.Load() {
		t.Fatalf("commits %d, stopped %v", commits, told.Load())
	}
}

// On a Mac each Agent's folder is asked about too: one the new build cannot read, which it read before, stops the
// rollout and the notice names it. A computer that is no Mac is asked about no folder.
func TestAMacThatLosesAnAgentFolderStopsTheRollout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, hub, box, _ := rolloutFixture(t)
		m := d.machineByID("box")
		const folder = "/Users/someone/Desktop/app"
		m.mu.Lock()
		m.info.OS = "darwin"
		m.sessions = []proto.Session{{SessionID: "a", Cwd: folder}, {SessionID: "b", Cwd: folder}}
		m.mu.Unlock()
		darwin := filepath.Join(os.Getenv("PERSONA_NODE_BINARIES"), "personad-darwin-amd64")
		copyFile(t, updatetest.VersionedProgram(t, "personad", "darwin", "amd64", "new-build"), darwin)
		mac, err := os.ReadFile(darwin)
		if err != nil {
			t.Fatal(err)
		}
		box.expected = mac
		box.answer = func(method string) error {
			m.mu.Lock()
			defer m.mu.Unlock()
			if method == "worktree.status" && m.info.Version == "new-build" {
				return errors.New("this computer is not letting Persona read " + folder)
			}
			return nil
		}
		var mu sync.Mutex
		var told []string
		d.opts.UpdatesStopped = func(_ context.Context, machine, _, why string) error {
			mu.Lock()
			defer mu.Unlock()
			told = append(told, machine+": "+why)
			return nil
		}
		questions := (nodeFleet{d}).Questions("box")
		if !slices.Contains(questions, folderQuestion+folder) || len(questions) != len((nodeFleet{d}).Questions("example-node"))+1 {
			t.Fatalf("questions %q", questions)
		}
		soaked(t, d)
		time.Sleep(rollout.AnswerWait + time.Minute)
		synctest.Wait()
		mu.Lock()
		defer mu.Unlock()
		if len(told) != 1 || !strings.HasPrefix(told[0], "box: ") || !strings.Contains(told[0], folder) {
			t.Fatalf("notices %q", told)
		}
		if _, commits := hub.counts(); commits != 1 {
			t.Fatal("the hub's own machine was not updated first")
		}
	})
}

// A release without node packages leaves the release before's in place, stamped with its version. Nothing is sent for
// it, to the hub's own computer (on that build) or one behind it, and nothing stops or is told.
func TestAReleaseWithoutNodePackagesSendsAndFlagsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, hub, _, log := rolloutFixture(t) // the hub is on new-build
		stamp := filepath.Join(os.Getenv("PERSONA_NODE_BINARIES"), "personad-linux-amd64.version")
		if err := os.WriteFile(stamp, []byte("prev-build\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		hub.target = "prev-build" // a node confirms the build it runs
		late := linkedNode(t, d, "late", hub.expected)
		var lateAsked atomic.Int32
		late.seen = func(method string) {
			if strings.HasPrefix(method, "node.update.") {
				lateAsked.Add(1)
			}
		}
		for _, id := range []string{"example-node", "box"} {
			m := d.machineByID(id)
			m.mu.Lock()
			m.info.Version = "prev-build"
			m.mu.Unlock()
		}
		var told atomic.Int32
		d.opts.UpdatesStopped = func(context.Context, string, string, string) error { told.Add(1); return nil }
		soaked(t, d)
		time.Sleep(time.Hour)
		synctest.Wait()
		for _, line := range log() {
			if strings.Contains(line, " node.update.") {
				t.Fatalf("an update was sent: %q", log())
			}
		}
		if told.Load() != 0 || lateAsked.Load() != 0 || rolloutStep(t, d) != "" {
			t.Fatalf("told %d, the lagging computer asked to update %d times, at %q", told.Load(), lateAsked.Load(), rolloutStep(t, d))
		}
	})
}

// A computer whose connection breaks during every transfer (a laptop that wakes for a moment) is sent the build a few
// times and then left out of it: it stops nothing and is not told, however often the rollout looks.
func TestAComputerThatNeverTakesTheBuildStopsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, hub, box, _ := rolloutFixture(t)
		m := d.machinesNow()[0]
		seen := hub.seen
		hub.seen = func(method string) {
			seen(method)
			if method == "node.update.chunk" {
				go m.peer.Close(rpc.ErrClosed)
			}
		}
		var told atomic.Int32
		d.opts.UpdatesStopped = func(context.Context, string, string, string) error { told.Add(1); return nil }
		soaked(t, d)
		for range 10 {
			synctest.Wait()
			d.rollout.Nudge() // as each reconnection does
			time.Sleep(time.Minute)
		}
		synctest.Wait()
		m.mu.Lock()
		dropped := m.dropped
		m.mu.Unlock()
		if _, commits := box.counts(); commits != 1 || told.Load() != 0 || dropped != rolloutDrops || rolloutStep(t, d) != "" {
			t.Fatalf("box commits %d, told %d, sent %d times, at %q", commits, told.Load(), dropped, rolloutStep(t, d))
		}
	})
}

func TestAMacRemovedSessionFolderDoesNotStopRollout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, _, box, _ := rolloutFixture(t)
		m := d.machineByID("box")
		const gone = "/Users/someone/Desktop/removed-wt"
		m.mu.Lock()
		m.info.OS = "darwin"
		m.sessions = []proto.Session{{SessionID: "a", Cwd: gone}}
		m.mu.Unlock()
		box.answer = func(method string) error {
			if method == "worktree.status" {
				return &rpc.Error{Code: proto.CodeNoFolder, Message: "missing"}
			}
			return nil
		}
		if err := (nodeFleet{d}).Ask(t.Context(), "box", folderQuestion+gone); err != nil {
			t.Fatalf("removed folder returning CodeNoFolder stopped rollout: %v", err)
		}
	})
}
