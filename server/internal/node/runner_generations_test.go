package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/node/launchkey"
	"github.com/shannon0321/jarvis/server/internal/node/reload"
	"github.com/shannon0321/jarvis/server/internal/node/runnergen"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/noderunner"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// fakeDriver answers a runner's handover calls as a driver does (harness.Generation): it lets a quiet session go
// with its record and adopts one.
type fakeDriver struct {
	mu             sync.Mutex
	draining       bool
	busy           map[string]bool
	refuseAdoption bool
	toolEpoch      int
	ownership      int64
	calls          []string
	release        chan struct{} // a release waits for one (nil: none does)
}

func (f *fakeDriver) serve(t *testing.T, c net.Conn) {
	peer := rpc.New("runner", c)
	peer.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
		var p struct {
			ID        string `json:"session_id"`
			Epoch     int64  `json:"epoch"`
			Draining  bool   `json:"draining"`
			Ownership int64  `json:"ownership_epoch"`
		}
		_ = json.Unmarshal(raw, &p)
		if method == "runtime.prepare_release" && f.release != nil {
			<-f.release
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, method+" "+p.ID)
		if method == "runtime.adopt" && f.refuseAdoption {
			return nil, &rpc.Error{Code: "try_later"}
		}
		switch method {
		case assistantwire.DeviceSessionPrepareTools:
			f.toolEpoch, f.ownership = int(p.Epoch), p.Ownership
		case "session.start":
			if f.draining {
				return nil, &rpc.Error{Code: "draining"}
			}
			return map[string]any{"session": proto.Session{SessionID: p.ID, Status: proto.StatusIdle}}, nil
		case "runtime.drain":
			f.draining = p.Draining
		case "runtime.prepare_release":
			if f.busy[p.ID] {
				return nil, &rpc.Error{Code: "agent_busy"}
			}
			return map[string]any{"session_id": p.ID, "epoch": p.Epoch, "record": map[string]string{"session": p.ID}}, nil
		case "runtime.seal", "runtime.prepare_adopt", "runtime.adopt", "runtime.release":
			return map[string]any{"session_id": p.ID, "epoch": p.Epoch}, nil
		}
		return map[string]any{}, nil
	}
	go func() { _ = peer.Serve(t.Context(), c) }()
}

// Two generations of a runner kind say hello side by side: the one of a build no longer installed drains, its quiet
// sessions move to the installed build's runner at the next epoch, a working one stays until its turn ends, and a
// message to it then moves it before its next turn starts.
func TestRunnerGenerationsDrainToTheInstalledBuild(t *testing.T) {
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
	rh := NewRuntimeHost("fixture", socket)
	rh.EnableAutoCompanions()
	connect := func(gen, exe string, d *fakeDriver) *runtimeConn { return connectRunner(t, rh, "codex", gen, exe, d) }
	oldDriver, newDriver := &fakeDriver{busy: map[string]bool{"working": true}}, &fakeDriver{}
	old := connect("v1", "an-older-build", oldDriver)
	current := connect("v2", noderunner.Installed(), newDriver)
	rh.reg.setSessions(old, []proto.Session{{SessionID: "idle", Status: proto.StatusIdle, Capabilities: &proto.SessionCapabilities{Read: true}},
		{SessionID: "working", Status: proto.StatusWorking}})

	rh.generationPass(t.Context())
	if !old.isDraining() || current.isDraining() || !oldDriver.draining {
		t.Fatalf("draining: old %v current %v", old.isDraining(), current.isDraining())
	}
	// node.info's runners: the installed build, which generation each runner runs, and which one drains.
	if r := rh.runnerBuilds(); r == nil || r.Installed != "fixture" || len(r.Runners) != 2 || r.Runners[0].Gen != "v1" ||
		r.Runners[0].DrainingSince == nil || r.Runners[0].Current || !r.Runners[1].Current || !r.Runners[1].Installed {
		t.Fatalf("node.info's runners: %+v", r)
	}
	if h, _, _ := rh.reg.belongs("idle"); h != current || rh.coordinator().Moves.Epoch("idle") != 1 {
		t.Fatalf("the idle session did not move: owner %v epoch %d", h == old, rh.coordinator().Moves.Epoch("idle"))
	}
	if row, _, ok := rh.reg.rowOf("idle"); !ok || row.Status != proto.StatusOffline || row.Capabilities.StopCause != proto.StopIdle {
		t.Fatal("the handover lost its idle boundary")
	}
	if h, _, _ := rh.reg.belongs("working"); h != old || slices.Contains(oldDriver.calls, "runtime.prepare_release working") {
		t.Fatal("the working session was asked to leave its runner mid-turn")
	}
	if owners := rh.reg.launcherOwners(); len(owners) > 0 {
		for name, h := range owners {
			if h == old {
				t.Fatalf("the draining runner still offers %s", name)
			}
		}
	}

	// Its turn ends; a message moves it before the next one starts.
	oldDriver.mu.Lock()
	oldDriver.busy["working"] = false
	oldDriver.mu.Unlock()
	rh.reg.setSessions(old, []proto.Session{{SessionID: "working", Status: proto.StatusIdle}})
	if !rh.moveNow(t.Context(), old, "working") {
		t.Fatal("a message did not move the session off the draining runner")
	}
	if h, _, _ := rh.reg.belongs("working"); h != current || !slices.Contains(newDriver.calls, "runtime.adopt working") {
		t.Fatal("the session's next turn would run on the draining runner")
	}
}

