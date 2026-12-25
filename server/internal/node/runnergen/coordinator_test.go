package runnergen

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
	refuse   bool            // adopt fails
	adoptErr error
	calls    []string
}

func (f *fakeRunner) Conn() Conn {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.conn
}

func (f *fakeRunner) SetDraining(on bool) {
	f.mu.Lock()
	f.conn.Draining = on
	f.mu.Unlock()
}

func (f *fakeRunner) Quiet() (ids []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, busy := range f.sessions {
		if !busy {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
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
	switch method {
	case "runtime.release":
		if f.sessions[p.ID] {
			return errors.New("agent_busy")
		}
		delete(f.sessions, p.ID)
		answer, _ := json.Marshal(map[string]any{"epoch": p.Epoch, "record": map[string]string{"session": p.ID}})
		return json.Unmarshal(answer, out)
	case "runtime.adopt":
		if f.adoptErr != nil {
			return f.adoptErr
		}
		if f.refuse {
			return errors.New("cannot")
		}
		f.sessions[p.ID] = false
	}
	return nil
}

func TestPassDrainsTheOlderRunnerAndMovesItsQuietSessions(t *testing.T) {
	old := &fakeRunner{conn: Conn{Serial: 1, Kind: "codex", Outdated: true}, sessions: map[string]bool{"idle": false, "busy": true}}
	cur := &fakeRunner{conn: Conn{Serial: 2, Kind: "codex"}, sessions: map[string]bool{}}
	c := &Coordinator{Moves: Open("")}
	c.Pass(context.Background(), []Runner{old, cur})
	if !old.Conn().Draining || cur.Conn().Draining {
		t.Fatalf("draining: old %v current %v", old.Conn().Draining, cur.Conn().Draining)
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
	old := &fakeRunner{conn: Conn{Serial: 1, Kind: "claude", Outdated: true, Draining: true}, sessions: map[string]bool{"s": false}}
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
	old := &fakeRunner{conn: Conn{Serial: 1, Kind: "codex", Outdated: true, Draining: true}, sessions: map[string]bool{"s": false}}
	gone := &fakeRunner{conn: Conn{Serial: 2, Kind: "codex"}, sessions: map[string]bool{}, refuse: true}
	old.refuse = true // nor can the old runner take it back: the host is going away
	c := &Coordinator{Moves: Open(path)}
	if err := c.Move(context.Background(), old, gone, "s"); err == nil {
		t.Fatal("a cut move counted")
	}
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
		if pass == 0 && len(cur.calls) != 240 {
			t.Fatalf("first pass: %d", len(cur.calls))
		}
	}
	t.Logf("240 rows + 10 repeated snapshots: %d adoptions", len(cur.calls))
	if len(cur.calls) != 240 || c.Moves.Epoch("0") != 1 || len(old.sessions) != 240 {
		t.Fatal("duplicate moves or fabricated retirement")
	}
	delete(cur.sessions, "0")
	c.Pass(t.Context(), runners)
	if c.Moves.Epoch("0") != 2 {
		t.Fatal("missing target did not recover")
	}
	cur.conn.Born = cur.conn.Born.Add(time.Hour)
	c.Pass(t.Context(), runners)
	if c.Moves.Epoch("1") != 2 {
		t.Fatal("a new generation was suppressed")
	}
}

func TestFailedTransfersBackOffButNewOwnersAndInputProceed(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		old := &fakeRunner{conn: Conn{Serial: 1, Born: time.Now(), Kind: "agy", Draining: true}, sessions: map[string]bool{"s": false}}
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
		if c.Moves.Epoch("s") != 2 {
			t.Fatal("ignored new work on the old generation")
		}
	})
}

func TestConfirmedMoveSurvivesHostChangeAndDoesNotWriteAgain(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "epochs.json")
	old := &fakeRunner{conn: Conn{Serial: 1, Born: time.Unix(1, 0), Kind: "agy", Draining: true}, sessions: map[string]bool{"s": false}}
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
	if len(cur.calls) != 1 || Open(path).Epoch("s") != 1 {
		t.Fatal("replayed an acknowledged epoch")
	}
}

func TestUnfinishedHandoffCannotBeOverwrittenByAStaleList(t *testing.T) {
	t.Parallel()
	old := &fakeRunner{conn: Conn{Serial: 1, Born: time.Unix(1, 0), Kind: "agy", Draining: true}, sessions: map[string]bool{"s": false}, refuse: true}
	cur := &fakeRunner{conn: Conn{Serial: 2, Born: time.Unix(2, 0), Kind: "agy"}, sessions: map[string]bool{}, refuse: true}
	c := &Coordinator{Moves: Open("")}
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
				old := &fakeRunner{conn: Conn{Serial: 1, Born: time.Now(), Kind: "codex", Draining: true}, sessions: map[string]bool{"s": false}, refuse: true}
				cur := &fakeRunner{conn: Conn{Serial: 2, Born: time.Now().Add(time.Hour), Kind: "codex"}, sessions: map[string]bool{}, adoptErr: errors.New("codex: adopt s: not a session to list")}
				logs := 0
				c := &Coordinator{Moves: Open(""), Logf: func(string, ...any) { logs++ }}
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
		old := &fakeRunner{conn: Conn{Kind: "claude", Serial: 1, Born: time.Unix(1, 0), Draining: true}, sessions: map[string]bool{"s": false}, refuse: true}
		cur := &fakeRunner{conn: Conn{Kind: "claude", Serial: 2, Born: time.Unix(2, 0)}, sessions: map[string]bool{"s": false}, adoptErr: errors.New("claude: adopt s: not a session to list")}
		if manual {
			cur.adoptErr = errors.New("claude: adopt s: the record is another's")
		}
		c := &Coordinator{Moves: Open(path)}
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
		if want := []string{"runtime.drain ", "runtime.release main"}; !slices.Equal(old.calls, want) {
			t.Fatalf("the older runner was asked %d times in ten minutes: %v, want %v", len(old.calls), old.calls, want)
		}
		if !slices.Equal(moved, []string{"main"}) || c.Moves.Epoch("main") != 1 || len(c.Moves.Unfinished()) != 0 {
			t.Fatalf("moved %v, epoch %d, unfinished %v", moved, c.Moves.Epoch("main"), c.Moves.Unfinished())
		}
	})
	// A runner that is busy with something else of that name, and does not answer for the session, has not taken it.
	old := &fakeRunner{conn: Conn{Serial: 1, Kind: "agy", Outdated: true, Draining: true}, sessions: map[string]bool{"s": false}}
	cur := &fakeRunner{conn: Conn{Serial: 2, Kind: "agy"}, sessions: map[string]bool{}, adoptErr: busy}
	c := &Coordinator{Moves: Open("")}
	if err := c.Move(t.Context(), old, cur, "s"); err == nil || !old.Owns("s") {
		t.Fatalf("the session was let go to a runner that does not have it: %v", err)
	}
}
