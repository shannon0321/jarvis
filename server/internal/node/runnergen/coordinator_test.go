package runnergen

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// fakeRunner keeps sessions as a driver does: it releases a quiet one with its record and adopts a record.
type fakeRunner struct {
	mu       sync.Mutex
	conn     Conn
	sessions map[string]bool // id -> busy
	offline  map[string]bool
	refuse   bool // adopt fails
	adoptErr error
	calls    []string
}

func (f *fakeRunner) Conn() Conn {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.conn
}

func (f *fakeRunner) SetDrain(role DrainState) {
	f.mu.Lock()
	f.conn.Drain = role
	f.mu.Unlock()
}

func (f *fakeRunner) Quiet() (ids, offline []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, busy := range f.sessions {
		if !busy {
			if f.offline[id] {
				offline = append(offline, id)
			} else {
				ids = append(ids, id)
			}
		}
	}
	slices.Sort(ids)
	slices.Sort(offline)
	return ids, offline
}

func (f *fakeRunner) Call(_ context.Context, method string, params, out any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, _ := json.Marshal(params)
	var p struct {
		ID     string          `json:"session_id"`
		Epoch  int64           `json:"epoch"`
		Record json.RawMessage `json:"record"`
	}
	_ = json.Unmarshal(raw, &p)
	f.calls = append(f.calls, method+" "+p.ID)
	reply := map[string]any{"session_id": p.ID, "epoch": p.Epoch}
	switch method {
	case "runtime.prepare_release":
		if f.sessions[p.ID] {
			return errors.New("agent_busy")
		}
		reply["record"] = map[string]string{"session": p.ID}
	case "runtime.release":
		delete(f.sessions, p.ID)
	case "runtime.prepare_adopt", "runtime.adopt":
		if f.adoptErr != nil {
			return f.adoptErr
		}
		if f.refuse {
			return errors.New("cannot")
		}
		if method == "runtime.adopt" {
			f.sessions[p.ID] = false
		}
	case "runtime.ownership":
		if !f.sessions[p.ID] {
			return errors.New("not adopted")
		}
	}
	if out == nil {
		return nil
	}
	answer, _ := json.Marshal(reply)
	return json.Unmarshal(answer, out)
}

func (f *fakeRunner) adoptions() int {
	n := 0
	for _, call := range f.calls {
		if strings.HasPrefix(call, "runtime.adopt ") {
			n++
		}
	}
	return n
}

// cutMove seeds a record written by a host that released before adoption.
func cutMove(t *testing.T, m *Moves, source *fakeRunner, id string) {
	t.Helper()
	delete(source.sessions, id)
	if err := m.storeLive(id, &Pending{Kind: source.conn.Kind, Record: json.RawMessage(`{"session":"` + id + `"}`), From: registration(source.conn)}, false); err != nil {
		t.Fatal(err)
	}

}

func TestPassDrainsTheOlderRunnerAndMovesItsQuietSessions(t *testing.T) {
	old := &fakeRunner{conn: Conn{Serial: 1, Kind: "codex", Outdated: true}, sessions: map[string]bool{"idle": false, "busy": true}}
	cur := &fakeRunner{conn: Conn{Serial: 2, Kind: "codex"}, sessions: map[string]bool{}}
	c := &Coordinator{Moves: Open("")}
	c.Pass(context.Background(), []Runner{old, cur})
	if old.Conn().Drain != Draining || cur.Conn().Drain != Serving {
		t.Fatalf("draining: old %v current %v", old.Conn().Drain == Draining, cur.Conn().Drain == Draining)
	}
	if _, moved := cur.sessions["idle"]; !moved || len(old.sessions) != 1 || c.Moves.Epoch("idle") != 1 {
		t.Fatalf("after the pass: old %v current %v epoch %d", old.sessions, cur.sessions, c.Moves.Epoch("idle"))
	}
	// The busy session's turn ends: the next pass moves it.
	old.sessions["busy"] = false
	c.Pass(context.Background(), []Runner{old, cur})
	if len(old.sessions) != 0 || len(cur.sessions) != 2 {
		t.Fatalf("after its turn: old %v current %v", old.sessions, cur.sessions)
	}
}

func TestMoveGivesASessionBackWhenTheNewRunnerRefusesIt(t *testing.T) {
	old := &fakeRunner{conn: Conn{Serial: 1, Kind: "claude", Outdated: true, Drain: Draining}, sessions: map[string]bool{"s": false}}
	cur := &fakeRunner{conn: Conn{Serial: 2, Kind: "claude"}, sessions: map[string]bool{}, refuse: true}
	c := &Coordinator{Moves: Open("")}
	if err := c.Move(context.Background(), old, cur, "s"); err == nil {
		t.Fatal("a refused adoption counted as a move")
	}
	if _, back := old.sessions["s"]; !back || c.Moves.Epoch("s") != 0 {
		t.Fatalf("the session was lost: old %v epoch %d", old.sessions, c.Moves.Epoch("s"))
	}
}

// A move cut after its release (the host went away before the adoption) is finished by the next host: the record is
// kept with the epochs, and its first pass gives it to the current runner.
func TestACutMoveIsFinishedByTheNextHost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "epochs.json")
	old := &fakeRunner{conn: Conn{Serial: 1, Kind: "codex", Outdated: true, Drain: Draining}, sessions: map[string]bool{"s": false}}
	cutMove(t, Open(path), old, "s")
	next := &Coordinator{Moves: Open(path)} // the next host
	cur := &fakeRunner{conn: Conn{Serial: 3, Kind: "codex"}, sessions: map[string]bool{}}
	next.Pass(context.Background(), []Runner{cur})
	if _, adopted := cur.sessions["s"]; !adopted || next.Moves.Epoch("s") != 1 || len(next.Moves.Unfinished()) != 0 {
		t.Fatalf("the cut move was not finished: %v epoch %d", cur.sessions, next.Moves.Epoch("s"))
	}
}

func (f *fakeRunner) Owns(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.sessions[id]
	return ok
}

func TestRepeatedLegacyInventoryDoesNotRepeatHandover(t *testing.T) {
	t.Parallel()
	born := time.Unix(1000, 0)
	old := &fakeRunner{conn: Conn{Kind: "agy", Serial: 1, Born: born, Outdated: true}, sessions: map[string]bool{}}
	cur := &fakeRunner{conn: Conn{Kind: "agy", Serial: 2, Born: born.Add(time.Hour)}, sessions: map[string]bool{}}
	c := &Coordinator{Moves: Open("")}
	runners := []Runner{old, cur}
	for pass := range 11 {
		for i := range 240 {
			old.sessions[fmt.Sprint(i)] = false
		}
		old.conn.Serial += 2
		cur.conn.Serial += 2
		c.Pass(t.Context(), runners)
		if pass == 0 && cur.adoptions() != 240 {
			t.Fatalf("first pass: %d", cur.adoptions())
		}
	}
	t.Logf("240 rows + 10 repeated snapshots: %d adoptions", cur.adoptions())
	if cur.adoptions() != 240 || c.Moves.Epoch("0") != 1 || len(old.sessions) != 240 {
		t.Fatal("duplicate moves or fabricated retirement")
	}
	delete(cur.sessions, "0")
	c.Pass(t.Context(), runners)
	if c.Moves.Epoch("0") != 2 {
		t.Fatal("missing target did not recover")
	}
	departed := registration(cur.conn)
	cur.conn.Born = cur.conn.Born.Add(time.Hour)
	c.Pass(t.Context(), runners)
	if c.Moves.Epoch("1") != 1 {
		t.Fatal("a disconnected writer was replaced without evidence")
	}
	c.SourceGone = func(_ string, reg int64) bool { return reg == departed }
	if err := c.Move(t.Context(), old, cur, "1"); err != nil {
		t.Fatal(err)
	}
	if c.Moves.Epoch("1") != 2 {
		t.Fatal("a new generation was suppressed")
	}
}