func connectRunner(t *testing.T, rh *RuntimeHost, kind, gen, exe string, d *fakeDriver) *runtimeConn {
	t.Helper()
	lease, err := noderunner.Register(noderunner.Dir(filepath.Dir(rh.path)), noderunner.Record{Kind: kind, Gen: gen, Instance: "runner-" + gen, Exe: exe})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lease.Close)
	host, runner := net.Pipe()
	t.Cleanup(func() { _ = host.Close(); _ = runner.Close() })
	d.serve(t, runner)
	peer := rpc.New("host", host)
	go func() { _ = peer.Serve(t.Context(), host) }()
	h := rh.reg.add(peer)
	h.pid = os.Getpid()
	if err := rh.registerRuntime(t.Context(), h, runtimeHello{Runtime: kind, Instance: "runner-" + gen, OwnershipEpoch: true}); err != nil {
		t.Fatalf("hello of %s: %v", gen, err)
	}
	return h
}

// The host's update waits for no Agent at work in a runner and for none of the idle sessions on their way to the new
// runner but the one it is moving: a computer with a thousand of them waited over three minutes for its new build.
func TestAnUpdateWaitsForNoRunnersSession(t *testing.T) {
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
	rh := NewRuntimeHost("fixture", socket)
	rh.EnableAutoCompanions()
	driver := &fakeDriver{busy: map[string]bool{"working": true}, release: make(chan struct{})}
	old := connectRunner(t, rh, "codex", "v1", "an-older-build", driver)
	connectRunner(t, rh, "codex", "v2", noderunner.Installed(), &fakeDriver{})
	rows := []proto.Session{{SessionID: "working", Status: proto.StatusWorking}}
	for i := range 1000 {
		rows = append(rows, proto.Session{SessionID: fmt.Sprintf("idle-%d", i), Status: proto.StatusIdle})
	}
	rh.reg.setSessions(old, rows)

	resident := NewResidentReload(rh)
	pass := make(chan struct{})
	go func() { defer close(pass); rh.generationPass(t.Context()) }()
	driver.release <- struct{}{}
	for !rh.coordinator().Moves.Busy() { // the second move is under way
		runtime.Gosched()
	}
	resident.Leaving(true)
	if err := resident.Prepare(t.Context(), false, true); !errors.Is(err, reload.ErrDeferred) {
		t.Fatalf("a session was cut on its way: %v", err)
	}
	close(driver.release)
	<-pass
	if err := resident.Prepare(t.Context(), false, true); err != nil {
		t.Fatalf("the update still waits, for %q: %v", resident.holder(), err)
	}
	rh.generationPass(t.Context())
	driver.mu.Lock()
	defer driver.mu.Unlock()
	moved := 0
	for _, call := range driver.calls {
		if strings.HasPrefix(call, "runtime.prepare_release ") {
			moved++
		}
	}
	if moved > 3 || slices.Contains(driver.calls, "runtime.prepare_release working") {
		t.Fatalf("%d sessions were moved before the update", moved)
	}
}

