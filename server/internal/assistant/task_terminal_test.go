package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func dispatchTerminalTask(t *testing.T, optIn, receipt bool) (*Service, *fakeHub, Todo) {
	t.Helper()
	return dispatchTerminalTaskOn(t, nil, optIn, receipt)
}

func dispatchTerminalTaskOn(t *testing.T, store Store, optIn, receipt bool) (*Service, *fakeHub, Todo) {
	t.Helper()
	s, f := newQuietServiceOn(t, store)
	f.answerNode(DeviceSessionStart, func(machine string, raw json.RawMessage) (any, error) {
		var in struct {
			Token string `json:"task_terminal_token"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		row := proto.Session{SessionID: "task-worker", MachineID: machine, Status: proto.StatusIdle,
			PaneID: "pane", TabID: "tab", WorkspaceID: "workspace", Agent: "claude", StartedByPersona: true}
		f.sessions[machine] = []proto.Session{row}
		out := map[string]any{"session": row}
		if in.Token != "" && receipt {
			out["task_terminal"] = devicewire.TaskTerminal{
				Token: in.Token, SessionID: row.SessionID, PaneID: row.PaneID, TabID: row.TabID,
				WorkspaceID: row.WorkspaceID, PID: 123, Process: "fixture",
			}
		}
		return out, nil
	})
	var p *TaskPlan
	if !optIn {
		// A plan that arrives claiming the owner's consent and a receipt (a tool call cannot: they are no task_plan fields).
		res, err := s.planTasksIn(t.Context(), "conv1", PlanTask{Title: "Finish a synthetic task", Prompt: "Write a task receipt", Machine: "box", Cwd: "/work",
			CloseTabOnAccept: true, TerminalCleanup: "closed", TerminalTarget: taskTerminalTarget{Machine: "claimed"}})
		if err != nil {
			t.Fatal(err)
		}
		p, err = s.loadPlan(t.Context(), planID(t, res))
		if err != nil {
			t.Fatal(err)
		}
		if p.Tasks[0].CloseTabOnAccept || p.Tasks[0].TerminalCleanup != "" || p.Tasks[0].TerminalTarget.Machine != "" {
			t.Fatal("the plan supplied owner consent or a terminal receipt")
		}
	} else {
		id := saveStoredPlan(t, s, "conv1", PlanTask{Title: "Finish a synthetic task", Prompt: "Write a task receipt", Machine: "box", Cwd: "/work",
			CloseTabOnAccept: true, TerminalCleanup: "closed", TerminalTarget: taskTerminalTarget{Machine: "claimed"}})
		var err error
		p, err = dispatchStoredPlan(t.Context(), s, id)
		if err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "task Agent linked", func() bool { return len(onlyTodo(s).Agents) == 1 })
	task := onlyTodo(s)
	pt, _, err := s.taskTerminalPlan(t.Context(), task)
	if err != nil || pt.CloseTabOnAccept != optIn || (pt.TerminalTarget.Machine != "") != (optIn && receipt) {
		t.Fatalf("saved consent and receipt = %+v, %v", pt, err)
	}
	return s, f, task
}

func TestTaskTerminalReviewOnlyAfterAcceptance(t *testing.T) {
	for _, scenario := range []struct {
		name        string
		optIn       bool
		noReceipt   bool
		outcome     string
		change      func(*proto.Session)
		shouldClose bool
		closeErr    error
		unreadable  bool
	}{
		{name: "accepted", optIn: true, shouldClose: true},
		{name: "clean profile"},
		{name: "uncertain ownership", optIn: true, noReceipt: true},
		{name: "cannot", optIn: true, outcome: outcomeCannot},
		{name: "owner viewing", optIn: true, change: func(s *proto.Session) { s.SeenAt = time.Now() }},
		{name: "queued", optIn: true, change: func(s *proto.Session) { s.Queued = []string{"More work"} }},
		{name: "interaction", optIn: true, change: func(s *proto.Session) { s.PendingInteractions = 1 }},
		{name: "working", optIn: true, change: func(s *proto.Session) { s.Status = proto.StatusWorking }},
		{name: "replaced pane", optIn: true, change: func(s *proto.Session) { s.PaneID = "replacement" }},
		{name: "disconnect after dispatch", optIn: true, shouldClose: true, closeErr: rpc.ErrClosed},
		{name: "deadline across the bus", optIn: true, shouldClose: true, closeErr: relayedDeadline},
		{name: "node failed after close", optIn: true, shouldClose: true, closeErr: nodeAfterWrite},
		{name: "unreadable close receipt", optIn: true, shouldClose: true, unreadable: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			s, f, task := dispatchTerminalTask(t, scenario.optIn, !scenario.noReceipt)
			var closes int
			f.mu.Lock()
			if scenario.change != nil {
				scenario.change(&f.sessions["box"][0])
			}
			f.nodes[devicewire.MethodCloseTaskTerminal] = func(machine string, raw json.RawMessage) (any, error) {
				closes++
				cur := todoNow(s, task.ID)
				if cur.DoneAt == nil || cur.DoneBy != managerstore.DoneByReview {
					t.Error("close requested before the task was marked done")
				}
				pt, _, err := s.taskTerminalPlan(context.Background(), cur)
				if err != nil || pt.TerminalCleanup != devicewire.TaskTerminalPending ||
					!strings.Contains(string(raw), pt.TerminalTarget.Token) {
					t.Errorf("close lacks recorded one-shot claim or identity: %+v, %v", pt, err)
				}
				var req devicewire.TaskTerminalCloseRequest
				if err := json.Unmarshal(raw, &req); err != nil {
					return nil, err
				}
				f.mu.Unlock()
				authorized := s.authorizeTaskTerminal(context.Background(), machine, req)
				repeated := s.authorizeTaskTerminal(context.Background(), machine, req)
				f.mu.Lock()
				if !authorized || repeated {
					t.Errorf("authorization = %t, repeated = %t", authorized, repeated)
				}
				f.sessions["box"] = nil
				if scenario.closeErr != nil {
					return nil, scenario.closeErr
				}
				if scenario.unreadable {
					return 42, nil
				}
				return map[string]string{"status": devicewire.TaskTerminalClosed}, nil
			}
			f.mu.Unlock()
			want := devicewire.TaskTerminalSkipped
			if scenario.shouldClose {
				want = devicewire.TaskTerminalClosed
			}
			if scenario.closeErr != nil || scenario.unreadable {
				want = devicewire.TaskTerminalPending
			}
			workerReportedDone(t, s, task.ID)
			review := func() {
				t.Helper()
				var res string
				var err error
				if scenario.outcome == outcomeCannot {
					res, err = reviewErr(s, task.ID, closeTaskArgs("cannot", "the work cannot be done"))
				} else { // the task has no criteria: Persona's own acceptance closes it
					res, err = acceptTodoErr(s, task.ID)
				}
				if err != nil || !strings.Contains(res, "Terminal cleanup: "+want) {
					t.Fatalf("review = %q, %v, want %s", res, err, want)
				}
				if want == devicewire.TaskTerminalPending && !strings.Contains(res, "may have reached the node") {
					t.Errorf("the review did not explain why terminal cleanup is pending: %s", res)
				}
			}
			review()
			if scenario.optIn {
				before := feedKinds(s, "conv1")
				review()
				if after := feedKinds(s, "conv1"); after != before {
					t.Fatalf("repeated acceptance wrote another feed item: %s → %s", before, after)
				}
			}
			if (closes == 1) != scenario.shouldClose || closes > 1 {
				t.Fatalf("close requests = %d", closes)
			}
			s.orphanWatch(t.Context(), time.Now())
			if orphan, ok := s.orphanOf(task.ID); ok {
				t.Fatalf("a reviewed task became orphaned: %+v", orphan)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, call := range f.calls {
				if call.Method == deviceSessionRetire || call.Method == "session.close" {
					t.Errorf("review used ordinary archive/close: %s", call.Method)
				}
			}
		})
	}
}

func TestTaskTerminalOwnerMarksDoneWithoutReview(t *testing.T) {
	s, f, task := dispatchTerminalTask(t, true, true)
	if r := request(s, "PATCH", "/api/v1/todos/"+task.ID, `{"done":true}`); r.Code != http.StatusOK {
		t.Fatalf("mark done: %d %s", r.Code, r.Body)
	}
	res, err := acceptTodoErr(s, task.ID)
	if err != nil || !strings.Contains(res, "Terminal cleanup: skipped") {
		t.Fatalf("review of already done task = %q, %v", res, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, call := range f.calls {
		if call.Method == devicewire.MethodCloseTaskTerminal {
			t.Fatal("manually completed task acquired a cleanup claim")
		}
	}
}

func TestTaskTerminalDisappearanceBeforeAcceptanceStillOrphans(t *testing.T) {
	s, f, task := dispatchTerminalTask(t, true, true)
	f.setSessions("box")
	// Past the start grace, its computer not listing it on two passes a confirmation window apart is its end.
	first := time.Now().Add(supervision.UnlistedStartGrace)
	s.orphanWatch(t.Context(), first)
	if sig, ok := s.orphanSignal(todoNow(s, task.ID)); ok {
		t.Fatalf("one pass without the session reported it gone: %+v", sig)
	}
	s.orphanWatch(t.Context(), first.Add(supervision.UnlistedConfirmAfter))
	sig, ok := s.orphanSignal(todoNow(s, task.ID))
	if !ok || sig.Kind != sigWorkerFault || sig.Orphan != orphanClosed {
		t.Fatalf("original worker gone before acceptance: %+v, %t", sig, ok)
	}
}
