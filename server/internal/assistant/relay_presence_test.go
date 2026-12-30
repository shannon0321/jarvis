package assistant

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/preempt"
	"github.com/shannon0321/jarvis/server/internal/assistant/rollover"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// presenceTimes sets how long the owner counts as present and the longest a decision waits in b's queue, for a test. The
// limits are b's own: a queue's timers outlive the test that made it, so limits shared by every queue would be changed
// under them.
func presenceTimes(b *relayBook, present, decision time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	limits := b.holdLimits()
	limits.Presence, limits.DecisionMax = present, decision
	b.limits = &limits
}

// ownerTurnTimes sets the owner-turn gate's safety limits of b's queue for a test (#6394).
func ownerTurnTimes(b *relayBook, startWait, max time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	limits := b.holdLimits()
	limits.TurnStart, limits.TurnMax = startWait, max
	b.limits = &limits
}

// stopHolds stops the timers a test's held queues left.
func stopHolds(t *testing.T, s *Service) {
	t.Helper()
	t.Cleanup(func() {
		b := &s.relays
		b.mu.Lock()
		defer b.mu.Unlock()
		for id, tm := range b.holds {
			tm.Stop()
			delete(b.holds, id)
		}
	})
}

// queuedRelays is a copy of conversation id's queue.
func queuedRelays(s *Service, id string) []relayMsg {
	b := &s.relays
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]relayMsg(nil), b.st.Queue[id]...)
}

// The supervision message itself (deliverDigest): held for the owner in an idle conversation, it waits on a decision
// exactly when one of its signals does, also once a later signal merged into the one still queued, and its
// relayDecisionMax then counts from that merge.
func TestSupervisionMessageWaitsOnADecisionByItsSignals(t *testing.T) {
	s, f := newQuietService(t)
	presenceTimes(&s.relays, time.Hour, time.Hour)
	stopHolds(t, s)
	ctx := context.Background()
	var ids []string
	for _, title := range []string{"one", "two"} {
		todo, err := s.createTodo(ctx, title, "do "+title, "conv1", "")
		if err != nil {
			t.Fatal(err)
		}
		s.superviseTodo(ctx, todo.ID, "conv1", []string{"merged"}, 0)
		ids = append(ids, todo.ID)
	}
	if _, _, err := s.updateSupervision(ctx, ids[0], func(v *Supervision) bool { v.State = reviewPending; return true }); err != nil {
		t.Fatal(err)
	}
	s.UserSpoke(ctx, SessionRef{MachineID: "server", SessionID: "conv1"})
	s.signal(superviseSignal{Todo: ids[0], Kind: sigWorkerStopped, Key: "1", Detail: "looks finished"})
	waitFor(t, "the supervision message to queue", func() bool { return s.queuedFor("conv1") == 1 })
	first := queuedRelays(s, "conv1")[0]
	if first.Tool != superviseTool || first.Urgent || first.rank() != relayRankOther || f.sentTo("conv1") != 0 {
		t.Fatalf("a review alone: %+v, %d sent", first, f.sentTo("conv1"))
	}
	s.signal(superviseSignal{Todo: ids[1], Kind: sigWorkerFault, FaultKind: "start_failed", Key: "x", Detail: "its computer is offline"})
	waitFor(t, "the failed start to merge in", func() bool {
		q := queuedRelays(s, "conv1")
		return len(q) == 1 && q[0].Urgent && q[0].At.After(first.QueuedAt)
	})
	merged := queuedRelays(s, "conv1")[0]
	if merged.rank() != relayRankDecision || !merged.decisionSince().After(first.QueuedAt) || !merged.QueuedAt.Equal(first.QueuedAt) || f.sentTo("conv1") != 0 {
		t.Fatalf("merged: rank %d, waits on its decision since %s, queued %s (the first %s), %d sent", merged.rank(), merged.decisionSince(), merged.QueuedAt, first.QueuedAt, f.sentTo("conv1"))
	}
}

