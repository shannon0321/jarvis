package assistant

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/membership"
	"github.com/shannon0321/jarvis/server/internal/assistant/repositorystore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A rework puts the member's part back to work and starts its estimate clock again: it is not due at once because it
// was linked long ago.

// A review or a park that ends gives the member back the time it was waiting.

// A join without an estimate has none of its own: it follows the to-do's, and is not told "about 60 minutes".
func TestAJoinWithoutAnEstimateFollowsTheTodosClock(t *testing.T) {
	s, f, todo := memberRequest(t)
	m := joinMember(t, s, f, todo, map[string]any{"title": "web side"})
	if m.Assignment == nil || m.Assignment.ExpectMinutes != 0 {
		t.Fatalf("assignment: %+v", m.Assignment)
	}
	if todoWorkingMembers(todoNow(s, todo.ID))[1].OwnClock() {
		t.Fatal("the member has a clock of its own")
	}
	f.mu.Lock()
	start := f.starts[len(f.starts)-1]
	f.mu.Unlock()
	prompt, _ := start["prompt"].(string)
	if strings.Contains(prompt, "about 60 minutes") || strings.Contains(prompt, "minutes") && strings.Contains(prompt, "Your part") && strings.Contains(prompt, "about") {
		t.Fatalf("the member is told an estimate:\n%s", prompt)
	}
}

// A member's estimate that a supervision message carried is told for good: not on the next tick, not after 30 minutes
// and not after a restart (the part keeps the mark, as the to-do's own clock does).

// A member that reported its part done and went idle is not stalled, idle or without progress while another member
// works: its silence is the end of its part. When it works on, or when it is the only one left, it is watched as ever.

