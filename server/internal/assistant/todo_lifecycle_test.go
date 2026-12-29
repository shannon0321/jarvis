package assistant

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"encoding/json"
	"github.com/shannon0321/jarvis/server/internal/assistant/conditions"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"slices"
)

// mainWaitsOn parks to-do id for an hour from main conversation conv1.
func mainWaitsOn(t *testing.T, s *Service, id string) {
	t.Helper()
	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	if _, err := runJSON(t, s, "conv1", "task_review", withTodo(id, waitTaskArgs("The bank answers", until, ""))); err != nil {
		t.Fatalf("wait: %v", err)
	}
}

// A personal to-do Main only waited on completes with todo_update: there is no work to accept.
func TestAPersonalTodoThatWasWaitedOnCompletes(t *testing.T) {
	s, _ := newQuietServiceOn(t, todoTestDB(t))
	own, err := s.createPlainTodo(t.Context(), "Renew the passport", "", managerstore.TodoEdit{})
	if err != nil {
		t.Fatal(err)
	}
	mainWaitsOn(t, s, own.ID)
	cur := todoNow(s, own.ID)
	if cur.Supervision == nil || cur.Supervision.Parking() == nil {
		t.Fatalf("the wait left no ledger: %+v", cur.Supervision)
	}
	if !plainTodoCompletion(cur) {
		t.Fatal("the owner's Complete is hidden behind an acceptance nobody can give")
	}
	if _, err := runJSON(t, s, "conv1", "todo_update", map[string]any{"id": own.ID, "state": "done"}); err != nil {
		t.Fatalf("todo_update done: %v", err)
	}
	if got := todoNow(s, own.ID); got.DoneAt == nil {
		t.Fatal("the to-do stayed open")
	}
}

// An acceptance or a close of a concern says what does close it, and writes nothing.
func TestAReviewDoesNotCloseAConcern(t *testing.T) {
	s, _ := newQuietServiceOn(t, todoTestDB(t))
	concern, err := s.createConcern(t.Context(), "Why did the build slow down?", "", managerstore.TodoEdit{})
	if err != nil {
		t.Fatal(err)
	}
	mainWaitsOn(t, s, concern.ID)
	before := todoNow(s, concern.ID)
	for name, args := range map[string]map[string]any{
		"accept": {"accept": map[string]any{}},
		"close":  {"close": map[string]any{"outcome": "unwanted", "why": "No longer matters"}},
	} {
		res, err := runJSON(t, s, "conv1", "task_review", withTodo(concern.ID, args))
		if err == nil || !strings.Contains(err.Error(), "todo_update state done and a report") {
			t.Fatalf("%s: %q, %v", name, res, err)
		}
	}
	after := todoNow(s, concern.ID)
	if after.DoneAt != nil || after.ClosedForGood() || len(after.Supervision.Reviews) != len(before.Supervision.Reviews) ||
		after.Supervision.State != before.Supervision.State {
		t.Fatalf("a refused review changed the concern: %+v", after.Supervision)
	}
}

// An Agent's execution pause, the review its stop waited for and what it asked end with its assignment: the Agent named to
// take the to-do over is watched like any other.
func TestTakingATodoOverEndsThePreviousAgentsHoldReviewAndQuestion(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	holdDigests(s)
	root := onBoxTask(t, s, "paused01", "conv1", false, "It is published")
	f.setSessions("box", boxAgent("paused01"), boxAgent("next0001"))
	asked := time.Now().UTC()
	if _, _, err := s.updateSupervision(t.Context(), root.ID, func(v *Supervision) bool {
		v.State, v.Escalation = reviewPending, supervision.Escalate(upReportQuestion, "Which branch?", "box/paused01", asked)
		return v.Control.SetExecution(assistantwire.ExecutionPause{Machine: "box", Session: "paused01", At: asked, Count: 60, Limit: 60})
	}); err != nil {
		t.Fatal(err)
	}
	if cur := todoNow(s, root.ID); cur.Supervision.ControlPhaseFor(cur) != supervision.WaitingHuman {
		t.Fatal("the pause does not hold its own Agent")
	}
	if _, err := giveTask(t, s, "conv1", "next0001", "Continue the existing task.", map[string]any{"todo_id": root.ID, "done_when": []string{"It is published"}}); err != nil {
		t.Fatal(err)
	}
	cur := todoNow(s, root.ID)
	if got := cur.Supervision.ControlPhaseFor(cur); got != supervision.Running || cur.Supervision.State != "" || cur.Supervision.Escalation != nil {
		t.Fatalf("phase %s, state %q, question %+v after another Agent took it over", got, cur.Supervision.State, cur.Supervision.Escalation)
	}
	if e := storedEscalation(t, s, root.ID); e != nil {
		t.Fatalf("the earlier Agent's question survived on disk: %v", e)
	}
	if stop := (superviseSignal{Todo: root.ID, Kind: sigWorkerStopped, Session: "next0001", Epoch: cur.Supervision.Epoch(cur)}); !stop.currentEpoch(cur) {
		t.Fatal("the new Agent's stop is still dropped")
	}
}