// A supervision message with a failed start goes straight to the queue as one that waits on a decision.
func TestSupervisionMessageWithADecisionIsQueuedUrgent(t *testing.T) {
	s, f := newQuietService(t)
	presenceTimes(&s.relays, time.Hour, time.Hour)
	stopHolds(t, s)
	ctx := context.Background()
	todo, err := s.createTodo(ctx, "one", "do one", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	s.superviseTodo(ctx, todo.ID, "conv1", []string{"merged"}, 0)
	s.UserSpoke(ctx, SessionRef{MachineID: "server", SessionID: "conv1"})
	s.signal(superviseSignal{Todo: todo.ID, Kind: sigWorkerFault, FaultKind: "start_failed", Key: "x", Detail: "its computer is offline"})
	waitFor(t, "the supervision message to queue", func() bool { return s.queuedFor("conv1") == 1 })
	if q := queuedRelays(s, "conv1"); !q[0].Urgent || q[0].rank() != relayRankDecision || f.sentTo("conv1") != 0 {
		t.Fatalf("queued: %+v, %d sent", q[0], f.sentTo("conv1"))
	}
}

// A message that could not go in (its delivery failed) holds up nothing but itself: the next drain takes another one
// first, whatever its rank, and the one after tries it again.
func TestAMessageThatCannotGoDoesNotBlockTheQueue(t *testing.T) {
	s, f := newQuietService(t)
	idle := proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle}
	at := time.Now().UTC()
	s.queueRelay("conv1", relayMsg{From: "t1", Tool: noticeTool, State: "done", Text: "report-1", At: at})
	s.queueRelay("conv1", relayMsg{From: "t2", Tool: noticeTool, State: "failed", Text: "decision-1", At: at})
	draining := func() bool {
		s.relays.mu.Lock()
		defer s.relays.mu.Unlock()
		return s.relays.draining["conv1"]
	}
	f.mu.Lock()
	f.failAssistant = errors.New("the launcher did not start")
	f.mu.Unlock()
	s.drainRelays("server", []proto.Session{idle})
	waitFor(t, "the failed delivery", func() bool {
		s.relays.mu.Lock()
		defer s.relays.mu.Unlock()
		return s.relays.stuck["conv1"].Text == "decision-1"
	})
	f.mu.Lock()
	f.failAssistant = nil
	f.mu.Unlock()
	if s.queuedFor("conv1") != 2 || draining() {
		t.Fatalf("after the failure: %d queued", s.queuedFor("conv1"))
	}
	for i := range 2 {
		s.drainRelays("server", []proto.Session{idle})
		waitFor(t, "the next message", func() bool { return f.sentTo("conv1") == i+1 && !draining() })
	}
	if n := f.notices(); !strings.Contains(n[0], "report-1") || !strings.Contains(n[1], "decision-1") || s.queuedFor("conv1") != 0 {
		t.Fatalf("went in as %q, %d left", n, s.queuedFor("conv1"))
	}
}

// A conversation the owner did not speak in is not held: only the one they talk in.
func TestPresenceHoldsOnlyTheConversationSpokenIn(t *testing.T) {
	s, f := newQuietService(t)
	presenceTimes(&s.relays, time.Hour, time.Hour)
	stopHolds(t, s)
	ctx := context.Background()
	f.known["lead1"] = true
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle},
		proto.Session{SessionID: "lead1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	s.UserSpoke(ctx, SessionRef{MachineID: "server", SessionID: "lead1"})
	msg := relayMsg{From: "c2", FromTitle: "Research", Tool: noticeTool, Text: "hello", At: time.Now().UTC()}
	s.relayOrQueue(ctx, "conv1", msg)
	s.relayOrQueue(ctx, "lead1", msg)
	if a, b := f.sentTo("conv1"), f.sentTo("lead1"); a != 1 || b != 0 {
		t.Fatalf("sent %d to the main conversation and %d to the leader the owner talks in", a, b)
	}
}