func TestRunnerHandoverPreventsTransientOfflineGapBetweenReleaseAndAdopt(t *testing.T) {
	shortHome(t)
	t.Setenv(noderunner.Env, "claude")
	socket := RuntimeSocketPath()
	for _, d := range []string{filepath.Dir(socket), filepath.Dir(nodeclient.LaunchKeyPath())} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := launchkey.Ensure(nodeclient.LaunchKeyPath()); err != nil {
		t.Fatal(err)
	}
	dir := noderunner.Dir(filepath.Dir(socket))
	rh := NewRuntimeHost("fixture", socket)
	rh.EnableAutoCompanions()
	connect := func(gen, exe string) *runtimeConn {
		lease, err := noderunner.Register(dir, noderunner.Record{Kind: "claude", Gen: gen, Instance: "runner-" + gen, Exe: exe})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(lease.Close)
		host, runner := net.Pipe()
		t.Cleanup(func() { _ = host.Close(); _ = runner.Close() })
		peer := rpc.New("host", host)
		go func() { _ = peer.Serve(t.Context(), host) }()
		h := rh.reg.add(peer)
		h.pid = os.Getpid()
		if err := rh.registerRuntime(t.Context(), h, runtimeHello{Runtime: "claude", Instance: "runner-" + gen}); err != nil {
			t.Fatalf("hello of %s: %v", gen, err)
		}
		return h
	}
	old := connect("v1", "older-build")
	current := connect("v2", noderunner.Installed())
	old.mu.Lock()
	old.drain = runnergen.Draining
	old.mu.Unlock()
	// Pre-populate: old owns "s1" idle, while current holds a stale offline copy loaded before turn completion.
	rh.reg.setSessions(old, []proto.Session{{SessionID: "s1", Status: proto.StatusIdle, Capabilities: &proto.SessionCapabilities{Read: true}}})
	rh.reg.setSessions(current, []proto.Session{{SessionID: "s1", Status: proto.StatusOffline, TurnError: "stale lost turn", Capabilities: &proto.SessionCapabilities{Read: true}}})
	coord := rh.coordinator()
	if _, ok := coord.Moves.Begin("s1"); !ok {
		t.Fatal("could not begin move")
	}
	// While the move is in flight, old publishes an empty list right after Release before Adopt finishes.
	rh.reg.setSessions(old, nil)
	if row, owner, ok := rh.reg.rowOf("s1"); !ok || owner != old || row.Status != proto.StatusIdle || row.TurnError != "" {
		t.Fatalf("mid-handover exposed stale/missing row: ok=%v ownerOld=%v status=%q err=%q", ok, owner == old, row.Status, row.TurnError)
	}
	// Once Adopt succeeds and OnMoved runs, ownership switches atomically with StopIdle and no duplicate row on current.
	rh.reg.moved("s1", old, current)
	_ = coord.Moves.End("s1", true)
	if row, owner, ok := rh.reg.rowOf("s1"); !ok || owner != current || row.Status != proto.StatusOffline || row.Capabilities.StopCause != proto.StopIdle || row.TurnError != "" {
		t.Fatalf("post-handover row = ok=%v ownerCur=%v status=%q cause=%q err=%q", ok, owner == current, row.Status, row.Capabilities.StopCause, row.TurnError)
	}
	current.mu.Lock()
	count := len(current.sessions)
	current.mu.Unlock()
	if count != 1 {
		t.Fatalf("duplicate rows on current after handover: %d", count)
	}
}

