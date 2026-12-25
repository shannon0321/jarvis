package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/ownerfence"
	"github.com/shannon0321/jarvis/server/internal/assistant/uplink"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestMainConversationAcceptanceStoresConclusionWithMainReviewer(t *testing.T) {
	s, _, todo, _ := uplinkRequest(t)
	if res, err := runJSON(t, s, "conv1", "task_review", acceptEveryCriterion(todoNow(s, todo.ID))); err != nil {
		t.Fatalf("accepted: %s %v", res, err)
	}
	settled(s)
	a := askOf(s, todo.ID)
	r := todoNow(s, todo.ID).Supervision.LastReview()
	if a == nil || !a.Conclusion || a.Outcome != outcomeDone || r == nil || r.Reviewer != "conv1" {
		t.Fatalf("the conclusion ask or review names the wrong accepter: ask=%+v review=%+v", a, r)
	}
}

// A secret the owner pasted into a member's session is neither queued for the supervisor Agent nor kept by the fence.
// The owner’s "not done" answer protects the worker session against stale supervisory writes.
func TestOwnerAnswerRecordsTheOwnerFence(t *testing.T) {
	s, _, todo, lead := uplinkRequest(t)
	todoEdit := s.todos.Edit()
	todoEdit.Item(todo.ID).Priority = "high"
	todoEdit.Close()
	leadAccepts(t, s, lead, todo.ID)
	mainAcceptsVerified(t, s, todo.ID)
	a := askOf(s, todo.ID)
	if a == nil || !a.AcceptedAt.IsZero() {
		t.Fatalf("no confirmation ask: %+v", a)
	}
	holdDigests(s)
	s.ownerAnswered(todoNow(s, todo.ID), "not done, the screenshots are missing", true)
	member := memberOf(t, s, todo.ID)
	fenced := s.ownerInputs.LastDirectInput(s.ownerInputRef(member.MachineID, member.SessionID))
	if !strings.Contains(fenced.Text, "screenshots are missing") {
		t.Fatalf("the owner fence: %+v", fenced)
	}
}

// requestOfPieces is a request root of the main conversation with two pieces a supervisor Agent supervises.
func requestOfPieces(t *testing.T) (s *Service, f *fakeHub, root Todo, pieces []Todo, lead TodoAgent) {
	t.Helper()
	s, f = newQuietService(t)
	f.hello.Locale = "en"
	f.known["conv1"] = true
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	ctx := context.Background()
	root, err := s.createTodo(ctx, "login rework", "all of it", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"page", "tests"} {
		raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{"title": title, "prompt": title, "machine": "box", "cwd": "/code/app",
			"role": "worker", "part_of": root.ID, "done_when": []string{title + " done"}}}})
		if _, err := s.toolTaskPlan(ctx, "conv1", raw); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "both pieces to run", func() bool { return f.agentCount() == 2 })
	waitFor(t, "both links", func() bool {
		n := 0
		for _, c := range s.todosOf(ctx, "*") {
			if c.PartOf == root.ID && len(c.Agents) == 1 {
				n++
			}
		}
		return n == 2
	})
	wantSupervisors(t, s)
	listAutoAgents(s, f)
	for _, c := range s.todosOf(ctx, "*") {
		if c.PartOf == root.ID {
			pieces = append(pieces, c)
		}
	}
	reviewWaits(t, s, pieces[0].ID)
	waitFor(t, "the request's supervisor", func() bool { _, ok := supervisorAgentOf(s, root.ID); return ok })
	lead, _ = supervisorAgentOf(s, root.ID)
	waitFor(t, "the pieces adopted", func() bool {
		for _, p := range pieces {
			cur := todoNow(s, p.ID)
			if cur.Supervision == nil || cur.Supervision.Supervisor != leaderRef(lead.MachineID, lead.SessionID) {
				return false
			}
		}
		return true
	})
	listAutoAgents(s, f)
	return s, f, root, pieces, lead
}

// A request that waits for the owner on one subtask, or has one that takes an irreversible action, does not end on its
// supervisor Agent's word: that subtask is Main's to close.
func TestSupervisorProofsAloneCannotRollUpAParentWithAnEffect(t *testing.T) {
	s, f, root, pieces, lead := requestOfPieces(t)
	off := closeoutClock(s)
	declareEffect(t, s, pieces[1].ID, "merge")
	for _, p := range pieces {
		leadAccepts(t, s, lead, p.ID)
	}
	s.sendDigest(t.Context())
	*off = 2 * time.Minute
	s.sweepParentCloseout(t.Context())
	if got := todoNow(s, root.ID); got.DoneAt != nil || askOf(s, root.ID) != nil {
		t.Fatalf("premature roll-up: %+v", got)
	}
	messages := strings.Join(f.notices(), "\n")
	if todoNow(s, pieces[0].ID).DoneAt == nil || strings.Contains(messages, pieces[0].ID) {
		t.Fatalf("the ordinary subtask is not closed, or Main was woken for it: %q", messages)
	}
	if !strings.Contains(messages, pieces[1].ID) || !todoNow(s, pieces[1].ID).AwaitingMain() {
		t.Fatalf("missing review of %s: %q", pieces[1].ID, messages)
	}
}