// What waits on a decision is held relayDecisionMax at most, counted from when it queued, while the owner keeps
// talking; the rest keeps waiting.
func TestDecisionWaitingMessagesAreHeldAtMost(t *testing.T) {
	b := &relayBook{rollover: &rollover.Domain{}, st: relayState{Queue: map[string][]relayMsg{}}}
	presenceTimes(b, 2*time.Minute, 5*time.Minute)
	now := time.Now()
	b.ownerSpokeLocked("conv1", now.Add(-30*time.Second))
	// While the owner's round is on, the gate holds every rank alike until its safety limit; the owner's own answer
	// and another conversation are not held (#6394).
	gateWait := ownerTurnStartWait - 30*time.Second
	for _, tc := range []struct {
		name string
		msg  relayMsg
		want time.Duration
	}{
		{"an ordinary message waits out the owner's round", relayMsg{Tool: noticeTool, At: now.Add(-10 * time.Minute)}, gateWait},
		{"a fresh decision waits just as long", relayMsg{Tool: superviseTool, Urgent: true, At: now}, gateWait},
		{"a decision past the old five-minute cap still waits", relayMsg{Tool: askAnswerTool, At: now.Add(-5 * time.Minute)}, gateWait},
		{"the owner's own answer is not held", relayMsg{Tool: askAnswerTool, Owner: true, At: now}, 0},
	} {
		if got := b.holdLocked("conv1", tc.msg, now); got != tc.want {
			t.Errorf("%s: held %s, want %s", tc.name, got, tc.want)
		}
	}
	if got := b.holdLocked("other", relayMsg{Tool: noticeTool, At: now}, now); got != 0 {
		t.Fatalf("a conversation the owner did not speak in is held %s", got)
	}
	// A round seen working moves the gate to its hard cap; a list showing it stopped releases the gate.
	b.ownerRoundsSeenLocked([]proto.Session{{SessionID: "conv1", Status: proto.StatusWorking}}, now)
	if got := b.holdLocked("conv1", relayMsg{Tool: noticeTool}, now); got != ownerTurnMax-30*time.Second {
		t.Fatalf("the working round is held %s, want the hard cap", got)
	}
	b.ownerRoundsSeenLocked([]proto.Session{{SessionID: "conv1", Status: proto.StatusIdle}}, now)
	if got := b.holdLocked("conv1", relayMsg{Tool: noticeTool}, now); got != 90*time.Second {
		t.Fatalf("after the round the presence window holds %s, want 90s", got)
	}
	// With the gate gone, the ranks and the decision cap decide as before.
	for _, tc := range []struct {
		name string
		msg  relayMsg
		want time.Duration
	}{
		{"an ordinary message waits out the owner", relayMsg{Tool: noticeTool, At: now.Add(-10 * time.Minute)}, 90 * time.Second},
		{"a fresh decision waits as long", relayMsg{Tool: superviseTool, Urgent: true, At: now}, 90 * time.Second},
		{"a decision that waited 4 minutes has one more", relayMsg{Tool: superviseTool, Urgent: true, At: now.Add(-4 * time.Minute)}, time.Minute},
		{"a decision that waited 5 minutes goes", relayMsg{Tool: askAnswerTool, At: now.Add(-5 * time.Minute)}, 0},
		{"a decision that does not say when it queued goes", relayMsg{Tool: askAnswerTool}, 0},
		// Since #5006 a queued message says when it queued (queued_at): the 5 minutes count from then, not from when
		// the message was written.
		{"a decision written long ago that queued a minute ago", relayMsg{Tool: askAnswerTool, At: now.Add(-time.Hour), QueuedAt: now.Add(-time.Minute)}, 90 * time.Second},
		{"a decision that queued 4 minutes ago has one more", relayMsg{Tool: superviseTool, Urgent: true, At: now, QueuedAt: now.Add(-4 * time.Minute)}, time.Minute},
		{"a decision that queued 5 minutes ago goes", relayMsg{Tool: askAnswerTool, At: now, QueuedAt: now.Add(-5 * time.Minute)}, 0},
		{"a message that began to wait on a decision a minute ago", relayMsg{Tool: noticeTool, State: "needs", QueuedAt: now.Add(-10 * time.Minute), DecisionAt: now.Add(-time.Minute)}, 90 * time.Second},
	} {
		if got := b.holdLocked("conv1", tc.msg, now); got != tc.want {
			t.Errorf("%s: held %s, want %s", tc.name, got, tc.want)
		}
	}
	if got := b.holdLocked("other", relayMsg{Tool: noticeTool, At: now}, now); got != 0 {
		t.Fatalf("a conversation the owner did not speak in is held %s", got)
	}
	// The pick skips what is held and says how long until the first may go.
	b.st.Queue["conv1"] = []relayMsg{
		{Tool: noticeTool, Text: "other", At: now.Add(-10 * time.Minute)},
		{Tool: superviseTool, Urgent: true, Text: "soon", At: now.Add(-4 * time.Minute)},
	}
	if i, wait := b.pickLocked("conv1", now, false, false); i != -1 || wait != time.Minute {
		t.Fatalf("pick %d, wait %s", i, wait)
	}
	if i, wait := b.pickLocked("conv1", now.Add(time.Minute), false, false); i != 1 || wait != 0 {
		t.Fatalf("after the decision's hold: pick %d, wait %s", i, wait)
	}
	b.frontLocked("conv1", 1)
	if q := b.st.Queue["conv1"]; q[0].Text != "soon" || q[1].Text != "other" {
		t.Fatalf("the picked message is not at the head: %+v", q)
	}
}