// While two generations of a runner list the same session, the one at work on it answers for it: a turn, an approval that
// is open or a background command stays with the runner that has it, whatever the new one lists. The new one lists it
// offline (its State's copy); a build from before that rule listed it idle. A quiet session is the current one's as soon
// as it has it open, and one the current runner works on is never pushed back by the move that follows.
func TestTheRunnerAtWorkOnASessionAnswersForIt(t *testing.T) {
	t.Parallel()
	two := func(older, newer proto.Session) (reg *runtimeRegistry, old, cur *runtimeConn) {
		reg = newRuntimeRegistry()
		conn := func(gen string) *runtimeConn {
			h := reg.add(rpc.New(gen, nil))
			h.mu.Lock()
			h.ready, h.hello.Runtime, h.runner = true, "agy", &noderunner.Record{Kind: "agy", Gen: gen}
			h.mu.Unlock()
			return h
		}
		old, cur = conn("v1"), conn("v2")
		old.drain = runnergen.Draining
		older.SessionID, newer.SessionID = "s", "s"
		reg.setSessions(old, []proto.Session{older})
		reg.setSessions(cur, []proto.Session{newer})
		return reg, old, cur
	}
	lost := proto.Session{Status: proto.StatusIdle, TurnError: "lost the connection to the running turn"}
	offline := proto.Session{Status: proto.StatusOffline}
	for name, older := range map[string]proto.Session{
		"a turn runs":                {Status: proto.StatusWorking},
		"an approval is open":        {Status: proto.StatusBlocked},
		"a question is pending":      {Status: proto.StatusIdle, PendingInteractions: 1},
		"a background command runs":  {Status: proto.StatusIdle, Background: []proto.BackgroundTask{{ID: "b1"}}},
		"a subagent runs":            {Status: proto.StatusIdle, Subagents: []proto.Subagent{{Running: true}}},
		"a session is being started": {Status: proto.StatusIdle, Starting: true},
		"a timer is scheduled":       {Status: proto.StatusIdle, Facets: &proto.SessionFacets{Timers: []proto.TaskFacet{{Status: proto.TaskStatusScheduled}}}},
		"compaction is running":      {Status: proto.StatusIdle, Compaction: &proto.Compaction{State: proto.CompactionRunning}},
	} {
		for copied, newer := range map[string]proto.Session{"offline": offline, "idle with an error": lost} {
			reg, old, _ := two(older, newer)
			if row, owner, ok := reg.rowOf("s"); !ok || owner != old || row.TurnError != "" {
				t.Errorf("%s on the older runner, %s on the new one: the older one answers %v, error %q", name, copied, owner == old, row.TurnError)
			}
			if ids := reg.quiet(old); len(ids) != 0 {
				t.Errorf("%s: handoff selected busy sessions %v", name, ids)
			}
		}
	}
	idle, working := proto.Session{Status: proto.StatusIdle}, proto.Session{Status: proto.StatusWorking}
	if reg, old, _ := two(idle, offline); reg.ownerOf("s") != old {
		t.Error("a quiet session left the older runner before it was moved")
	}
	reg, old, cur := two(idle, working)
	if reg.ownerOf("s") != cur {
		t.Error("the older runner answers for a session the current one works on")
	}
	reg.moved("s", old, cur)
	if row, owner, ok := reg.rowOf("s"); !ok || owner != cur || row.Status != proto.StatusWorking {
		t.Errorf("after the move: the current one answers %v, status %q; want its own word", owner == cur, row.Status)
	}
}

// Block the starts at the runner while its replacement registers. Only a
// coded drain proves the driver did not accept the start.
func TestConcurrentSessionStartsAcrossRunnerDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n, cwd := testNode(t)
		n.runtimes = newRuntimeRegistry()
		n.runtimeHost = &RuntimeHost{reg: n.runtimes, autoCompanions: true}
		connect := func(stamp int64, start func(string) (any, error)) *runtimeConn {
			h := switchRuntimeFixture(t, n, "codex", func(method string, p map[string]any) (any, error) {
				if method != "session.start" {
					return nil, &rpc.Error{Code: "unsupported"}
				}
				id := str(p["session_id"])
				if p["client_msg_id"] != "input-"+id || p["first_input_deferred"] != true || p["managed_role"] == nil {
					t.Errorf("lost launch identity or input boundary: %v", p)
				}
				return start(id)
			})
			h.runner = &noderunner.Record{Kind: "codex", At: time.Unix(stamp, 0)}
			h.hello.Caps.ToolPreparation = assistantwire.DriverCapabilities{ManagedRoles: []string{assistantwire.ManagedRoleLeader}, PrivateCache: true}
			return h
		}
		release := make(chan struct{})
		var attempts, accepted atomic.Int32
		old := connect(1, func(id string) (any, error) {
			attempts.Add(1)
			<-release
			if id == "failed" {
				return nil, &rpc.Error{Code: "provider_unavailable", Message: "RPC session.start failed (draining)"}
			}
			return nil, &rpc.Error{Code: "draining"}
		})
		ids := []string{"first", "second", "failed"}
		results := make(chan error, len(ids))
		for _, id := range ids {
			raw, _ := json.Marshal(map[string]any{"launcher": "codex", "cwd": cwd, "session_id": id, "client_msg_id": "input-" + id,
				"first_input_deferred": true, "managed_role": assistantwire.ManagedRoleStart{Role: assistantwire.ManagedRoleLeader, LaunchID: id, Epoch: 7}})
			go func() {
				_, err := n.handle(t.Context(), "session.start", raw)
				if id == "failed" {
					if rpcCode(err) != "provider_unavailable" {
						t.Errorf("provider failure changed: %v", err)
					}
					err = nil
				}
				results <- err
			}()
		}
		synctest.Wait()
		current := connect(2, func(id string) (any, error) {
			accepted.Add(1)
			return map[string]any{"session": proto.Session{SessionID: id, Cwd: cwd, Launcher: "codex", Status: proto.StatusIdle}}, nil
		})
		if n.runtimes.launcherRuntime("codex") != current {
			t.Error("the launcher still offers the predecessor before the drain acknowledgement")
		}
		genRunner{old, n.runtimes}.SetDrain(runnergen.Draining)
		close(release)
		for range ids {
			if err := <-results; err != nil {
				t.Errorf("start: %v", err)
			}
		}
		if attempts.Load() != 3 || accepted.Load() != 2 {
			t.Fatalf("predecessor attempts %d, replacement starts %d", attempts.Load(), accepted.Load())
		}
		for _, id := range ids[:2] {
			if n.runtimes.ownerOf(id) != current || current.catalogEpoch.Key(id) != "7" {
				t.Errorf("%s missing owner or tool binding on the replacement", id)
			}
		}
	})
}