func TestFailedTransfersBackOffButNewOwnersAndInputProceed(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		old := &fakeRunner{conn: Conn{Serial: 1, Born: time.Now(), Kind: "agy", Drain: Draining}, sessions: map[string]bool{"s": false}}
		cur := &fakeRunner{conn: Conn{Serial: 2, Born: time.Now().Add(time.Hour), Kind: "agy"}, sessions: map[string]bool{}, refuse: true}
		c := &Coordinator{Moves: Open("")}
		pass := func() { c.Pass(t.Context(), []Runner{old, cur}) }
		for i, d := range []time.Duration{2, 4, 8, 16, 30, 30} {
			pass()
			time.Sleep(d*time.Second - time.Nanosecond)
			pass()
			if len(cur.calls) != i+1 || c.Moves.Epoch("s") != 0 || len(old.sessions) != 1 {
				t.Fatal("unexpected retry or lost rollback", i)
			}
			time.Sleep(time.Nanosecond)
		}
		pass()
		cur.conn.Born = cur.conn.Born.Add(time.Hour)
		pass()
		if len(cur.calls) != 8 {
			t.Fatal("new generation was delayed")
		}
		cur.refuse = false
		if err := c.Move(t.Context(), old, cur, "s"); err != nil || c.Moves.Epoch("s") != 1 {
			t.Fatal("input was delayed", err)
		}
		old.sessions["s"] = false
		c.Active(old.conn.Born, "s")
		pass()
		if c.Moves.Epoch("s") != 1 || c.Moves.Owner("s") != registration(cur.Conn()) {
			t.Fatal("a stale activity report displaced the committed writer")
		}
	})
}

func TestConfirmedMoveSurvivesHostChangeAndDoesNotWriteAgain(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "epochs.json")
	old := &fakeRunner{conn: Conn{Serial: 1, Born: time.Unix(1, 0), Kind: "agy", Drain: Draining}, sessions: map[string]bool{"s": false}}
	cur := &fakeRunner{conn: Conn{Serial: 2, Born: time.Unix(2, 0), Kind: "agy"}, sessions: map[string]bool{}}
	c := &Coordinator{Moves: Open(path)}
	c.Pass(t.Context(), []Runner{old, cur})
	old.sessions["s"] = false
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	c = &Coordinator{Moves: Open(path)}
	for range 10 {
		c.Pass(t.Context(), []Runner{old, cur})
	}
	// An atomic save would replace the file even if its contents were identical.
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("rewrote durable handoff", err)
	}
	if cur.adoptions() != 1 || Open(path).Epoch("s") != 1 {
		t.Fatal("replayed an acknowledged epoch")
	}
}

func TestUnfinishedHandoffCannotBeOverwrittenByAStaleList(t *testing.T) {
	t.Parallel()
	old := &fakeRunner{conn: Conn{Serial: 1, Born: time.Unix(1, 0), Kind: "agy", Drain: Draining}, sessions: map[string]bool{"s": false}, refuse: true}
	cur := &fakeRunner{conn: Conn{Serial: 2, Born: time.Unix(2, 0), Kind: "agy"}, sessions: map[string]bool{}, refuse: true}
	c := &Coordinator{Moves: Open("")}
	cutMove(t, c.Moves, old, "s")
	if err := c.Move(t.Context(), old, cur, "s"); err == nil {
		t.Fatal("expected interrupted move")
	}
	old.sessions["s"] = false
	before := len(old.calls)
	c.Pass(t.Context(), []Runner{old, cur})
	if len(old.calls) != before || len(c.Moves.Unfinished()) != 1 || c.Moves.Epoch("s") != 0 {
		t.Fatal("a fresh release displaced pending recovery")
	}
	cur.refuse = false
	cur.conn.Born = cur.conn.Born.Add(time.Hour)
	c.Pass(t.Context(), []Runner{old, cur})
	if len(old.calls) != before || len(c.Moves.Unfinished()) != 0 || c.Moves.Epoch("s") != 1 {
		t.Fatal("did not finish exactly once")
	}
}

func TestUnlistableAdoptionWaitsForDiscoveryOrGeneration(t *testing.T) {
	t.Parallel()
	for _, wake := range []string{"inventory", "generation", "explicit"} {
		t.Run(wake, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				old := &fakeRunner{conn: Conn{Serial: 1, Born: time.Now(), Kind: "codex", Drain: Draining}, sessions: map[string]bool{"s": false}, refuse: true}
				cur := &fakeRunner{conn: Conn{Serial: 2, Born: time.Now().Add(time.Hour), Kind: "codex"}, sessions: map[string]bool{}, adoptErr: errors.New("codex: adopt s: not a session to list")}
				logs := 0
				c := &Coordinator{Moves: Open(""), Logf: func(string, ...any) { logs++ }}
				cutMove(t, c.Moves, old, "s")
				pass := func() { c.Pass(t.Context(), []Runner{old, cur}) }
				pass()
				cur.adoptErr = nil
				for range 5 {
					time.Sleep(time.Hour)
					pass()
				}
				if len(cur.calls) != 1 || logs != 1 || len(c.Moves.Unfinished()) != 1 || c.Moves.Busy() {
					t.Fatalf("adoptions=%d logs=%d pending=%d", len(cur.calls), logs, len(c.Moves.Unfinished()))
				}
				switch wake {
				case "inventory":
					cur.sessions["s"] = false
				case "generation":
					cur.conn.Born = cur.conn.Born.Add(time.Hour)
				case "explicit":
					if err := c.Move(t.Context(), old, cur, "s"); err != nil {
						t.Fatal(err)
					}
				}
				pass()
				if len(cur.calls) != 2 || c.Moves.Epoch("s") != 1 || len(c.Moves.Unfinished()) != 0 {
					t.Fatalf("adoptions=%d epoch=%d", len(cur.calls), c.Moves.Epoch("s"))
				}
			})
		})
	}
}

func TestAdoptionWaitSurvivesReconnectAndRequiresNewEvidence(t *testing.T) {
	t.Parallel()
	for _, manual := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "epochs.json")
		old := &fakeRunner{conn: Conn{Kind: "claude", Serial: 1, Born: time.Unix(1, 0), Drain: Draining}, sessions: map[string]bool{"s": false}, refuse: true}
		cur := &fakeRunner{conn: Conn{Kind: "claude", Serial: 2, Born: time.Unix(2, 0)}, sessions: map[string]bool{"s": false}, adoptErr: errors.New("claude: adopt s: not a session to list")}
		if manual {
			cur.adoptErr = errors.New("claude: adopt s: the record is another's")
		}
		c := &Coordinator{Moves: Open(path)}
		cutMove(t, c.Moves, old, "s")
		pass := func() { c.Pass(t.Context(), []Runner{old, cur}) }
		pass()
		cur.conn.Serial++
		c = &Coordinator{Moves: Open(path)}
		pass()
		if len(cur.calls) != 1 || len(c.Moves.Unfinished()) != 1 {
			t.Fatal("replayed a failed adoption on reconnect")
		}
		delete(cur.sessions, "s")
		pass()
		old.sessions["s"] = false
		cur.adoptErr = nil
		pass()
		if manual {
			cur.conn.Born = cur.conn.Born.Add(time.Hour)
			pass()
			if len(cur.calls) != 1 {
				t.Fatal("automatically retried a mismatched record")
			}
			if err := c.Move(t.Context(), old, cur, "s"); err != nil {
				t.Fatal(err)
			}
		}
		if len(cur.calls) != 2 || Open(path).Epoch("s") != 1 || len(c.Moves.Unfinished()) != 0 {
			t.Fatalf("manual=%v calls=%d epoch=%d", manual, len(cur.calls), c.Moves.Epoch("s"))
		}
	}
}