// End to end: while the owner's round runs, even a decision that has waited its time stays queued; once the round is
// seen over, the decision goes in first by rank and the ordinary message waits (#6394).
func TestDecisionGoesInWhileTheOwnerKeepsTalking(t *testing.T) {
	s, f := newQuietService(t)
	presenceTimes(&s.relays, time.Hour, 150*time.Millisecond)
	ownerTurnTimes(&s.relays, time.Hour, time.Hour)
	stopHolds(t, s)
	ctx := context.Background()
	session := func(status string) proto.Session {
		return proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: status}
	}
	s.UserSpoke(ctx, SessionRef{MachineID: "server", SessionID: "conv1"})
	s.relayOrQueue(ctx, "conv1", relayMsg{From: "c2", FromTitle: "Research", Tool: noticeTool, Text: "ordinary", At: time.Now().UTC()})
	s.relayOrQueue(ctx, "conv1", relayMsg{From: "t1", Tool: askAnswerTool, Text: "the late answer", At: time.Now().UTC()})
	if q, sent := s.queuedFor("conv1"), f.sentTo("conv1"); q != 2 || sent != 0 {
		t.Fatalf("at first: %d queued, %d sent", q, sent)
	}
	// Move the queued messages past the old 150 ms decision cap, without a wall-clock sleep. The owner's round must
	// hold both until its own round is seen over.
	s.relays.mu.Lock()
	for i := range s.relays.st.Queue["conv1"] {
		m := &s.relays.st.Queue["conv1"][i]
		m.At = m.At.Add(-time.Second)
		m.QueuedAt = m.QueuedAt.Add(-time.Second)
	}
	s.relays.mu.Unlock()
	s.drainRelays("server", []proto.Session{session(proto.StatusIdle)})
	if sent := f.sentTo("conv1"); sent != 0 {
		t.Fatalf("the gate let %d message(s) in while the owner's round ran", sent)
	}
	// The round runs, then ends: the next drain takes the decision first.
	s.setSessions("server", []proto.Session{session(proto.StatusWorking)})
	waitFor(t, "the round shown working", func() bool {
		s.relays.mu.Lock()
		defer s.relays.mu.Unlock()
		return s.relays.ownerTurns["conv1"].working
	})
	s.setSessions("server", []proto.Session{session(proto.StatusIdle)})
	waitFor(t, "the decision after the round", func() bool {
		return len(f.notices()) == 1 && s.queuedFor("conv1") == 1
	})
	if n := f.notices(); len(n) != 1 || !strings.Contains(n[0], "the late answer") || s.queuedFor("conv1") != 1 {
		t.Fatalf("sent %q, %d still queued", n, s.queuedFor("conv1"))
	}
}

