package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// reviewTestTask plans one supervised task from conv1 and waits for either its linked Agent or its failed start.
func reviewTestTask(t *testing.T, s *Service, f *fakeHub, over map[string]any, startErr error) Todo {
	t.Helper()
	known := map[string]bool{}
	for _, todo := range s.todosOf(context.Background(), "conv1") {
		known[todo.ID] = true
	}
	f.mu.Lock()
	f.failStart = startErr
	f.mu.Unlock()
	raw, err := json.Marshal(briefTask(over))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.toolTaskPlan(context.Background(), "conv1", raw); err != nil {
		t.Fatal(err)
	}
	var found Todo
	waitFor(t, "the planned task's start result", func() bool {
		for _, todo := range s.todosOf(context.Background(), "conv1") {
			if known[todo.ID] {
				continue
			}
			if startErr != nil && todo.FailedStart() || startErr == nil && len(todo.Agents) == 1 {
				found = todo
				return true
			}
		}
		return false
	})
	f.mu.Lock()
	f.failStart = nil
	f.mu.Unlock()
	return found
}

func reviewTestAsk(s *Service, id string) *todoAsk {
	ask, ok := s.todoAsks(context.Background())[id]
	if !ok {
		return nil
	}
	return &ask
}

func failedStartReviewService(t *testing.T, withStore bool) (*Service, *fakeHub, Store) {

	t.Helper()
	var st Store
	if withStore {
		st = todoTestDB(t)
	}
	s, f := newQuietServiceOn(t, st)
	s.reports.mu.Lock()
	s.reports.delay = time.Hour
	s.reports.mu.Unlock()
	t.Cleanup(func() {
		s.reports.mu.Lock()
		defer s.reports.mu.Unlock()
		if s.reports.timer != nil {
			s.reports.timer.Stop()
		}
	})
	return s, f, st
}

// Accepted and cancelled reviews both settle the failed-start fields in memory and in the store, without inventing
// completion effects for a task whose Agent never ran. The unreviewed fixture is the positive failed-start control.
func TestTaskReviewClosesAFailedStart(t *testing.T) {
	for _, withStore := range []bool{false, true} {
		for _, tc := range []struct {
			verdict string
			doneBy  string
		}{{verdict: reviewCancelled, doneBy: managerstore.DoneByCancelled}, {verdict: reviewAccepted, doneBy: managerstore.DoneByReview}} {
			name := tc.verdict + "/memory"
			if withStore {
				name = tc.verdict + "/postgres"
			}
			t.Run(name, func(t *testing.T) {
				s, f, st := failedStartReviewService(t, withStore)
				todo := reviewTestTask(t, s, f, nil, errors.New("synthetic start failure"))
				before := todoNow(s, todo.ID)
				if !before.FailedStart() || before.StartFailedAt == nil || before.DoneBy != "" {
					t.Fatalf("failed-start fixture = %+v", before)
				}
				v := projectedView(listedTodo{Todo: before}, time.Now())
				if v.Section != assistantwire.TodoListSectionNeedsYou || v.Reason != assistantwire.TodoReasonFailedStart {
					t.Fatalf("unreviewed failed start is not actionable: %+v", v)
				}
				waitFor(t, "the original failed-start report", func() bool {
					s.reports.mu.Lock()
					defer s.reports.mu.Unlock()
					item := s.reports.pending[todo.ID]
					return item != nil && item.state == reportFailed
				})

				s.reports.mu.Lock()
				pending := s.reports.pending[todo.ID]
				var reportBefore reportItem
				hadReport := pending != nil
				if hadReport {
					reportBefore = *pending
				}
				s.reports.mu.Unlock()
				pushesBefore := len(f.pushed())

				var err error
				if tc.verdict == reviewAccepted {
					_, err = acceptTodoErr(s, todo.ID)
				} else {
					_, err = reviewErr(s, todo.ID, closeTaskArgs("unwanted", "review the failed start"))
				}
				if err != nil {
					t.Fatal(err)
				}
				s.tasks.outcomeRuns.Wait()
				got := todoNow(s, todo.ID)
				if got.StartError != "" || got.DoneBy != tc.doneBy || got.DoneAt == nil {
					t.Fatalf("reviewed failed start = %+v, want start_error empty and done_by %q", got, tc.doneBy)
				}
				if database, ok := st.(*managerstore.Store); ok {
					stored, err := database.GetTodo(context.Background(), todo.ID)
					if err != nil || stored.StartError != got.StartError || stored.DoneBy != got.DoneBy || stored.DoneAt == nil || !stored.DoneAt.Equal(*got.DoneAt) {
						t.Fatalf("stored = %+v, memory = %+v, err=%v", stored, got, err)
					}
				}
				v = projectedView(listedTodo{Todo: got}, time.Now())
				if v.Section == assistantwire.TodoListSectionNeedsYou || v.Reason == assistantwire.TodoReasonFailedStart {
					t.Fatalf("the reviewed failed start still asks for action: %+v", v)
				}

				s.reports.mu.Lock()
				afterReport := s.reports.pending[todo.ID]
				s.reports.mu.Unlock()
				if hadReport != (afterReport != nil) || hadReport && (afterReport.state != reportBefore.state || afterReport.text != reportBefore.text) {
					t.Fatalf("a close report was added: before=%+v, after=%+v", reportBefore, afterReport)
				}
				if askOf(s, todo.ID) != nil || len(f.pushed()) != pushesBefore {
					t.Fatalf("a conclusion or notification was added: ask=%+v pushes=%d",
						askOf(s, todo.ID), len(f.pushed()))
				}
				s.tasks.mu.Lock()
				outcome := false
				for key := range s.tasks.outcomes {
					outcome = outcome || strings.HasPrefix(key, "outcome:"+todo.ID+":")
				}
				s.tasks.mu.Unlock()
				if outcome {
					t.Fatal("an outcome was recorded for a task that never started")
				}
			})
		}
	}
}

