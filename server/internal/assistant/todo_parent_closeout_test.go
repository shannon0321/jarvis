package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/parentcloseout"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

func dbTodoDoneEdit(done bool) managerstore.TodoEdit {
	return managerstore.TodoEdit{Done: &done}
}

func pendingParentCloseout(s *Service, parentID string) (superviseSignal, bool) {
	b := &s.supervise
	b.mu.Lock()
	defer b.mu.Unlock()
	g, ok := b.Pending[(superviseSignal{Todo: parentID, Kind: sigParentCloseout}).id()]
	return g, ok
}

// closeoutClock gives the closeout rules a clock that stands at a fixed moment plus the returned offset.
func closeoutClock(s *Service) *time.Duration {
	base, off := time.Now(), new(time.Duration)
	s.todos.closeoutNow = func() time.Time { return base.Add(*off) }
	return off
}

// withOwnCriteria gives to-do id its own acceptance criteria.
func withOwnCriteria(s *Service, id string) {
	todoEdit := s.todos.Edit()
	todoEdit.Item(id).Supervision = &Supervision{Supervisor: "conv1", DoneWhen: []string{"the whole request works"}}
	todoEdit.Close()
}

func TestGoldenParentCloseoutWake(t *testing.T) {
	golden(t, "parent_closeout_wake.container.en", prompts.RenderParentCloseoutWake(prompts.ParentCloseoutWake{
		Children: []prompts.ParentCloseoutChild{
			{ID: "todo_child_1", Title: "Implement API", PRs: []string{"https://github.com/example/app/pull/101"}},
			{ID: "todo_child_2", Title: "Add UI tests", PRs: []string{"https://github.com/example/app/pull/102"}},
			{ID: "todo_child_3", Title: "Publish preview", Cancelled: true},
		},
		Notes: "Track API + UI rollout",
	}))
}

func TestParentCloseoutHooksAndPartialCompletion(t *testing.T) {
	for _, hook := range []string{"todo_done", "task_review_accepted"} {
		t.Run(hook, func(t *testing.T) {
			st := &memStore{}
			s, f := newTodoReadyService(t, st)
			s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
			ctx := context.Background()

			parent := createRequestAndPiece(t, s, "conv1", "Ship auth refresh", "Parent container", "", nil)
			withOwnCriteria(s, parent.ID)
			child1 := createRequestAndPiece(t, s, "conv1", "Backend token refresh", "", parent.ID, nil)
			child2 := createRequestAndPiece(t, s, "conv1", "Client retry wiring", "", parent.ID, nil)
			const pr1 = "https://github.com/example/app/pull/201"
			const pr2 = "https://github.com/example/app/pull/202"
			s.setTaskStage(ctx, child1.ID, "merge", pr1)
			s.setTaskStage(ctx, child2.ID, "merge", pr2)

			complete := func(id string) {
				t.Helper()
				switch hook {
				case "todo_done":
					if _, err := s.editTodo(ctx, id, dbTodoDoneEdit(true)); err != nil {
						t.Fatal(err)
					}
				case "task_review_accepted":
					if closed, err := s.closeTodo(ctx, id, reviewClose(true, "Verified"), nil); err != nil || !closed {
						t.Fatalf("close %s: closed=%v err=%v", id, closed, err)
					}

				}
			}

			// Completing only child 1 (partial completion) must NOT wake the parent.
			complete(child1.ID)
			if _, ok := pendingParentCloseout(s, parent.ID); ok {
				t.Fatal("partial completion woke the parent prematurely")
			}

			complete(child2.ID)
			g, ok := pendingParentCloseout(s, parent.ID)
			if !ok {
				t.Fatal("completing last part_of child did not queue sigParentCloseout")
			}
			if !g.urgent() || !supervisionBatchImmediate(g) {
				t.Fatalf("sigParentCloseout should be urgent and batch-immediate: %+v", g)
			}

			// Parent itself remains open (never silently auto-closed).
			if got := todoNow(s, parent.ID); got.DoneAt != nil {
				t.Fatal("parent to-do was silently auto-completed")
			}

			flushParentCloseoutDigest(s)
			notices := sendsToConversation(f, "conv1")
			if len(notices) != 1 {
				t.Fatalf("got %d notices to main, want 1: %q", len(notices), notices)
			}
			for _, want := range []string{"signal=" + sigParentCloseout, parent.ID, child1.Title, child2.Title, pr1, pr2, "todo_update state done"} {
				if !strings.Contains(notices[0], want) {
					t.Errorf("parent closeout notice missing %q:\n%s", want, notices[0])
				}
			}
		})
	}
}