// A card holds its to-do only while the Agent that shows it is assigned there, and a check that came due meanwhile fires
// once the card is gone. Nothing of it is written into the ledger.
func TestACardHoldsItsTodoOnlyWhileItsAgentIsAssigned(t *testing.T) {
	s, _, todo := newSupervisedServiceOn(t, todoTestDB(t))
	due := time.Now().Add(-time.Minute).UTC()
	if _, _, err := s.updateSupervision(t.Context(), todo.ID, func(v *Supervision) bool { v.NextCheckAt = &due; return true }); err != nil {
		t.Fatal(err)
	}
	worker := todoNow(s, todo.ID).Agents[0]
	card := func(id string) proto.Interaction {
		ix := proto.Interaction{ID: id, Kind: proto.IxPermission, MachineID: worker.MachineID, SessionID: worker.SessionID, CreatedAt: time.Now().UTC()}
		s.fleet.mu.Lock()
		s.ixMapLocked()[id] = &pending{ix: ix}
		s.fleet.mu.Unlock()
		return ix
	}
	phase := func() string { cur := todoNow(s, todo.ID); return cur.Supervision.ControlPhaseFor(cur) }
	checks := func() int { return len(watchSignals(todoNow(s, todo.ID), nil, time.Now())) }
	ledger := todoNow(s, todo.ID).Supervision.Row(todo.ID)

	card("first")
	if phase() != supervision.WaitingHuman || checks() != 0 {
		t.Fatalf("phase %s with %d checks while the card waits", phase(), checks())
	}
	s.finishInteraction("first")
	if phase() != supervision.Running || checks() != 1 {
		t.Fatalf("phase %s with %d checks after the card", phase(), checks())
	}
	card("second")
	if err := s.releaseStoppedAgents(t.Context(), todo.ID, []TodoAgent{worker}); err != nil {
		t.Fatal(err)
	}
	if phase() != supervision.Running {
		t.Fatalf("phase %s: the card of a released Agent still holds the to-do", phase())
	}
	if got := todoNow(s, todo.ID).Supervision.Row(todo.ID); string(got.Control) != string(ledger.Control) {
		t.Fatalf("the card was copied into the ledger: %s", got.Control)
	}
}

// Nothing writes a to-do when a card or a watch of its Agent begins or ends, yet its row on the apps says so: each of them
// has the changed rows sent, and the row is the one from before once it is over.
func TestAHoldNothingWritesReachesThePushedRow(t *testing.T) {
	s, _, todo := newSupervisedServiceOn(t, todoTestDB(t))
	s.supervise.digestMu.Lock() // Keep the supervisor turn separate from the hold transition.
	defer s.supervise.digestMu.Unlock()
	worker, ctx := todoNow(s, todo.ID).Agents[0], t.Context()
	todosTold(t, s)
	var pushes atomic.Int32 // the pusher's goroutine counts, the steps read
	s.tpush.mu.Lock()
	s.tpush.after = func(_ time.Duration, send func()) { pushes.Add(1); send() }
	s.tpush.mu.Unlock()
	row := func() string {
		rows, _, err := s.todoRows(ctx)
		i := slices.IndexFunc(rows, func(r proto.Row) bool { return r.ID == todo.ID })
		if err != nil || i < 0 {
			t.Fatalf("no row: %v", err)
		}
		return string(rows[i].Row)
	}
	free := row()
	step := func(what string, held bool, do func()) {
		t.Helper()
		told := pushes.Load()
		do()
		if got := row(); pushes.Load() == told || (got != free) != held {
			t.Fatalf("%s: %d pushes, held=%v, row %s", what, pushes.Load()-told, held, got)
		}
	}
	step("card", true, func() {
		ix := proto.Interaction{ID: "ix_open", Kind: proto.IxPermission, MachineID: worker.MachineID, SessionID: worker.SessionID, CreatedAt: time.Now().UTC()}
		s.fleet.mu.Lock()
		s.ixMapLocked()[ix.ID] = &pending{ix: ix, done: make(chan proto.Resolution, 1)}
		s.fleet.mu.Unlock()
		s.announce(ix)
	})
	step("answer", false, func() { s.finishInteraction("ix_open") })
	owner, id := conditionHost{s}.owner(worker.MachineID, worker.SessionID), ""
	step("watch", true, func() {
		w, _, err := s.conditions.Register(ctx, owner, conditions.Probe{ConditionProbe: proto.ConditionProbe{Kind: "webhook"}}, time.Hour, false)
		if err != nil {
			t.Fatal(err)
		}
		id = w.ID
	})
	step("cancel", false, func() {
		if err := s.conditions.Cancel(ctx, owner, id); err != nil {
			t.Fatal(err)
		}
	})
}