// The predecessor failed to start and was cancelled; its continuation is parked. Only the predecessor's stale
// failed-start reminder disappears. The continuation and its lineage remain open, parked, and need no owner decision.
func TestCancelledFailedStartWithParkedContinuation(t *testing.T) {
	for _, withStore := range []bool{false, true} {
		name := "memory"
		if withStore {
			name = "postgres"
		}
		t.Run(name, func(t *testing.T) {
			s, f, _ := failedStartReviewService(t, withStore)
			title := "failed start with parked continuation"
			first := reviewTestTask(t, s, f, map[string]any{"title": title}, errors.New("synthetic start failure"))
			// Reconstruct a historical successor chain. New continues calls now reopen first in place.
			second, err := s.createTaskTodo(context.Background(), title, "Continue the original fix", "conv1", "", "")
			if err != nil {
				t.Fatal(err)
			}
			brief, err := s.ensureTaskBrief(context.Background(), first)
			if err != nil {
				t.Fatal(err)
			}
			legacyLink(t, s, brief.ID, second.ID, first.ID, "the first Agent did not start")
			if err := s.linkTodoAgent(context.Background(), second.ID, "box", "legacy-agent", title, "/code/app", "claude"); err != nil {
				t.Fatal(err)
			}
			s.superviseTodo(context.Background(), second.ID, "conv1", brief.Criteria, brief.ExpectNow)

			raw, err := s.todoView(context.Background(), second.ID)
			if err != nil {
				t.Fatal(err)
			}
			var view struct {
				Lineage []LineageStep `json:"lineage"`
			}
			if err := json.Unmarshal(raw, &view); err != nil || len(view.Lineage) != 2 ||
				view.Lineage[0].TodoID != first.ID || view.Lineage[1].TodoID != second.ID || view.Lineage[1].Continues != first.ID {
				t.Fatalf("continuation lineage = %+v, raw=%s, err=%v", view.Lineage, raw, err)
			}
			if _, err := reviewErr(s, first.ID, closeTaskArgs("unwanted", "the replacement has the work")); err != nil {
				t.Fatal(err)
			}
			if _, err := reviewErr(s, second.ID, unrelatedPark()); err != nil {
				t.Fatal(err)
			}

			firstNow, secondNow := todoNow(s, first.ID), todoNow(s, second.ID)
			firstView := projectedView(listedTodo{Todo: firstNow}, time.Now())
			if firstNow.StartError != "" || firstNow.DoneBy != managerstore.DoneByCancelled || firstView.Section == assistantwire.TodoListSectionNeedsYou || firstView.Reason == assistantwire.TodoReasonFailedStart {
				t.Fatalf("cancelled predecessor still has a failed-start reminder: todo=%+v view=%+v", firstNow, firstView)
			}
			if secondNow.DoneAt != nil || secondNow.ReviewState() != reviewParked || askOf(s, second.ID) != nil {
				t.Fatalf("continuation is no longer parked without a decision: %+v, ask=%+v", secondNow, askOf(s, second.ID))
			}
			secondView := projectedView(listedTodo{Todo: secondNow, Ask: reviewTestAsk(s, second.ID)}, time.Now())
			if secondView.Section == assistantwire.TodoListSectionNeedsYou || secondView.Reason == assistantwire.TodoReasonOwnerDecides {
				t.Fatalf("parked continuation asks for action: %+v", secondView)
			}
			staleAgent := proto.Session{MachineID: "box", SessionID: secondNow.Agents[0].SessionID, State: proto.StateWorking,
				Status: proto.StatusWorking, UpdatedAt: time.Now().Add(-6 * time.Hour)}
			if signals := watchSignals(secondNow, []proto.Session{staleAgent}, time.Now().Add(24*time.Hour)); len(signals) != 0 {
				t.Fatalf("parked continuation produced needs-user signals: %+v", signals)
			}
		})
	}
}