// A session the current runner has at work already, begun there by a message that came before the move, has moved: its
// refusal to adopt the older record ends the move. It is not offered again every half minute for as long as that runner
// keeps the session, and the older runner is left holding nothing.
func TestASessionAtWorkOnTheCurrentRunnerHasMoved(t *testing.T) {
	t.Parallel()
	busy := &rpc.Error{Code: "agent_busy", Message: "the session is at work"}
	synctest.Test(t, func(t *testing.T) {
		old := &fakeRunner{conn: Conn{Serial: 1, Kind: "agy", Outdated: true}, sessions: map[string]bool{"main": false}}
		cur := &fakeRunner{conn: Conn{Serial: 2, Kind: "agy"}, sessions: map[string]bool{"main": true}, adoptErr: busy}
		var moved []string
		c := &Coordinator{Moves: Open(""), OnMoved: func(id string, from, to Runner) {
			if from == old && to == cur {
				moved = append(moved, id)
			}
		}}
		for range 600 {
			c.Pass(t.Context(), []Runner{old, cur})
			time.Sleep(time.Second)
		}
		if want := []string{"runtime.drain ", "runtime.prepare_release main", "runtime.seal main", "runtime.release main"}; !slices.Equal(old.calls, want) {
			t.Fatalf("the older runner was asked %d times in ten minutes: %v, want %v", len(old.calls), old.calls, want)
		}
		if !slices.Equal(moved, []string{"main"}) || c.Moves.Epoch("main") != 1 || len(c.Moves.Unfinished()) != 0 {
			t.Fatalf("moved %v, epoch %d, unfinished %v", moved, c.Moves.Epoch("main"), c.Moves.Unfinished())
		}
	})
	// A runner that is busy with something else of that name, and does not answer for the session, has not taken it.
	old := &fakeRunner{conn: Conn{Serial: 1, Kind: "agy", Outdated: true, Drain: Draining}, sessions: map[string]bool{"s": false}}
	cur := &fakeRunner{conn: Conn{Serial: 2, Kind: "agy"}, sessions: map[string]bool{}, adoptErr: busy}
	c := &Coordinator{Moves: Open("")}
	if err := c.Move(t.Context(), old, cur, "s"); err == nil || !old.Owns("s") {
		t.Fatalf("the session was let go to a runner that does not have it: %v", err)
	}
}

// A host about to be replaced moves no session of its own accord: its exec waits for the move under way, and hundreds of
// quiet sessions follow each other for minutes. It ends the pass at the move it is at, still tells the older runner to
// drain, and still moves the session a message is for. The next host does the rest, a move that was cut included.
func TestAHostAboutToBeReplacedStartsNoMove(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "epochs.json")
	old := &fakeRunner{conn: Conn{Serial: 1, Born: time.Unix(1, 0), Kind: "agy", Outdated: true}, sessions: map[string]bool{}}
	for i := range 30 {
		old.sessions[fmt.Sprintf("s%03d", i)] = false
	}
	cur := &fakeRunner{conn: Conn{Serial: 2, Born: time.Unix(2, 0), Kind: "agy"}, sessions: map[string]bool{}}
	runners := []Runner{old, cur}
	staged, moved := false, 0
	c := &Coordinator{Moves: Open(path), Leaving: func() bool { return staged }, OnMoved: func(string, Runner, Runner) {
		moved++
		staged = staged || moved == 3 // the next build is there while the pass runs
	}}
	c.Pass(t.Context(), runners)
	c.Pass(t.Context(), runners)
	if moved != 3 || c.Moves.Busy() || len(old.sessions) != 27 {
		t.Fatalf("%d sessions moved, %d left, on the way %v; want 3 and none", moved, len(old.sessions), c.Moves.Busy())
	}
	if err := c.Move(t.Context(), old, cur, "s029"); err != nil || !cur.Owns("s029") {
		t.Fatalf("a message did not move its session: %v", err)
	}
	cutMove(t, c.Moves, old, "s028")
	c.Pass(t.Context(), runners)
	if len(c.Moves.Unfinished()) != 1 {
		t.Fatal("a host about to go finished a cut move")
	}

	// Another kind's older runner says hello meanwhile: it is told to drain, so that new sessions start on the new build.
	other := &fakeRunner{conn: Conn{Serial: 3, Born: time.Unix(1, 0), Kind: "codex", Outdated: true}, sessions: map[string]bool{"t": false}}
	newer := &fakeRunner{conn: Conn{Serial: 4, Born: time.Unix(2, 0), Kind: "codex"}, sessions: map[string]bool{}}
	c.Pass(t.Context(), []Runner{other, newer})
	if other.Conn().Drain != Draining || len(other.sessions) != 1 {
		t.Fatalf("draining %v, sessions %v", other.Conn().Drain == Draining, other.sessions)
	}

	next := &Coordinator{Moves: Open(path)}
	next.Pass(t.Context(), runners)
	if len(old.sessions) != 0 || len(cur.sessions) != 30 || len(next.Moves.Unfinished()) != 0 {
		t.Fatalf("the next host left %d of 30, %d cut", len(old.sessions), len(next.Moves.Unfinished()))
	}
}

type offlineFakeRunner struct {
	*fakeRunner
	offline     bool
	releaseBusy bool
}

func (r *offlineFakeRunner) AllOffline() bool { return r.offline }

func (r *offlineFakeRunner) Call(ctx context.Context, method string, params, out any) error {
	if r.releaseBusy && method == "runtime.prepare_release" {
		return &rpc.Error{Code: codeBusy, Message: "the session is at work"}
	}
	return r.fakeRunner.Call(ctx, method, params, out)
}

// An older draining runner whose sessions are all offline (zero live processes) yet refuses runtime.release is retired
// after WedgedOfflineAfter so its process does not linger forever; a runner with any live session is never retired.
func TestWedgedOfflineDrainingRunnerIsRetiredWithoutTouchingLiveRunners(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	wedged := &offlineFakeRunner{
		fakeRunner:  &fakeRunner{conn: Conn{Serial: 1, Born: time.Unix(1, 0), Kind: "claude", Outdated: true}, sessions: map[string]bool{"stuck": false}},
		offline:     true,
		releaseBusy: true,
	}
	live := &offlineFakeRunner{
		fakeRunner: &fakeRunner{conn: Conn{Serial: 2, Born: time.Unix(2, 0), Kind: "claude", Outdated: true}, sessions: map[string]bool{"busy": true}},
		offline:    false,
	}
	cur := &offlineFakeRunner{
		fakeRunner: &fakeRunner{conn: Conn{Serial: 3, Born: time.Unix(3, 0), Kind: "claude"}, sessions: map[string]bool{}},
		offline:    false,
	}
	var retired []int
	c := &Coordinator{
		Moves:       Open(""),
		Clock:       func() time.Time { return now },
		RetireEmpty: func(r Runner) { retired = append(retired, r.Conn().Serial) },
	}
	runners := []Runner{wedged, live, cur}
	c.Pass(t.Context(), runners) // drains wedged & live, hits agent_busy on wedged, starts wedged clock
	if wedged.Conn().Drain != Draining || len(retired) != 0 {
		t.Fatalf("after first pass: draining=%v retired=%v", wedged.Conn().Drain == Draining, retired)
	}
	now = now.Add(WedgedOfflineAfter - time.Second)
	c.Pass(t.Context(), runners)
	if len(retired) != 0 {
		t.Fatalf("retired before WedgedOfflineAfter: %v", retired)
	}
	now = now.Add(time.Second)
	c.Pass(t.Context(), runners)
	if !slices.Equal(retired, []int{1}) {
		t.Fatalf("retired = %v, want [1] only (never live runner 2)", retired)
	}
}

func TestRetiredKindDrainsWithoutASuccessor(t *testing.T) {
	t.Parallel()
	now := time.Unix(100, 0)
	old := &offlineFakeRunner{fakeRunner: &fakeRunner{
		conn: Conn{Serial: 1, Born: now, Kind: "retired", Outdated: true}, sessions: map[string]bool{"s": true},
	}}
	var retired int
	c := &Coordinator{Moves: Open(""), Clock: func() time.Time { return now }, RetireEmpty: func(Runner) { retired++ }}
	pass := func() { c.Pass(t.Context(), []Runner{old}) }
	pass()
	now = now.Add(WedgedOfflineAfter)
	pass()
	if old.Conn().Drain != Draining || retired != 0 || len(old.calls) != 1 {
		t.Fatalf("live retired kind: calls %v, retirements %d", old.calls, retired)
	}
	old.offline = true
	pass()
	now = now.Add(WedgedOfflineAfter)
	pass()
	if retired != 1 || len(old.calls) != 1 {
		t.Fatalf("offline retired kind: calls %v, retirements %d", old.calls, retired)
	}
}

