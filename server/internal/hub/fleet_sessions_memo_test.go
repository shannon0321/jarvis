package hub

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// memoHub is a hub with one machine and apps of each kind: two older ones and three delta ones, a fourth delta app
// connecting later.
type memoHub struct {
	h    *Hub
	m    *Machine
	apps []*client
}

func newMemoHub(t *testing.T) *memoHub {
	h := newTestHub(t)
	m := newMachine(h, MachineConfig{ID: "box", Name: "Box", Kind: "local"})
	h.machines, h.byID["box"] = append(h.machines, m), m
	x := &memoHub{h: h, m: m}
	for i := range 5 {
		x.connect(i >= 2)
	}
	return x
}

func (x *memoHub) connect(delta bool) *client {
	c := &client{out: make(chan []byte, 64), subs: map[[2]string]bool{}, role: roleFull}
	if delta {
		c.delta, c.have = true, map[string]map[string][]byte{}
	}
	x.h.mu.Lock()
	x.h.clients[c] = struct{}{}
	x.h.mu.Unlock()
	x.apps = append(x.apps, c)
	return c
}

// A manager's list with one session of 150 changed costs the hub that one session: the list is decoded by changed
// rows (fleet_link.go) and the other sessions' rows are pushed again as the same slices (encodeKept). The oracle test
// above sees only the bytes, which are the same either way. 38 allocations measured for the hop with five delta apps
// and two older ones (43 while jsontext's decoder split the list), 571 with the list decoded whole; encoding every row
// again is 39, told apart by the rows' identity.
func TestFleetSessionsOneChangedReusesRows(t *testing.T) {
	if !isolatedSessionAllocation(t) {
		return
	}
	h := newTestHub(t)
	send := oneChangedHop(t, h)
	before := h.sessionsSent["box"]
	send(1) // s000 changed
	after := h.sessionsSent["box"]
	if len(after) != len(before) || len(after) != 150 {
		t.Fatalf("pushed %d rows, then %d", len(before), len(after))
	}
	for i := range after {
		if kept := &after[i].raw[0] == &before[i].raw[0]; kept != (i > 0) {
			t.Fatalf("row %d (%s) pushed as the same slice: %v, want %v", i, after[i].id, kept, i > 0)
		}
	}
	n := 1
	if allocs := testing.AllocsPerRun(20, func() { n++; send(n) }); allocs > 40 && !raceEnabled {
		t.Fatalf("a list with one session changed allocates %v times", allocs)
	}
}

// raceEnabled: built with -race, whose instrumentation allocates on its own (race_test.go).
var raceEnabled bool

func TestWholeListProjectedOncePerKind(t *testing.T) {
	x := newMemoHub(t)
	x.apps[1].urlFeatures = map[string]bool{compat.Feature: true}
	x.apps[3].canonicalContracts.Store(true)
	x.m.sessions = []proto.Session{{MachineID: "box", SessionID: "s", Title: "persona-visor", StartedByPersona: true,
		Work: &proto.WorkState{Link: &proto.WorkLink{URL: "persona://pair"}}}}
	check := func(c *client, delta bool, suffix string) {
		t.Helper()
		var event struct{ Sessions, Upsert []proto.Session }
		select {
		case b := <-c.out:
			if err := json.Unmarshal(b, &event); err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatal("missing session message")
		}
		rows := event.Sessions
		if delta {
			rows = event.Upsert
		}
		want := "jarvis://" + suffix
		if c.canonical() {
			want = "persona://" + suffix
		}
		if len(rows) != 1 || rows[0].Work.Link.URL != want || rows[0].Title != "persona-visor" || !rows[0].StartedByPersona || rows[0].Manager != x.h.machineOwner("box") {
			t.Fatalf("wrong session projection for %q: %+v", want, rows)
		}
	}
	for _, c := range x.apps {
		if c.delta {
			x.h.snapshotSessions(c, x.m)
			check(c, false, "pair")
		}
	}
	x.h.sessionsChanged(x.m)
	for _, c := range x.apps {
		if !c.delta {
			check(c, false, "pair")
		}
		if len(c.out) != 0 {
			t.Fatal("repeated unchanged row")
		}
	}
	x.m.sessions[0].Work.Link.URL = "persona://next"
	x.h.sessionsChanged(x.m)
	for _, c := range x.apps {
		check(c, c.delta, "next")
	}
	if got := x.m.sessions[0].Work.Link.URL; got != "persona://next" {
		t.Fatal(got)
	}
}

func TestWholeListProjectedByRows(t *testing.T) {
	rows := encodeSessions([]proto.Session{
		{SessionID: "persona-visor", Title: "persona://pair", LastText: "<persona-context>", Work: &proto.WorkState{Link: &proto.WorkLink{URL: "persona:custom"}}},
		{SessionID: "s1", Work: &proto.WorkState{Link: &proto.WorkLink{URL: "persona://pair?code=1"}}},
	})
	older, changed := legacyRows(rows)
	if !changed || &older[0].raw[0] != &rows[0].raw[0] || !bytes.Contains(older[1].raw, []byte("jarvis://pair?code=1")) || !bytes.Contains(rows[1].raw, []byte("persona://pair?code=1")) {
		t.Fatalf("unexpected row projection: %s", sessionsMessage("box", older))
	}
}

// Delta apps that have the same list share one map and one sessionsDelta per push, and each still gets what
// sessionsDelta gives for what it has itself: apps connect at different times, Codex history comes and goes (a live
// session turned history stays with the apps that had it, so their maps differ), sessions change and go.
func TestDeltaAppsShareOneComputation(t *testing.T) {
	x := newMemoHub(t)
	x.apps = nil
	x.h.clients = map[*client]struct{}{}
	rng := rand.New(rand.NewPCG(3, 5))
	shadow := map[*client]map[string][]byte{} // what each app has, by sessionsDelta alone
	list := func() []proto.Session {
		var out []proto.Session
		for i := range 8 {
			if rng.IntN(6) == 0 {
				continue
			}
			s := proto.Session{MachineID: "box", SessionID: fmt.Sprintf("s%d", i), Title: fmt.Sprint(rng.IntN(2))}
			if rng.IntN(3) == 0 {
				s.SourceKind = "codex_history"
			}
			out = append(out, s)
		}
		return out
	}
	shared := false
	for step := range 200 {
		if rng.IntN(5) == 0 && len(x.apps) < 6 {
			c := x.connect(true)
			x.h.snapshotSessions(c, x.m)
			shadow[c] = maps.Clone(c.have["box"])
			<-c.out
			continue
		}
		x.h.takeFleetSessions(assistantwire.FleetSessions{MachineID: "box", Sessions: list()})
		enc := x.h.sessionsSent["box"]
		for i, c := range x.apps {
			want, next := sessionsDelta("box", enc, shadow[c], false)
			shadow[c] = next
			var got []byte
			if len(c.out) > 0 {
				got = <-c.out
			}
			if string(got) != string(want) || !maps.EqualFunc(c.have["box"], next, bytes.Equal) {
				t.Fatalf("step %d, app %d:\n got %s\nwant %s", step, i, got, want)
			}
			for _, o := range x.apps[:i] {
				shared = shared || mapIdentity(o.have["box"]) == mapIdentity(c.have["box"]) && len(c.have["box"]) > 0
			}
		}
	}
	if !shared {
		t.Fatal("no two apps ever shared a map")
	}
}