// A late receipt is not a new turn, and the late Agent's own turn is no word that the task wants more either: an
// accepted failed start with a still-linked Agent stays closed until its conversation sends that Agent more (#7539);
// the turn that starts then reopens it, and its completed end waits for review again. A cancelled failed start never
// reopens this way.
func TestReviewedFailedStartAndLateAgentWork(t *testing.T) {
	t.Run("accepted", func(t *testing.T) {
		s, f, todo := newSupervisedService(t)
		if err := s.failTodo(context.Background(), todo.ID, "synthetic start failure"); err != nil {
			t.Fatal(err)
		}
		f.setSessions("box", workerRow(todo.Agents[0], proto.StatusOffline, time.Now()))
		if _, err := acceptTodoErr(s, todo.ID); err != nil {
			t.Fatal(err)
		}
		got := todoNow(s, todo.ID)
		if got.StartError != "" || got.DoneBy != managerstore.DoneByReview || got.DoneAt == nil {
			t.Fatalf("accepted failed start = %+v", got)
		}
		agentTurn(s, f, proto.StatusDone, "a receipt from the old turn", 0)
		if got = todoNow(s, todo.ID); got.DoneAt == nil || got.ReopenedAt != nil {
			t.Fatalf("an old receipt reopened the task: %+v", got)
		}

		agentTurn(s, f, proto.StatusWorking, "", 0)
		if got = todoNow(s, todo.ID); got.DoneAt == nil || got.ReopenedAt != nil || got.DoneBy != managerstore.DoneByReview {
			t.Fatalf("the late Agent's own turn reopened the accepted task: %+v", got)
		}
		agentTurn(s, f, proto.StatusDone, "the late turn is over", 0)
		if _, err := s.routeToTask(context.Background(), "conv1", todo.ID, "carry on with the task"); err != nil {
			t.Fatalf("the owner's message on its card: %v", err)
		}
		agentTurn(s, f, proto.StatusWorking, "", 0)
		got = todoNow(s, todo.ID)
		if got.DoneAt != nil || got.ReopenedAt == nil || got.StartError != "" || got.DoneBy != "" {
			t.Fatalf("a turn its conversation sent did not reopen the accepted task: %+v", got)
		}
		f.judge = `{"verdict":"done","reason":"the new work is complete"}`
		agentTurn(s, f, proto.StatusDone, "the new turn is complete", 0)
		waitFor(t, "review of the new turn", func() bool { return todoNow(s, todo.ID).Supervision.State == reviewPending })
		got = todoNow(s, todo.ID)
		if got.DoneAt != nil || got.Supervision.State != reviewPending {
			t.Fatalf("the new turn did not wait for review: %+v", got)
		}
		if _, err := acceptTodoErr(s, todo.ID); err != nil {
			t.Fatal(err)
		}
		if got = todoNow(s, todo.ID); got.DoneAt == nil || got.DoneBy != managerstore.DoneByReview || got.StartError != "" {
			t.Fatalf("the second acceptance did not close the task: %+v", got)
		}
	})

	t.Run("cancelled", func(t *testing.T) {
		s, f, todo := newSupervisedService(t)
		if err := s.failTodo(context.Background(), todo.ID, "synthetic start failure"); err != nil {
			t.Fatal(err)
		}
		if _, err := reviewErr(s, todo.ID, closeTaskArgs("unwanted", "no more work")); err != nil {
			t.Fatal(err)
		}
		got := todoNow(s, todo.ID)
		if got.StartError != "" || got.DoneBy != managerstore.DoneByCancelled || got.DoneAt == nil {
			t.Fatalf("cancelled failed start = %+v", got)
		}
		agentTurn(s, f, proto.StatusWorking, "", 0)
		if got = todoNow(s, todo.ID); got.DoneAt == nil || got.DoneBy != managerstore.DoneByCancelled || got.ReopenedAt != nil {
			t.Fatalf("a late turn reopened the cancelled task: %+v", got)
		}
	})
}

// A genuine pending review stays visible; clearing a reviewed failed start must not hide it.
func TestPendingReviewStaysVisible(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	waitsForReview(t, s, f, todo.ID, "the requested work is ready for review")
	got := todoNow(s, todo.ID)
	if got.DoneAt != nil || got.Supervision.State != reviewPending {
		t.Fatalf("pending-review fixture = %+v", got)
	}
	v := projectedView(listedTodo{Todo: got, Ask: reviewTestAsk(s, todo.ID)}, time.Now())
	if v.Section != assistantwire.TodoListSectionJustFinished || v.Reason != assistantwire.TodoReasonFinishedUnseen {
		t.Fatalf("pending review is no longer visible: %+v", v)
	}
}