func TestBusyReleaseStopsRetryingUntilTheNextQuietBoundary(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		old := &offlineFakeRunner{fakeRunner: &fakeRunner{
			conn: Conn{Serial: 1, Born: time.Now(), Kind: "agy", Drain: Draining}, sessions: map[string]bool{"s": false},
		}, releaseBusy: true}
		cur := &fakeRunner{conn: Conn{Serial: 2, Born: time.Now().Add(time.Hour), Kind: "agy"}, sessions: map[string]bool{}}
		var logs []string
		c := &Coordinator{Moves: Open(""), Logf: func(f string, args ...any) { logs = append(logs, fmt.Sprintf(f, args...)) }}
		pass := func() { c.Pass(t.Context(), []Runner{old, cur}) }
		for range moveAttempts + 3 {
			pass()
			time.Sleep(time.Minute)
		}
		if len(logs) != moveAttempts+1 || len(cur.sessions) != 0 {
			t.Fatalf("after repeated busy releases: calls %v, logs %v, new sessions %v", old.calls, logs, cur.sessions)
		}
		old.sessions["s"] = true
		pass()
		old.sessions["s"], old.releaseBusy = false, false
		pass()
		if !cur.Owns("s") || old.Owns("s") {
			t.Fatalf("new quiet boundary: old %v, current %v", old.sessions, cur.sessions)
		}
	})
}

type lostDrainReply struct {
	*fakeRunner
	draining bool
}

func (r *lostDrainReply) Call(ctx context.Context, method string, params, out any) error {
	if method == "runtime.drain" {
		r.draining = params.(map[string]bool)["draining"]
		if r.draining {
			return context.DeadlineExceeded
		}
	}
	return r.fakeRunner.Call(ctx, method, params, out)
}

func TestLostDrainReplyRequiresConfirmationAfterRollback(t *testing.T) {
	t.Parallel()
	old := &lostDrainReply{fakeRunner: &fakeRunner{conn: Conn{Kind: "codex", Serial: 1, Outdated: true}}}
	next := &fakeRunner{conn: Conn{Kind: "codex", Serial: 2}}
	c := &Coordinator{Moves: Open("")}
	c.Pass(t.Context(), []Runner{old, next})
	if !old.draining || old.Conn().Drain != Unconfirmed {
		t.Fatal("a lost reply cannot confirm the runner's role")
	}
	c.Pass(t.Context(), []Runner{old})
	if old.draining || old.Conn().Drain != Serving {
		t.Fatal("the surviving runner still refuses starts")
	}
}

type preparingTarget struct {
	*fakeRunner
	beforeCommit func()
}

func (r preparingTarget) Call(ctx context.Context, method string, params, out any) error {
	err := r.fakeRunner.Call(ctx, method, params, out)
	if method == "runtime.prepare_adopt" {
		r.beforeCommit()
	}
	return err
}

func TestRollbackCannotOvertakeExplicitTransfer(t *testing.T) {
	t.Parallel()
	source, target := fixtureRunner("codex", 1, true), fixtureRunner("codex", 2, false)
	source.sessions["s"] = false
	c := &Coordinator{Moves: Open("")}
	rollback := func() {
		target.conn.Outdated = true
		c.Pass(t.Context(), []Runner{source, target})
		if source.Conn().Drain != Draining || target.Conn().Drain != Serving {
			t.Fatal("role changed during a transfer")
		}
	}
	if err := c.Move(t.Context(), source, preparingTarget{target, rollback}, "s"); err != nil {
		t.Fatal(err)
	}
	c.Pass(t.Context(), []Runner{source, target})
	if !source.Owns("s") || target.Owns("s") || c.Moves.Epoch("s") != 2 {
		t.Fatal("rollback failed after the move finished")
	}
}

func TestExhaustedTransferHoldsOnlyItsOwnSession(t *testing.T) {
	t.Parallel()
	a, b := fixtureRunner("codex", 1, true), fixtureRunner("codex", 2, false)
	b.conn.Outdated = true
	a.sessions["s"] = false
	m := Open("")
	pair := handoff{Kind: "codex", From: registration(a.Conn()), To: registration(b.Conn())}
	p := &Pending{Kind: pair.Kind, From: pair.From, To: pair.To, Epoch: 1, Record: json.RawMessage(`{"session":"s"}`)}
	if err := m.storeLive("s", p, true); err != nil {
		t.Fatal(err)
	}
	c := &Coordinator{Moves: m, retries: map[retryKey]retry{{id: "s", from: pair.From}: {epoch: 1, pair: pair, tries: moveAttempts}}}
	runners := []Runner{a, b}
	for range 3 {
		c.Pass(t.Context(), runners)
		if !m.Parked("s") || a.Conn().Drain != Serving || b.Conn().Drain != Draining {
			t.Fatal("parked session prevented rollback")
		}
	}
	if err := c.Resume(t.Context(), "s", runners); err != nil || m.Parked("s") {
		t.Fatal("explicit recovery unavailable", err)
	}
}

// legacyEpochRunner models a pre-ownership_epoch runner: it supports runtime.drain, runtime.release (returning
// the session record and deleting the session when quiet, or agent_busy when working), and runtime.adopt, while
// refusing ownership_epoch RPCs (runtime.prepare_release, runtime.seal, runtime.prepare_adopt) as unsupported.
type legacyEpochRunner struct {
	*fakeRunner
	// A native blocker (for example an unfinished setup phase) can be
	// invisible to the host's quiet inventory.
	busyRelease map[string]bool
}

func (r *legacyEpochRunner) SupportsOwnershipEpoch() bool { return false }

func (r *legacyEpochRunner) Call(ctx context.Context, method string, params, out any) error {
	switch method {
	case "runtime.prepare_release", "runtime.seal", "runtime.prepare_adopt", "runtime.ownership", "runtime.writer":
		return &rpc.Error{Code: "unsupported", Message: method + ": runner does not support ownership_epoch"}
	case "runtime.release":
		r.mu.Lock()
		defer r.mu.Unlock()
		raw, _ := json.Marshal(params)
		var p struct {
			ID    string `json:"session_id"`
			Epoch int64  `json:"epoch"`
		}
		_ = json.Unmarshal(raw, &p)
		r.calls = append(r.calls, method+" "+p.ID)
		busy, ok := r.sessions[p.ID]
		if !ok {
			return &rpc.Error{Code: "not_found", Message: "not found"}
		}
		if busy || r.busyRelease[p.ID] {
			return &rpc.Error{Code: codeBusy, Message: "the session is at work"}
		}
		delete(r.sessions, p.ID)
		if out == nil {
			return nil
		}
		answer, _ := json.Marshal(map[string]any{"session_id": p.ID, "epoch": p.Epoch, "record": map[string]string{"session": p.ID}})
		return json.Unmarshal(answer, out)
	}
	return r.fakeRunner.Call(ctx, method, params, out)
}

type legacyInventory struct {
	*legacyEpochRunner
	probes int
}

func (r *legacyInventory) OfflineSessions(context.Context) []string {
	r.probes++
	return nil
}

func TestLegacyReleaseWaitFollowsTheSourceAcrossUpgrades(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		old := &legacyInventory{legacyEpochRunner: &legacyEpochRunner{
			fakeRunner: fixtureRunner("agy", 1, true), busyRelease: map[string]bool{"prepared": true},
		}}
		old.sessions["prepared"], old.sessions["working"], old.sessions["ready"] = false, true, false
		var pauses int
		var cur *fakeRunner
		var c *Coordinator
		for round := range 44 {
			old.conn.Serial = 100 + round
			cur = fixtureRunner("agy", round+2, false)
			c = &Coordinator{Moves: OpenRegistry(dir), Logf: func(f string, args ...any) {
				if strings.Contains(f, "automatic handoff paused") {
					pauses++
				}
			}}
			for range moveAttempts + 1 {
				c.Pass(t.Context(), []Runner{old, cur})
				time.Sleep(time.Minute)
			}
			if (round == 0 && !cur.Owns("ready")) || cur.Conn().Drain != Serving || !old.Owns("working") || !old.Owns("prepared") ||
				c.Moves.Moving("prepared") || c.Moves.Owner("prepared") != 0 || c.Moves.Busy() {
				t.Fatalf("round %d: source=%v target=%v transfers=%v", round, old.sessions, cur.sessions, c.Moves.Unfinished())
			}
			c.Active(cur.Conn().Born, "prepared") // another runner's inventory cannot reopen the source
		}
		var releases int
		for _, call := range old.calls {
			switch call {
			case "runtime.release prepared":
				releases++
			case "runtime.release working":
				t.Fatal("attempted to release an active turn")
			}
		}
		t.Logf("44 hosts: %d source refusals, %d pauses, %d offline probes", releases, pauses, old.probes)
		if releases != moveAttempts || pauses != 1 || old.probes != moveAttempts {
			t.Errorf("unchanged source got %d release attempts, %d pauses and %d probes, want one budget", releases, pauses, old.probes)
		}

		// The legacy runner still accepts input. A real turn, then a quiet
		// inventory, lets the next host finish the move.
		_, done, err := c.Admit(t.Context(), "prepared", old)
		if err != nil {
			t.Fatal(err)
		}
		done()
		old.sessions["prepared"] = true
		c.Active(old.Conn().Born, "prepared")
		c.Pass(t.Context(), []Runner{old, cur})
		old.sessions["prepared"], old.busyRelease["prepared"] = false, false
		next := &Coordinator{Moves: OpenRegistry(dir)}
		next.Pass(t.Context(), []Runner{old, cur})
		if !cur.Owns("prepared") || old.Owns("prepared") || next.Moves.Epoch("prepared") != 1 || !old.Owns("working") {
			t.Fatalf("quiet boundary lost: source=%v target=%v epoch=%d", old.sessions, cur.sessions, next.Moves.Epoch("prepared"))
		}
	})
}