// declareEffect has the plan of to-do id declare that it takes action.
func declareEffect(t *testing.T, s *Service, id, action string) {
	t.Helper()
	todo := todoNow(s, id)
	plan, i, err := s.currentPlanAssignment(t.Context(), todo)
	if err == nil {
		err = s.patchPlanTask(t.Context(), plan.ID, i, func(p *PlanTask) { p.Effects = append(p.Effects, action) })
	}
	if err != nil {
		t.Fatal(err)
	}
}

// A root whose pieces each already recorded a conclusion ask (the main conversation accepted them) gets none from the roll-up.
func TestARootWhoseAcceptedPiecesEachHadACardGetsNoneFromTheRollUp(t *testing.T) {
	s, f, root, pieces, _ := requestOfPieces(t)
	off := closeoutClock(s)
	n := len(f.notices())
	for _, p := range pieces {
		if res, err := runJSON(t, s, "conv1", "task_review", acceptEveryCriterion(todoNow(s, p.ID))); err != nil {
			t.Fatalf("%s %v", res, err)
		}
	}
	settled(s)
	for _, p := range pieces {
		if a := askOf(s, p.ID); a == nil || !a.Conclusion {
			t.Fatalf("piece %s lacks its conclusion ask: %+v", p.ID, a)
		}
	}
	*off = 2 * time.Minute
	s.sweepParentCloseout(context.Background())
	s.sweepParentCloseout(context.Background())
	if todoNow(s, root.ID).DoneAt == nil {
		t.Fatal("the root did not close")
	}
	settled(s)
	if a := askOf(s, root.ID); a != nil {
		t.Fatalf("the roll-up created a root conclusion ask although every piece had one: %+v", a)
	}
	if got := f.notices()[n:]; len(got) != 0 {
		t.Fatalf("the roll-up woke the conversation above although every piece had a conclusion: %q", got)
	}
}

// A conclusion that cannot be persisted to the Web UI is told to the conversation above once, as on_done would.
func TestACardThatCannotBePostedIsToldToTheConversationAbove(t *testing.T) {
	st := &acceptSaveFailStore{memRepoStore: newMemRepoStore()}
	s, f, todo := conclusionServiceOn(t, st, false)
	bindRepos(st.memRepoStore, todo.ID, "o/r")
	answerGit(f, "", "work")
	wantSupervisors(t, s)
	listAutoAgents(s, f)
	reviewWaits(t, s, todo.ID)
	waitFor(t, "the supervisor Agent", func() bool { cur, _ := s.todoNow(todo.ID); return isMemberSupervised(cur) })
	listAutoAgents(s, f)
	lead, _ := supervisorAgentOf(s, todo.ID)
	st.failAcceptance.Store(true)
	leadAccepts(t, s, lead, todo.ID)
	waitFor(t, "the line above", func() bool { return len(f.notices()) >= 1 })
	settled(s)
	got := f.notices()
	if len(got) != 1 || !strings.Contains(got[0], sigMainCloseout) {
		t.Fatalf("%d messages %q", len(got), got)
	}
}

// A to-do a side conversation planned with on_done "wake" gives that conversation one message, not an ended notice and
// an accepted one.
func TestASideConversationsToDoWithOnDoneWakeGoesToMainForReview(t *testing.T) {
	st := newMemRepoStore()
	s, f := newQuietServiceOn(t, st)
	ctx := context.Background()
	f.known["side"] = true
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle},
		proto.Session{SessionID: "side", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	raw, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{"title": "side job", "prompt": "do it", "machine": "box", "cwd": "/code/app",
		"role": "worker", "done_when": []string{seenFirst, seenLast}, "on_done": "wake"}}})
	if _, err := s.toolTaskPlan(ctx, "side", raw); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the link", func() bool { return len(onlyTodo(s).Agents) == 1 })
	todo := onlyTodo(s)
	if todo.Origin != "side" {
		t.Fatalf("origin %q", todo.Origin)
	}
	bindRepos(st, todo.ID, "o/r")
	answerGit(f, "", "work")
	listAutoAgents(s, f)
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle},
		proto.Session{SessionID: "side", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	s.acceptanceFetcher = testHTTPFetch(passingHTTP)

	deliveryOn(t, s)
	s.setTaskStage(ctx, todo.ID, "review", "https://github.com/o/r/pull/9")
	if _, err := declareChecks(s, todo.ID, bothTyped); err != nil {
		t.Fatal(err)
	}
	n := len(sendsToConversation(f, "side"))
	reviewWaits(t, s, todo.ID)
	s.tasks.outcomeRuns.Wait()
	s.sendDigest(ctx)
	if got := sendsToConversation(f, "conv1"); len(got) != 1 || !strings.Contains(got[0], sigMainCloseout) || len(sendsToConversation(f, "side")) != n {
		t.Fatalf("expected only Main to receive the review: %q", got)
	}
}