// A supervision message or task notice that takes a queued one's place has waited since the first queued, for its
// hold and for its queue wait alike; one that only now waits on a decision counts its hold from now, and its queue
// wait still from when the first queued.
func TestReplacedQueuedMessageKeepsItsWait(t *testing.T) {
	s, _ := newQuietService(t)
	presenceTimes(&s.relays, 2*time.Minute, 5*time.Minute)
	first := time.Now().Add(-4 * time.Minute).UTC()
	s.queueRelay("conv1", relayMsg{From: superviseTool, Tool: superviseTool, Urgent: true, Text: "one"})
	s.queueRelay("conv1", relayMsg{From: "t1", Tool: noticeTool, State: "needs", Text: "needs"})
	s.queueRelay("conv1", relayMsg{From: "t2", Tool: noticeTool, State: "done", Text: "done"})
	s.relays.mu.Lock()
	for i := range s.relays.st.Queue["conv1"] {
		s.relays.st.Queue["conv1"][i].QueuedAt = first // they queued 4 minutes ago
	}
	s.relays.mu.Unlock()
	before := time.Now()
	if !s.replaceQueuedSupervise("conv1", relayMsg{From: superviseTool, Tool: superviseTool, Urgent: true, Text: "both", At: before.UTC()}) {
		t.Fatal("not replaced")
	}
	if !s.replaceQueuedNotice("conv1", relayMsg{From: "t1", Tool: noticeTool, State: "failed", Text: "failed", At: before.UTC()}) {
		t.Fatal("notice not replaced")
	}
	if !s.replaceQueuedNotice("conv1", relayMsg{From: "t2", Tool: noticeTool, State: "needs", Text: "now needs", At: before.UTC()}) {
		t.Fatal("second notice not replaced")
	}
	b := &s.relays
	b.mu.Lock()
	defer b.mu.Unlock()
	q := b.st.Queue["conv1"]
	if len(q) != 3 || q[0].Text != "both" || !q[0].Urgent || q[1].Text != "failed" || q[2].Text != "now needs" {
		t.Fatalf("queue: %+v", q)
	}
	for i, m := range q {
		if !m.QueuedAt.Equal(first) || m.Depth != i+1 {
			t.Fatalf("message %d lost when the first queued (its queue wait): %+v", i, m)
		}
	}
	if !q[0].decisionSince().Equal(first) || !q[1].decisionSince().Equal(first) {
		t.Fatalf("a decision that replaced a decision counts from %s and %s, want %s", q[0].decisionSince(), q[1].decisionSince(), first)
	}
	if since := q[2].decisionSince(); since.Before(before.Add(-time.Second)) || since.After(time.Now()) {
		t.Fatalf("a message that only now waits on a decision counts from %s, want now", since)
	}
	// The owner keeps talking: the two that waited 4 minutes have one more, the new decision its full hold. The
	// owner-turn gate is released here on purpose: these assertions cover the presence-window math underneath it.
	now := time.Now()
	b.ownerSpokeLocked("conv1", now)
	delete(b.ownerTurns, "conv1")
	if h := b.holdLocked("conv1", q[1], now); h <= 0 || h > time.Minute {
		t.Fatalf("the replaced decision is held %s, want at most a minute", h)
	}
	if h := b.holdLocked("conv1", q[2], now); h != 2*time.Minute {
		t.Fatalf("the new decision is held %s, want the owner's 2 minutes", h)
	}
	// A notice that waits on nothing any more takes its place: no decision time is left behind.
	if got := (relayMsg{Tool: noticeTool, State: "done"}).replacing(q[2], now); !got.DecisionAt.IsZero() || !got.QueuedAt.Equal(first) {
		t.Fatalf("an outcome that replaced a decision: %+v", got)
	}
}

