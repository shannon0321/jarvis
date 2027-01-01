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
	c := &Coordinator{Moves: m, retries: map[string]retry{"s": {epoch: 1, pair: pair, tries: moveAttempts}}}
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
		if busy {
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