func mainPlansASupervisedPiece(t *testing.T, s *Service, root string) string {
	t.Helper()
	task := map[string]any{"title": "Check the sample", "prompt": "Verify the output", "machine": "box", "cwd": "/code/app",
		"done_when": []string{"The output is verified"}, "part_of": root, "supervisor": true}
	result, err := runJSON(t, s, "conv1", "task_plan", map[string]any{"tasks": []any{task}})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := s.loadPlan(t.Context(), planIDRe.FindString(result))
	if err != nil || plan == nil || plan.Tasks[0].TodoID == "" {
		t.Fatalf("worker start: %+v %v", plan, err)
	}
	return plan.Tasks[0].TodoID
}

func TestOnlyMainCanCancelAnAssignedFailedWorkerStart(t *testing.T) {
	s, f := newQuietService(t)
	root := startTaskLeader(t, s, f)
	f.mu.Lock()
	f.failStart = errors.New("synthetic worker start failure")
	f.mu.Unlock()
	worker := mainPlansASupervisedPiece(t, s, root.ID)
	waitFor(t, "the failure in the ledger", func() bool { return todoNow(s, worker).StartError != "" })
	res := leaderCall(s, "task_review", withTodo(worker, closeTaskArgs("unwanted", "stop the failed worker")))
	if !res.IsError || todoNow(s, worker).StartError == "" {
		t.Fatalf("supervisor cancellation: %+v", res)
	}
	if _, err := reviewErr(s, worker, closeTaskArgs("unwanted", "stop the failed worker")); err != nil {
		t.Fatal(err)
	}
	got := todoNow(s, worker)
	if got.StartError != "" || got.DoneBy != managerstore.DoneByCancelled || got.DoneAt == nil {
		t.Fatalf("cancelled worker = %+v", got)
	}
	v := projectedView(listedTodo{Todo: got}, time.Now())
	if v.Section == assistantwire.TodoListSectionNeedsYou || v.Reason == assistantwire.TodoReasonFailedStart {
		t.Fatalf("cancelled worker still asks for action: %+v", v)
	}
}

// Only Main can start an Agent, so a subtask that did not start is told Main, not the supervisor Agent it is under.
func TestOwnerCanRetryASupervisedWorkersFailedStart(t *testing.T) {
	s, f := newQuietService(t)
	root := startTaskLeader(t, s, f)
	f.mu.Lock()
	f.failStart = keptRefusal(proto.CodeShellWaiting)
	f.mu.Unlock()
	worker := mainPlansASupervisedPiece(t, s, root.ID)
	waitFor(t, "the failed start recorded for the owner", func() bool {
		return todoNow(s, worker).FailedStart() && !s.taskStartOnWay(worker)
	})
	// The failed task is visible before the start finishes recording its kept pane.
	requestTestIdle(t, s)
	_, p, i, err := s.remedyOf(t.Context(), worker)
	if err != nil {
		t.Fatal(err)
	}
	if task := p.Tasks[i]; task.Start != nil || keptTabOf(task, time.Now()) != "w1:p2" {
		t.Fatalf("expected a manually retryable kept tab: %+v", task)
	}
	waitFor(t, "the failed-start signal in the supervisor session", func() bool {
		return hasSignal(strings.Join(sendsTo(f, "box", "s1"), "\n"), sigWorkerFault)
	})
	f.mu.Lock()
	f.failStart = nil
	f.mu.Unlock()
	if status, body := serveJSON(t, s, "POST", "/api/v1/todos/"+worker+"/retry", "en", "{}"); status != 200 {
		t.Fatalf("owner retry: %d %v", status, body)
	}
	waitFor(t, "the worker to start", func() bool {
		return len(todoWorkingMembers(todoNow(s, worker))) == 1
	})
	if st := startsOf(f); st[len(st)-1]["in_pane"] != "w1:p2" {
		t.Fatalf("retry did not reuse the kept tab: %v", st[len(st)-1])
	}
	if told := strings.Join(sendsTo(f, "box", "s1"), "\n"); strings.Count(told, "signal=worker_fault") != 1 || len(f.notices()) != 0 {
		t.Fatalf("expected one failure at the supervisor and a silent retry: %s", told)
	}
	if got := todoNow(s, worker); len(todoWorkingMembers(got)) != 1 || supervisorOf(got) != "box/s1" {
		t.Fatalf("repaired worker lost supervision: %+v", got)
	}
}

func unrelatedPark() map[string]any {
	return waitTaskArgs("The design team has to pick the icon set first", "3d", "")
}