// A rollback selects the previously draining process. Only the host forgot its role.
func TestReconnectedRunnerConfirmsItsRoleBeforeStarting(t *testing.T) {
	for _, kind := range []string{"claude", "codex", "agy"} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv(noderunner.Env, kind)
			n, home := testNode(t)
			rh := NewRuntimeHost("fixture", filepath.Join(home, "runtime.sock"))
			n.runtimes = rh.reg
			driver := &fakeDriver{draining: true}
			current := connectRunner(t, rh, kind, "restored", noderunner.Installed(), driver)
			other := connectRunner(t, rh, kind, "superseded", "older-build", &fakeDriver{})
			start := func(id string) error {
				_, err := n.runtimeStartWith(t.Context(), current, map[string]any{"session_id": id})
				return err
			}
			if err := start("early"); rpcCode(err) != "draining" {
				t.Fatalf("unconfirmed start: %v", err)
			}
			for range 2 {
				rh.generationPass(t.Context())
			}
			if !other.isDraining() || current.isDraining() {
				t.Fatal("wrong runner selected after rollback")
			}
			for _, id := range []string{"first", "second"} {
				if err := start(id); err != nil || rh.reg.ownerOf(id) != current {
					t.Errorf("start %s on the restored runner: %v", id, err)
				}
			}
			driver.mu.Lock()
			defer driver.mu.Unlock()
			if !slices.Equal(driver.calls, []string{"runtime.drain ", "session.start first", "session.start second"}) {
				t.Fatalf("calls on restored runner: %v", driver.calls)
			}
		})
	}
}

func TestAsyncRunnerDrainRecordsAVisibleRefusal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n, cwd := testNode(t)
		n.runtimes = newRuntimeRegistry()
		n.runtimeHost = &RuntimeHost{reg: n.runtimes, autoCompanions: true}
		h := switchRuntimeFixture(t, n, "codex", func(method string, _ map[string]any) (any, error) {
			t.Errorf("unexpected call to draining runner: %s", method)
			return nil, &rpc.Error{Code: "unsupported"}
		})
		h.runner = &noderunner.Record{Kind: "codex"}
		h.drain = runnergen.Draining
		row, err := n.startRuntimeAsync(h, runtimeStartParams{Cwd: cwd, Launcher: "codex", SessionID: "pending"})
		if err != nil || !row.Starting {
			t.Fatalf("initial session: %+v, %v", row, err)
		}
		synctest.Wait()
		_, failed := n.starts.failed(row.SessionID)
		if failed.Starting || failed.StartErrorCode != "draining" || failed.StartError == "" {
			t.Fatalf("starting=%v code=%q error=%q", failed.Starting, failed.StartErrorCode, failed.StartError)
		}
	})
}