func TestUnresolvedSupervisionHeadBlocksLaterReplacement(t *testing.T) {
	for _, tc := range []struct {
		name      string
		doubtful  bool
		withdrawn bool
	}{{"doubtful", true, false}, {"withdrawn", false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newQuietService(t)
			head := relayMsg{From: superviseTool, Tool: superviseTool, Text: "original", Withdrawn: tc.withdrawn}
			if tc.doubtful {
				head.DoubtedAt = time.Now().UTC()
			}
			s.queueRelay("conv1", head)
			s.queueRelay("conv1", relayMsg{From: superviseTool, Tool: superviseTool, Text: "later"})
			before := append([]relayMsg(nil), s.relays.st.Queue["conv1"]...)
			if s.replaceQueuedSupervise("conv1", relayMsg{From: superviseTool, Tool: superviseTool, Text: "merged replacement"}) {
				t.Fatal("a later message was replaced while the original send's outcome stayed unresolved")
			}
			got := s.relays.st.Queue["conv1"]
			if len(got) != len(before) || got[0] != before[0] || got[1] != before[1] {
				t.Fatalf("queue changed while the original send's outcome stayed unresolved: %+v", got)
			}
		})
	}
}

// A message that goes in ahead of earlier ones by its rank records its own queue wait and the queue's length when
// it was added; those it passed record theirs when they go in, the longer for it.
func TestQueueWaitOfReRankedMessages(t *testing.T) {
	s, f := newQuietService(t)
	s.queueRelay("conv1", relayMsg{From: "c2", FromTitle: "Research", Tool: "fixture", Text: "ordinary"})
	s.queueRelay("conv1", relayMsg{From: "t1", Tool: noticeTool, State: "done", Text: "report"})
	s.queueRelay("conv1", relayMsg{From: "t4", Tool: askAnswerTool, Text: "answer"})
	now := time.Now().UTC()
	s.relays.mu.Lock()
	for i, ago := range []time.Duration{30 * time.Minute, 20 * time.Minute, 10 * time.Minute} {
		s.relays.st.Queue["conv1"][i].QueuedAt = now.Add(-ago)
	}
	s.relays.mu.Unlock()
	idle := []proto.Session{{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle}}
	for i := range 3 {
		s.drainRelays("server", idle)
		waitFor(t, "the next queue wait", func() bool { return len(availEvents(s, queueWaitEvent)) == i+1 })
	}
	if n := f.notices(); len(n) != 3 || !strings.Contains(n[0], "answer") || !strings.Contains(n[1], "report") || !strings.Contains(n[2], "ordinary") {
		t.Fatalf("went in as %q", n)
	}
	for i, want := range []struct {
		kind  string
		depth int
		wait  float64
	}{{preempt.Notice, 3, 600}, {preempt.Notice, 2, 1200}, {preempt.Notice, 1, 1800}} {
		e := availEvents(s, queueWaitEvent)[i]
		if wait, _ := e["wait"].(float64); e["kind"] != want.kind || e["depth"] != want.depth || wait < want.wait || wait > want.wait+30 {
			t.Fatalf("queue wait %d is %v, want %+v", i, e, want)
		}
	}
}

