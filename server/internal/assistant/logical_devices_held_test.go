package assistant

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A send to a rolled-over conversation goes to its active segment (cloneLogicalParams), so the devices hold a refused
// one under the segment's physical session. Rows, the owner's Retry and Delete, and the card check of a held send
// must still meet at the logical conversation.

// heldSegmentPair is logicalPair switched to its second segment (server/target-chat), on devices that list both
// physical sessions of the conversation and a coding Agent outside it.
func heldSegmentPair(t *testing.T) (*Service, *fleetDevs) {
	t.Helper()
	s, _, st, _ := logicalPair(t, "codex")
	activatePair(t, st)
	devs := newFleetDevs()
	devs.add("server", "Server")
	devs.setSessions("server", []proto.Session{
		{SessionID: "side-chat", Cwd: "/home/u/.persona/assistant", Assistant: true, Agent: "claude", Rev: 100},
		{SessionID: "target-chat", Cwd: "/home/u/.persona/assistant", Assistant: true, Agent: "codex", Rev: 100},
		{SessionID: "coding-agent", Cwd: "/home/u/project", Agent: "claude", Rev: 100},
	})
	s.devs = &logicalDevices{Devices: devs, s: s}
	s.logicalChanged()
	return s, devs
}

func heldMessage(id string, at time.Time, forInteraction bool) proto.UndeliveredMessage {
	return proto.UndeliveredMessage{ID: id, Text: "example " + id, At: at, State: proto.UndeliveredWaiting, Computer: "Server",
		HeldForInteraction: forInteraction}
}

func undeliveredIDs(list []proto.UndeliveredMessage) []string {
	out := make([]string, 0, len(list))
	for _, m := range list {
		out = append(out, m.ID)
	}
	return out
}

func TestHeldMessagesOfARolledOverSegmentShowOnTheLogicalConversationWithoutAGhostRow(t *testing.T) {
	s, devs := heldSegmentPair(t)
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	devs.mu.Lock()
	devs.held = map[string]map[string][]proto.UndeliveredMessage{"server": {
		"target-chat":  {heldMessage("held-segment", at.Add(time.Minute), true)},
		"side-chat":    {heldMessage("held-root", at, true)},
		"coding-agent": {heldMessage("held-agent", at, false)},
	}}
	devs.mu.Unlock()

	held := s.devs.HeldMessages("server", i18n.En)
	if got := undeliveredIDs(held["side-chat"]); !slices.Equal(got, []string{"held-root", "held-segment"}) {
		t.Fatalf("logical conversation holds %v, want both segments' messages oldest first", got)
	}
	if list, leaked := held["target-chat"]; leaked {
		t.Fatalf("the physical segment kept its own key: %v", undeliveredIDs(list))
	}
	if got := undeliveredIDs(held["coding-agent"]); !slices.Equal(got, []string{"held-agent"}) {
		t.Fatalf("a session outside logical conversations holds %v", got)
	}

	rows := s.decoratedUnarchived("server")
	if row := heldRow(rows, "target-chat"); row.SessionID != "" {
		t.Fatalf("a placeholder row was drawn for the physical segment: %+v", row)
	}
	row := heldRow(rows, "side-chat")
	if row.Undelivered == nil || !slices.Equal(undeliveredIDs(*row.Undelivered), []string{"held-root", "held-segment"}) {
		t.Fatalf("the logical row carries %s", undeliveredJSON(row.Undelivered))
	}
}

func TestHeldMessagesOfAnAbsorbedComputersSegmentFollowTheLogicalConversation(t *testing.T) {
	s, _, _, raw := absorbedPair(t)
	raw.mu.Lock()
	raw.held = map[string]map[string][]proto.UndeliveredMessage{"connected": {
		"target-chat": {heldMessage("held-segment", time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), true)},
	}}
	raw.mu.Unlock()
	if got := undeliveredIDs(s.devs.HeldMessages("server", i18n.En)["side-chat"]); !slices.Equal(got, []string{"held-segment"}) {
		t.Fatalf("logical conversation holds %v", got)
	}
	if held := s.devs.HeldMessages("connected", i18n.En); len(held) != 0 {
		t.Fatalf("the absorbed computer still shows the segment's messages: %v", held)
	}
}

func TestHeldRetryAndDeleteOnALogicalRowReachTheMessageHeldUnderItsSegment(t *testing.T) {
	s, devs := heldSegmentPair(t)
	devs.mu.Lock()
	devs.held = map[string]map[string][]proto.UndeliveredMessage{"server": {
		"target-chat": {heldMessage("held-segment", time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), true)},
	}}
	devs.mu.Unlock()
	acts := func() []string {
		devs.mu.Lock()
		defer devs.mu.Unlock()
		out := slices.Clone(devs.heldActs)
		devs.heldActs = nil
		return out
	}

	if found, err := s.devs.HeldRetry(t.Context(), "side-chat", "held-segment"); !found || err != nil {
		t.Fatalf("retry by the logical session: found=%t err=%v", found, err)
	}
	if got := acts(); !slices.Equal(got, []string{"retry side-chat/held-segment", "retry target-chat/held-segment"}) {
		t.Fatalf("retry asked %q", got)
	}
	if found, err := s.devs.HeldDelete(t.Context(), "side-chat", "missing"); found || err != nil {
		t.Fatalf("delete of a message nobody holds: found=%t err=%v", found, err)
	}
	acts()

	// The app's held route on the logical row, in front of the devices' own route (next).
	var passed []string
	h := s.fleetHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		passed = append(passed, r.Method+" "+r.URL.Path)
		http.NotFound(w, r)
	}))
	do := func(method, path string) int {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set(RoleHeader, roleFull)
		req.Header.Set(assistantwire.PersonHeader, "1")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := do(http.MethodPost, "/api/v1/sessions/server/side-chat/held/held-segment/retry"); code != http.StatusOK || len(passed) != 0 {
		t.Fatalf("retry through the logical row's held route: %d, passed on %q", code, passed)
	}
	if code := do(http.MethodPost, "/api/v1/sessions/server/coding-agent/held/held-agent/retry"); code != http.StatusNotFound ||
		!slices.Equal(passed, []string{"POST /api/v1/sessions/server/coding-agent/held/held-agent/retry"}) {
		t.Fatalf("a session outside logical conversations was not left to the devices: %d, passed on %q", code, passed)
	}
	if got := acts(); !slices.Equal(got, []string{"retry side-chat/held-segment", "retry target-chat/held-segment"}) {
		t.Fatalf("held route asked %q", got)
	}

	// Older apps' undelivered route.
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/assistant/conversations/side-chat/undelivered/held-segment", nil)
	req.Header.Set(assistantwire.PersonHeader, "1")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete through the undelivered route: %d %s", rec.Code, rec.Body)
	}
	if got := acts(); !slices.Equal(got, []string{"delete side-chat/held-segment", "delete target-chat/held-segment"}) {
		t.Fatalf("undelivered route asked %q", got)
	}
	if held := s.devs.HeldMessages("server", i18n.En); len(held["side-chat"]) != 0 {
		t.Fatalf("the deleted message is still held: %v", undeliveredIDs(held["side-chat"]))
	}
}