func TestParentCloseoutUsesTheStateOfThePieces(t *testing.T) {
	t.Run("the parent may have work of its own", func(t *testing.T) {
		s, _ := newTodoReadyService(t, &memStore{})
		s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
		ctx := context.Background()

		*closeoutClock(s) = time.Hour
		parent := createRequestAndPiece(t, s, "conv1", "Parent with active agent", "", "", nil)
		child := createRequestAndPiece(t, s, "conv1", "Subtask", "", parent.ID, nil)
		todoEdit := s.todos.Edit()
		todoEdit.Item(parent.ID).Agents = []TodoAgent{{MachineID: "box", SessionID: "sess-1", LinkedAt: time.Now()}}
		todoEdit.Close()

		if _, err := s.editTodo(ctx, child.ID, dbTodoDoneEdit(true)); err != nil {
			t.Fatal(err)
		}
		if _, ok := pendingParentCloseout(s, parent.ID); !ok || todoNow(s, parent.ID).DoneAt != nil {
			t.Fatal("finishing the pieces must request review and leave the parent open")
		}
	})

	t.Run("failed-start child does not trigger parent closeout", func(t *testing.T) {
		for _, mode := range []string{"failed_start"} {
			t.Run(mode, func(t *testing.T) {
				s, _ := newTodoReadyService(t, &memStore{})
				s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
				*closeoutClock(s) = time.Hour
				ctx := context.Background()

				parent := createRequestAndPiece(t, s, "conv1", "Parent", "", "", nil)
				c1 := createRequestAndPiece(t, s, "conv1", "Done child", "", parent.ID, nil)
				c2 := createRequestAndPiece(t, s, "conv1", "Bad child", "", parent.ID, nil)

				if _, err := s.editTodo(ctx, c1.ID, dbTodoDoneEdit(true)); err != nil {
					t.Fatal(err)
				}
				now := time.Now().UTC()
				todoEdit := s.todos.Edit()
				todoEdit.Item(c2.ID).DoneAt = &now
				todoEdit.Item(c2.ID).StartError = "machine offline"
				todoEdit.Close()
				s.sweepParentCloseout(ctx)
				if _, ok := pendingParentCloseout(s, parent.ID); ok {
					t.Fatalf("%s child unexpectedly triggered sigParentCloseout", mode)
				}
			})
		}
	})

	t.Run("synthetic ask or outside-decision rows do not block or trigger parent closeout", func(t *testing.T) {
		s, _ := newTodoReadyService(t, &memStore{})
		s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
		ctx := context.Background()

		*closeoutClock(s) = time.Hour
		parent := createRequestAndPiece(t, s, "conv1", "Parent with ask child", "", "", nil)
		withOwnCriteria(s, parent.ID)
		child := createRequestAndPiece(t, s, "conv1", "Real child", "", parent.ID, nil)
		todoEdit := s.todos.Edit()
		todoEdit.Put(askTodoPrefix+"1", &Todo{ID: askTodoPrefix + "1", Title: "Pending question", PartOf: parent.ID})
		todoEdit.Put("todo_od_1", &Todo{ID: "todo_od_1", Title: "Outside decision", PartOf: parent.ID})
		todoEdit.Close()

		if _, err := s.editTodo(ctx, child.ID, dbTodoDoneEdit(true)); err != nil {
			t.Fatal(err)
		}
		s.sweepParentCloseout(ctx)
		if _, ok := pendingParentCloseout(s, parent.ID); !ok {
			t.Fatal("synthetic ask/outside-decision rows blocked parent closeout wake")
		}
	})
}