// A manager that restarts with messages held for the owner has no timer for them: the supervision tick hands them on
// once the hold ended, and not before.
func TestHeldRelaysSurviveARestart(t *testing.T) {
	st := &memStore{}
	s, f := newQuietServiceOn(t, st)
	presenceTimes(&s.relays, time.Hour, time.Hour)
	stopHolds(t, s)
	ctx := context.Background()
	s.UserSpoke(ctx, SessionRef{MachineID: "server", SessionID: "conv1"})
	s.relayOrQueue(ctx, "conv1", relayMsg{From: "c2", FromTitle: "Research", Tool: noticeTool, Text: "held", At: time.Now().UTC()})
	if s.queuedFor("conv1") != 1 {
		t.Fatal("not held")
	}
	restarted := withSettings(t, f, New(Options{Hub: f, Store: func() Store { return st }, Logf: testLogf(t)}))
	presenceTimes(&restarted.relays, time.Hour, time.Hour)
	setSettings(t, restarted, func(v *Settings) { v.Main = "conv1" })
	stopHolds(t, restarted)
	if restarted.queuedFor("conv1") != 1 || restarted.relays.st.Spoke["conv1"].IsZero() {
		t.Fatalf("restored: %d queued, spoke %v", restarted.queuedFor("conv1"), restarted.relays.st.Spoke)
	}
	restarted.drainHeldRelays(ctx, time.Now())
	if sent := f.sentTo("conv1"); sent != 0 {
		t.Fatalf("%d sent while the owner still counts as present", sent)
	}
	presenceTimes(&restarted.relays, 0, time.Hour) // the hold is over
	restarted.drainHeldRelays(ctx, time.Now())
	waitFor(t, "the held message after the restart", func() bool { return f.sentTo("conv1") == 1 && restarted.queuedFor("conv1") == 0 })
	restarted.relays.mu.Lock()
	_, kept := restarted.relays.st.Spoke["conv1"]
	restarted.relays.mu.Unlock()
	if kept {
		t.Fatal("the owner's last message is kept after its hold ended and its queue was handed on")
	}
}

func TestConversationFollowUpReachesRunningRuntimeDuringOwnerTurn(t *testing.T) {
	for _, agent := range []string{"agy", "claude", "codex"} {
		t.Run(agent, func(t *testing.T) {
			s, f := newQuietService(t)
			ctx := t.Context()
			f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Agent: agent, Assistant: true, Status: proto.StatusWorking},
				proto.Session{SessionID: "conv2", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
			s.UserSpoke(ctx, SessionRef{MachineID: "server", SessionID: "conv1"})
			result, err := s.sendConversation(ctx, "conv2", "conv1", "follow up with this result")
			if err != nil || !strings.HasPrefix(result, "Sent to") || f.sentTo("conv1") != 1 || s.queuedFor("conv1") != 0 {
				t.Fatalf("result %q, error %v, sent %d, pending %d", result, err, f.sentTo("conv1"), s.queuedFor("conv1"))
			}
		})
	}
}

// While the conversation runs, only what goes into its own input queue may be picked: a message from another
// conversation; every supervision digest waits for the active turn to end.
func TestOnlyNativeFollowUpsAreRetriedWhileRecipientIsWorking(t *testing.T) {
	now := time.Now()
	book := relayBook{rollover: &rollover.Domain{}, st: relayState{Queue: map[string][]relayMsg{
		"conv1": {
			{Tool: noticeTool, State: "needs", At: now},
			{Tool: superviseTool, At: now},
			{Tool: "conversation_send", At: now},
		},
		"conv2": {{Tool: superviseTool, At: now}, {Tool: superviseTool, SentUp: true, At: now}},
		"conv3": {{Tool: superviseTool, At: now}},
	}}}
	book.ownerSpokeLocked("conv1", now)
	for to, want := range map[string]int{"conv1": 2, "conv2": -1, "conv3": -1} {
		if i, wait := book.pickLocked(to, now, true, false); i != want || wait != 0 {
			t.Fatalf("%s: selected %d after %s during the owner's turn, want %d", to, i, wait, want)
		}
	}
}