func TestHeldSendToASegmentWaitsWhileItsLogicalConversationHasACard(t *testing.T) {
	s, _ := heldSegmentPair(t)
	now := time.Now()
	hold := func(id, session string) {
		ix := proto.Interaction{ID: id, MachineID: "server", SessionID: session, Kind: proto.IxPermission, ToolName: "Bash",
			CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
		s.fleet.mu.Lock()
		s.ixMapLocked()[id] = &pending{ix: ix, done: make(chan proto.Resolution, 1)}
		s.fleet.mu.Unlock()
	}
	hold("ix-root", "side-chat") // re-keyed to the logical root (logical_authority.go)
	if !s.segmentBlocked("server", "target-chat") || !s.segmentBlocked("server", "side-chat") {
		t.Fatal("the active segment's held send does not see the logical conversation's card")
	}
	if s.segmentBlocked("server", "coding-agent") {
		t.Fatal("a session outside the logical conversation waits for its card")
	}
	hold("ix-agent", "coding-agent")
	if !s.segmentBlocked("server", "coding-agent") {
		t.Fatal("a session outside logical conversations no longer waits for its own card")
	}
}

// An answered card frees the held messages waiting behind it at once: the devices are woken after the card left the
// pending ones, not at their next periodic look.
func TestAnsweredCardWakesTheHeldMessagesOnceItIsNoLongerPending(t *testing.T) {
	ft := newFleetTestNoStore(t)
	ix := proto.Interaction{ID: "ix_wake", MachineID: "mac", SessionID: "s1", Kind: proto.IxPermission, ToolName: "Bash",
		CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
	ft.hold(ix)
	var blockedAtWake []bool
	ft.d.mu.Lock()
	ft.d.onHeldWake = func() { blockedAtWake = append(blockedAtWake, ft.s.segmentBlocked("mac", "s1")) }
	ft.d.mu.Unlock()
	allow := true
	if err := ft.s.resolve(ix.ID, proto.Resolution{Allow: &allow}); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	ft.d.mu.Lock()
	defer ft.d.mu.Unlock()
	if ft.d.heldWakes != 1 || !slices.Equal(blockedAtWake, []bool{false}) {
		t.Fatalf("held wakes %d, card still blocking at each: %v", ft.d.heldWakes, blockedAtWake)
	}
	if ft.d.heldAllWakes != 0 || !slices.Equal(ft.d.heldWoken, []string{"mac/s1"}) {
		t.Fatalf("the card's end woke %v (every machine %d times), want only mac/s1", ft.d.heldWoken, ft.d.heldAllWakes)
	}
}

// A card of a logical conversation kept the held messages of each of its segments waiting (segmentBlocked): its end
// wakes those and its own row's, and no other session's or machine's.
func TestEndedCardWakesOnlyTheHeldMessagesItKeptWaiting(t *testing.T) {
	s, devs := heldSegmentPair(t)
	_, index, _ := s.logicalIndex()
	var root [2]string
	var segments []string
	for key, c := range index {
		if len(c.Segments) > 0 {
			root = key
			for _, seg := range c.Segments {
				segments = append(segments, seg.MachineID+"/"+seg.SessionID)
			}
		}
	}
	if root[1] == "" || len(segments) == 0 {
		t.Fatalf("no logical conversation with segments: %v", index)
	}
	s.wakeHeldBehind(root[0], root[1])
	devs.mu.Lock()
	woken, all := slices.Clone(devs.heldWoken), devs.heldAllWakes
	devs.heldWoken = nil
	devs.mu.Unlock()
	want := append([]string{root[0] + "/" + root[1]}, segments...)
	slices.Sort(want)
	want = slices.Compact(want)
	slices.Sort(woken)
	if all != 0 || !slices.Equal(woken, want) || slices.Contains(woken, "server/coding-agent") {
		t.Fatalf("a card of %v woke %v (every machine %d times), want %v", root, woken, all, want)
	}
	s.wakeHeldBehind("server", "coding-agent")
	devs.mu.Lock()
	defer devs.mu.Unlock()
	if !slices.Equal(devs.heldWoken, []string{"server/coding-agent"}) || devs.heldAllWakes != 0 {
		t.Fatalf("a session's own card woke %v (every machine %d times)", devs.heldWoken, devs.heldAllWakes)
	}
}