func TestParentCloseoutIdempotentAcrossSweepsAndRestart(t *testing.T) {
	st := &memStore{}
	s1, f1 := newTodoReadyService(t, st)
	s1.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	ctx := context.Background()

	*closeoutClock(s1) = time.Hour
	parent := createRequestAndPiece(t, s1, "conv1", "Container parent", "", "", nil)
	withOwnCriteria(s1, parent.ID)
	c1 := createRequestAndPiece(t, s1, "conv1", "Child 1", "", parent.ID, nil)
	if _, err := s1.editTodo(ctx, c1.ID, dbTodoDoneEdit(true)); err != nil {
		t.Fatal(err)
	}
	s1.sweepParentCloseout(ctx)
	flushParentCloseoutDigest(s1)
	if got := sendsToConversation(f1, "conv1"); len(got) != 1 || !hasSignal(got[0], sigParentCloseout) {
		t.Fatalf("expected 1 parent_closeout wake, got %q", got)
	}

	// Verify durable wake marker was persisted to the store.
	markers := map[string]supervision.WakeMark{}
	if found, err := st.Setting(ctx, "assistant.parent_closeout_wakes", &markers); err != nil || !found || markers[parent.ID].Key == "" {
		t.Fatalf("expected persisted parent_closeout_wakes marker: found=%v err=%v markers=%+v", found, err, markers)
	}

	// Repeated sweep on the same service must not duplicate.
	s1.sweepParentCloseout(ctx)
	flushParentCloseoutDigest(s1)
	if got := sendsToConversation(f1, "conv1"); len(got) != 1 {
		t.Fatalf("repeated sweep duplicated parent_closeout wake: %d", len(got))
	}

	// Restarted service sharing the same store and reloaded todos must not re-emit for the same child set.
	s2, f2 := newTodoReadyService(t, st)
	s2.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	*closeoutClock(s2) = time.Hour
	parentCopy, c1Copy := todoNow(s1, parent.ID), todoNow(s1, c1.ID)
	todoEdits2 := s2.todos.Edit()
	todoEdits2.SetLoaded(true)
	replaceTestTodoItems(todoEdits2, map[string]*Todo{
		parent.ID: &parentCopy,
		c1.ID:     &c1Copy,
	})
	todoEdits2.Close()
	s2.sweepParentCloseout(ctx)
	flushParentCloseoutDigest(s2)
	if got := sendsToConversation(f2, "conv1"); len(got) != 0 {
		t.Fatalf("restarted service re-emitted duplicate parent_closeout wake: %q", got)
	}

	// Adding a new child c2 and completing it produces a new canonical child-set key and wakes once more.
	c2 := createRequestAndPiece(t, s2, "conv1", "Child 2", "", parent.ID, nil)
	if _, err := s2.editTodo(ctx, c2.ID, dbTodoDoneEdit(true)); err != nil {
		t.Fatal(err)
	}
	s2.sweepParentCloseout(ctx)
	flushParentCloseoutDigest(s2)
	if got := sendsToConversation(f2, "conv1"); len(got) != 1 || !strings.Contains(got[0], c2.Title) {
		t.Fatalf("new completed child set did not trigger fresh parent_closeout wake: %q", got)
	}

	// Completing the same child after reopening it starts a fresh review of the same IDs.
	for _, done := range []bool{false, true} {
		if _, err := s2.editTodo(ctx, c2.ID, dbTodoDoneEdit(done)); err != nil {
			t.Fatal(err)
		}
	}
	s2.sweepParentCloseout(ctx)
	flushParentCloseoutDigest(s2)
	if got := sendsToConversation(f2, "conv1"); len(got) != 2 || !strings.Contains(got[1], c2.Title) {
		t.Fatalf("a prior receipt hid the reopened child's completion: %q", got)
	}

	// Closing and reopening parent resets the persisted marker so a subsequent sweep can wake if needed.
	if _, err := s2.editTodo(ctx, parent.ID, dbTodoDoneEdit(true)); err != nil {
		t.Fatal(err)
	}
	s2.pruneWakes(ctx)
	markers = map[string]supervision.WakeMark{}
	if _, err := st.Setting(ctx, "assistant.parent_closeout_wakes", &markers); err != nil {
		t.Fatal(err)
	}
	if _, ok := markers[parent.ID]; ok {
		t.Fatalf("closed parent marker was not pruned: %+v", markers)
	}
}

