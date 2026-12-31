package runnergen

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestPlanDrainsAllButTheInstalledBuildsNewestRunner(t *testing.T) {
	cases := []struct {
		name           string
		conns          []Conn
		drain, undrain []int
		current        int
	}{
		{"the installed build drains the older", []Conn{{Serial: 1, Kind: "codex", Outdated: true, Drain: Serving}, {Serial: 2, Kind: "codex", Outdated: false, Drain: Serving}}, []int{1}, nil, 2},
		{"already draining: nothing to say", []Conn{{Serial: 1, Kind: "codex", Outdated: true, Drain: Draining}, {Serial: 2, Kind: "codex", Outdated: false, Drain: Serving}}, nil, nil, 2},
		// The new runner left (it crashed): the draining one takes its sessions again.
		{"the only one left stops draining", []Conn{{Serial: 1, Kind: "codex", Outdated: true, Drain: Draining}}, nil, []int{1}, 1},
		// A third build is installed while the first still drains: no runner of it yet, the second stays current.
		{"no installed one: the newest not draining stays", []Conn{{Serial: 1, Kind: "codex", Outdated: true, Drain: Draining}, {Serial: 2, Kind: "codex", Outdated: true, Drain: Serving}}, nil, nil, 2},
		// A host that started again knows nothing it told: the older of two outdated runners drains into the newer.
		{"a host started again confirms both roles", []Conn{{Serial: 1, Kind: "codex", Outdated: true, Drain: Unconfirmed}, {Serial: 2, Kind: "codex", Outdated: true, Drain: Unconfirmed}}, []int{1}, []int{2}, 2},
		{"kinds are apart", []Conn{{Serial: 1, Kind: "codex", Outdated: true, Drain: Serving}, {Serial: 2, Kind: "claude", Outdated: false, Drain: Serving}}, nil, nil, 1},
	}
	for _, c := range cases {
		drain, undrain := Plan(c.conns)
		if !slices.Equal(drain, c.drain) || !slices.Equal(undrain, c.undrain) {
			t.Errorf("%s: drain %v undrain %v, want %v %v", c.name, drain, undrain, c.drain, c.undrain)
		}
		if cur, _ := Current(c.conns); c.name != "kinds are apart" && cur.Serial != c.current {
			t.Errorf("%s: current %d, want %d", c.name, cur.Serial, c.current)
		}
	}
}

func TestMovesKeepEpochsAndHoldCallsWhileMoving(t *testing.T) {
	path := filepath.Join(t.TempDir(), "epochs.json")
	m := Open(path)
	e, ok := m.Begin("s")
	if !ok || e != 0 {
		t.Fatalf("begin %d %v", e, ok)
	}
	if _, again := m.Begin("s"); again {
		t.Fatal("a session moved twice at once")
	}
	waited := make(chan error, 1)
	go func() { waited <- m.Wait(context.Background(), "s", 5*time.Second) }()
	select {
	case <-waited:
		t.Fatal("a call went on while its session moved")
	case <-time.After(50 * time.Millisecond):
	}
	if err := m.End("s", true); err != nil {
		t.Fatal(err)
	}
	if err := <-waited; err != nil {
		t.Fatal(err)
	}
	if Open(path).Epoch("s") != 1 {
		t.Fatal("the epoch was not kept")
	}
	m.Begin("s")
	_ = m.End("s", false)
	if m.Epoch("s") != 1 {
		t.Fatal("a move that failed counted")
	}
	m.Begin("t")
	if err := m.Wait(context.Background(), "t", 10*time.Millisecond); err != ErrMoving {
		t.Fatalf("wait %v", err)
	}
}

// Which runner is newer is when it registered, not the order its connections came back in after the host restarted.
func TestCurrentIsTheLatestRegistered(t *testing.T) {
	at := time.Unix(1000, 0)
	older := Conn{Serial: 2, Born: at, Kind: "claude", Outdated: true}
	newer := Conn{Serial: 1, Born: at.Add(time.Minute), Kind: "claude", Outdated: true}
	if cur, _ := Current([]Conn{older, newer}); cur.Serial != 1 {
		t.Fatalf("current %d", cur.Serial)
	}
	if drain, _ := Plan([]Conn{older, newer}); !slices.Equal(drain, []int{2}) {
		t.Fatalf("drain %v", drain)
	}
}