func TestRuntimeForRefusesAnExpiredMove(t *testing.T) {
	shortHome(t)
	rh := NewRuntimeHost("fixture", RuntimeSocketPath())
	n := &Node{runtimeHost: rh, runtimes: rh.reg}
	h := rh.reg.add(rpc.New("fixture", nil))
	rh.reg.setSessions(h, []proto.Session{{SessionID: "moving", Status: proto.StatusIdle}})
	moves := rh.coordinator().Moves
	moves.Begin("moving")
	defer moves.End("moving", false)
	prior := runtimeClaimTimeout
	runtimeClaimTimeout = 0
	defer func() { runtimeClaimTimeout = prior }()
	if got, err := n.runtimeFor(t.Context(), "session.send", "moving"); got != nil || !errors.Is(err, runnergen.ErrMoving) {
		t.Fatalf("routed=%v err=%v", got != nil, err)
	}
}

func TestExplicitSendFinishesParkedMoveAndStampsToolReadiness(t *testing.T) {
	shortHome(t)
	t.Setenv(noderunner.Env, "codex")
	rh := NewRuntimeHost("fixture", RuntimeSocketPath())
	rh.EnableAutoCompanions()
	old := connectRunner(t, rh, "codex", "v1", "earlier", &fakeDriver{})
	driver := &fakeDriver{refuseAdoption: true}
	target := connectRunner(t, rh, "codex", "v2", noderunner.Installed(), driver)
	rh.reg.setSessions(old, []proto.Session{{SessionID: "s", Status: proto.StatusIdle}})
	rh.generationPass(t.Context())
	if !rh.coordinator().Moves.Parked("s") {
		t.Fatal("no recoverable transfer")
	}
	driver.mu.Lock()
	driver.refuseAdoption = false
	driver.mu.Unlock()
	n := &Node{runtimeHost: rh, runtimes: rh.reg}
	got, err := n.runtimeFor(t.Context(), "session.send", "s")
	if err != nil || got != target {
		t.Fatalf("parked transfer: target %t err %v", got == target, err)
	}
	if err := got.Call(t.Context(), assistantwire.DeviceSessionPrepareTools, assistantwire.PrepareToolsRequest{SessionID: "s", Epoch: 7}, nil); err != nil {
		t.Fatal(err)
	}
	driver.mu.Lock()
	defer driver.mu.Unlock()
	if driver.ownership != 1 || driver.toolEpoch != 7 {
		t.Fatalf("ownership %d catalog %d", driver.ownership, driver.toolEpoch)
	}
}