// Every way to close a to-do ends everything it stood on in one step: its park, its check, its Agent's card and the
// decision only it could use. Reopened, it is at work, and nothing from before comes back.
func TestEveryCloseEndsWhereTheTodoStood(t *testing.T) {
	for name, end := range map[string]struct {
		state string
		do    func(t *testing.T, s *Service, id string) error
	}{
		"by the owner": {"", func(t *testing.T, s *Service, id string) error {
			done := true
			_, err := s.editTodo(t.Context(), id, managerstore.TodoEdit{Done: &done})
			return err
		}},
		"by the hub": {"", func(t *testing.T, s *Service, id string) error {
			_, err := s.autoDoneTodo(t.Context(), id, "Every piece is done", time.Now())
			return err
		}},
		"accepted": {reviewAccepted, func(t *testing.T, s *Service, id string) error {
			_, err := runJSON(t, s, "conv1", "task_review", acceptEveryCriterion(todoNow(s, id)))
			return err
		}},
		"cancelled": {reviewCancelled, func(t *testing.T, s *Service, id string) error {
			_, err := runJSON(t, s, "conv1", "task_review", withTodo(id, closeTaskArgs("unwanted", "No longer needed")))
			return err
		}},
	} {
		t.Run(name, func(t *testing.T) {
			database := todoTestDB(t)
			s, _, todo := newSupervisedServiceOn(t, database)
			mainWaitsOn(t, s, todo.ID)
			worker := todoNow(s, todo.ID).Agents[0]
			card := proto.Interaction{ID: "ix_open", Kind: proto.IxPermission, MachineID: worker.MachineID, SessionID: worker.SessionID, CreatedAt: time.Now().UTC()}
			s.fleet.mu.Lock()
			s.ixMapLocked()[card.ID] = &pending{ix: card, done: make(chan proto.Resolution, 1)}
			s.fleet.mu.Unlock()
			if err := database.DecisionTransaction(t.Context(), func(tx *managerstore.DecisionTx) error {
				return tx.InsertDecision(managerstore.ExternalDecision{ID: "dec_1", Source: "ci", DedupeKey: "k", State: "pending", Epoch: 1, TodoID: todo.ID,
					Card: json.RawMessage(`{"title":"Retry?"}`), CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()})
			}); err != nil {
				t.Fatal(err)
			}
			if err := end.do(t, s, todo.ID); err != nil {
				t.Fatal(err)
			}
			closed := todoNow(s, todo.ID)
			if v := closed.Supervision; closed.DoneAt == nil || v.State != end.state || v.Parking() != nil || v.NextCheckAt != nil {
				t.Fatalf("closed at a position: %+v", v)
			}
			waitFor(t, "the open card to end", func() bool { _, open := s.pendingIx(card.ID); return !open })
			if r, ok, err := database.ExternalDecision(t.Context(), "dec_1"); err != nil || !ok || r.State != "withdrawn" {
				t.Fatalf("its decision still waits for the owner: %+v, %v", r, err)
			}
			restarted := newServiceOn(t, newFakeHub(), database)
			if err := restarted.ensureTodosLoaded(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := todoNow(restarted, todo.ID); got.DoneAt == nil || got.ReviewState() != end.state || got.Supervision.NextCheckAt != nil {
				t.Fatalf("stored: %+v", got.Supervision)
			}
			if err := s.reopenTodo(t.Context(), todo.ID); err != nil {
				t.Fatal(err)
			}
			if got := todoNow(s, todo.ID); got.ReviewState() != "" || got.Supervision.ControlPhaseFor(got) != supervision.Running || got.Supervision.NextCheckAt != nil {
				t.Fatalf("reopened where it stood: %+v", got.Supervision)
			}
		})
	}
}

// What waited for a superseded to-do waits for its successor, in the same write; the successor never waits for itself.
func TestDependentsFollowASupersededTodo(t *testing.T) {
	ctx, database := t.Context(), todoTestDB(t)
	s, _, old := plannedTask(t, database)
	create := func(title string, after ...string) Todo {
		t.Helper()
		made, err := s.createPlainTodo(ctx, title, "", managerstore.TodoEdit{After: &after})
		if err != nil {
			t.Fatal(err)
		}
		return made
	}
	dependent := create("Announce it", old.ID)
	successor := create("Do it another way", old.ID, dependent.ID)
	if _, err := s.putTaskBrief(ctx, briefRecord{StartedBy: briefByOwner, Conversation: "conv1", Goal: "Do it another way"}, successor.ID); err != nil {
		t.Fatal(err)
	}
	later := create("Clean up", dependent.ID, old.ID)
	follow, err := s.writeClose(ctx, old.ID, managerstore.Close{By: managerstore.DoneBySuperseded, Successor: successor.ID}, nil)
	if err != nil || follow == nil {
		t.Fatalf("supersede: %v", err)
	}
	follow(ctx)
	rows, err := database.ListTodos(ctx)
	if err != nil {
		t.Fatal(err)
	}
	stored := map[string][]string{}
	for _, r := range rows {
		stored[r.ID] = r.After
	}
	for id, want := range map[string][]string{
		later.ID:     {dependent.ID, successor.ID},
		dependent.ID: {}, // the successor waits for it: waiting back would never end
		successor.ID: {dependent.ID},
	} {
		if got := todoNow(s, id).After; !slices.Equal(got, want) || !slices.Equal(stored[id], want) {
			t.Errorf("%s waits for %v (stored %v), want %v", todoNow(s, id).Title, got, stored[id], want)
		}
	}
}