func TestOnDoneDoesNotAuthorizeSupervisorCancellation(t *testing.T) {
	s, f, todo, lead := uplinkRequest(t)
	if _, _, err := s.updateSupervision(t.Context(), todo.ID, func(v *Supervision) bool { v.OnDone = uplink.OnDoneWake; return true }); err != nil {
		t.Fatal(err)
	}
	res := leadCall(s, lead, "task_review", withTodo(todo.ID, closeTaskArgs("unwanted", "archived")))
	if !res.IsError || !strings.Contains(resultText(res), "only Main") || todoNow(s, todo.ID).DoneAt != nil || len(f.notices()) != 0 {
		t.Fatalf("supervisor cancellation: %+v", res)
	}
}

// The wake of a to-do closed as cannot-do says that, with the closer's words, not that it was accepted.
func TestTheWakeOfACannotDoTodoSaysItCannotBeDone(t *testing.T) {
	s, _, todo, lead := uplinkRequest(t)
	leadAccepts(t, s, lead, todo.ID)
	mainAcceptsVerified(t, s, todo.ID)
	s.accept.mu.Lock()
	s.accept.asks[todo.ID] = &acceptAsk{Conclusion: true, Outcome: outcomeCannot, Reason: "the vendor has no API", AskedAt: time.Now()}
	s.accept.mu.Unlock()
	e, ok := s.acceptedDigestEntry(context.Background(), superviseSignal{Todo: todo.ID, Kind: sigAccepted}, "")
	if !ok || !strings.Contains(e.Detail, "cannot be done") || !strings.Contains(e.Detail, "the vendor has no API") || strings.Contains(e.Detail, "Accepted") {
		t.Fatalf("%v %q", ok, e.Detail)
	}
}

// The conversation above cancelling its own to-do is not told of it.
func TestOnDoneDoesNotTellTheConversationThatCancelledItself(t *testing.T) {
	s, f := newQuietServiceOn(t, nil)
	todo := onBoxTask(t, s, "s1", "conv1", false, "a", "b")
	if _, _, err := s.updateSupervision(context.Background(), todo.ID, func(v *Supervision) bool { v.OnDone = uplink.OnDoneWake; return true }); err != nil {
		t.Fatal(err)
	}
	if res, err := runJSON(t, s, "conv1", "task_review", map[string]any{"todo_id": todo.ID, "close": map[string]any{"outcome": "unwanted", "why": "not needed"}}); err != nil {
		t.Fatalf("%s %v", res, err)
	}
	settled(s)
	if got := f.notices(); len(got) != 0 {
		t.Fatalf("the canceller was told: %q", got)
	}
}

// An input the supervisor never read keeps blocking after a day while the member's to-do is open, and goes once it is not.
func TestAnInputIsKeptPastADayWhileItsTodoIsOpen(t *testing.T) {
	s, _, todo, _ := supervisedLongIDs(t)
	member := memberOf(t, s, todo.ID)
	ref := s.ownerInputRef(member.MachineID, member.SessionID)
	s.ownerInputs.Record(ref, ownerfence.Input{At: time.Now().Add(-72 * time.Hour), Text: "stop", ByOwner: true})
	s.ownerInputs.Record(s.ownerInputRef("box", "elsewhere"), ownerfence.Input{At: time.Now().Add(-72 * time.Hour), Text: "old", ByOwner: true}) // prunes
	if got := s.ownerInputs.Latest(ref); got.Text != "stop" {
		t.Fatalf("the input of an open to-do was pruned: %+v", got)
	}
	if got := s.ownerInputs.Latest(s.ownerInputRef("box", "elsewhere")); got.Seq != 0 {
		t.Fatalf("an old input nobody works on was kept: %+v", got)
	}
}
