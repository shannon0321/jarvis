package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// todoReadyRepoStore augments memStore with in-memory todoRepositoryStore bindings for offline delivery-role tests.
type todoReadyRepoStore struct {
	*memStore
	mu    sync.Mutex
	repos map[string]repository.TaskSet
	err   error
}

func newTodoReadyService(t *testing.T, st Store) (*Service, *fakeHub) {
	t.Helper()
	s, f := newQuietServiceOn(t, st)
	presenceTimes(&s.relays, 0, 0)
	ownerTurnTimes(&s.relays, 0, 0)
	f.hello.PublicURL = "https://persona.example"
	return s, f
}

func sendsToConversation(f *fakeHub, sessionID string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, a := range f.sends {
		if a["session_id"] == sessionID {
			text, _ := a["text"].(string)
			out = append(out, text)
		}
	}
	return out
}

func createRequestAndPiece(t *testing.T, s *Service, origin, title, notes, partOf string, after []string) Todo {
	t.Helper()
	ctx := context.Background()
	var plan managerstore.TodoEdit
	if partOf != "" {
		plan.PartOf = &partOf
	}
	if len(after) > 0 {
		a := append([]string(nil), after...)
		plan.After = &a
	}
	var (
		todo Todo
		err  error
	)
	if origin != "" {
		todo, err = s.createPieceTodo(ctx, origin, title, notes, plan)
	} else {
		todo, err = s.createPlainTodo(ctx, title, notes, plan)
	}
	if err != nil {
		t.Fatalf("create todo %q: %v", title, err)
	}
	return todo
}

func TestTodoAfterReadySinglePrereqTodoCompleteRoutesToMain(t *testing.T) {
	st := &memStore{}
	s, f := newTodoReadyService(t, st)
	ctx := context.Background()

	f.hello.Assistant.CompleteAgentlessTodos = true

	root := createRequestAndPiece(t, s, "conv1", "Batch rollout", "", "", nil)
	pre := createRequestAndPiece(t, s, "conv1", "Batch 1 schema", "", root.ID, nil)
	dep := createRequestAndPiece(t, s, "conv1", "Batch 2 migration", "Launch on box:/code/app with readonly=false", root.ID, []string{pre.ID})

	raw, _ := json.Marshal(map[string]any{"id": pre.ID, "state": "done"})
	if _, err := s.toolTodo(ctx, "server", "conv1", "todo_update", raw); err != nil {
		t.Fatalf("todo_update state done: %v", err)
	}

	waitFor(t, "todo_ready wake to main", func() bool { return len(sendsToConversation(f, "conv1")) == 1 })
	msg := sendsToConversation(f, "conv1")[0]
	for _, want := range []string{
		"signal=todo_ready",
		dep.ID,
		dep.Title,
		"link /todos/" + dep.ID + ")",
		pre.ID,
		pre.Title,
		"Launch on box:/code/app with readonly=false",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("wake message missing %q:\n%s", want, msg)
		}
	}
	// Safety: dependent to-do must remain open with no auto-started Agent.
	afterDep := todoNow(s, dep.ID)
	if afterDep.DoneAt != nil || todoHasActiveAgent(afterDep) {
		t.Fatalf("dependent to-do was silently closed or started: %+v", afterDep)
	}
	if len(f.starts) != 0 {
		t.Fatalf("expected 0 auto-started agents, got %d", len(f.starts))
	}
}