// durableSignalIDs are the ids of the signals the durable outbox holds, sorted.
func durableSignalIDs(s *Service) []string {
	r := &s.relays
	r.mu.Lock()
	defer r.mu.Unlock()
	s.relayLocked(context.Background())
	var ids []string
	for id := range r.st.SupervisePending {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// raiseFor queues an idle, a report and a question for the member session of todo.
func raiseFor(s *Service, todo, machine, session string) {
	for _, g := range []superviseSignal{
		{Kind: sigWorkerStopped, Key: "i@" + session},
		{Kind: sigWorkerInput, Report: upReportQuestion, Key: "q@" + session},
		{Kind: sigWorkerInput, Report: upReportQuestion, Key: "n@" + session},
	} {
		g.Todo, g.Machine, g.Session = todo, machine, session
		g.NotBefore = time.Now().Add(time.Hour)
		s.signal(g)
	}
}

// leavingMemberCase is two members on a database, each with signals waiting, in memory and in the durable outbox.
func leavingMemberCase(t *testing.T) (s *Service, f *fakeHub, todo Todo, second TodoAgent) {
	t.Helper()
	s, f, todo = memberRequestOn(t, todoTestDB(t))
	holdDigests(s)
	second = joinMember(t, s, f, todo, map[string]any{"title": "web side"})
	raiseFor(s, todo.ID, "box", firstAgent)
	raiseFor(s, todo.ID, "mac", second.SessionID)
	if got := durableSignalIDs(s); len(got) != 4 {
		t.Fatalf("both members' signals are durable: %v", got)
	}
	return s, f, todo, second
}

// requireOnlyTheStayer: of the member signals only the one of session is left, with the ids of a to-do with one member,
// in memory, in the durable outbox and after a restart.
func requireOnlyTheStayer(t *testing.T, s *Service, todo, stayer string) {
	t.Helper()
	want := []string{todo + "|worker_input:question", todo + "|worker_stopped"}
	if got := waitingSignalIDs(s); !slices.Equal(got, want) {
		t.Fatalf("in memory: %v, want %v", got, want)
	}
	if got := durableSignalIDs(s); !slices.Equal(got, want) {
		t.Fatalf("in the outbox: %v, want %v", got, want)
	}
	simulateSupervisionRestart(t, s)
	s.restoreSupervisePending(context.Background())
	if got := waitingSignalIDs(s); !slices.Equal(got, want) {
		t.Fatalf("after a restart: %v, want %v", got, want)
	}
	s.supervise.mu.Lock()
	defer s.supervise.mu.Unlock()
	for id, g := range s.supervise.Pending {
		if g.Session != stayer || g.Members {
			t.Fatalf("%s is about %s (members %v), want %s alone", id, g.Session, g.Members, stayer)
		}
	}
}

// A member released with the Agent that takes the to-do over loses its waiting signals too, and a signal that was
// queued anyway renders nothing for a session that is no longer a working member.
func TestAReleasedMembersSignalsGoAndNothingIsRenderedForIt(t *testing.T) {
	s, _, todo, second := leavingMemberCase(t)
	ctx := context.Background()
	if err := s.releaseStoppedAgents(ctx, todo.ID, []TodoAgent{todoNow(s, todo.ID).Agents[0]}); err != nil {
		t.Fatal(err)
	}
	requireOnlyTheStayer(t, s, todo.ID, second.SessionID)
	for _, kind := range []string{sigWorkerStopped, sigWorkerInput, sigWorkerInput, sigWorkerStopped} {
		g := superviseSignal{Todo: todo.ID, Kind: kind, Machine: "box", Session: firstAgent, Key: "late", Report: upReportQuestion, Members: true}
		if e, ok := s.digestEntry(ctx, g, ""); ok {
			t.Fatalf("%s of a released member is rendered: %+v", kind, e)
		}
	}
}

// needs_you and its question are about one session: a stale needs_you of one member is not told while only another
// waits, and each is told with its own question.
func TestNativeQuestionsBelongToTheMemberThatAsked(t *testing.T) {
	s, f, todo := memberRequest(t)
	m := joinMember(t, s, f, todo, map[string]any{"title": "web side"})
	ctx := t.Context()
	var signals []superviseSignal
	for i, member := range []struct{ machine, session, text string }{
		{"box", firstAgent, "Which branch is the base?"},
		{"mac", m.SessionID, "Which key do I use?"},
	} {
		ix := askOn(fmt.Sprintf("ix-member-%d", i), member.text, false, "One", "Two")
		ix.MachineID, ix.SessionID = member.machine, member.session
		putPending(s, &pending{ix: ix, route: &askRoute{todo: todo.ID, to: "conv1"}, done: make(chan proto.Resolution, 1)})
		g := superviseSignal{Todo: todo.ID, Kind: sigWorkerInput, Key: ix.ID, To: "conv1", Machine: member.machine, Session: member.session}
		signals = append(signals, g)
		e, ok := s.digestEntry(ctx, g, "")
		if !ok || len(e.Asks) != 1 || e.Asks[0].ID != ix.ID || !strings.Contains(e.Asks[0].Text, member.text) {
			t.Fatalf("the input does not identify its question: %+v", e)
		}
	}
	s.fleet.mu.Lock()
	s.fleet.interactions[signals[0].Key].claimed = true
	s.fleet.mu.Unlock()
	if _, ok := s.digestEntry(ctx, signals[0], ""); ok {
		t.Fatal("the answered question was rendered again")
	}
	if _, ok := s.digestEntry(ctx, signals[1], ""); !ok {
		t.Fatal("answering one question hid the other")
	}
}

// twoMembersWithPRs is a to-do of two members that each reported its own pull request (the first one's, then the
// second one's, which is the newest on the to-do): the first Agent stopped (unread), the second works.
func twoMembersWithPRs(t *testing.T) (*Service, *fakeHub, Todo, TodoAgent) {
	t.Helper()
	s, f, todo := memberRequest(t)
	holdDigests(s)
	m := joinMember(t, s, f, todo, map[string]any{"title": "web side"})
	memberReportPR(t, s, "box", firstAgent, upReportProgress, "opened the PR for the app side", "https://github.com/o/r/pull/7")
	memberReportPR(t, s, "mac", m.SessionID, upReportProgress, "opened the PR for the web side", "https://github.com/o/r/pull/8")
	if got := todoNow(s, todo.ID).PRURL; got != "https://github.com/o/r/pull/8" {
		t.Fatalf("the current PR: %q", got)
	}
	f.setSessions("box", proto.Session{SessionID: firstAgent, MachineID: "box", Status: proto.StatusDone, State: proto.StateUnread, Agent: "claude", Cwd: "/code/app", UpdatedAt: time.Now()})
	f.setSessions("mac", proto.Session{SessionID: m.SessionID, MachineID: "mac", Status: proto.StatusWorking, State: proto.StateWorking, Agent: "claude", Cwd: "/code/web", UpdatedAt: time.Now()})
	return s, f, todoNow(s, todo.ID), m
}

// Words for "the" Agent of a to-do with several members name none: they are refused, and the owner's card reply that
// names no member gets the same target error; one that names a member reaches it alone.
func TestWordsForNoNamedMemberRequireATarget(t *testing.T) {
	s, f, todo, m := twoMembersWithPRs(t)
	ctx := context.Background()
	if _, err := s.sendToTask(ctx, todo, "rework text"); err == nil || !strings.Contains(err.Error(), "several working members") {
		t.Fatalf("sendToTask on two members: %v", err)
	}
	if got := toSession2(f, "mac", m.SessionID) + toSession2(f, "box", firstAgent); strings.Contains(got, "rework text") {
		t.Fatalf("sent to a guess: %q", got)
	}
	if _, err := s.routeToTask(ctx, "conv1", todo.ID, "use the other branch"); err == nil || !strings.Contains(err.Error(), "several working members") {
		t.Fatalf("the card reply: %v", err)
	}
	if got := toSession2(f, "mac", m.SessionID) + toSession2(f, "box", firstAgent); strings.Contains(got, "other branch") {
		t.Fatalf("the card reply went to a member: %q", got)
	}
	if _, err := s.routeToTask(withMember(ctx, m.SessionID), "conv1", todo.ID, "use the web checkout"); err != nil {
		t.Fatal(err)
	}
	if got := toSession2(f, "mac", m.SessionID); !strings.Contains(got, "web checkout") {
		t.Fatalf("the named member was not told: %q", got)
	}
	if got := toSession2(f, "box", firstAgent); strings.Contains(got, "web checkout") {
		t.Fatalf("another member was told: %q", got)
	}
}

// endReviewRun puts a running review of the directory dir on machine into the ledger of todo and ends it with blocking
// findings, as the reviewer's answer does.

// The rework of the independent review reaches the member whose directory it reviewed, and puts that member's part back
// to work (next round, clock restarted); the other member is told nothing.

// A review of a directory no member can be named for sends nothing to a guess: the reviewer hears that the rework did
// not reach an Agent, with the members to name.

// The independent review of a to-do on two computers reviews one directory and says which it did not cover.

// A member that stopped with background work or a scheduled wake has not finished: another member's done report does
// not complete the to-do over it.
func TestAMemberWithBackgroundWorkHasNotFinished(t *testing.T) {
	s, f, todo := memberRequest(t)
	ctx := context.Background()
	holdDigests(s)
	m := joinMember(t, s, f, todo, map[string]any{"title": "web side"})
	idle := proto.Session{SessionID: m.SessionID, MachineID: "mac", Agent: "claude", Status: proto.StatusDone, State: proto.StateUnread, Cwd: "/code/web", UpdatedAt: time.Now()}
	f.setSessions("mac", idle)
	if s.memberDone(ctx, todoNow(s, todo.ID), "box", firstAgent) {
		t.Fatal("a stopped member counts as working")
	}
	idle.Background = []proto.BackgroundTask{{ID: "b1", Kind: "shell", Description: "npm test"}}
	f.setSessions("mac", idle)
	if !s.memberDone(ctx, todoNow(s, todo.ID), "box", firstAgent) {
		t.Fatal("a member with background work was taken as finished")
	}
	idle.Background, idle.Loop = nil, &proto.LoopInfo{Kind: "wakeup", NextAt: time.Now().Add(time.Hour)}
	f.setSessions("mac", idle)
	if !s.memberDone(ctx, todoNow(s, todo.ID), "box", firstAgent) {
		t.Fatal("a member with a scheduled wake was taken as finished")
	}
}

// The resume of a timed-out to-do leaves the supervisor Agent and the members whose part is done alone.

// A to-do run by a planned supervisor Agent whose pieces are open is not judged done because a stray row of its own
// finished a turn: overMembers reads the stray as a member and hides the supervisor, but the pieces are the work.
func TestAStrayRowOnALeaderRunTodoDoesNotLetItBeJudgedDoneWhilePiecesAreOpen(t *testing.T) {
	s, _ := newQuietService(t)
	now := time.Now()
	lead := TodoAgent{MachineID: "server", SessionID: "sup-00001", Source: sourceLeader, LinkedAt: now.Add(-3 * time.Hour)}
	stray := TodoAgent{MachineID: "box", SessionID: "stray-001", Source: "manual", LinkedAt: now.Add(-time.Hour)}
	parent := &Todo{ID: "t_parent", Title: "request", Origin: "conv1", Supervision: &Supervision{Supervisor: "conv1"}, Agents: []TodoAgent{lead, stray}}
	piece := &Todo{ID: "t_piece", Title: "piece", Origin: "conv1", PartOf: "t_parent", Supervision: &Supervision{Supervisor: leaderRef("server", "sup-00001")}}
	todoEdit := s.todos.Edit()
	replaceTestTodoItems(todoEdit, map[string]*Todo{parent.ID: parent, piece.ID: piece})
	todoEdit.SetLoaded(true)
	todoEdit.Close()
	if got := s.doneSkip(*parent, now, true); got != "supervisor" {
		t.Fatalf("with a piece open the stray row's turn is judged: skip %q", got)
	}
	now2 := time.Now()
	todoEdit = s.todos.Edit()
	piece.DoneAt = &now2
	todoEdit.Close()
	if got := s.doneSkip(*parent, now, true); got == "supervisor" {
		t.Fatal("with every piece closed the to-do is never judged")
	}
}

// failAssignStore is the database, with the write of a member's part failing for the next fail writes.
type failAssignStore struct {
	*repositorystore.Store
	fail atomic.Int32 // the next writes that fail
}

// A session linked again to the to-do it was released from starts with no part: the old one (done) is not kept.
func TestASessionLinkedAgainDoesNotKeepItsOldPart(t *testing.T) {
	database := todoTestDB(t)
	s, f, todo := memberRequestOn(t, database)
	ctx := context.Background()
	holdDigests(s)
	m := joinMember(t, s, f, todo, map[string]any{"title": "web side"})
	if err := s.setAssignment(ctx, todo.ID, "mac", m.SessionID, &membership.Assignment{Title: "web side", State: membership.StateDone}); err != nil {
		t.Fatal(err)
	}
	if err := s.releaseStoppedAgents(ctx, todo.ID, []TodoAgent{m}); err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgentWithSource(ctx, todo.ID, "mac", m.SessionID, "web side", "/code/web", "claude", "", "manual", ""); err != nil {
		t.Fatal(err)
	}
	row := func(s *Service) TodoAgent {
		cur := todoNow(s, todo.ID)
		return cur.Agents[slices.IndexFunc(cur.Agents, func(a TodoAgent) bool { return a.SessionID == m.SessionID })]
	}
	if row(s).Assignment != nil {
		t.Fatalf("in memory: %+v", row(s).Assignment)
	}
	again, _ := restartedOn(t, database)
	if row(again).Assignment != nil || !row(again).Active() {
		t.Fatalf("after a restart: %+v", row(again))
	}
}

// An older member whose session was deleted on a computer that answers is taken as taken over by the newer one: it is
// not waited for, so the to-do settles when the members that still exist have (a deleted session cannot finish).
func TestAnOlderMembersDeletedSessionIsNotWaitedFor(t *testing.T) {
	now := time.Now()
	todo := Todo{ID: "t1", Agents: []TodoAgent{
		{MachineID: "box", SessionID: "old-0001", Source: "manual", LinkedAt: now.Add(-3 * time.Hour)},
		{MachineID: "mac", SessionID: "new-0001", Source: "manual", LinkedAt: now.Add(-time.Hour)}}}
	idle := proto.Session{MachineID: "mac", SessionID: "new-0001", Status: proto.StatusIdle, State: proto.StateIdle}
	listed := []proto.Session{idle} // box answered and no longer lists old-0001
	if gone := supersededAgents(todo, listed); !gone[[2]string{"box", "old-0001"}] {
		t.Fatalf("the deleted member is waited for: %v", gone)
	}
	if !taskAgentsSettled(todo, listed) {
		t.Fatal("the to-do cannot settle over a session that no longer exists")
	}
}

// One member with waiting session-bound signals, a second member joins, the manager restarts: the signals are in the
// durable outbox under the ids of a to-do with several members, and each is there once, not also under the old id.
func TestAMembersSignalsAreRekeyedWhenASecondMemberJoinsAlsoAfterARestart(t *testing.T) {
	database := todoTestDB(t)
	s, f, todo := memberRequestOn(t, database)
	holdDigests(s)
	raiseFor(s, todo.ID, "box", firstAgent)
	alone := []string{todo.ID + "|worker_input:question", todo.ID + "|worker_stopped"}
	if got := durableSignalIDs(s); !slices.Equal(got, alone) {
		t.Fatalf("before the join: %v", got)
	}
	joinMember(t, s, f, todo, map[string]any{"title": "web side"})
	var want []string
	for _, g := range []superviseSignal{{Kind: sigWorkerStopped}, {Kind: sigWorkerInput, Report: upReportQuestion}} {
		g.Todo, g.Session, g.Members = todo.ID, firstAgent, true
		want = append(want, g.id())
	}
	slices.Sort(want)
	if got := waitingSignalIDs(s); !slices.Equal(got, want) {
		t.Fatalf("in memory: %v, want %v", got, want)
	}
	if got := durableSignalIDs(s); !slices.Equal(got, want) {
		t.Fatalf("in the outbox: %v, want %v", got, want)
	}
	storedIDs := func(s *Service) []string {
		return slices.Sorted(maps.Keys(storedSupervisePending(t, s)))
	}
	if got := storedIDs(s); !slices.Equal(got, want) {
		t.Fatalf("in PostgreSQL before restart: %v, want %v", got, want)
	}
	// Keep the stored settings and hold digest delivery before the cold inventory load.
	restartedHub := newFakeHub().withMachine()
	restartedHub.known["conv1"] = true
	restartedHub.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	again := newServiceOn(t, restartedHub, database)
	holdDigests(again)
	cleanupSuperviseTimer(t, again)
	ctx := context.Background()
	if err := again.ensureTodosLoaded(ctx); err != nil {
		t.Fatal(err)
	}
	again.restoreSupervisePending(ctx)
	if got := waitingSignalIDs(again); !slices.Equal(got, want) {
		t.Fatalf("after a restart: %v, want %v", got, want)
	}
	again.settleMemberSignals(ctx, todoNow(again, todo.ID))
	if got, durable := waitingSignalIDs(again), durableSignalIDs(again); !slices.Equal(got, want) || !slices.Equal(durable, want) {
		t.Fatalf("settled again after a restart: memory %v, outbox %v, want %v", got, durable, want)
	}
	if got := storedIDs(again); !slices.Equal(got, want) {
		t.Fatalf("in PostgreSQL after restart and settling: %v, want %v", got, want)
	}
}