func TestPreEpochRunnerDrainsThroughRuntimeHostWithoutBlankErrors(t *testing.T) {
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
	rh := NewRuntimeHost("fixture", socket)
	rh.EnableAutoCompanions()

	// Connect a pre-ownership_epoch legacy runner (OwnershipEpoch: false) supporting only drain/release/adopt.
	legacyLease, err := noderunner.Register(noderunner.Dir(filepath.Dir(rh.path)), noderunner.Record{Kind: "codex", Gen: "legacy", Instance: "runner-legacy", Exe: "pre-epoch-build"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(legacyLease.Close)
	hostEnd, runnerEnd := net.Pipe()
	t.Cleanup(func() { _ = hostEnd.Close(); _ = runnerEnd.Close() })
	var legacyMu sync.Mutex
	legacyBusy := map[string]bool{"working": true}
	legacyAbsent := map[string]bool{}
	var legacyCalls []string
	legacyPeer := rpc.New("legacy-runner", runnerEnd)
	legacyPeer.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
		var p struct {
			ID       string `json:"session_id"`
			Epoch    int64  `json:"epoch"`
			Draining bool   `json:"draining"`
		}
		_ = json.Unmarshal(raw, &p)
		legacyMu.Lock()
		defer legacyMu.Unlock()
		legacyCalls = append(legacyCalls, method+" "+p.ID)
		switch method {
		case "runtime.drain":
			return map[string]any{"held": 2}, nil
		case "runtime.release":
			if legacyAbsent[p.ID] {
				return nil, &rpc.Error{Code: proto.CodeNotFound, Message: "not found"}
			}
			if legacyBusy[p.ID] {
				return nil, &rpc.Error{Code: "agent_busy", Message: "the session is at work"}
			}
			return map[string]any{"session_id": p.ID, "epoch": p.Epoch, "record": map[string]string{"session": p.ID}}, nil
		default:
			return nil, &rpc.Error{Code: "unsupported", Message: "unknown method " + method}
		}
	}
	go func() { _ = legacyPeer.Serve(t.Context(), runnerEnd) }()
	hostPeer := rpc.New("host", hostEnd)
	go func() { _ = hostPeer.Serve(t.Context(), hostEnd) }()
	legacy := rh.reg.add(hostPeer)
	legacy.pid = os.Getpid()
	if err := rh.registerRuntime(t.Context(), legacy, runtimeHello{Runtime: "codex", Instance: "runner-legacy", OwnershipEpoch: false}); err != nil {
		t.Fatalf("register legacy runner: %v", err)
	}

	// Direct ownership_epoch RPC on pre-epoch genRunner returns a non-blank coded unsupported error.
	if err := (genRunner{legacy, rh.reg}).Call(t.Context(), "runtime.prepare_release", map[string]any{"session_id": "idle", "epoch": 0}, nil); err == nil {
		t.Fatal("expected unsupported error on pre-epoch genRunner.Call")
	} else {
		var coded *rpc.Error
		if !errors.As(err, &coded) || coded.Code != "unsupported" || !strings.Contains(err.Error(), "runtime.prepare_release") || !strings.Contains(err.Error(), "ownership_epoch") {
			t.Fatalf("pre-epoch Call error = %q (coded=%+v), want non-blank unsupported diagnostic", err.Error(), coded)
		}
	}

	newDriver := &fakeDriver{}
	current := connectRunner(t, rh, "codex", "v2", noderunner.Installed(), newDriver)
	rh.reg.setSessions(legacy, []proto.Session{
		{SessionID: "idle", Status: proto.StatusIdle, Capabilities: &proto.SessionCapabilities{Read: true}},
		{SessionID: "working", Status: proto.StatusWorking},
	})

	rh.generationPass(t.Context())
	if !legacy.isDraining() || current.isDraining() {
		t.Fatalf("draining: legacy=%v current=%v", legacy.isDraining(), current.isDraining())
	}
	if h, _, _ := rh.reg.belongs("idle"); h != current || rh.coordinator().Moves.Epoch("idle") != 1 {
		t.Fatalf("idle session did not move from legacy runner: owner_is_current=%v epoch=%d", h == current, rh.coordinator().Moves.Epoch("idle"))
	}
	if h, _, _ := rh.reg.belongs("working"); h != legacy {
		t.Fatal("working session left legacy runner mid-turn")
	}
	legacyMu.Lock()
	for _, call := range legacyCalls {
		if strings.HasPrefix(call, "runtime.prepare_release") {
			t.Fatalf("legacy runner received prepare_release: %v", legacyCalls)
		}
	}
	legacyBusy["working"] = false
	legacyMu.Unlock()

	// Once working goes quiet, explicit moveNow drains it cleanly onto current too.
	rh.reg.setSessions(legacy, []proto.Session{{SessionID: "working", Status: proto.StatusIdle}})
	if !rh.moveNow(t.Context(), legacy, "working") {
		t.Fatal("moveNow failed to drain quiet session off legacy runner")
	}
	if h, _, _ := rh.reg.belongs("working"); h != current || rh.coordinator().Moves.Epoch("working") != 1 {
		t.Fatalf("working session after moveNow: owner_is_current=%v epoch=%d", h == current, rh.coordinator().Moves.Epoch("working"))
	}

	// If legacy reports not_found for a stale row, OnAbsent drops it from runtimeRegistry cleanly.
	legacyMu.Lock()
	legacyAbsent["ghost"] = true
	legacyMu.Unlock()
	rh.reg.setSessions(legacy, []proto.Session{{SessionID: "ghost", Status: proto.StatusIdle}})
	rh.generationPass(t.Context())
	if rh.reg.ownerOf("ghost") != nil {
		t.Fatal("not_found on legacy release left stale row in runtimeRegistry")
	}

	// moved must never overwrite a newer offline target row with a stale predecessor row.
	newerAt := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	olderAt := newerAt.Add(-time.Hour)
	rh.reg.setSessions(current, []proto.Session{{SessionID: "fresh", Status: proto.StatusOffline, Title: "newer-title", UpdatedAt: newerAt}})
	rh.reg.setSessions(legacy, []proto.Session{{SessionID: "fresh", Status: proto.StatusIdle, Title: "stale-title", UpdatedAt: olderAt}})
	rh.reg.moved("fresh", legacy, current)
	row, owner, ok := rh.reg.rowOf("fresh")
	if !ok || owner != current || row.Title != "newer-title" || !row.UpdatedAt.Equal(newerAt) {
		t.Fatalf("moved overwrote newer offline target row: ok=%v owner_current=%v row=%+v", ok, owner == current, row)
	}
}