func TestTodoAfterReadyMultiPrereqPartialAndTaskReviewAccepted(t *testing.T) {
	st := &memStore{}
	s, f := newTodoReadyService(t, st)
	ctx := context.Background()

	root := createRequestAndPiece(t, s, "conv1", "Release train", "", "", nil)
	p1 := createRequestAndPiece(t, s, "conv1", "Prereq 1", "", root.ID, nil)
	p2 := createRequestAndPiece(t, s, "conv1", "Prereq 2", "", root.ID, nil)
	p3 := createRequestAndPiece(t, s, "conv1", "Prereq 3 (cancelled)", "", root.ID, nil)
	dep := createRequestAndPiece(t, s, "conv1", "Batch 2 task", "Start after p1 and p2", root.ID, []string{p1.ID, p2.ID})
	depCancelled := createRequestAndPiece(t, s, "conv1", "Depends on cancelled", "", root.ID, []string{p3.ID})

	s.superviseTodo(ctx, p1.ID, "conv1", nil, 0)
	s.superviseTodo(ctx, p2.ID, "conv1", nil, 0)
	s.superviseTodo(ctx, p3.ID, "conv1", nil, 0)

	// Cancelling p3 must NOT satisfy depCancelled: its owner is asked to decide.
	if closed, err := s.closeTodo(ctx, p3.ID, reviewClose(false, "cancelled"), nil); err != nil || !closed {
		t.Fatalf("cancel p3: closed=%v err=%v", closed, err)
	}
	waitFor(t, "the wake for the cancelled prerequisite", func() bool { return len(sendsToConversation(f, "conv1")) == 1 })
	if msg := sendsToConversation(f, "conv1")[0]; !strings.Contains(msg, depCancelled.ID) || !strings.Contains(msg, p3.ID+", cancelled") ||
		strings.Contains(msg, "prerequisites are satisfied") {
		t.Fatalf("the wake for the cancelled prerequisite:\n%s", msg)
	}
	waitForWakeMark(t, st, depCancelled.ID, s.afterOf(ctx, depCancelled).key(depCancelled))
	// Completing only 1 of 2 prerequisites must NOT emit a premature wake.
	if closed, err := s.closeTodo(ctx, p1.ID, reviewClose(true, "accepted"), nil); err != nil || !closed {
		t.Fatalf("accept p1: closed=%v err=%v", closed, err)
	}
	s.sweepTodoAfterReady(ctx)
	requireNoTodoReadyQueued(t, s, "premature wake after partial satisfaction, or the cancellation told twice")
	if got := len(sendsToConversation(f, "conv1")); got != 1 {
		t.Fatalf("premature wake after partial satisfaction, or the cancellation told twice: %v", sendsToConversation(f, "conv1"))
	}

	// Completing the second prerequisite satisfies all after edges of dep (and still not depCancelled).
	if closed, err := s.closeTodo(ctx, p2.ID, reviewClose(true, "accepted"), nil); err != nil || !closed {
		t.Fatalf("accept p2: closed=%v err=%v", closed, err)
	}
	waitFor(t, "multi-prereq todo_ready wake", func() bool { return len(sendsToConversation(f, "conv1")) == 2 })
	msg := sendsToConversation(f, "conv1")[1]
	for _, want := range []string{"signal=todo_ready", dep.ID, p1.ID, p1.Title, p2.ID, p2.Title, "Start after p1 and p2"} {
		if !strings.Contains(msg, want) {
			t.Errorf("multi-prereq wake missing %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, depCancelled.ID) {
		t.Fatalf("cancelled prerequisite unexpectedly woke %s:\n%s", depCancelled.ID, msg)
	}
}

// A deleted prerequisite never closes: before, whatever waited for it waited for good and nobody was told.
func TestADeletedPrerequisiteIsToldToTheDependentsOwnerOnce(t *testing.T) {
	st := &memStore{}
	s, f := newTodoReadyService(t, st)
	ctx := t.Context()
	root := createRequestAndPiece(t, s, "conv1", "Release train", "", "", nil)
	gone := createRequestAndPiece(t, s, "conv1", "Prereq", "", root.ID, nil)
	other := createRequestAndPiece(t, s, "conv1", "Other prereq", "", root.ID, nil)
	dep := createRequestAndPiece(t, s, "conv1", "Dependent", "", root.ID, []string{gone.ID, other.ID})
	if err := s.deleteTodo(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the wake", func() bool { return len(sendsToConversation(f, "conv1")) == 1 })
	if msg := sendsToConversation(f, "conv1")[0]; !strings.Contains(msg, dep.ID) || !strings.Contains(msg, gone.ID+", deleted") || !strings.Contains(msg, "Decide") {
		t.Fatalf("the wake:\n%s", msg)
	}
	waitForWakeMark(t, st, dep.ID, s.afterOf(ctx, dep).key(dep))
	s.sweepTodoAfterReady(ctx)
	requireNoTodoReadyQueued(t, s, "told twice")

	// Taking the deleted one off the list leaves the other: its completion is the ordinary wake.
	after, done := []string{other.ID}, true
	if _, err := s.editTodo(ctx, dep.ID, managerstore.TodoEdit{After: &after}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.editTodo(ctx, other.ID, managerstore.TodoEdit{Done: &done}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the ordinary wake", func() bool { return len(sendsToConversation(f, "conv1")) == 2 })
	if msg := sendsToConversation(f, "conv1")[1]; !strings.Contains(msg, "prerequisites are satisfied") {
		t.Fatalf("the ordinary wake:\n%s", msg)
	}
}

func TestTodoAfterReadySkipsAlreadyStartedDependent(t *testing.T) {
	st := &memStore{}
	s, f := newTodoReadyService(t, st)
	ctx := context.Background()

	root := createRequestAndPiece(t, s, "conv1", "Skip started", "", "", nil)
	pre := createRequestAndPiece(t, s, "conv1", "Prereq", "", root.ID, nil)
	dep := createRequestAndPiece(t, s, "conv1", "Already started dependent", "", root.ID, []string{pre.ID})

	// Link an active Agent to dep before pre completes.
	if err := s.linkTodoAgent(ctx, dep.ID, "box", "agent_dep", "Working on dep", "/code/app", "claude"); err != nil {
		t.Fatalf("linkTodoAgent: %v", err)
	}
	done := true
	if _, err := s.editTodo(ctx, pre.ID, managerstore.TodoEdit{Done: &done}); err != nil {
		t.Fatalf("complete pre: %v", err)
	}
	requireNoTodoReadyQueued(t, s, "already-started dependent received unexpected wake")
	if got := len(sendsToConversation(f, "conv1")); got != 0 {
		t.Fatalf("already-started dependent received unexpected wake: %v", sendsToConversation(f, "conv1"))
	}

	// Also verify delivery-time revalidation: if a dependent gains an active Agent while the signal is gathered,
	// digestEntry drops the stale wake.
	pre2 := createRequestAndPiece(t, s, "conv1", "Prereq 2", "", root.ID, nil)
	dep2 := createRequestAndPiece(t, s, "conv1", "Started during gather", "", root.ID, []string{pre2.ID})
	s.superviseTimes.gather = 5 * time.Second
	if _, err := s.editTodo(ctx, pre2.ID, managerstore.TodoEdit{Done: &done}); err != nil {
		t.Fatalf("complete pre2: %v", err)
	}
	if err := s.linkTodoAgent(ctx, dep2.ID, "box", "agent_dep2", "Started meanwhile", "/code/app", "claude"); err != nil {
		t.Fatalf("linkTodoAgent dep2: %v", err)
	}
	if _, ok := s.digestEntry(ctx, superviseSignal{Todo: dep2.ID, Kind: sigTodoReady, Key: todoReadyKey(dep2), To: "conv1"}, "https://persona.example"); ok {
		t.Fatal("digestEntry did not drop stale todo_ready after dependent gained an active Agent")
	}
}

func TestTodoAfterReadyRestartAndResweepIdempotency(t *testing.T) {
	st := &memStore{}
	s1, f1 := newTodoReadyService(t, st)
	ctx := context.Background()

	root := createRequestAndPiece(t, s1, "conv1", "Restart test", "", "", nil)
	pre := createRequestAndPiece(t, s1, "conv1", "Prereq A", "", root.ID, nil)
	dep := createRequestAndPiece(t, s1, "conv1", "Dependent B", "Launch instructions", root.ID, []string{pre.ID})

	// Complete pre -> emits exactly one wake and persists durable marker.
	done := true
	if _, err := s1.editTodo(ctx, pre.ID, managerstore.TodoEdit{Done: &done}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "first wake", func() bool { return len(sendsToConversation(f1, "conv1")) == 1 })

	waitForTodoReadyReceipt(t, st, dep)

	// Repeated sweeps on the same Service must NOT re-emit.
	s1.sweepTodoAfterReady(ctx)
	s1.superviseWatch(ctx, time.Now())
	s1.evaluateTodoAfterDependents(ctx, pre.ID)
	requireNoTodoReadyQueued(t, s1, "repeated sweeps emitted")
	if got := len(sendsToConversation(f1, "conv1")); got != 1 {
		t.Fatalf("repeated sweeps emitted %d wakes, want 1", got)
	}

	// Simulate Hub restart: brand-new Service sharing the same persistent store and reloaded todos.
	s2, f2 := newTodoReadyService(t, st)
	rootCopy, preCopy, depCopy := todoNow(s1, root.ID), todoNow(s1, pre.ID), todoNow(s1, dep.ID)
	todoEdits2 := s2.todos.Edit()
	todoEdits2.SetLoaded(true)
	replaceTestTodoItems(todoEdits2, map[string]*Todo{
		root.ID: &rootCopy,
		pre.ID:  &preCopy,
		dep.ID:  &depCopy,
	})
	todoEdits2.Close()

	s2.sweepTodoAfterReady(ctx)
	s2.superviseWatch(ctx, time.Now())
	requireNoTodoReadyQueued(t, s2, "restarted service re-emitted")
	if got := len(sendsToConversation(f2, "conv1")); got != 0 {
		t.Fatalf("restarted service re-emitted %d duplicate wakes, want 0", got)
	}

	// Crash-before-delivery recovery: a second dependent whose marker was never persisted IS recovered on sweep once.
	dep2 := createRequestAndPiece(t, s2, "conv1", "Dependent C (unwoken before crash)", "Recover me", root.ID, []string{pre.ID})
	s2.sweepTodoAfterReady(ctx)
	waitFor(t, "recovered wake for C", func() bool { return len(sendsToConversation(f2, "conv1")) == 1 })
	if msg := sendsToConversation(f2, "conv1")[0]; !strings.Contains(msg, dep2.ID) || !strings.Contains(msg, "Recover me") {
		t.Fatalf("recovered wake mismatch:\n%s", msg)
	}
	s2.sweepTodoAfterReady(ctx)
	requireNoTodoReadyQueued(t, s2, "recovered dependent re-emitted wake")
	if got := len(sendsToConversation(f2, "conv1")); got != 1 {
		t.Fatalf("recovered dependent re-emitted wake: got %d", got)
	}
}

func TestTodoAfterReadyPromptRendering(t *testing.T) {
	entry := prompts.SuperviseEntry{
		ID:    "todo_dep1",
		Title: "Batch 2 task",
		Kind:  sigTodoReady,
		Link:  "https://persona.example/todos/todo_dep1",
		TodoReady: &prompts.SuperviseTodoReady{
			PartOf: "todo_root1",
			Notes:  "Run migration script on box",
			Satisfied: []prompts.SupervisePrerequisite{
				{ID: "todo_pre1", Title: "Schema PR"},
			},
		},
	}
	got := prompts.RenderSupervise(prompts.Supervise{Entries: []prompts.SuperviseEntry{entry}})
	for _, want := range []string{
		"signal=todo_ready",
		"todo_dep1",
		"Batch 2 task",
		"https://persona.example/todos/todo_dep1",
		"todo_root1",
		"todo_pre1",
		"Schema PR",
		"done",
		"Run migration script on box",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("RenderSupervise missing %q:\n%s", want, got)
		}
	}
	worker := prompts.RenderWorkerSupervise([]prompts.SuperviseEntry{entry})
	for _, want := range []string{"todo_dep1", "Batch 2 task", "todo_pre1", "done", "Run migration script on box"} {
		if !strings.Contains(worker, want) {
			t.Errorf("RenderWorkerSupervise missing %q:\n%s", want, worker)
		}
	}
}

func TestTodoAfterReadyFailedStartAndRequireAcceptedGateAndUpdatedAfterSet(t *testing.T) {
	t.Run("failed-start prerequisite never satisfies dependent", func(t *testing.T) {
		st := &memStore{}
		s, f := newTodoReadyService(t, st)
		ctx := context.Background()

		root := createRequestAndPiece(t, s, "conv1", "Fail gate", "", "", nil)
		pre := createRequestAndPiece(t, s, "conv1", "Failed start prereq", "", root.ID, nil)
		_ = createRequestAndPiece(t, s, "conv1", "Waiting dep", "", root.ID, []string{pre.ID})

		if err := s.failTodo(ctx, pre.ID, "launcher unavailable"); err != nil {
			t.Fatalf("failTodo: %v", err)
		}
		s.sweepTodoAfterReady(ctx)
		requireNoTodoReadyQueued(t, s, "failed-start prerequisite emitted wake")
		if got := len(sendsToConversation(f, "conv1")); got != 0 {
			t.Fatalf("failed-start prerequisite emitted wake: %v", sendsToConversation(f, "conv1"))
		}
	})

	t.Run("RequireAcceptedAfter root requires accepted review, not PR merge alone", func(t *testing.T) {
		st := &memStore{}
		s, f := newTodoReadyService(t, st)
		ctx := context.Background()

		enforced := true
		root, err := s.createPieceTodo(ctx, "conv1", "Strict root", "", managerstore.TodoEdit{RequireAcceptedAfter: &enforced})
		if err != nil {
			t.Fatal(err)
		}
		pre := createRequestAndPiece(t, s, "conv1", "Strict prereq", "", root.ID, nil)
		dep := createRequestAndPiece(t, s, "conv1", "Strict dependent", "Strict notes", root.ID, []string{pre.ID})
		s.superviseTodo(ctx, pre.ID, "conv1", nil, 0)

		prURL := "https://github.com/example/app/pull/501"
		s.setTaskStage(ctx, pre.ID, "review", prURL)

		requireNoTodoReadyQueued(t, s, "PR merge bypassed RequireAcceptedAfter")
		if got := len(sendsToConversation(f, "conv1")); got != 0 {
			t.Fatalf("PR merge bypassed RequireAcceptedAfter: %v", sendsToConversation(f, "conv1"))
		}

		// Record accepted review and close as an acceptance does.
		if _, _, err := s.updateSupervision(ctx, pre.ID, func(v *Supervision) bool {
			v.State = reviewAccepted
			v.Reviews = append(v.Reviews, TaskReview{At: time.Now().UTC(), Verdict: reviewAccepted})
			return true
		}); err != nil {
			t.Fatal(err)
		}
		if closed, err := s.closeTodo(ctx, pre.ID, reviewClose(true, "accepted"), nil); err != nil || !closed {
			t.Fatalf("close: closed=%v err=%v", closed, err)
		}
		waitFor(t, "strict accepted wake", func() bool { return len(sendsToConversation(f, "conv1")) == 1 })
		if msg := sendsToConversation(f, "conv1")[0]; !strings.Contains(msg, dep.ID) {
			t.Fatalf("strict wake missing dependent:\n%s", msg)
		}
	})

	t.Run("adding a new prerequisite later emits a fresh wake once it completes", func(t *testing.T) {
		st := &memStore{}
		s, f := newTodoReadyService(t, st)
		ctx := context.Background()

		root := createRequestAndPiece(t, s, "conv1", "Dynamic deps", "", "", nil)
		p1 := createRequestAndPiece(t, s, "conv1", "First prereq", "", root.ID, nil)
		p2 := createRequestAndPiece(t, s, "conv1", "Second prereq", "", root.ID, nil)
		dep := createRequestAndPiece(t, s, "conv1", "Dynamic dependent", "", root.ID, []string{p1.ID})

		done := true
		if _, err := s.editTodo(ctx, p1.ID, managerstore.TodoEdit{Done: &done}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "first wake for [p1]", func() bool { return len(sendsToConversation(f, "conv1")) == 1 })

		// Edit dep to also wait on p2, then complete p2 -> canonical key changes and emits a fresh wake.
		both := []string{p1.ID, p2.ID}
		if _, err := s.editTodo(ctx, dep.ID, managerstore.TodoEdit{After: &both}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.editTodo(ctx, p2.ID, managerstore.TodoEdit{Done: &done}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "second wake for [p1, p2]", func() bool { return len(sendsToConversation(f, "conv1")) == 2 })
		if msg := sendsToConversation(f, "conv1")[1]; !strings.Contains(msg, dep.ID) || !strings.Contains(msg, p2.ID) {
			t.Fatalf("second wake missing p2:\n%s", msg)
		}
	})
}

func TestTodoAfterReadyReopenDependentClearsWakeStateAndAllowsNextWake(t *testing.T) {
	t.Run("closing and reopening a woken dependent without intermediate prune wakes again on next prerequisite completion", func(t *testing.T) {
		st := &memStore{}
		s, f := newTodoReadyService(t, st)
		ctx := context.Background()

		root := createRequestAndPiece(t, s, "conv1", "Reopen cycle root", "", "", nil)
		pre := createRequestAndPiece(t, s, "conv1", "Prereq", "", root.ID, nil)
		dep := createRequestAndPiece(t, s, "conv1", "Dependent", "Reopen cycle notes", root.ID, []string{pre.ID})

		done, open := true, false
		if _, err := s.editTodo(ctx, pre.ID, managerstore.TodoEdit{Done: &done}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "initial todo_ready wake", func() bool { return len(sendsToConversation(f, "conv1")) == 1 })

		waitForTodoReadyReceipt(t, st, dep)
		dedupKey, _ := supervision.FingerprintKey(supervision.Signal{Todo: dep.ID, Kind: sigTodoReady})
		dedup := map[string]superviseFingerprint{}
		if found, err := st.Setting(ctx, superviseDedupKey, &dedup); err != nil || !found {
			t.Fatalf("initial dedup = %+v (found=%v err=%v)", dedup, found, err)
		}
		if _, ok := dedup[dedupKey]; !ok {
			t.Fatalf("expected initial todo_ready dedup entry %s in %+v", dedupKey, dedup)
		}

		// Close and reopen dep (and reopen pre) without running any prune sweep in between.
		if _, err := s.editTodo(ctx, dep.ID, managerstore.TodoEdit{Done: &done}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.editTodo(ctx, pre.ID, managerstore.TodoEdit{Done: &open}); err != nil {
			t.Fatal(err)
		}
		reopenedDep, err := s.editTodo(ctx, dep.ID, managerstore.TodoEdit{Done: &open})
		if err != nil {
			t.Fatal(err)
		}
		if reopenedDep.ReopenedAt == nil {
			t.Fatalf("expected ReopenedAt set on reopened dependent")
		}
		if reopenedKey := todoReadyKey(reopenedDep); reopenedKey == todoReadyKey(dep) {
			t.Fatalf("reopened todoReadyKey stayed %q, want new generation key", reopenedKey)
		}

		// Durable wake marker, todo_ready dedup fingerprint, and in-memory pending/sent must be cleared on reopen.
		markersAfterReopen := map[string]supervision.WakeMark{}
		if _, err := st.Setting(ctx, "assistant.todo_ready_wakes", &markersAfterReopen); err != nil {
			t.Fatal(err)
		}
		if _, exists := markersAfterReopen[dep.ID]; exists {
			t.Fatalf("reopen left stale wake marker for %s: %+v", dep.ID, markersAfterReopen)
		}
		dedupAfterReopen := map[string]superviseFingerprint{}
		if _, err := st.Setting(ctx, superviseDedupKey, &dedupAfterReopen); err != nil {
			t.Fatal(err)
		}
		if _, exists := dedupAfterReopen[dedupKey]; exists {
			t.Fatalf("reopen left stale todo_ready dedup entry %s: %+v", dedupKey, dedupAfterReopen)
		}
		sigID := dep.ID + "|" + sigTodoReady
		s.supervise.mu.Lock()
		_, stillPending := s.supervise.Pending[sigID]
		_, stillSent := s.supervise.Sent[sigID]
		s.supervise.mu.Unlock()
		if stillPending || stillSent {
			t.Fatalf("reopen left stale signal state: pending=%v sent=%v", stillPending, stillSent)
		}

		// While pre is open, sweep must not wake dep prematurely.
		s.sweepTodoAfterReady(ctx)
		requireNoTodoReadyQueued(t, s, "premature wake while reopened prereq is open")
		if got := len(sendsToConversation(f, "conv1")); got != 1 {
			t.Fatalf("premature wake while reopened prereq is open: got %d, want 1", got)
		}

		// Re-completing pre must emit a fresh wake for the reopened dependent.
		if _, err := s.editTodo(ctx, pre.ID, managerstore.TodoEdit{Done: &done}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "second todo_ready wake after reopen", func() bool { return len(sendsToConversation(f, "conv1")) == 2 })
		if msg := sendsToConversation(f, "conv1")[1]; !strings.Contains(msg, dep.ID) || !strings.Contains(msg, "Reopen cycle notes") {
			t.Fatalf("unexpected second wake:\n%s", msg)
		}

		waitForTodoReadyReceipt(t, st, reopenedDep)

		// Repeated sweeps and a simulated restart (with Postgres microsecond ReopenedAt truncation) must not duplicate.
		s.sweepTodoAfterReady(ctx)
		requireNoTodoReadyQueued(t, s, "re-sweep duplicated reopened wake")
		if got := len(sendsToConversation(f, "conv1")); got != 2 {
			t.Fatalf("re-sweep duplicated reopened wake: got %d, want 2", got)
		}

		s2, f2 := newTodoReadyService(t, st)
		rootCopy, preCopy, depCopy := todoNow(s, root.ID), todoNow(s, pre.ID), todoNow(s, dep.ID)
		if depCopy.ReopenedAt != nil {
			trunc := depCopy.ReopenedAt.UTC().Truncate(time.Microsecond)
			depCopy.ReopenedAt = &trunc
		}
		todoEdits2 := s2.todos.Edit()
		todoEdits2.SetLoaded(true)
		replaceTestTodoItems(todoEdits2, map[string]*Todo{
			root.ID: &rootCopy,
			pre.ID:  &preCopy,
			dep.ID:  &depCopy,
		})
		todoEdits2.Close()

		s2.sweepTodoAfterReady(ctx)
		requireNoTodoReadyQueued(t, s2, "restarted service re-emitted")
		if got := len(sendsToConversation(f2, "conv1")); got != 0 {
			t.Fatalf("restarted service re-emitted %d duplicate wakes for reopened dependent, want 0", got)
		}
	})

	t.Run("closing and reopening a woken dependent while prerequisite remains done wakes once on sweep", func(t *testing.T) {
		st := &memStore{}
		s, f := newTodoReadyService(t, st)
		ctx := context.Background()

		root := createRequestAndPiece(t, s, "conv1", "Reopen sweep root", "", "", nil)
		pre := createRequestAndPiece(t, s, "conv1", "Prereq", "", root.ID, nil)
		dep := createRequestAndPiece(t, s, "conv1", "Dependent", "Sweep notes", root.ID, []string{pre.ID})

		done, open := true, false
		if _, err := s.editTodo(ctx, pre.ID, managerstore.TodoEdit{Done: &done}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "initial wake", func() bool { return len(sendsToConversation(f, "conv1")) == 1 })
		waitForTodoReadyReceipt(t, st, dep)

		if _, err := s.editTodo(ctx, dep.ID, managerstore.TodoEdit{Done: &done}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.editTodo(ctx, dep.ID, managerstore.TodoEdit{Done: &open}); err != nil {
			t.Fatal(err)
		}

		s.sweepTodoAfterReady(ctx)
		waitFor(t, "reopened dependent sweep wake", func() bool { return len(sendsToConversation(f, "conv1")) == 2 })
		s.sweepTodoAfterReady(ctx)
		requireNoTodoReadyQueued(t, s, "second sweep duplicated reopened wake")
		if got := len(sendsToConversation(f, "conv1")); got != 2 {
			t.Fatalf("second sweep duplicated reopened wake: got %d, want 2", got)
		}
	})

	t.Run("no-op reopen on an already-open woken dependent preserves wake deduplication", func(t *testing.T) {
		st := &memStore{}
		s, f := newTodoReadyService(t, st)
		ctx := context.Background()

		root := createRequestAndPiece(t, s, "conv1", "No-op reopen root", "", "", nil)
		pre := createRequestAndPiece(t, s, "conv1", "Prereq", "", root.ID, nil)
		dep := createRequestAndPiece(t, s, "conv1", "Dependent", "No-op notes", root.ID, []string{pre.ID})

		done, open := true, false
		if _, err := s.editTodo(ctx, pre.ID, managerstore.TodoEdit{Done: &done}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "initial wake", func() bool { return len(sendsToConversation(f, "conv1")) == 1 })
		waitForTodoReadyReceipt(t, st, dep)

		if _, err := s.editTodo(ctx, dep.ID, managerstore.TodoEdit{Done: &open}); err != nil {
			t.Fatal(err)
		}
		s.sweepTodoAfterReady(ctx)
		requireNoTodoReadyQueued(t, s, "no-op reopen caused duplicate wake")
		if got := len(sendsToConversation(f, "conv1")); got != 1 {
			t.Fatalf("no-op reopen caused duplicate wake: got %d, want 1", got)
		}
	})
}

// Delivery records the send before the digest persists its wake marker.
func waitForTodoReadyReceipt(t *testing.T, st *memStore, dep Todo) {
	t.Helper()
	waitForWakeMark(t, st, dep.ID, todoReadyKey(dep))
}

func waitForWakeMark(t *testing.T, st *memStore, id, key string) {
	t.Helper()
	waitFor(t, "persisted wake marker "+key, func() bool {
		var markers map[string]supervision.WakeMark
		found, err := st.Setting(t.Context(), "assistant.todo_ready_wakes", &markers)
		if err != nil {
			t.Fatal(err)
		}
		return found && markers[id].Key == key
	})
}

// requireNoTodoReadyQueued checks, right after the call that could have raised one, that no todo_ready wake waits to
// go out. The call checks the dependents' prerequisites itself (evaluateTodoAfterDependents, sweepTodoAfterReady) and
// queues a wake on the spot (s.signal), while the digest takes the queue only a gather later: a wake raised by the call
// is still in the queue here, and one delivered before shows in the sends the caller counts next.
func requireNoTodoReadyQueued(t *testing.T, s *Service, why string) {
	t.Helper()
	b := &s.supervise
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, g := range b.Pending {
		if g.Kind == sigTodoReady {
			t.Fatalf("%s: a todo_ready wake for %s is queued", why, g.Todo)
		}
	}
}

func TestATaskThatStartedMeanwhileIsNotReadyToStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := dispatchTestService(t)
		ctx := context.Background()
		first, err := s.createTodo(ctx, "Step A", "", "conv1", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.linkTodoAgent(ctx, first.ID, "box", "sess-a", first.Title, "/code/app", ""); err != nil {
			t.Fatal(err)
		}
		planID := saveStoredPlan(t, s, "conv1", PlanTask{Title: "Step B", Prompt: "Build on Step A", Machine: "box", Cwd: "/code/app", After: []string{first.ID}})
		plan, err := dispatchStoredPlan(ctx, s, planID)
		if err != nil {
			t.Fatal(err)
		}
		id := plan.Tasks[0].TodoID
		synctest.Wait()
		before := todoNow(s, id)
		if len(before.Agents) != 0 || len(f.starts) != 0 {
			t.Fatalf("precondition: Step B waits for its prerequisite: %+v", before)
		}
		if ok, err := s.closeTodo(ctx, first.ID, reviewClose(true, "Accepted Step A"), nil); err != nil || !ok {
			t.Fatalf("accept A: ok=%v err=%v", ok, err)
		}
		s.sweepAdmissionQueue(ctx)
		synctest.Wait()
		if len(f.starts) != 1 || len(todoNow(s, id).Agents) != 1 {
			t.Fatalf("precondition: Step B started and left the queue: %d starts, %+v", len(f.starts), todoNow(s, id))
		}
		s.maybeEmitTodoReady(ctx, before)
		s.supervise.mu.Lock()
		_, told := s.supervise.Pending[id+"|"+sigTodoReady]
		s.supervise.mu.Unlock()
		if told {
			t.Fatal("a task that has started is announced as ready to start")
		}
	})
}
