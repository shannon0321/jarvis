package hub

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/hubedge"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A hub that updated itself alone sets aside the unlabelled node builds of its previous version: the manager would
// hand them out as the hub's own version, and Redeploy would put the old node back (#1825).
func TestHubOnlyUpdateSetsAsideOldNodeBuilds(t *testing.T) {
	nodes := t.TempDir()
	t.Setenv("PERSONA_NODE_BINARIES", nodes)
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(nodes, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("personad-linux-arm64", "v1 build")           // left by the last deploy: passes for the hub's version
	write("personad-darwin-arm64", "a release's build") // labelled: says what it is, stays
	write("personad-darwin-arm64.version", "v1-202611010000\n")
	write("persona-node-linux-arm64", "persona-node") // only ever used with a matching version file
	write("persona-node-linux-arm64.version", "v1\n")
	write("personad-linux-arm64.gz", "an archive") // not a build
	h := newTestHub(t)
	h.version = "v2"

	h.upd.updateNodes(context.Background(), "", "v2") // the same version again: still the hub's own
	if _, err := os.Stat(filepath.Join(nodes, "personad-linux-arm64")); err != nil {
		t.Fatalf("a reinstall of the same version moved the hub's own build: %v", err)
	}

	h.upd.updateNodes(context.Background(), "", "v1")
	if _, err := os.Stat(filepath.Join(nodes, "personad-linux-arm64")); !os.IsNotExist(err) {
		t.Fatalf("the v1 build still passes for v2: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(nodes, "personad-linux-arm64.prev")); err != nil || string(b) != "v1 build" {
		t.Fatalf("set aside: %q %v", b, err)
	}
	for _, kept := range []string{"personad-darwin-arm64", "personad-darwin-arm64.version", "persona-node-linux-arm64",
		"persona-node-linux-arm64.version", "personad-linux-arm64.gz"} {
		if _, err := os.Stat(filepath.Join(nodes, kept)); err != nil {
			t.Errorf("%s: %v", kept, err)
		}
	}

	// Node updates on: the release's builds replace them (TestUpdateNodesBinariesInPlace), and one the release does not
	// bring goes aside all the same (TestUpdateNodesSetsAsideWhatTheReleaseDoesNotCarry).
	h.cfg.AutoUpdateNodes = new(true)
	write("personad-linux-amd64", "v2 build")
	h.version = "v3"
	h.upd.updateNodes(context.Background(), "", "v2")
	if _, err := os.Stat(filepath.Join(nodes, "personad-linux-amd64")); !os.IsNotExist(err) {
		t.Fatalf("the v2 build still passes for v3 with node updates on: %v", err)
	}
}

func TestUpdaterReadsPrivateFileSource(t *testing.T) {
	h := newTestHub(t)
	dir := t.TempDir()
	manifest := `{"version":"v2","build":202611021700,"files":{"linux-amd64":{"name":"personad-linux-amd64.gz"}}}`
	if err := os.WriteFile(filepath.Join(dir, "latest.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	h.build.UpdateURL = "file://" + dir
	if _, err := h.upd.check(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// Behind the edge a hub's update waits for no Agent of a resident node or in a terminal, on any machine and with node
// updates on too. It waits for one that may run in the process of a temporary node.
func TestASlotsUpdateWaitsForNoAgentItDoesNotCut(t *testing.T) {
	p := newPublisher(t, "v2-202611021700", 202611021700)
	h, m, _, _ := updatingHub(t, p, "release")
	setSessions(m, proto.Session{SessionID: "long-task", Status: proto.StatusWorking, Host: proto.EngineHerdr})
	h.slot = &hubedge.Slot{}
	if busy := h.updateBusy(); len(busy) != 0 {
		t.Fatalf("remote node held Hub-only switch: %+v", busy)
	}
	setSessions(m, proto.Session{SessionID: "direct-assistant", Status: proto.StatusWorking})
	if len(h.updateBusy()) != 1 {
		t.Fatal("unknown remote assistant was not protected")
	}
	m.info.NodeUpdate = true
	if len(h.updateBusy()) != 0 {
		t.Fatal("resident node should survive transport reconnect")
	}
	h.cfg.AutoUpdateNodes = new(true)
	m.cfg.Kind = "local"
	if busy := h.updateBusy(); len(busy) != 0 {
		t.Fatalf("an Agent of the hub's own resident node held the update: %+v", busy)
	}
	m.info.NodeUpdate = false
	if len(h.updateBusy()) != 1 {
		t.Fatal("an Agent in the process of a temporary node was not protected")
	}
}

// A machine's staged build waits there for the machine's own work, which may take days; its transfer does hold the hub.
func TestAStagedMachineDoesNotHoldTheHubBack(t *testing.T) {
	p := newPublisher(t, "v2-202611021700", 202611021700)
	h, m, _, _ := updatingHub(t, p, "release")
	for phase, holds := range map[string]int{"transferring": 1, "pending_reload": 0} {
		s := m.snapshot()
		s.Deploying, s.DeployPhase = true, phase
		m.mu.Lock()
		m.snap = &s
		m.mu.Unlock()
		if busy := h.updateBusy(); len(busy) != holds {
			t.Fatalf("%s: %+v", phase, busy)
		}
	}
}
