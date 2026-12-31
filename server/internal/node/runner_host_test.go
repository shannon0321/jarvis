package node

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/node/launchkey"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/noderunner"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// A runtime that proves itself the registered runner of an externalized kind (its instance and its process) is that
// kind's built-in companion: it is not refused as an impostor, its session tool tickets do not change with the
// connection (the host's restart), and its turns do not hold a reload back, since they outlive the controller.
func TestRunnerIsAdoptedAsTheBuiltInCompanion(t *testing.T) {
	home := shortHome(t)
	t.Setenv(noderunner.Env, "codex,claude")
	socket := RuntimeSocketPath()
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(nodeclient.LaunchKeyPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := launchkey.Ensure(nodeclient.LaunchKeyPath()); err != nil {
		t.Fatal(err)
	}
	lease, err := noderunner.Register(noderunner.Dir(filepath.Dir(socket)), noderunner.Record{Kind: "codex", Gen: "fixture", Instance: "runner-secret"})
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	rh := NewRuntimeHost("fixture", socket)
	rh.EnableAutoCompanions()
	connect := func(instance string, pid int) (*runtimeConn, error) {
		h := rh.reg.add(rpc.New("r", nil))
		h.pid = pid
		return h, rh.registerRuntime(context.Background(), h, runtimeHello{Runtime: "codex", Instance: instance})
	}
	if _, err := connect("someone-else", os.Getpid()); err == nil {
		t.Fatal("a runtime without the runner's instance took the codex companion's id")
	}
	first, err := connect("runner-secret", os.Getpid())
	if err != nil || first.runner == nil || first.builtin != "codex" {
		t.Fatalf("the runner was not adopted: %v (%+v)", err, first.runner)
	}
	ticket, err := signRuntimeTools(first, "session-1")
	if err != nil {
		t.Fatal(err)
	}
	again, err := connect("runner-secret", os.Getpid()) // the runner after the host restarted: another serial
	if err != nil || again.serial == first.serial {
		t.Fatalf("reconnect: %v", err)
	}
	if renewed, _ := signRuntimeTools(again, "session-1"); renewed != ticket {
		t.Fatal("the runner's session tool ticket changed with its connection")
	}
	again.mu.Lock()
	again.ready, again.sessions = true, []proto.Session{{SessionID: "session-1", Status: proto.StatusWorking}}
	again.mu.Unlock()
	if rh.CompanionsBusy() {
		t.Fatal("a runner's turn held the controller's reload back")
	}
	_ = home
}

// A managed (supervised) session's tickets carry its tool catalog epoch: a runner's are kept beside its record, so a
// session whose epoch the manager raised keeps its ticket across the host's restart, and no epoch goes back.
func TestRunnerManagedTicketHoldsAcrossHostRestart(t *testing.T) {
	shortHome(t)
	t.Setenv(noderunner.Env, "codex")
	socket := RuntimeSocketPath()
	for _, d := range []string{filepath.Dir(socket), filepath.Dir(nodeclient.LaunchKeyPath())} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := launchkey.Ensure(nodeclient.LaunchKeyPath()); err != nil {
		t.Fatal(err)
	}
	lease, err := noderunner.Register(noderunner.Dir(filepath.Dir(socket)), noderunner.Record{Kind: "codex", Gen: "fixture", Instance: "managed-secret"})
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	connect := func() *runtimeConn { // each host: a runtime host of its own, the runner dialing it
		rh := NewRuntimeHost("fixture", socket)
		rh.EnableAutoCompanions()
		h := rh.reg.add(rpc.New("r", nil))
		h.pid = os.Getpid()
		if err := rh.registerRuntime(context.Background(), h, runtimeHello{Runtime: "codex", Instance: "managed-secret"}); err != nil {
			t.Fatal(err)
		}
		return h
	}
	first := connect()
	req := assistantwire.PrepareToolsRequest{SessionID: "managed-1", Role: assistantwire.ManagedRoleLeader, Epoch: 2}
	if err := first.catalogEpoch.Activate(req); err != nil {
		t.Fatal(err)
	}
	first.catalogEpoch.MarkReady(req)
	ticket, err := signRuntimeTools(first, "managed-1")
	if err != nil {
		t.Fatal(err)
	}
	next := connect() // the host restarted: a new connection, a new registry
	if renewed, _ := signRuntimeTools(next, "managed-1"); renewed != ticket {
		t.Fatal("a managed session's ticket did not hold across the host's restart")
	}
	if !next.catalogEpoch.Ready(req) {
		t.Fatal("the managed session's catalog was not ready again after the restart")
	}
	if err := next.catalogEpoch.Activate(assistantwire.PrepareToolsRequest{SessionID: "managed-1", Epoch: 1}); err == nil {
		t.Fatal("a restored epoch went back")
	}
}

// A runtime's rows say which process drives them (fleettext.ApplyNodeState counts by it): a companion in this host is
// the host's, a runner's go on through its reload (stale: of another build, draining), a runtime of its own neither.
func TestRuntimeRowsSayWhoDrivesThem(t *testing.T) {
	reg := newRuntimeRegistry()
	conn := func(id, builtin string, rec *noderunner.Record) {
		h := reg.add(rpc.New(id, nil))
		h.mu.Lock()
		h.ready, h.hello.Runtime, h.builtin = true, id, builtin
		h.sessions = []proto.Session{{SessionID: id, Status: proto.StatusWorking}}
		h.mu.Unlock()
		h.adoptRunner(rec, runtimeHello{Runtime: id}, t.TempDir(), "build-2")
	}
	conn("opencode", "opencode", nil)
	conn("codex", "", &noderunner.Record{Kind: "codex", Gen: "v2", Instance: "a", Exe: "build-2"})
	conn("claude", "", &noderunner.Record{Kind: "claude", Gen: "v1", Instance: "b", Exe: "build-1"})
	conn("pi", "", nil)
	reg.mu.Lock()
	reg.recomputeOwners()
	reg.mu.Unlock()
	want := map[string][3]bool{"opencode": {true, false, false}, "codex": {false, true, false}, "claude": {false, true, true}, "pi": {}}
	rows := reg.appendSessions(nil)
	if len(rows) != len(want) {
		t.Fatalf("rows %d", len(rows))
	}
	for _, s := range rows {
		if got := [3]bool{s.ControllerDriven, s.RunnerDriven, s.RunnerStale}; got != want[s.SessionID] {
			t.Errorf("%s: controller, runner, stale %v, want %v", s.SessionID, got, want[s.SessionID])
		}
	}
}

func TestRefusedRunnerDoesNotRefreshSessionsOrLaunchers(t *testing.T) {
	t.Setenv(noderunner.Env, "off")
	n, home := testNode(t)
	var updates bytes.Buffer
	n.peer = rpc.New("node", &updates)
	rh := NewRuntimeHost("fixture", filepath.Join(home, "runtime.sock"))
	rh.attach(n)
	rh.EnableAutoCompanions()
	for _, kind := range noderunner.Externalized {
		host, runner := net.Pipe()
		done := make(chan struct{})
		go func() { rh.serve(t.Context(), host); close(done) }()
		peer := rpc.New("runner", runner)
		go func() { _ = peer.Serve(t.Context(), runner) }()
		err := peer.Call(t.Context(), "runtime.hello", map[string]string{"runtime": kind, "instance": "fixture"}, nil)
		_ = runner.Close()
		<-done
		var refusal *rpc.Error
		if !errors.As(err, &refusal) || refusal.Code != "runtime_conflict" {
			t.Fatalf("%s: expected a runtime conflict, got %v", kind, err)
		}
		if len(rh.reg.conns) != 0 || updates.Len() != 0 {
			t.Fatalf("%s: refused connection left %d entries and sent %d bytes", kind, len(rh.reg.conns), updates.Len())
		}
	}
}