func closeoutFeed(t *testing.T, s *Service, conversation string) []FeedItem {
	t.Helper()
	items, err := s.rawFeed(context.Background(), conversation, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func TestParentCloseoutWakesMainUntilExplicitCompletion(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	ctx := t.Context()
	holdDigests(s)
	off := closeoutClock(s)
	runtimeChats(f, "conv1", "side")
	parent := createRequestAndPiece(t, s, "side", "Ship the release", "", "", nil)
	child := createRequestAndPiece(t, s, "conv1", "Build", "", parent.ID, nil)
	if _, err := s.editTodo(ctx, child.ID, dbTodoDoneEdit(true)); err != nil {
		t.Fatal(err)
	}
	if _, ok := pendingParentCloseout(s, parent.ID); !ok {
		t.Fatal("the last child did not request immediate review")
	}
	for _, after := range []time.Duration{time.Minute, 90 * time.Second, 24 * time.Hour} {
		*off = after
		s.sweepParentCloseout(ctx)
		if todoNow(s, parent.ID).DoneAt != nil {
			t.Fatalf("closed automatically after %s", after)
		}
	}
	flushParentCloseoutDigest(s)
	if notices := supervisionTo(f, "conv1", sigParentCloseout); len(notices) != 1 || !strings.Contains(notices[0], child.Title) || len(supervisionTo(f, "side", sigParentCloseout)) != 0 {
		t.Fatalf("expected a review only in Main: main=%q side=%q", notices, f.noticesTo("side"))
	}
	complete := map[string]any{"id": parent.ID, "state": "done"}
	if _, err := runJSON(t, s, "side", "todo_update", complete); err == nil || !strings.Contains(err.Error(), "Main") || todoNow(s, parent.ID).DoneAt != nil {
		t.Fatalf("the originating side conversation must leave root closure to Main: %v", err)
	}
	if _, err := runJSON(t, s, "conv1", "todo_update", complete); err != nil {
		t.Fatal(err)
	}
	if cur := todoNow(s, parent.ID); cur.DoneAt == nil || cur.DoneBy != "" {
		t.Fatalf("explicit completion: closed=%v by=%q", cur.DoneAt, cur.DoneBy)
	}
}

func TestParentCloseoutAsksAboutCancelledPiecesWithoutReleasingDependents(t *testing.T) {
	s, f := newTodoReadyService(t, &memStore{})
	holdDigests(s)
	ctx := t.Context()
	root := createRequestAndPiece(t, s, "conv1", "Release", "", "", nil)
	child := createRequestAndPiece(t, s, "conv1", "Preview", "", root.ID, nil)
	if closed, err := s.closeTodo(ctx, child.ID, reviewClose(false, "No longer needed"), nil); err != nil || !closed {
		t.Fatalf("cancel piece: closed=%v err=%v", closed, err)
	}
	flushParentCloseoutDigest(s)
	if notices := supervisionTo(f, "conv1", sigParentCloseout); len(notices) != 1 || !strings.Contains(notices[0], child.ID+", cancelled") {
		t.Fatalf("expected the cancellation in the review request: %q", notices)
	}
	if todoNow(s, root.ID).DoneAt != nil || len(s.unfinished([]string{root.ID})) == 0 {
		t.Fatal("a cancelled piece completed the request")
	}
}

func TestParentCloseoutWaitsForExplicitTopicCompletion(t *testing.T) {
	s, _ := newTodoReadyService(t, &memStore{})
	ctx := t.Context()
	off := closeoutClock(s)
	root := createRequestAndPiece(t, s, "conv1", "Demo release", "", "", nil)
	group := createRequestAndPiece(t, s, "conv1", "Visual polish", "", root.ID, nil)
	leaf := createRequestAndPiece(t, s, "conv1", "Contrast", "", group.ID, nil)
	sibling := createRequestAndPiece(t, s, "conv1", "Guide", "", root.ID, nil)
	draft := createRequestAndPiece(t, s, "conv1", "Example", "", sibling.ID, nil)
	if _, err := s.editTodo(ctx, leaf.ID, dbTodoDoneEdit(true)); err != nil {
		t.Fatal(err)
	}
	setDelivery := func(state string) {
		w := s.todos.Edit()
		w.Item(leaf.ID).Delivery = &TodoDelivery{State: state}
		w.Close()
	}
	setDelivery("merged")
	*off = 2 * time.Minute
	states := func() map[string]string {
		var list []listedTodo
		for _, item := range s.todosOf(ctx, "*") {
			list = append(list, listedTodo{Todo: item})
		}
		return s.closeoutStates(ctx, list)
	}
	if got := states(); got[group.ID] != parentcloseout.StateHolding || got[root.ID] != "" {
		t.Fatalf("a held topic and an unfinished topic: %v", got)
	}
	if _, err := s.editTodo(ctx, draft.ID, dbTodoDoneEdit(true)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.editTodo(ctx, sibling.ID, dbTodoDoneEdit(true)); err != nil {
		t.Fatal(err)
	}
	s.sweepParentCloseout(ctx)
	if got := states(); got[group.ID] != parentcloseout.StateHolding || got[root.ID] != parentcloseout.StateHolding {
		t.Fatalf("a held topic and a finished topic: %v", got)
	}
	if todoNow(s, group.ID).DoneAt != nil || todoNow(s, root.ID).DoneAt != nil {
		t.Fatal("the merged slice closed a container ahead of live delivery")
	}
	setDelivery("live")
	s.sweepParentCloseout(ctx)
	if got := states(); got[group.ID] != parentcloseout.StateAwaiting || got[root.ID] != "" {
		t.Fatalf("live delivery still needs a topic decision: %v", got)
	}
	if _, err := s.editTodo(ctx, group.ID, dbTodoDoneEdit(true)); err != nil {
		t.Fatal(err)
	}
	if got := states(); got[root.ID] != parentcloseout.StateAwaiting || todoNow(s, root.ID).DoneAt != nil {
		t.Fatalf("explicit topic completion should request root review: %v", got)
	}
}

func TestParentCloseoutSupervisedRootKeepsItsNextPhase(t *testing.T) {
	s, f, _ := policyMain(t)
	ctx := t.Context()
	root := createRequestAndPiece(t, s, "conv1", "Ship the release", "", "", nil)
	first := planWithTool(t, s, f, part(root.ID, "Audit", nil))
	_, lead := attach(t, s, f, root.ID)
	holdDigests(s)
	off := closeoutClock(s)
	if res := leadCall(s, lead, "task_review", acceptEveryCriterion(root)); !res.IsError {
		t.Fatal("the supervisor submitted a goal with work still open")
	}
	leadAccepts(t, s, lead, first.ID)
	if todoNow(s, first.ID).DoneAt == nil {
		t.Fatal("the supervisor did not close the last audit")
	}
	*off = 2 * time.Minute
	s.sweepParentCloseout(ctx)
	if cur := todoNow(s, root.ID); cur.DoneAt != nil || cur.Supervision != nil && len(cur.Supervision.DoneWhen) > 0 {
		t.Fatalf("the root without its own criteria must stay open, closed by %q", cur.DoneBy)
	}

	flushParentCloseoutDigest(s)
	if got := toldTo(f, lead)[root.ID+" "+sigParentCloseout]; got != 1 || len(supervisionTo(f, "conv1", sigParentCloseout)) != 0 {
		t.Fatalf("expected one parent wake for its supervisor, got %d, Main %q", got, f.noticesTo("conv1"))
	}

	const question = "Should I dispatch the implementation phase?"
	res := leadCall(s, lead, "report_to_supervisor", map[string]any{"kind": "question", "text": question})
	if res.IsError {
		t.Fatal(resultText(res))
	}
	flushParentCloseoutDigest(s)
	if notices := strings.Join(f.noticesTo("conv1"), "\n"); strings.Count(notices, question) != 1 {
		t.Fatalf("the supervisor's question must reach Main once: %q", notices)
	}
	if q, _ := todoNow(s, root.ID).OpenQuestion(); q == nil || q.Body != question {
		t.Fatalf("the root lost its question: %+v", q)
	}
	const answer = "Proceed with implementation."
	sent, err := s.supervisoryAction(withAgentSend(ctx, answer), "server", "conv1", lead.MachineID, lead.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.call(sent, lead.MachineID, DeviceSessionSend, sendParams(lead.SessionID, answer, false), nil); err != nil {
		t.Fatal(err)
	}
	next := leadCall(s, lead, "task_plan", supervisorPlanArgs("Implementation"))
	second := scopedDispatchChild(t, s, next, root, lead, root.ID)
	waitFor(t, "the second phase worker", func() bool { return len(todoNow(s, second.ID).Agents) == 1 })
	leadAccepts(t, s, lead, second.ID)
	s.sweepParentCloseout(ctx)
	if todoNow(s, second.ID).DoneAt == nil || todoNow(s, root.ID).DoneAt != nil {
		t.Fatal("only the second phase should be closed")
	}
	leadAccepts(t, s, lead, root.ID)
	s.sweepParentCloseout(ctx)
	flushParentCloseoutDigest(s)
	if got := supervisionTo(f, "conv1", sigMainCloseout); len(got) != 1 {
		t.Fatalf("expected one closeout request in Main: %q", got)
	}
	mainAcceptsVerified(t, s, root.ID)
}

func TestParentCloseoutSupervisorSubmitsAnOwnerCreatedParent(t *testing.T) {
	s, f, root, parts := seatRequest(t, todoTestDB(t), "Audit")
	_, lead := attach(t, s, f, root.ID)
	holdDigests(s)
	leadAccepts(t, s, lead, parts[0].ID)
	if todoNow(s, root.ID).Supervision != nil {
		t.Fatal("the grouping parent already has a ledger")
	}
	runtimeChats(f, "conv1", "side")
	if _, err := runJSON(t, s, "side", "todo_update", map[string]any{"id": root.ID, "state": "done"}); err == nil || !strings.Contains(err.Error(), "task_review") {
		t.Fatalf("a side conversation could bypass the supervisor: %v", err)
	}
	leadAccepts(t, s, lead, root.ID)
	mainAcceptsVerified(t, s, root.ID)
}

func TestParentCloseoutRevalidatesBeforeDelivery(t *testing.T) {
	s, f := newTodoReadyService(t, &memStore{})
	holdDigests(s)
	ctx := t.Context()
	parent := createRequestAndPiece(t, s, "conv1", "Request", "", "", nil)
	first := createRequestAndPiece(t, s, "conv1", "First piece", "", parent.ID, nil)
	if _, err := s.editTodo(ctx, first.ID, dbTodoDoneEdit(true)); err != nil {
		t.Fatal(err)
	}
	second := createRequestAndPiece(t, s, "conv1", "Second piece", "", parent.ID, nil)
	flushParentCloseoutDigest(s)
	if notices := sendsToConversation(f, "conv1"); len(notices) != 0 {
		t.Fatalf("stale wake while a second piece is open: %q", notices)
	}
	if _, err := s.editTodo(ctx, second.ID, dbTodoDoneEdit(true)); err != nil {
		t.Fatal(err)
	}
	flushParentCloseoutDigest(s)
	if notices := sendsToConversation(f, "conv1"); len(notices) != 1 || !strings.Contains(notices[0], second.Title) {
		t.Fatalf("expected a wake for both pieces: %q", notices)
	}
}

func TestParentCloseoutWakeIsRaisedAgain(t *testing.T) {
	s, _ := newTodoReadyService(t, &memStore{})
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	ctx := context.Background()
	off := closeoutClock(s)

	parent := createRequestAndPiece(t, s, "conv1", "Request with its own criteria", "", "", nil)
	withOwnCriteria(s, parent.ID)
	p := createRequestAndPiece(t, s, "conv1", "Only piece", "", parent.ID, nil)
	if _, err := s.editTodo(ctx, p.ID, dbTodoDoneEdit(true)); err != nil {
		t.Fatal(err)
	}
	delivered := func(want string) {
		t.Helper()
		g, ok := pendingParentCloseout(s, parent.ID)
		if !ok || !strings.HasSuffix(g.Key, want) {
			t.Fatalf("pending wake = %+v (%v), want a key ending %q", g, ok, want)
		}
		s.supervise.mu.Lock()
		delete(s.supervise.Pending, g.id())
		s.supervise.mu.Unlock()
		s.wakesTold(ctx, []superviseSignal{g})
	}
	*off = 2 * time.Minute
	s.sweepParentCloseout(ctx)
	if got := todoNow(s, parent.ID); got.DoneAt != nil {
		t.Fatal("a parent with criteria of its own was closed by the hub")
	}
	delivered(p.ID)

	*off = 20 * time.Minute // inside the back-off
	s.sweepParentCloseout(ctx)
	if _, ok := pendingParentCloseout(s, parent.ID); ok {
		t.Fatal("raised again inside the back-off")
	}
	*off = 40 * time.Minute
	s.sweepParentCloseout(ctx)
	delivered("#2")
	*off = 80 * time.Minute
	s.sweepParentCloseout(ctx)
	delivered("#3")
	*off = 200 * time.Minute
	s.sweepParentCloseout(ctx)
	if _, ok := pendingParentCloseout(s, parent.ID); ok {
		t.Fatal("raised a fourth time")
	}
}

func TestCloseoutStatesForTheView(t *testing.T) {
	s, _ := newTodoReadyService(t, &memStore{})
	ctx := context.Background()
	container := createRequestAndPiece(t, s, "conv1", "Container", "", "", nil)
	own := createRequestAndPiece(t, s, "conv1", "Own criteria", "", "", nil)
	withOwnCriteria(s, own.ID)
	open := createRequestAndPiece(t, s, "conv1", "Still open", "", "", nil)
	for _, p := range []Todo{container, own, open} {
		piece := createRequestAndPiece(t, s, "conv1", "Piece of "+p.Title, "", p.ID, nil)
		if p.ID != open.ID {
			if _, err := s.editTodo(ctx, piece.ID, dbTodoDoneEdit(true)); err != nil {
				t.Fatal(err)
			}
		}
	}
	var list []listedTodo
	for _, td := range s.todosOf(ctx, "*") {
		list = append(list, listedTodo{Todo: td})
	}
	got := s.closeoutStates(ctx, list)
	if got[container.ID] != parentcloseout.StateAwaiting || got[own.ID] != parentcloseout.StateAwaiting || got[open.ID] != "" {
		t.Fatalf("states %v", got)
	}
	// Once the wakes are used up nobody is told again: the parent is unattended, no longer awaiting.
	*closeoutClock(s) = 10 * time.Minute // the pieces have settled
	_, ps := s.closeoutPieces(own.ID)
	key := parentcloseout.Key(ps, time.Time{})
	s.wakesTold(ctx, []superviseSignal{{Todo: own.ID, Kind: sigParentCloseout, Key: key, To: "conv1"}})
	if got := s.closeoutStates(ctx, list); got[own.ID] != parentcloseout.StateAwaiting {
		t.Fatalf("one wake delivered, more may follow: %v", got)
	}
	s.wakesTold(ctx, []superviseSignal{{Todo: own.ID, Kind: sigParentCloseout, Key: key + "#2", To: "conv1"}})
	s.wakesTold(ctx, []superviseSignal{{Todo: own.ID, Kind: sigParentCloseout, Key: key + "#3", To: "conv1"}})
	if got := s.closeoutStates(ctx, list); got[own.ID] != "" {
		t.Fatalf("every wake used up, yet still awaiting: %v", got)
	}
}

func flushParentCloseoutDigest(s *Service) {
	b := &s.supervise
	b.mu.Lock()
	if b.Timer != nil {
		b.Timer.Stop()
	}
	b.Timer, b.TimerAt = nil, time.Time{}
	clear(b.Told)
	clear(b.Batch)
	for id, g := range b.Pending {
		g.BatchTo, g.BatchUntil = "", time.Time{}
		g.At = time.Now().Add(-2 * time.Hour)
		b.Pending[id] = g
	}
	b.mu.Unlock()
	s.sendDigest(context.Background())
}

func TestParentCloseoutDefersAdmissionAndDeliveryDuringExternalWait(t *testing.T) {
	s, f := newTodoReadyService(t, &memStore{})
	holdDigests(s)
	ctx := t.Context()
	parent := createRequestAndPiece(t, s, "conv1", "Parent", "", "", nil)
	child := createRequestAndPiece(t, s, "conv1", "Child", "", parent.ID, nil)
	wait := func(parked, outside bool) {
		edit := s.todos.Edit()
		p := edit.Item(parent.ID)
		p.Holds.Outside = outside
		p.Supervision = &Supervision{Supervisor: "conv1"}
		if parked {
			p.Supervision.State = reviewParked
			p.Supervision.Reviews = []TaskReview{{Verdict: reviewParked, WaitingOn: "external", Until: time.Now().Add(time.Hour)}}
		}
		edit.Close()
	}
	wait(true, false)
	if _, err := s.editTodo(ctx, child.ID, dbTodoDoneEdit(true)); err != nil {
		t.Fatal(err)
	}
	if _, ok := pendingParentCloseout(s, parent.ID); ok {
		t.Error("queued first wake during park")
	}
	wait(false, false)
	s.evaluateParentCloseout(ctx, parent.ID)
	if _, ok := pendingParentCloseout(s, parent.ID); !ok {
		t.Fatal("missing wake after park ended")
	}
	wait(false, true)
	flushParentCloseoutDigest(s)
	if got := len(sendsToConversation(f, "conv1")); got != 0 {
		t.Errorf("sent %d wakes during outside hold", got)
	}
	wait(false, false)
	s.evaluateParentCloseout(ctx, parent.ID)
	flushParentCloseoutDigest(s)
	if got := len(sendsToConversation(f, "conv1")); got != 1 {
		t.Fatalf("got %d wakes after wait ended", got)
	}
}