type busySnapshot struct{ *batchFixture }

func (b busySnapshot) SnapshotOffline(_ context.Context, entries []OfflineMove) ([]OfflineMove, error) {
	entries[0].Err = &rpc.Error{Code: codeBusy}
	return entries, nil
}

func TestLegacyReleaseWaitOnlyDefersUnchangedSourceWork(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		old := &legacyEpochRunner{fakeRunner: fixtureRunner("agy", 1, true), busyRelease: map[string]bool{"input": true, "offline": true, "replace": true}}
		cur := fixtureRunner("agy", 2, false)
		c := &Coordinator{Moves: OpenRegistry(dir)}
		for id := range old.busyRelease {
			old.sessions[id] = false
		}
		old.sessions["call"] = false
		_, done, err := c.Admit(t.Context(), "call", old)
		if err != nil {
			t.Fatal(err)
		}
		for range moveAttempts {
			c.Pass(t.Context(), []Runner{old, cur})
			time.Sleep(time.Minute)
		}
		done()
		clear(old.busyRelease)
		old.offline["offline"] = true
		next := &Coordinator{Moves: OpenRegistry(dir)}
		next.Pass(t.Context(), []Runner{old, cur})
		if !cur.Owns("call") || !cur.Owns("offline") || !old.Owns("input") || !old.Owns("replace") {
			t.Fatalf("host call, offline transition or source wait misclassified: source=%v target=%v", old.sessions, cur.sessions)
		}
		if err := next.Move(t.Context(), old, cur, "input"); err != nil || !cur.Owns("input") {
			t.Fatalf("explicit input could not move: %v", err)
		}
		old.conn.Born = old.conn.Born.Add(time.Second / 2)
		next.Pass(t.Context(), []Runner{old, cur})
		if !cur.Owns("replace") {
			t.Fatal("replacement source inherited a busy refusal")
		}

		// A target's busy snapshot says nothing about the source.
		old.sessions["snapshot"] = false
		target := busySnapshot{&batchFixture{fakeRunner: cur}}
		for range moveAttempts {
			next.Pass(t.Context(), []Runner{old, target})
			time.Sleep(time.Minute)
		}
		fresh := fixtureRunner("agy", 3, false)
		next.Pass(t.Context(), []Runner{old, fresh})
		if !fresh.Owns("snapshot") {
			t.Fatal("target refusal parked the source")
		}
	})
}

func TestPreEpochDrainingRunnerMovesQuietSessionsAndKeepsActiveTurns(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "epochs.json")
	legacy := &legacyEpochRunner{fakeRunner: &fakeRunner{
		conn:     Conn{Serial: 1, Born: time.Unix(1, 0), Kind: "codex", Outdated: true},
		sessions: map[string]bool{"idle": false, "busy": true, "history": false},
		offline:  map[string]bool{"history": true},
	}}
	modern := fixtureRunner("codex", 2, false)
	var logs []string
	var movedIDs []string
	c := &Coordinator{
		Moves:   Open(path),
		Logf:    func(f string, args ...any) { logs = append(logs, fmt.Sprintf(f, args...)) },
		OnMoved: func(id string, _, _ Runner) { movedIDs = append(movedIDs, id) },
	}
	c.Pass(t.Context(), []Runner{legacy, modern})
	if legacy.Conn().Drain != Draining || modern.Conn().Drain != Serving {
		t.Fatalf("roles: legacy=%v modern=%v", legacy.Conn().Drain, modern.Conn().Drain)
	}
	if !modern.Owns("idle") || !modern.Owns("history") || legacy.Owns("idle") || legacy.Owns("history") {
		t.Fatalf("quiet sessions did not move: legacy=%v modern=%v", legacy.sessions, modern.sessions)
	}
	if !legacy.Owns("busy") || modern.Owns("busy") {
		t.Fatalf("active turn was disturbed: legacy=%v modern=%v", legacy.sessions, modern.sessions)
	}
	if c.Moves.Epoch("idle") != 1 || c.Moves.Epoch("history") != 1 || len(c.Moves.Unfinished()) != 0 {
		t.Fatalf("epochs idle=%d history=%d unfinished=%d", c.Moves.Epoch("idle"), c.Moves.Epoch("history"), len(c.Moves.Unfinished()))
	}
	for _, call := range legacy.calls {
		if strings.HasPrefix(call, "runtime.prepare_release") {
			t.Fatalf("unexpected ownership_epoch call on pre-epoch runner: %v", legacy.calls)
		}
	}
	for _, line := range logs {
		if strings.Contains(line, "move ") || strings.Contains(line, "paused after") {
			t.Fatalf("unexpected handoff error log: %q", line)
		}
	}
	if !slices.Contains(movedIDs, "idle") || !slices.Contains(movedIDs, "history") {
		t.Fatalf("OnMoved missing moved sessions: %v", movedIDs)
	}

	// Once the active turn finishes, the next pass moves it cleanly and legacy drains to zero.
	legacy.sessions["busy"] = false
	c.Pass(t.Context(), []Runner{legacy, modern})
	if len(legacy.sessions) != 0 || len(modern.sessions) != 3 || c.Moves.Epoch("busy") != 1 {
		t.Fatalf("after busy finishes: legacy=%v modern=%v epoch=%d", legacy.sessions, modern.sessions, c.Moves.Epoch("busy"))
	}

	// Subsequent upgrade from modern -> next uses the full 5-step ownership_epoch transfer.
	modern.conn.Outdated = true
	next := fixtureRunner("codex", 3, false)
	c.Pass(t.Context(), []Runner{modern, next})
	if len(modern.sessions) != 0 || len(next.sessions) != 3 || c.Moves.Epoch("idle") != 2 {
		t.Fatalf("next modern generation: modern=%v next=%v epoch=%d", modern.sessions, next.sessions, c.Moves.Epoch("idle"))
	}
	if !slices.Contains(modern.calls, "runtime.prepare_release idle") || !slices.Contains(modern.calls, "runtime.seal idle") {
		t.Fatalf("modern -> next did not use ownership_epoch transfer: %v", modern.calls)
	}
}

type legacyAdoptTarget struct {
	*fakeRunner
	loseAdoptReply bool
	writerBusy     bool
}

func (r *legacyAdoptTarget) Call(ctx context.Context, method string, params, out any) error {
	if method == "runtime.adopt" && r.loseAdoptReply {
		// Apply adoption then simulate a lost RPC reply.
		_ = r.fakeRunner.Call(ctx, method, params, out)
		r.loseAdoptReply = false
		return context.DeadlineExceeded
	}
	if method == "runtime.adopt" && r.writerBusy {
		return &rpc.Error{Code: codeBusy, Message: "the session is at work"}
	}
	if method == "runtime.writer" && r.writerBusy {
		raw, _ := json.Marshal(params)
		var p struct {
			ID    string `json:"session_id"`
			Epoch int64  `json:"epoch"`
		}
		_ = json.Unmarshal(raw, &p)
		if out != nil {
			b, _ := json.Marshal(map[string]any{"session_id": p.ID, "epoch": p.Epoch})
			return json.Unmarshal(b, out)
		}
		return nil
	}
	if method == "runtime.ownership" {
		r.mu.Lock()
		raw, _ := json.Marshal(params)
		var p struct {
			ID    string `json:"session_id"`
			Epoch int64  `json:"epoch"`
		}
		_ = json.Unmarshal(raw, &p)
		_, ok := r.sessions[p.ID]
		r.mu.Unlock()
		if !ok {
			return &rpc.Error{Code: "stale_epoch"}
		}
		if out != nil {
			b, _ := json.Marshal(map[string]any{"session_id": p.ID, "epoch": p.Epoch})
			return json.Unmarshal(b, out)
		}
		return nil
	}
	return r.fakeRunner.Call(ctx, method, params, out)
}

func TestPreEpochLegacyMoveEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("lost adopt reply reconciles via runtime.ownership", func(t *testing.T) {
		legacy := &legacyEpochRunner{fakeRunner: &fakeRunner{
			conn:     Conn{Serial: 1, Born: time.Unix(1, 0), Kind: "agy", Outdated: true},
			sessions: map[string]bool{"s": false},
		}}
		target := &legacyAdoptTarget{fakeRunner: fixtureRunner("agy", 2, false), loseAdoptReply: true}
		c := &Coordinator{Moves: Open(filepath.Join(t.TempDir(), "epochs.json"))}
		c.Pass(t.Context(), []Runner{legacy, target})
		if legacy.Owns("s") || !target.Owns("s") || c.Moves.Epoch("s") != 1 || len(c.Moves.Unfinished()) != 0 {
			t.Fatalf("lost adopt reply: legacy=%v target=%v epoch=%d unfinished=%d", legacy.sessions, target.sessions, c.Moves.Epoch("s"), len(c.Moves.Unfinished()))
		}
	})

	t.Run("stale copy on pre-epoch runner retires without overwriting committed target", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "epochs.json")
		legacy := &legacyEpochRunner{fakeRunner: &fakeRunner{
			conn:     Conn{Serial: 1, Born: time.Unix(1, 0), Kind: "codex", Outdated: true},
			sessions: map[string]bool{"s": false},
		}}
		target := fixtureRunner("codex", 2, false)
		target.sessions["s"] = true
		m := Open(path)
		if err := m.storeLive("s", &Pending{Kind: "codex", From: registration(legacy.Conn()), To: registration(target.Conn()), Epoch: 3, Record: json.RawMessage(`{}`)}, true); err != nil {
			t.Fatal(err)
		}
		if err := m.storeLive("s", nil, false); err != nil {
			t.Fatal(err)
		}
		legacy.SetDrain(Draining)
		target.SetDrain(Serving)
		c := &Coordinator{Moves: m}
		if err := c.Move(t.Context(), staleCopyRunner{legacyEpochRunner: legacy, owned: false}, target, "s"); err != nil {
			t.Fatalf("stale copy move: %v", err)
		}
		if len(legacy.sessions) != 0 || target.adoptions() != 0 || m.Epoch("s") != 3 {
			t.Fatalf("stale copy: legacy=%v target_adopts=%d epoch=%d", legacy.sessions, target.adoptions(), m.Epoch("s"))
		}
	})

	t.Run("target already serving session reconciles via runtime.writer", func(t *testing.T) {
		legacy := &legacyEpochRunner{fakeRunner: &fakeRunner{
			conn:     Conn{Serial: 1, Born: time.Unix(1, 0), Kind: "codex", Outdated: true},
			sessions: map[string]bool{"s": false},
		}}
		target := &legacyAdoptTarget{fakeRunner: fixtureRunner("codex", 2, false), writerBusy: true}
		target.sessions["s"] = true
		c := &Coordinator{Moves: Open(filepath.Join(t.TempDir(), "epochs.json"))}
		c.Pass(t.Context(), []Runner{legacy, target})
		if len(legacy.sessions) != 0 || !target.Owns("s") || len(c.Moves.Unfinished()) != 0 || c.Moves.Owner("s") != registration(target.Conn()) {
			t.Fatalf("retained writer: legacy=%v target=%v unfinished=%d owner=%d", legacy.sessions, target.sessions, len(c.Moves.Unfinished()), c.Moves.Owner("s"))
		}
	})

	t.Run("pre-epoch target skips live moves cleanly without retry storm and reports non-blank error on explicit Move", func(t *testing.T) {
		source := fixtureRunner("codex", 1, true)
		source.sessions["s"] = false
		oldTarget := &legacyEpochRunner{fakeRunner: fixtureRunner("codex", 2, false)}
		var logs []string
		c := &Coordinator{Moves: Open(""), Logf: func(f string, args ...any) { logs = append(logs, fmt.Sprintf(f, args...)) }}
		for range moveAttempts + 2 {
			c.Pass(t.Context(), []Runner{source, oldTarget})
		}
		if !source.Owns("s") || oldTarget.Owns("s") {
			t.Fatalf("pre-epoch target unexpectedly moved session: source=%v target=%v", source.sessions, oldTarget.sessions)
		}
		for _, line := range logs {
			if strings.Contains(line, "move ") || strings.Contains(line, "paused after") {
				t.Fatalf("retry storm against pre-epoch target: %q", line)
			}
		}
		err := c.Move(t.Context(), source, oldTarget, "s")
		var coded *rpc.Error
		if !errors.As(err, &coded) || coded.Code != "unsupported" || strings.TrimSpace(err.Error()) == "" {
			t.Fatalf("explicit Move to pre-epoch target = %v (coded=%+v), want non-blank unsupported error", err, coded)
		}
	})
}

type staleCopyRunner struct {
	*legacyEpochRunner
	owned bool
}

func (r staleCopyRunner) Owns(string) bool { return r.owned }

