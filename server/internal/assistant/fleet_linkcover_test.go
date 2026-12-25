package assistant

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A card's push spares the phone (LinkCovered) only once the manager's Persona Link desktop confirmed it handed the
// card's notification to Notification Center, and the manager waits for that only for a card its summary is to ring
// for (the card that stands for its agent, notifying, among the listed items). These tests have the manager look at the
// fleet by hand (as liveLoop does) and play the desktop's app (appRings), so what each summary holds and which cards
// the app confirms is the test's to say; they check every card's push.

// coverFlow is a manager with n blocked agents on "mac" (s01…) and one Persona Link desktop.
type coverFlow struct {
	s *Service
	f *fakeHub
	d *fleetDevs
}

func newCoverFlow(t *testing.T, n int) *coverFlow {
	t.Helper()
	f, d := newFakeHub(), newFleetDevs()
	d.add("mac", "Mac")
	d.linkDesktop = true
	st := newFleetMem()
	s := New(Options{Hub: f, Store: func() Store { return st }, Logf: testLogf(t), Devices: d})
	var list []proto.Session
	for i := 1; i <= n; i++ {
		// Waiting since two hours ago: a card that comes now is newer than the agents without one (screen items).
		list = append(list, proto.Session{SessionID: fmt.Sprintf("s%02d", i), Title: fmt.Sprintf("Task %d", i), Cwd: "/code/app",
			Status: proto.StatusBlocked, UpdatedAt: time.Now().Add(-2 * time.Hour).UTC()})
	}
	d.setSessions("mac", list)
	f.setSessions("mac", list...)
	return &coverFlow{s: s, f: f, d: d}
}

// look is one of liveLoop's looks: the summary of the fleet as it is now, handed to the devices.
func (cf *coverFlow) look() {
	agents, ixs, told := cf.s.fleetInputs()
	cf.d.SetAttention(linkAttention(cf.s.lang(context.Background()), agents, ixs, told))
}

// raise has a hook raise ix (it waits for an answer until the test ends) and waits until the card is pending.
func (cf *coverFlow) raise(t *testing.T, ix proto.Interaction) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _, _ = cf.s.waitInteraction(ctx, ix) }()
	waitUntil(t, func() bool { _, ok := cf.s.pendingIx(ix.ID); return ok })
}

// appRings is the desktop's app given the last summary: it hands the notification of every card listed as notifying to
// Notification Center and confirms it (a card in More, or one no summary lists, it has nothing to show of).
func (cf *coverFlow) appRings() {
	all := cf.d.handedAttention()
	for _, it := range all[len(all)-1].Items {
		if it.Notify && it.InteractionID != "" {
			cf.d.confirm(it.InteractionID)
		}
	}
}

// told waits until n cards are the user's (tell rang them).
func (cf *coverFlow) told(t *testing.T, n int) {
	t.Helper()
	waitUntil(t, func() bool { _, _, told := cf.s.fleetInputs(); return len(told) >= n })
}

func permissionCard(id, session string, at time.Time) proto.Interaction {
	return proto.Interaction{ID: id, MachineID: "mac", SessionID: session, Kind: proto.IxPermission, ToolName: "Bash",
		Summary: "npm test", CreatedAt: at.UTC(), ExpiresAt: at.Add(24 * time.Hour).UTC()}
}

// pushes waits for n card pushes and returns them by card; every one that spared the phone was confirmed by the
// desktop's app.
func (cf *coverFlow) pushes(t *testing.T, n int) map[string]Notification {
	t.Helper()
	out := map[string]Notification{}
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for len(out) < n {
		for _, p := range cf.f.pushed() {
			if p.Kind == assistantwire.NotifyInput && p.Interaction != nil {
				out[p.Interaction.ID] = p
			}
		}
		if len(out) < n {
			select {
			case <-tick.C:
			case <-timeout.C:
				t.Fatalf("%d card pushes, want %d", len(out), n)
			}
		}
	}
	for id, p := range out {
		cf.d.mu.Lock()
		confirmed := cf.d.confirmed[id]
		cf.d.mu.Unlock()
		if p.LinkCovered && !confirmed {
			t.Fatalf("card %s spared the phone, but the desktop's app never confirmed it", id)
		}
	}
	return out
}

// One agent with two cards: the summary stands for it by the older one, so only that one is left to Persona Link; the
// second goes to the phone.
func TestLinkCoverSecondCardOfAnAgent(t *testing.T) {
	cf := newCoverFlow(t, 1)
	cf.look()
	base := time.Now().Add(-time.Minute)
	cf.raise(t, permissionCard("a1", "s01", base))
	cf.told(t, 1)
	cf.look()
	cf.appRings()
	start := time.Now()
	cf.raise(t, permissionCard("b1", "s01", base.Add(time.Second)))
	cf.told(t, 2)
	cf.look()
	cf.appRings()
	got := cf.pushes(t, 2)
	if took := time.Since(start); took > linkRangWait/2 {
		t.Fatalf("the second card waited %v for Persona Link, which never rings for it", took)
	}
	if !got["a1"].LinkCovered {
		t.Fatal("the card that stands for the agent was pushed to the phone too")
	}
	if got["b1"].LinkCovered {
		t.Fatal("the agent's second card, which no summary rings for, spared the phone")
	}
}

// Without a Persona Link desktop every card goes to the phone at once.
func TestLinkCoverWithoutADesktop(t *testing.T) {
	cf := newCoverFlow(t, 1)
	cf.d.mu.Lock()
	cf.d.linkDesktop = false
	cf.d.mu.Unlock()
	cf.look()
	start := time.Now()
	cf.raise(t, permissionCard("a1", "s01", time.Now()))
	if got := cf.pushes(t, 1); got["a1"].LinkCovered || time.Since(start) > linkRangWait {
		t.Fatal("a card spared the phone, or waited, with no desktop")
	}
}