func TestPreEpochP1Hardening(t *testing.T) {
	t.Parallel()

	t.Run("P1_1 journal save failure after legacy release returns record to predecessor", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "epochs.json")
		legacy := &legacyEpochRunner{fakeRunner: &fakeRunner{
			conn:     Conn{Serial: 1, Born: time.Unix(1, 0), Kind: "codex", Outdated: true},
			sessions: map[string]bool{"s": false},
		}}
		target := fixtureRunner("codex", 2, false)
		m := Open(path)
		m.write = func(string, []byte, os.FileMode) error { return errors.New("disk full") }
		c := &Coordinator{Moves: m}
		legacy.SetDrain(Draining)
		target.SetDrain(Serving)
		err := c.Move(t.Context(), legacy, target, "s")
		if err == nil || !strings.Contains(err.Error(), "disk full") {
			t.Fatalf("err = %v, want disk full", err)
		}
		// Takeback runtime.adopt restored the session on legacy instead of silently stranding it.
		if !legacy.Owns("s") || target.Owns("s") || len(m.Unfinished()) != 0 {
			t.Fatalf("after journal failure: legacy=%v target=%v unfinished=%d", legacy.sessions, target.sessions, len(m.Unfinished()))
		}
	})

	t.Run("P1_2 Admit and legacy release mutually fence concurrent host RPCs", func(t *testing.T) {
		legacy := &legacyEpochRunner{fakeRunner: &fakeRunner{
			conn:     Conn{Serial: 1, Born: time.Unix(1, 0), Kind: "claude", Outdated: true, Drain: Draining},
			sessions: map[string]bool{"s": false},
		}}
		target := fixtureRunner("claude", 2, false)
		target.SetDrain(Serving)
		c := &Coordinator{Moves: Open("")}

		// Case A: in-flight legacy Admit blocks legacy release without calling runtime.release.
		_, done, err := c.Admit(t.Context(), "s", legacy)
		if err != nil {
			t.Fatalf("Admit: %v", err)
		}
		var busyErr *rpc.Error
		if err := c.Move(t.Context(), legacy, target, "s"); !errors.As(err, &busyErr) || busyErr.Code != codeBusy {
			t.Fatalf("Move during active legacy Admit = %v, want agent_busy", err)
		}
		if len(legacy.calls) != 0 {
			t.Fatalf("runtime.release called during active legacy Admit: %v", legacy.calls)
		}
		done()

		// Case B: while legacy release is in flight, concurrent Admit returns ErrMoving immediately.
		entered := make(chan struct{})
		proceed := make(chan struct{})
		blocking := &blockingLegacyRunner{legacyEpochRunner: legacy, entered: entered, proceed: proceed}
		moveDone := make(chan error, 1)
		go func() { moveDone <- c.Move(t.Context(), blocking, target, "s") }()
		<-entered
		if _, _, err := c.Admit(t.Context(), "s", legacy); !errors.Is(err, ErrMoving) {
			t.Fatalf("Admit during legacy release = %v, want ErrMoving", err)
		}
		close(proceed)
		if err := <-moveDone; err != nil {
			t.Fatalf("Move after Admit released: %v", err)
		}
		if legacy.Owns("s") || !target.Owns("s") || c.Moves.Epoch("s") != 1 {
			t.Fatalf("post-move: legacy=%v target=%v epoch=%d", legacy.sessions, target.sessions, c.Moves.Epoch("s"))
		}
	})

	t.Run("P1_3 crash recovery fences recorded target, checks capability, and runs OnMoved", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "epochs.json")
		legacy := &legacyEpochRunner{fakeRunner: &fakeRunner{
			conn:     Conn{Serial: 1, Born: time.Unix(1, 0), Kind: "codex", Outdated: true, Drain: Draining},
			sessions: map[string]bool{},
		}}
		target1 := fixtureRunner("codex", 2, true)
		target2 := fixtureRunner("codex", 3, false)
		preEpochTarget := &legacyEpochRunner{fakeRunner: fixtureRunner("codex", 4, false)}
		m := Open(path)
		p := &Pending{
			Kind:         "codex",
			From:         registration(legacy.Conn()),
			To:           registration(target1.Conn()),
			SourceEpoch:  0,
			Record:       json.RawMessage(`{"session":"s"}`),
			LegacySource: true,
		}
		if err := m.storeLive("s", p, false); err != nil {
			t.Fatal(err)
		}

		// Recovery against a pre-epoch target skips cleanly with zero adoptions.
		cPre := &Coordinator{Moves: Open(path)}
		cPre.Pass(t.Context(), []Runner{legacy, preEpochTarget})
		if preEpochTarget.adoptions() != 0 || !cPre.Moves.Parked("s") {
			t.Fatalf("pre-epoch target adopted cut legacy move: adopts=%d parked=%v", preEpochTarget.adoptions(), cPre.Moves.Parked("s"))
		}

		// Recovery against target2 without SourceGone(target1) refuses to replay onto a different target.
		cFenced := &Coordinator{Moves: Open(path)}
		cFenced.Pass(t.Context(), []Runner{legacy, target2})
		if target2.adoptions() != 0 || !cFenced.Moves.Parked("s") {
			t.Fatalf("retarget bypassed SourceGone: adopts=%d parked=%v", target2.adoptions(), cFenced.Moves.Parked("s"))
		}

		// Once SourceGone confirms target1 exited, recovery retargets to target2, commits durably, and calls OnMoved.
		var movedCalled bool
		cGone := &Coordinator{
			Moves:      Open(path),
			SourceGone: func(_ string, reg int64) bool { return reg == registration(target1.Conn()) },
			OnMoved: func(id string, _, to Runner) {
				movedCalled = true
				disk := Open(path)
				if disk.Epoch(id) != 1 || disk.Unfinished()[id] != nil {
					t.Errorf("OnMoved ran before durable commit: epoch=%d unfinished=%v", disk.Epoch(id), disk.Unfinished())
				}
			},
		}
		cGone.Pass(t.Context(), []Runner{legacy, target2})
		if !movedCalled || !target2.Owns("s") || cGone.Moves.Epoch("s") != 1 || len(cGone.Moves.Unfinished()) != 0 {
			t.Fatalf("retarget after SourceGone: moved=%v target2=%v epoch=%d unfinished=%d", movedCalled, target2.sessions, cGone.Moves.Epoch("s"), len(cGone.Moves.Unfinished()))
		}
	})

	t.Run("P1_4 tokenized release never clears another reservation and saveErr propagates", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "epochs.json")
		m := Open(path)
		_, tok1, ok1 := m.beginToken("s", nil)
		if !ok1 {
			t.Fatal("beginToken 1 failed")
		}
		m.releaseToken("s", tok1)
		_, tok2, ok2 := m.beginToken("s", nil)
		if !ok2 {
			t.Fatal("beginToken 2 failed")
		}
		// Calling releaseToken again with stale tok1 must NOT close tok2.
		m.releaseToken("s", tok1)
		if !m.Moving("s") {
			t.Fatal("stale releaseToken cleared a newer reservation")
		}
		m.releaseToken("s", tok2)
		if m.Moving("s") {
			t.Fatal("tok2 not released")
		}

		// Recovery final journal save failure propagates error and does not invoke OnMoved.
		m2 := Open(path)
		p := &Pending{Kind: "codex", From: 1, Record: json.RawMessage(`{"session":"s"}`), LegacySource: true}
		if err := m2.storeLive("s", p, false); err != nil {
			t.Fatal(err)
		}
		m2.write = func(string, []byte, os.FileMode) error { return errors.New("journal write failed") }
		target := fixtureRunner("codex", 2, false)
		target.SetDrain(Serving)
		onMoved := false
		c := &Coordinator{Moves: m2, OnMoved: func(string, Runner, Runner) { onMoved = true }}
		if err := c.recover(t.Context(), "s", p, nil, target); err == nil || !strings.Contains(err.Error(), "journal write failed") {
			t.Fatalf("recover final saveErr = %v, want journal write failed", err)
		}
		if onMoved {
			t.Fatal("OnMoved ran despite final journal commit failure")
		}
	})

	t.Run("P1_5 stale legacy copy uses SnapshotOffline before release and passes Before to AdoptOffline", func(t *testing.T) {
		legacy := &legacyEpochRunner{fakeRunner: &fakeRunner{
			conn:     Conn{Serial: 1, Born: time.Unix(1, 0), Kind: "codex", Outdated: true},
			sessions: map[string]bool{"s": false},
		}}
		target := &freshnessTarget{batchFixture: &batchFixture{fakeRunner: fixtureRunner("codex", 2, false)}, legacy: legacy}
		target.sessions["s"], target.offline["s"] = false, true
		c := &Coordinator{Moves: Open(filepath.Join(t.TempDir(), "epochs.json"))}
		c.Pass(t.Context(), []Runner{legacy, target})
		if legacy.Owns("s") || !target.Owns("s") || target.adopts != 1 || !target.snapshotBeforeRelease || target.gotBefore != "fixture" || c.Moves.Epoch("s") != 1 {
			t.Fatalf("freshness batch adopt: legacy=%v target=%v adopts=%d snapshotBefore=%v gotBefore=%q epoch=%d",
				legacy.sessions, target.sessions, target.adopts, target.snapshotBeforeRelease, target.gotBefore, c.Moves.Epoch("s"))
		}
	})

	t.Run("P1_6 not_found clears stale inventory via OnAbsent and multi-source retries stay bounded", func(t *testing.T) {
		legacy := &legacyEpochRunner{fakeRunner: &fakeRunner{
			conn:     Conn{Serial: 1, Born: time.Unix(1, 0), Kind: "codex", Outdated: true, Drain: Draining},
			sessions: map[string]bool{}, // session missing on runner -> not_found
		}}
		target := fixtureRunner("codex", 2, false)
		target.SetDrain(Serving)
		var dropped []string
		c := &Coordinator{Moves: Open(""), OnAbsent: func(id string, _ Runner) { dropped = append(dropped, id) }}
		if err := c.Move(t.Context(), legacy, target, "ghost"); err != nil || !slices.Equal(dropped, []string{"ghost"}) {
			t.Fatalf("with OnAbsent: err=%v dropped=%v", err, dropped)
		}
		// Without OnAbsent, not_found returns an error so retries remain bounded.
		cNoHook := &Coordinator{Moves: Open("")}
		var nf *rpc.Error
		if err := cNoHook.Move(t.Context(), legacy, target, "ghost"); !errors.As(err, &nf) || nf.Code != "not_found" {
			t.Fatalf("without OnAbsent: err=%v, want not_found", err)
		}

		// Two draining sources failing on the same session ID must not reset each other's retry cap.
		synctest.Test(t, func(t *testing.T) {
			a := &offlineFakeRunner{fakeRunner: &fakeRunner{
				conn: Conn{Serial: 1, Born: time.Unix(1, 0), Kind: "codex", Outdated: true}, sessions: map[string]bool{"dup": false},
			}, releaseBusy: true}
			b := &offlineFakeRunner{fakeRunner: &fakeRunner{
				conn: Conn{Serial: 2, Born: time.Unix(2, 0), Kind: "codex", Outdated: true}, sessions: map[string]bool{"dup": false},
			}, releaseBusy: true}
			cur := fixtureRunner("codex", 3, false)
			var paused int
			c := &Coordinator{
				Moves: Open(""),
				Logf: func(f string, args ...any) {
					if strings.Contains(fmt.Sprintf(f, args...), "automatic handoff paused") {
						paused++
					}
				},
			}
			for range moveAttempts + 4 {
				c.Pass(t.Context(), []Runner{a, b, cur})
				time.Sleep(time.Minute)
			}
			if paused != 2 {
				t.Fatalf("paused = %d, want 2 (once per draining source)", paused)
			}
		})
	})
}

type blockingLegacyRunner struct {
	*legacyEpochRunner
	entered chan struct{}
	proceed chan struct{}
}

func (r *blockingLegacyRunner) Call(ctx context.Context, method string, params, out any) error {
	if method == "runtime.release" {
		close(r.entered)
		<-r.proceed
	}
	return r.legacyEpochRunner.Call(ctx, method, params, out)
}

type freshnessTarget struct {
	*batchFixture
	legacy                *legacyEpochRunner
	snapshotBeforeRelease bool
	gotBefore             string
}

func (f *freshnessTarget) SnapshotOffline(ctx context.Context, entries []OfflineMove) ([]OfflineMove, error) {
	f.legacy.mu.Lock()
	f.snapshotBeforeRelease = !slices.Contains(f.legacy.calls, "runtime.release s")
	f.legacy.mu.Unlock()
	return f.batchFixture.SnapshotOffline(ctx, entries)
}

func (f *freshnessTarget) AdoptOffline(ctx context.Context, entries []OfflineMove) ([]OfflineMove, error) {
	if len(entries) == 1 && entries[0].Before != nil {
		f.gotBefore = *entries[0].Before
	}
	return f.batchFixture.AdoptOffline(ctx, entries)
}

type flakyCapTarget struct {
	*batchFixture
	failCap   bool
	capChecks int
	preserve  bool
}

func (f *flakyCapTarget) CheckOfflineBatch(context.Context) (bool, error) {
	f.capChecks++
	if f.failCap {
		return false, context.DeadlineExceeded
	}
	return true, nil
}

func (f *flakyCapTarget) AdoptOffline(ctx context.Context, entries []OfflineMove) ([]OfflineMove, error) {
	reply, err := f.batchFixture.AdoptOffline(ctx, entries)
	if err == nil && f.preserve {
		for i := range reply {
			reply[i].Preserved = true
		}
	}
	return reply, err
}

type legacyBatchSource struct {
	*batchFixture
}

func (*legacyBatchSource) SupportsOwnershipEpoch() bool { return false }

func TestRound2SurgicalFixes(t *testing.T) {
	t.Parallel()

	t.Run("R2_1 failed capability RPC is never cached as false and aborts before legacy release", func(t *testing.T) {
		legacy := &legacyEpochRunner{fakeRunner: &fakeRunner{
			conn:     Conn{Serial: 1, Born: time.Unix(1, 0), Kind: "codex", Outdated: true, Drain: Draining},
			sessions: map[string]bool{"s": false},
		}}
		target := &flakyCapTarget{batchFixture: &batchFixture{fakeRunner: fixtureRunner("codex", 2, false)}, failCap: true}
		target.SetDrain(Serving)
		c := &Coordinator{Moves: Open(filepath.Join(t.TempDir(), "epochs.json"))}
		batch := newBatchPeers(t.Context())

		// First attempt: capability RPC times out -> abort BEFORE calling runtime.release on legacy.
		if err := c.moveWithBatch(t.Context(), legacy, target, "s", batch); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("first move = %v, want DeadlineExceeded", err)
		}
		if len(legacy.calls) != 0 || !legacy.Owns("s") || target.capChecks != 1 {
			t.Fatalf("after cap failure: legacy_calls=%v owns=%v capChecks=%d", legacy.calls, legacy.Owns("s"), target.capChecks)
		}

		// Recovery on the SAME batch lookup cache: CheckOfflineBatch must be re-queried (never cached false).
		target.failCap = false
		if err := c.moveWithBatch(t.Context(), legacy, target, "s", batch); err != nil {
			t.Fatalf("second move after cap recovery: %v", err)
		}
		if target.capChecks != 2 || target.adopts != 1 || legacy.Owns("s") || !target.Owns("s") {
			t.Fatalf("after recovery: capChecks=%d adopts=%d legacy=%v target=%v", target.capChecks, target.adopts, legacy.sessions, target.sessions)
		}
	})

	t.Run("R2_2 pre-epoch moveOffline skips sessions with an active legacy host call", func(t *testing.T) {
		legacy := &legacyBatchSource{batchFixture: &batchFixture{fakeRunner: fixtureRunner("codex", 1, true)}}
		legacy.sessions["off"], legacy.offline["off"] = false, true
		target := &batchFixture{fakeRunner: fixtureRunner("codex", 2, false)}
		c := &Coordinator{Moves: Open("")}

		_, done, err := c.Admit(t.Context(), "off", legacy)
		if err != nil {
			t.Fatalf("Admit: %v", err)
		}
		c.Pass(t.Context(), []Runner{legacy, target})
		if legacy.releases != 0 || !legacy.Owns("off") || target.Owns("off") {
			t.Fatalf("moveOffline ran during active legacy Admit: releases=%d legacy=%v target=%v", legacy.releases, legacy.sessions, target.sessions)
		}
		done()

		c.Pass(t.Context(), []Runner{legacy, target})
		if legacy.releases != 1 || legacy.Owns("off") || !target.Owns("off") || c.Moves.Epoch("off") != 1 {
			t.Fatalf("after Admit done: releases=%d legacy=%v target=%v epoch=%d", legacy.releases, legacy.sessions, target.sessions, c.Moves.Epoch("off"))
		}
	})

	t.Run("R2_3 preserved newer target record calls OnAbsent without OnMoved overwrite", func(t *testing.T) {
		legacy := &legacyEpochRunner{fakeRunner: &fakeRunner{
			conn:     Conn{Serial: 1, Born: time.Unix(1, 0), Kind: "codex", Outdated: true},
			sessions: map[string]bool{"s": false},
		}}
		target := &flakyCapTarget{batchFixture: &batchFixture{fakeRunner: fixtureRunner("codex", 2, false)}, preserve: true}
		target.sessions["s"], target.offline["s"] = false, true
		var moved, absent int
		c := &Coordinator{
			Moves:    Open(filepath.Join(t.TempDir(), "epochs.json")),
			OnMoved:  func(string, Runner, Runner) { moved++ },
			OnAbsent: func(string, Runner) { absent++ },
		}
		c.Pass(t.Context(), []Runner{legacy, target})
		if moved != 0 || absent != 1 || legacy.Owns("s") || !target.Owns("s") || c.Moves.Epoch("s") != 1 {
			t.Fatalf("preserved target: moved=%d absent=%d legacy=%v target=%v epoch=%d", moved, absent, legacy.sessions, target.sessions, c.Moves.Epoch("s"))
		}
	})

	t.Run("R2_4 persistent ApplyBatch journal save failure is bounded by moveAttempts", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "epochs.json")
			old := &batchFixture{fakeRunner: fixtureRunner("codex", 1, true)}
			target := &batchFixture{fakeRunner: fixtureRunner("codex", 2, false)}
			m := Open(path)
			p := &Pending{Kind: "codex", From: registration(old.Conn()), To: registration(target.Conn()), Offline: true, Record: json.RawMessage(`{"session":"s"}`)}
			if err := m.storeLive("s", p, false); err != nil {
				t.Fatal(err)
			}
			m.write = func(string, []byte, os.FileMode) error { return errors.New("disk full") }
			var paused int
			c := &Coordinator{
				Moves: m,
				Logf: func(f string, args ...any) {
					if strings.Contains(fmt.Sprintf(f, args...), "automatic handoff paused") {
						paused++
					}
				},
			}
			for range moveAttempts + 4 {
				c.Pass(t.Context(), []Runner{old, target})
				time.Sleep(time.Minute)
			}
			if paused != 1 || target.adopts != moveAttempts {
				t.Fatalf("persistent ApplyBatch failure: paused=%d adopts=%d (want 1/%d)", paused, target.adopts, moveAttempts)
			}
		})
	})
}
