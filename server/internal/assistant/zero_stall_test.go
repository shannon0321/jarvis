package assistant

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/parentcloseout"
	"github.com/shannon0321/jarvis/server/internal/assistant/sessionwait"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// zeroStallTask plans one supervised task with its worker on box, Main conv1 supervising it (newQuietServiceOn), and
// stops the digest timers so each test sends what is pending itself.
func zeroStallTask(t *testing.T) (*Service, *fakeHub, Todo, TodoAgent) {
	t.Helper()
	s, f := newQuietServiceOn(t, todoTestDB(t))
	todo := planWithTool(t, s, f, map[string]any{"title": "Zero stall", "prompt": "Do the work.", "machine": "box",
		"cwd": "/code/app", "done_when": []string{"Done"}})
	freezeDigestTimers(t.Context(), s)
	return s, f, todo, todo.Agents[0]
}

func workerRow(w TodoAgent, status string, updated time.Time) proto.Session {
	state := proto.StateIdle
	if status == proto.StatusWorking {
		state = proto.StateWorking
	}
	return proto.Session{MachineID: w.MachineID, SessionID: w.SessionID, Agent: "codex", Cwd: w.Cwd, Status: status,
		State: state, Rev: 20, OutputTokens: 200, UpdatedAt: updated}
}

// pendingFaults are the worker_fault signals waiting for todo, by fault kind.
func pendingFaults(s *Service, todo string) map[string]superviseSignal {
	s.supervise.mu.Lock()
	defer s.supervise.mu.Unlock()
	out := map[string]superviseSignal{}
	for _, g := range s.supervise.Pending {
		if g.Todo == todo && g.Kind == sigWorkerFault {
			out[g.FaultKind] = g
		}
	}
	return out
}

func clearPending(s *Service) {
	s.supervise.mu.Lock()
	defer s.supervise.mu.Unlock()
	s.supervise.Pending = map[string]superviseSignal{}
}

func TestWaitWhileAnAgentWorksOnlyArmsTheNextCheckAndNeverParks(t *testing.T) {
	s, f, todo, w := zeroStallTask(t)
	f.setSessions(w.MachineID, workerRow(w, proto.StatusWorking, time.Now()))

	out, err := reviewErr(s, todo.ID, map[string]any{"wait": map[string]any{"in": "30m", "note": "Check the test run"}})
	if err != nil || !strings.Contains(out, "keeps running") {
		t.Fatalf("task_review wait = %q, %v; want a running check", out, err)
	}
	cur := todoNow(s, todo.ID)
	v := cur.Supervision
	if v.Parking() != nil || cur.ReviewState() == reviewParked {
		t.Fatalf("a wait with its Agent at work parked the task: state %q", v.State)
	}
	if phase := v.ControlPhaseFor(cur); phase != supervision.Running || supervision.Quiescent(phase) {
		t.Fatalf("control phase = %q, want running (not quiescent)", phase)
	}
	if v.NextCheckAt == nil || v.NextCheckAt.Before(time.Now().Add(29*time.Minute)) || v.CheckNote != "Check the test run" {
		t.Fatalf("next check = %v %q, want in 30m with its note", v.NextCheckAt, v.CheckNote)
	}

	// Naming something outside its Agents parks it legally, whatever they do.
	if out, err := reviewErr(s, todo.ID, map[string]any{"wait": map[string]any{"in": "2h", "on": "ci", "note": "Release pipeline"}}); err != nil {
		t.Fatalf("task_review wait on ci = %q, %v", out, err)
	}
	cur = todoNow(s, todo.ID)
	if p := cur.Supervision.Parking(); p == nil || p.WaitingOn != parkExternalEvent || cur.Supervision.ControlPhaseFor(cur) != supervision.WaitingExternal {
		t.Fatalf("wait on ci = %+v phase %q, want a legal external park", p, cur.Supervision.ControlPhaseFor(cur))
	}
}

func TestWaitWithNoLiveAgentStillParksOnTheDate(t *testing.T) {
	s, f, todo, w := zeroStallTask(t)
	f.setSessions(w.MachineID, workerRow(w, proto.StatusIdle, time.Now()))
	if out, err := reviewErr(s, todo.ID, map[string]any{"wait": map[string]any{"in": "1h", "note": "Check tomorrow's data"}}); err != nil || !strings.Contains(out, "will be checked") {
		t.Fatalf("task_review wait = %q, %v", out, err)
	}
	if p := todoNow(s, todo.ID).Supervision.Parking(); p == nil || !supervision.DatePark(p, parkDate) {
		t.Fatalf("parking = %+v, want a date park", p)
	}
}

// fleetSettled waits until the fleet queue ran everything put on it before this call (it runs in order).
func fleetSettled(s *Service) {
	done := make(chan struct{})
	s.inOrder(func() { close(done) })
	<-done
}

func TestAWorkerGoingOfflineMidRunIsToldAtOnceButNotAStopOrAFlap(t *testing.T) {
	t.Run("lost, then a flap within the cooldown", func(t *testing.T) {
		s, _, todo, w := zeroStallTask(t)
		now := time.Now()
		s.setSessions(w.MachineID, []proto.Session{workerRow(w, proto.StatusWorking, now)})
		s.setSessions(w.MachineID, []proto.Session{workerRow(w, proto.StatusOffline, now)})
		fleetSettled(s)
		g, ok := pendingFaults(s, todo.ID)[supervision.StallWorkerOffline]
		if !ok || g.Session != w.SessionID || !strings.Contains(g.Detail, "offline") {
			t.Fatalf("pending faults = %+v, want one worker_offline for %s", pendingFaults(s, todo.ID), w.SessionID)
		}
		clearPending(s)
		s.setSessions(w.MachineID, []proto.Session{workerRow(w, proto.StatusWorking, now)})
		s.setSessions(w.MachineID, []proto.Session{workerRow(w, proto.StatusInterrupted, now)})
		fleetSettled(s)
		if got := pendingFaults(s, todo.ID); len(got) != 0 {
			t.Fatalf("a flap within the cooldown was told again: %+v", got)
		}
	})
	t.Run("a stop its owner asked for", func(t *testing.T) {
		s, _, todo, w := zeroStallTask(t)
		now := time.Now()
		stopped := workerRow(w, proto.StatusOffline, now)
		stopped.Capabilities = &proto.SessionCapabilities{StopCause: proto.StopUser}
		s.setSessions(w.MachineID, []proto.Session{workerRow(w, proto.StatusWorking, now)})
		s.setSessions(w.MachineID, []proto.Session{stopped})
		fleetSettled(s)
		if got := pendingFaults(s, todo.ID); len(got) != 0 {
			t.Fatalf("an owner's stop was told as a loss: %+v", got)
		}
	})
}

func TestStallWatchWakesTheSupervisorPastItsCheckForALostWorkerAndEscalatesToMainAfterFiveMinutes(t *testing.T) {
	s, f, todo, w := zeroStallTask(t)
	ctx := t.Context()
	now := time.Now().UTC()
	ahead := now.Add(time.Hour)
	if _, _, err := s.updateSupervisionAt(ctx, todo.ID, now, func(v *Supervision) bool { v.NextCheckAt = &ahead; return true }); err != nil {
		t.Fatal(err)
	}
	f.setSessions(w.MachineID, workerRow(w, proto.StatusOffline, now.Add(-time.Minute)))

	s.superviseWatch(ctx, now)
	g, ok := pendingFaults(s, todo.ID)[supervision.StallWorkerOffline]
	if !ok || !strings.Contains(g.Detail, "worker offline") {
		t.Fatalf("first pass: pending faults %+v, want an immediate worker_offline wake despite NextCheckAt an hour ahead", pendingFaults(s, todo.ID))
	}
	if st, ok := s.supervise.stalls.Of(todo.ID); !ok || st.Reason != supervision.StallWorkerOffline {
		t.Fatalf("stall = %+v %v", st, ok)
	}
	s.sendDigest(ctx)
	if notices := strings.Join(f.noticesTo("conv1"), "\n"); !strings.Contains(notices, todo.ID) {
		t.Fatalf("the supervisor was not told: %q", notices)
	}

	// The supervisor did not recover it: five minutes on, Main hears of it once.
	clearPending(s)
	s.superviseWatch(ctx, now.Add(2*time.Minute))
	if got := pendingFaults(s, todo.ID); len(got) != 0 {
		t.Fatalf("within five minutes: %+v, want nothing new", got)
	}
	s.superviseWatch(ctx, now.Add(supervision.StallRecoverWithin))
	esc, ok := pendingFaults(s, todo.ID)[supervision.FaultTaskStalled]
	if !ok || esc.To != "conv1" || !esc.SupervisorUp {
		t.Fatalf("after five minutes: %+v, want one task_stalled line to Main", pendingFaults(s, todo.ID))
	}
	clearPending(s)
	s.superviseWatch(ctx, now.Add(supervision.StallRecoverWithin+time.Minute))
	if got := pendingFaults(s, todo.ID); len(got) != 0 {
		t.Fatalf("Main was told twice: %+v", got)
	}

	// The worker comes back: the stall clears.
	f.setSessions(w.MachineID, workerRow(w, proto.StatusWorking, now))
	s.superviseWatch(ctx, now.Add(supervision.StallRecoverWithin+2*time.Minute))
	if _, ok := s.supervise.stalls.Of(todo.ID); ok {
		t.Fatal("a recovered task is still stalled")
	}
}

func TestParentCloseoutDoesNotHideALostWorker(t *testing.T) {
	s, f, parent, worker := zeroStallTask(t)
	child := createRequestAndPiece(t, s, "conv1", "Review", "", parent.ID, nil)
	if _, err := s.editTodo(t.Context(), child.ID, dbTodoDoneEdit(true)); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	f.setSessions(worker.MachineID, workerRow(worker, proto.StatusOffline, now.Add(-time.Minute)))
	s.superviseWatch(t.Context(), now)
	if _, ok := pendingFaults(s, parent.ID)[supervision.StallWorkerOffline]; !ok {
		t.Fatalf("finished parts hid the missing worker: %+v", pendingFaults(s, parent.ID))
	}
}

func TestStallWatchSeesALostWorkerOfAParkedTaskOnlyOnceItsWaitIsOverdue(t *testing.T) {
	s, f, todo, w := zeroStallTask(t)
	ctx := t.Context()
	f.setSessions(w.MachineID, workerRow(w, proto.StatusIdle, time.Now()))
	if _, err := reviewErr(s, todo.ID, map[string]any{"wait": map[string]any{"in": "1h", "on": "pr_merge", "note": "Review"}}); err != nil {
		t.Fatal(err)
	}
	f.setSessions(w.MachineID, workerRow(w, proto.StatusOffline, time.Now()))
	now := time.Now().UTC()
	s.superviseWatch(ctx, now)
	if _, ok := s.supervise.stalls.Of(todo.ID); ok {
		t.Fatal("a legal wait on a PR was taken for a stall")
	}
	s.superviseWatch(ctx, now.Add(time.Hour+supervision.WaitOverdueAfter+time.Minute))
	if st, ok := s.supervise.stalls.Of(todo.ID); !ok || st.Reason != supervision.StallWorkerOffline {
		t.Fatalf("overdue wait = %+v %v, want stalled", st, ok)
	}
}

func TestStallWatchSelfChecksAnIdleSupervisorOnceThenEscalatesToMain(t *testing.T) {
	s, f, todo, w := zeroStallTask(t)
	ctx := t.Context()
	now := time.Now().UTC()
	f.setSessions(w.MachineID, workerRow(w, proto.StatusIdle, now.Add(-time.Hour)))
	noEffect := func(at time.Time) {
		if _, _, err := s.updateSupervisionAt(ctx, todo.ID, at, func(v *Supervision) bool {
			v.NextCheckAt, v.RunStartedAt = nil, nil
			v.Runs = append(v.Runs, SupervisionRun{At: at, DurationMs: 1000, Summary: supervision.RunSummary{Action: "no_effect"}})
			return true
		}); err != nil {
			t.Fatal(err)
		}
	}
	noEffect(now)
	s.superviseWatch(ctx, now)
	if _, ok := pendingFaults(s, todo.ID)[supervision.FaultTaskStalled]; ok {
		t.Fatalf("first sight: %+v, want nothing for a stall of no length", pendingFaults(s, todo.ID))
	}
	s.superviseWatch(ctx, now.Add(s.settleDelay(ctx)+supervision.StallSettleGrace+time.Second))
	g, ok := pendingFaults(s, todo.ID)[supervision.FaultTaskStalled]
	if !ok || g.SupervisorUp || !strings.Contains(g.Detail, "supervisor idle") {
		t.Fatalf("first no_effect: %+v, want a self-check wake of its supervisor once it lasted the grace", pendingFaults(s, todo.ID))
	}
	clearPending(s)
	noEffect(now.Add(time.Minute))
	s.superviseWatch(ctx, now.Add(time.Minute))
	if esc, ok := pendingFaults(s, todo.ID)[supervision.FaultTaskStalled]; !ok || !esc.SupervisorUp || esc.To != "conv1" {
		t.Fatalf("second no_effect: %+v, want an escalation to Main", pendingFaults(s, todo.ID))
	}
	if _, ok := s.digestEntry(ctx, g, ""); !ok {
		t.Fatal("a current stall must reach the supervisor")
	}
	row := workerRow(w, proto.StatusIdle, now)
	row.Facets = &proto.SessionFacets{Timers: []proto.TaskFacet{{Status: proto.TaskStatusScheduled,
		Timer: &proto.TimerSpec{IntervalS: 60, MaxRuns: 1, NextAt: now.Add(time.Minute)}}}}
	f.setSessions(w.MachineID, row)
	if _, ok := s.digestEntry(ctx, g, ""); ok {
		t.Fatal("a worker waiting on its own one-shot timer still raised a stall")
	}
}

func TestRecoveredBackgroundProgressCanDeferAfterAnOfflineFault(t *testing.T) {
	s, _, todo, w := zeroStallTask(t)
	ctx, now := t.Context(), time.Now().UTC()
	due := now.Add(-time.Second)
	if _, _, err := s.updateSupervisionAt(ctx, todo.ID, now.Add(-time.Minute), func(v *Supervision) bool {
		v.NextCheckAt = &due
		return true
	}); err != nil {
		t.Fatal(err)
	}
	s.noteWorkerFault(todo.ID, w.SessionID)
	row := workerRow(w, proto.StatusIdle, now)
	row.BackgroundWorking = true
	if !s.deferCheckDueIfHealthy(ctx, todoNow(s, todo.ID), []proto.Session{row}, now) {
		t.Fatal("a historical fault blocked deferral of healthy background work")
	}
}

func TestDeferNeverPutsOffAnExplicitParkForAHealthyLookingWorker(t *testing.T) {
	s, f, todo, w := zeroStallTask(t)
	ctx := t.Context()
	now := time.Now().UTC()
	due := now.Add(-time.Second)
	if _, _, err := s.updateSupervisionAt(ctx, todo.ID, now.Add(-20*time.Minute), func(v *Supervision) bool {
		v.NextCheckAt, v.State = &due, reviewParked
		v.Reviews = []TaskReview{{At: now.Add(-20 * time.Minute), Verdict: reviewParked, WaitingOn: parkDate, Until: due}}
		v.Control.ResetLiveness([]proto.Session{{MachineID: w.MachineID, SessionID: w.SessionID, Rev: 10}}, now.Add(-20*time.Minute))
		return true
	}); err != nil {
		t.Fatal(err)
	}
	f.setSessions(w.MachineID, workerRow(w, proto.StatusWorking, now.Add(-30*time.Second)))
	cur := todoNow(s, todo.ID)
	if s.deferCheckDueIfHealthy(ctx, cur, s.taskAgents(ctx, cur), now) {
		t.Fatal("an explicit park was put off for a working worker")
	}
	if p := todoNow(s, todo.ID).Supervision.Parking(); p == nil || !p.Until.Equal(due) {
		t.Fatalf("park until = %+v, want unchanged %s", p, due)
	}

	// A running check with a fresh worker is deferred, one step on; a stale heartbeat is not.
	if _, _, err := s.updateSupervisionAt(ctx, todo.ID, now.Add(-20*time.Minute), func(v *Supervision) bool {
		v.State, v.Reviews, v.NextCheckAt = "", nil, &due
		return true
	}); err != nil {
		t.Fatal(err)
	}
	cur = todoNow(s, todo.ID)
	if !s.deferCheckDueIfHealthy(ctx, cur, s.taskAgents(ctx, cur), now) {
		t.Fatal("a running check with a fresh, progressing worker was not deferred")
	}
	if next := todoNow(s, todo.ID).Supervision.NextCheckAt; next == nil || next.After(now.Add(supervision.MaxLivenessStep)) {
		t.Fatalf("deferred to %v, want one step ahead", next)
	}
}

func TestMainTurnsCarryTheTasksWatchLineOnlyWhileATaskIsStalled(t *testing.T) {
	s, _, todo, _ := zeroStallTask(t)
	ctx := t.Context()
	send := func() string {
		params, err := s.SendParams(ctx, SendParams{MachineID: "server", SessionID: "conv1", Params: map[string]any{"text": "status?"}})
		if err != nil {
			t.Fatal(err)
		}
		text, _ := params["text"].(string)
		return text
	}
	if text := send(); strings.Contains(text, "Tasks Watch") || strings.Contains(text, "tasks-watch") {
		t.Fatalf("no stall, yet the turn carries %q", text)
	}
	now := time.Now()
	s.supervise.stalls.Observe(todo.ID, supervision.StallFacts{Now: now.Add(-17 * time.Minute), Supervised: true, SupervisorLive: true, Lost: supervision.StallWorkerOffline})
	text := send()
	head, rest, _ := strings.Cut(text, "\n\n")
	if !strings.HasPrefix(head, `<persona-context kind="tasks-watch">[Tasks Watch] stalled=1 (`+todo.ID+": worker offline 17m)") || rest != "status?" {
		t.Fatalf("turn = %q", text)
	}
	if n := (len(head) + 2) / 3; n >= 120 {
		t.Fatalf("watch block ~%d tokens, want < 120", n)
	}
}

func TestTodoListBriefingAndTheTodoRouteShowLiveWorkersAndStallsFirst(t *testing.T) {
	s, f, todo, w := zeroStallTask(t)
	ctx := t.Context()
	f.setSessions(w.MachineID, workerRow(w, proto.StatusIdle, time.Now()))
	if _, err := reviewErr(s, todo.ID, map[string]any{"wait": map[string]any{"in": "1h", "note": "Tomorrow"}}); err != nil {
		t.Fatal(err)
	}
	s.superviseWatch(ctx, time.Now())
	if line := s.todoLine(todoNow(s, todo.ID), time.UTC); !strings.Contains(line, "worker_live=0") || strings.Contains(line, "agent(s) on it") {
		t.Fatalf("todo line = %q, want the live count, not the bindings", line)
	}

	now := time.Now()
	s.supervise.stalls.Observe(todo.ID, supervision.StallFacts{Now: now.Add(-3 * time.Minute), Supervised: true, SupervisorLive: true, Lost: supervision.StallWorkerInterrupted})
	cur := todoNow(s, todo.ID)
	if line := s.todoLine(cur, time.UTC); !strings.Contains(line, "stalled: worker interrupted 3m") {
		t.Fatalf("todo line = %q", line)
	}
	// Parked, and stalled: the briefing says stalled first.
	wait, ok := s.briefTaskWait(ctx, cur, nil, nil, nil, now, BriefingWaits{}, map[string]bool{}, map[string]map[string]proto.Session{}, map[string]bool{})
	if !ok || wait.Kind != "stalled" || wait.Reason != "worker interrupted" {
		t.Fatalf("briefing wait = %+v, want stalled before parked", wait)
	}
	stalled, _ := listedTodos(t, s)[todo.ID]["stalled"].(map[string]any)
	if stalled == nil || stalled["reason"] != supervision.StallWorkerInterrupted || stalled["since"] == nil {
		t.Fatalf("listed to-do's stalled = %+v, want its reason and since", listedTodos(t, s)[todo.ID]["stalled"])
	}
}

func TestMainWarningPreservesUndeliveredSupervisorFault(t *testing.T) {
	s, f := newQuietService(t)
	startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	freezeDigestTimers(t.Context(), s)
	clearPending(s)
	stalled := superviseSignal{Todo: w.ID, Kind: sigWorkerFault, Key: "blocked", FaultKind: "turn_error", To: supervisorOf(w), NotBefore: time.Now().Add(time.Hour)}
	alert := superviseSignal{Todo: w.ID, Kind: sigWorkerFault, Key: "warning", FaultKind: supervision.FaultTaskStalled, SupervisorUp: true, To: "conv1"}
	s.signal(stalled)
	s.signal(alert)
	s.sendDigest(t.Context())
	if !strings.Contains(strings.Join(f.noticesTo("conv1"), " "), w.ID) {
		t.Fatalf("no immediate warning: %v", f.noticesTo("conv1"))
	}
	if got := pendingFaults(s, w.ID)["turn_error"]; got.Key != stalled.Key || !got.NotBefore.Equal(stalled.NotBefore) {
		t.Fatalf("original fault was lost: %+v", got)
	}
}

func TestStallWatchWarnsMainWithoutEvictingAnUnlistedSupervisor(t *testing.T) {
	s, f := newQuietServiceOn(t, &profileTaskStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}})
	ctx := t.Context()
	startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	freezeDigestTimers(ctx, s)
	worker := w.Agents[0]
	now := time.Now().UTC()
	// The worker finished but its supervisor is unreachable.
	f.setSessions("box", proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusOffline, UpdatedAt: now},
		workerRow(worker, proto.StatusIdle, now))
	clearPending(s)
	s.superviseWatch(ctx, now)
	if st, ok := s.supervise.stalls.Of(w.ID); !ok || st.Reason != supervision.StallSupervisorGone {
		t.Fatalf("stall = %+v %v, want supervisor_gone", st, ok)
	}
	s.superviseWatch(ctx, now.Add(supervision.StallRecoverWithin-time.Second))
	if _, ok := pendingFaults(s, w.ID)[supervision.FaultTaskStalled]; ok {
		t.Fatal("Main was told before the supervisor had five minutes to come back")
	}
	s.superviseWatch(ctx, now.Add(supervision.StallRecoverWithin))
	if g, ok := pendingFaults(s, w.ID)[supervision.FaultTaskStalled]; !ok || g.To != "conv1" || !g.SupervisorUp || supervisorOf(todoNow(s, w.ID)) != supervisorOf(w) {
		t.Fatalf("want warning to Main and unchanged assignment, got %+v, %s", pendingFaults(s, w.ID), supervisorOf(todoNow(s, w.ID)))
	}
}

func TestTheTasksWatchLineIsEmptyUntilATaskIsStalled(t *testing.T) {
	s, _, todo, _ := zeroStallTask(t)
	now := time.Now()
	ahead := now.Add(time.Hour)
	s.supervise.stalls.Observe("todo_ok", supervision.StallFacts{Now: now, Supervised: true, SupervisorLive: true, Live: 1})
	s.supervise.stalls.Observe("todo_check", supervision.StallFacts{Now: now, Supervised: true, SupervisorLive: true, NextCheckAt: &ahead})
	if line := s.tasksWatch(now); line != "" {
		t.Fatalf("tasksWatch with nothing stalled = %q, want zero tokens", line)
	}
	s.supervise.stalls.Observe(todo.ID, supervision.StallFacts{Now: now.Add(-17 * time.Minute), Supervised: true, SupervisorLive: true, Lost: supervision.StallWorkerOffline})
	if line := s.tasksWatch(now); line != "[Tasks Watch] stalled=1 ("+todo.ID+": worker offline 17m); todo_get <id> for details" {
		t.Fatalf("tasksWatch = %q", line)
	}
}

// parkWithoutOn is a supervisor's task_review wait naming no outside dependency (a date-only park when no Agent runs).
func parkWithoutOn(t *testing.T, s *Service, id string) {
	t.Helper()
	if out, err := reviewErr(s, id, map[string]any{"wait": map[string]any{"in": "30m", "note": "Check again later"}}); err != nil {
		t.Fatalf("task_review wait = %q, %v", out, err)
	}
}

func TestALostWorkerReachesMainInFiveMinutesWhateverDateOnlyParksItsSupervisorSets(t *testing.T) {
	s, f, todo, w := zeroStallTask(t)
	ctx := t.Context()
	now := time.Now().UTC()
	f.setSessions(w.MachineID, workerRow(w, proto.StatusOffline, now.Add(-time.Minute)))
	s.superviseWatch(ctx, now)
	if _, ok := pendingFaults(s, todo.ID)[supervision.StallWorkerOffline]; !ok {
		t.Fatalf("first pass: %+v, want the supervisor woken", pendingFaults(s, todo.ID))
	}
	// The supervisor parks it on the date again and again while its worker stays offline.
	for _, after := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute} {
		clearPending(s)
		parkWithoutOn(t, s, todo.ID)
		if p := todoNow(s, todo.ID).Supervision.Parking(); p == nil || !supervision.DatePark(p, parkDate) {
			t.Fatalf("park = %+v, want a date park", p)
		}
		s.superviseWatch(ctx, now.Add(after))
		if st, ok := s.supervise.stalls.Of(todo.ID); !ok || st.Reason != supervision.StallWorkerOffline || !st.Since.Equal(now) {
			t.Fatalf("after a date-only park at +%s: stall %+v %v, want worker_offline still timed from the first pass", after, st, ok)
		}
		if _, ok := pendingFaults(s, todo.ID)[supervision.FaultTaskStalled]; ok {
			t.Fatalf("Main told before five minutes (at +%s)", after)
		}
	}
	clearPending(s)
	s.superviseWatch(ctx, now.Add(supervision.StallRecoverWithin))
	if esc, ok := pendingFaults(s, todo.ID)[supervision.FaultTaskStalled]; !ok || esc.To != "conv1" || !esc.SupervisorUp {
		t.Fatalf("at five minutes: %+v, want one task_stalled line to Main", pendingFaults(s, todo.ID))
	}
}

func TestALostWorkerIsExcusedWhileItsTaskWaitsOnAPullRequest(t *testing.T) {
	s, f, todo, w := zeroStallTask(t)
	ctx := t.Context()
	now := time.Now().UTC()
	f.setSessions(w.MachineID, workerRow(w, proto.StatusOffline, now.Add(-time.Minute)))
	if _, err := reviewErr(s, todo.ID, map[string]any{"wait": map[string]any{"in": "2h", "on": "pr_merge", "note": "Review"}}); err != nil {
		t.Fatal(err)
	}
	for _, after := range []time.Duration{0, supervision.StallRecoverWithin, time.Hour} {
		s.superviseWatch(ctx, now.Add(after))
		if st, ok := s.supervise.stalls.Of(todo.ID); ok {
			t.Fatalf("a wait on a pull request at +%s was taken for a stall: %+v", after, st)
		}
	}
	if got := pendingFaults(s, todo.ID); len(got) != 0 {
		t.Fatalf("signals for a legal wait: %+v", got)
	}
}

// withoutAgents drops every Agent row of supervised to-do id, as when its Agents were released and none came after.
func withoutAgents(s *Service, id string) {
	todoEdit := s.todos.Edit()
	defer todoEdit.Close()
	todoEdit.Item(id).Agents = nil
}

func TestASupervisedTaskWithNoAgentIsHeldToTheInvariantToo(t *testing.T) {
	t.Run("its outside wait overdue, with its NextCheckAt as overdue", func(t *testing.T) {
		s, f, todo, w := zeroStallTask(t)
		ctx := t.Context()
		f.setSessions(w.MachineID, workerRow(w, proto.StatusIdle, time.Now()))
		if _, err := reviewErr(s, todo.ID, map[string]any{"wait": map[string]any{"in": "1h", "on": "external_approval", "note": "Sign-off"}}); err != nil {
			t.Fatal(err)
		}
		withoutAgents(s, todo.ID)
		v := todoNow(s, todo.ID).Supervision
		if v.NextCheckAt == nil || v.Parking() == nil {
			t.Fatalf("setup: %+v", v)
		}
		later := v.NextCheckAt.Add(supervision.WaitOverdueAfter + time.Minute)
		s.superviseWatch(ctx, later)
		if st, ok := s.supervise.stalls.Of(todo.ID); !ok || st.Reason != supervision.StallWaitOverdue {
			t.Fatalf("stall = %+v %v, want wait_overdue though NextCheckAt is set", st, ok)
		}
	})
	t.Run("its supervisor changed nothing and set no check", func(t *testing.T) {
		s, _, todo, _ := zeroStallTask(t)
		ctx := t.Context()
		now := time.Now().UTC()
		withoutAgents(s, todo.ID)
		if _, _, err := s.updateSupervisionAt(ctx, todo.ID, now, func(v *Supervision) bool {
			v.NextCheckAt, v.RunStartedAt = nil, nil
			v.Runs = append(v.Runs, SupervisionRun{At: now, DurationMs: 1000, Summary: supervision.RunSummary{Action: "no_effect"}})
			return true
		}); err != nil {
			t.Fatal(err)
		}
		clearPending(s)
		s.superviseWatch(ctx, now)
		s.superviseWatch(ctx, now.Add(supervision.StallSettleGrace))
		if g, ok := pendingFaults(s, todo.ID)[supervision.FaultTaskStalled]; !ok || !strings.Contains(g.Detail, "supervisor idle") {
			t.Fatalf("pending = %+v, want its supervisor woken for a self-check", pendingFaults(s, todo.ID))
		}
	})
}

// A planned to-do nobody holds, with no ledger, no Agent and no start queued, was skipped by the watch and stayed so.
func TestAPlannedTaskNobodyHoldsReachesMain(t *testing.T) {
	s, _ := newQuietService(t)
	ctx, now := t.Context(), time.Now().UTC()
	freezeDigestTimers(ctx, s)
	putTodo(s, Todo{ID: "todo_planned", Title: "Planned", Origin: "conv1", PlanID: "plan_gone", CreatedAt: now, UpdatedAt: now})
	putTodo(s, Todo{ID: "todo_mine", Title: "Buy milk", Origin: "conv1", CreatedAt: now, UpdatedAt: now})
	s.superviseWatch(ctx, now)
	s.superviseWatch(ctx, now.Add(supervision.StallRecoverWithin-time.Second))
	if got := pendingFaults(s, "todo_planned"); len(got) != 0 {
		t.Fatalf("told while its start may be under way: %+v", got)
	}
	s.superviseWatch(ctx, now.Add(supervision.StallRecoverWithin))
	if g := pendingFaults(s, "todo_planned")[supervision.FaultTaskStalled]; g.To != "conv1" || !strings.Contains(g.Detail, "no worker") {
		t.Fatalf("nobody was told: %+v", g)
	}
	if got := pendingFaults(s, "todo_mine"); len(got) != 0 {
		t.Fatalf("a personal to-do was told as stalled: %+v", got)
	}
}

// A worker that ends its turn normally is idle a few seconds before its worker_stopped is raised (the turn's settle
// time). A pass in between must not take its idle supervisor for a stall: before, it raised "task_stalled: supervisor
// idle, no check set for 0m", which cost the supervisor (Main here) a turn.
func TestStallWatchRaisesNoTaskStalledBetweenAWorkersStopAndItsWorkerStopped(t *testing.T) {
	setup := func(t *testing.T) (*Service, Todo, TodoAgent, time.Time) {
		s, f, todo, w := zeroStallTask(t)
		stop := time.Now().UTC()
		f.setSessions(w.MachineID, workerRow(w, proto.StatusIdle, stop)) // it just ended its turn, normally
		if _, _, err := s.updateSupervisionAt(t.Context(), todo.ID, stop.Add(-time.Minute), func(v *Supervision) bool {
			v.NextCheckAt, v.RunStartedAt = nil, nil
			v.Runs = append(v.Runs, SupervisionRun{At: stop.Add(-time.Minute), DurationMs: 1000, Summary: supervision.RunSummary{Action: "no_effect"}})
			return true
		}); err != nil {
			t.Fatal(err)
		}
		clearPending(s)
		return s, todo, w, stop
	}
	t.Run("nothing inside the window, one wake with its real idle span past it", func(t *testing.T) {
		s, todo, _, stop := setup(t)
		ctx := t.Context()
		window := s.settleDelay(ctx) + supervision.StallSettleGrace
		for _, at := range []time.Duration{4 * time.Second, window - time.Second} {
			s.superviseWatch(ctx, stop.Add(at))
			if g, ok := pendingFaults(s, todo.ID)[supervision.FaultTaskStalled]; ok {
				t.Fatalf("%s after a normal stop: %+v, want no task_stalled while the stop settles", at, g)
			}
		}
		s.superviseWatch(ctx, stop.Add(window+time.Second))
		g, ok := pendingFaults(s, todo.ID)[supervision.FaultTaskStalled]
		if !ok || !strings.Contains(g.Detail, "supervisor idle") || strings.Contains(g.Detail, " 0m") || strings.Contains(g.Detail, " 0s") {
			t.Fatalf("past the window: %+v, want one wake with its real idle span", pendingFaults(s, todo.ID))
		}
	})
	t.Run("worker_stopped arriving inside the window cancels it", func(t *testing.T) {
		s, todo, w, stop := setup(t)
		ctx := t.Context()
		window := s.settleDelay(ctx) + supervision.StallSettleGrace
		s.superviseWatch(ctx, stop.Add(4*time.Second))
		s.signal(superviseSignal{Todo: todo.ID, Machine: w.MachineID, Session: w.SessionID, Kind: sigWorkerStopped,
			Key: "turn-1", At: stop.Add(5 * time.Second)})
		s.superviseWatch(ctx, stop.Add(window+time.Second))
		if g, ok := pendingFaults(s, todo.ID)[supervision.FaultTaskStalled]; ok {
			t.Fatalf("with its worker_stopped pending: %+v, want no task_stalled", g)
		}
	})
}

// A task's card says that it is stalled, and nothing is written when that changes: the apps are told exactly then.
func TestAStallTellsTheAppsWhenItsCardChanges(t *testing.T) {
	s, f, todo, w := zeroStallTask(t)
	waitFor(t, "the dispatch to finish", func() bool { return s.taskStarting.Load() == 0 })
	todosTold(t, s)
	now := time.Now().UTC()
	pushes, changes := 0, 0
	s.tpush.mu.Lock()
	s.tpush.after = func(_ time.Duration, send func()) { pushes++; send() }
	s.tpush.mu.Unlock()
	card := func() string {
		st, shown := s.supervise.stalls.Of(todo.ID)
		if !shown {
			return ""
		}
		return fmt.Sprintf("%s@%s:%v", st.Reason, st.Since, st.Escalated)
	}
	for i, step := range []struct {
		offset time.Duration
		status string
	}{
		{0, proto.StatusWorking},
		{time.Minute, proto.StatusOffline},
		{2 * time.Minute, proto.StatusOffline},
		{1*time.Minute + supervision.StallRecoverWithin, proto.StatusOffline}, // escalates with same Reason and Since
		{2*time.Minute + supervision.StallRecoverWithin, proto.StatusOffline},
		{3*time.Minute + supervision.StallRecoverWithin, proto.StatusWorking},
		{4*time.Minute + supervision.StallRecoverWithin, proto.StatusWorking},
	} {
		at := now.Add(step.offset)
		row := workerRow(w, step.status, at.Add(-time.Minute))
		f.setSessions(w.MachineID, row)
		current, _ := s.todoNow(todo.ID)
		clearPending(s)
		before, told := card(), pushes
		s.stallWatch(t.Context(), current, []proto.Session{row}, machineSessions{}, at, func() time.Duration { return 0 }, false, false)
		want := 0
		if card() != before {
			want, changes = 1, changes+1
		}
		if pushes-told != want {
			t.Fatalf("step %d (%s): the card went from %q to %q and the apps were told %d times", i, step.status, before, card(), pushes-told)
		}
	}
	if changes < 3 || card() != "" {
		t.Fatalf("the stall did not start, escalate, and end: %d changes, now %q", changes, card())
	}
}

// unlistedTask is a to-do supervisor watches with its worker on box, a computer that is connected and has not said what
// it runs since the manager started. list has box say it.
func unlistedTask(t *testing.T, supervisor string) (s *Service, fd *fleetDevs, todo Todo, list func(...proto.Session)) {
	t.Helper()
	s, _ = newQuietServiceOn(t, todoTestDB(t))
	fd = newFleetDevs()
	fd.add("server", "server")
	box := fd.add("box", "box")
	box.unlisted = true
	s.devs = fd
	freezeDigestTimers(t.Context(), s)
	todo, err := s.createTodo(t.Context(), "Zero stall", "Do the work.", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.superviseTodo(t.Context(), todo.ID, supervisor, []string{"Done"}, 15); err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgentWithSource(t.Context(), todo.ID, "box", "worker01", todo.Title, "/code/app", "claude", "", sourceWorker, ""); err != nil {
		t.Fatal(err)
	}
	return s, fd, todoNow(s, todo.ID), func(rows ...proto.Session) {
		fd.setSessions("box", rows)
		fd.mu.Lock()
		box.unlisted = false
		fd.mu.Unlock()
	}
}

// After a manager's restart a computer takes a while to say what it runs. Until it has, a worker that is not in its
// list is unknown, not lost: nobody is woken for it and no live count is claimed. Its first list says at once.
func TestAComputerThatHasNotListedYetHasLostNoWorker(t *testing.T) {
	s, _, todo, list := unlistedTask(t, "conv1")
	ctx := t.Context()
	now := time.Now().UTC().Add(supervision.UnlistedStartGrace) // past the grace of a worker linked a moment ago
	for _, after := range []time.Duration{0, time.Minute, supervision.StallRecoverWithin + time.Minute} {
		s.superviseWatch(ctx, now.Add(after))
		if st, stalled := s.supervise.stalls.Of(todo.ID); stalled {
			t.Fatalf("at +%s, with its computer's list unknown: stalled %+v", after, st)
		}
		if got := pendingFaults(s, todo.ID); len(got) != 0 {
			t.Fatalf("at +%s, with its computer's list unknown: %+v", after, got)
		}
		if n, known := s.supervise.stalls.Live(todo.ID); known {
			t.Fatalf("at +%s: %d live workers claimed, with its computer's list unknown", after, n)
		}
	}
	list(workerRow(todo.Agents[0], proto.StatusOffline, now))
	s.superviseWatch(ctx, now.Add(10*time.Minute))
	if _, told := pendingFaults(s, todo.ID)[supervision.StallWorkerOffline]; !told {
		t.Fatalf("its first list has the worker offline: %+v, want its supervisor woken at once", pendingFaults(s, todo.ID))
	}
}

// A node that has just connected, after its own restart above all, lists the Agents of its runtimes again only once those
// are back. A worker its first lists lack, or have as stopped, is unknown for as long as the orphan watch waits too.
func TestAWorkerMissingRightAfterAReconnectIsNotLostYet(t *testing.T) {
	s, fd, todo, list := unlistedTask(t, "conv1")
	ctx, worker := t.Context(), todo.Agents[0]
	now := time.Now().UTC().Add(supervision.UnlistedStartGrace)
	connects := func(after time.Duration) {
		fd.mu.Lock()
		fd.machines["box"].connected = now.Add(after)
		fd.mu.Unlock()
	}
	connects(0)
	watch := func(after time.Duration, rows ...proto.Session) bool {
		t.Helper()
		list(rows...)
		s.superviseWatch(ctx, now.Add(after))
		_, told := pendingFaults(s, todo.ID)[supervision.StallWorkerOffline]
		return told
	}
	if watch(0) || watch(time.Second, workerRow(worker, proto.StatusOffline, now)) || watch(orphanReconnectWait-time.Second) {
		t.Fatalf("a worker on its way back was told as lost: %+v", pendingFaults(s, todo.ID))
	}
	if _, known := s.supervise.stalls.Live(todo.ID); known {
		t.Fatal("no live workers were claimed, with the computer still finding its Agents")
	}
	if watch(orphanReconnectWait-time.Second, workerRow(worker, proto.StatusWorking, now)) {
		t.Fatal("a worker that is back was told as lost")
	}
	if n, known := s.supervise.stalls.Live(todo.ID); n != 1 || !known {
		t.Fatalf("%d live workers (%v) with the worker back, want 1", n, known)
	}
	if !watch(orphanReconnectWait) {
		t.Fatal("a worker that did not come back was not told")
	}
	clearPending(s)
	watch(10*time.Minute, workerRow(worker, proto.StatusWorking, now))
	if connects(20 * time.Minute); watch(20 * time.Minute) {
		t.Fatal("a worker that was back, and is on its way back again, was told as lost")
	}
}

// A worker that is gone for good, on a computer whose connection starts again all the time: its loss is told within the
// first minutes, and once.
func TestALostWorkerOnAComputerThatKeepsReconnectingIsToldOnce(t *testing.T) {
	for _, every := range []time.Duration{90 * time.Second, 10 * time.Minute} {
		s, fd, todo, list := unlistedTask(t, "conv1")
		list()
		start := time.Now().UTC().Add(supervision.UnlistedStartGrace)
		told, first := map[string]bool{}, time.Duration(-1)
		for at := time.Duration(0); at <= 3*time.Hour; at += superviseTick {
			fd.mu.Lock()
			fd.machines["box"].connected = start.Add(at.Truncate(every))
			fd.mu.Unlock()
			s.superviseWatch(t.Context(), start.Add(at))
			if g, ok := pendingFaults(s, todo.ID)[supervision.StallWorkerOffline]; ok && !told[g.Key] {
				if told[g.Key] = true; first < 0 {
					first = at
				}
			}
			clearPending(s)
		}
		if first < 0 || first > 3*time.Minute || len(told) != 1 {
			t.Errorf("a connection every %s: first told after %s, %d times; want within three minutes, and once", every, first, len(told))
		}
	}
}

// The same for the supervisor Agent of a to-do: while its computer has not listed yet it is not gone, so Main is not
// told so and the to-do does not read as waiting on the owner. A list without it says it is gone, as its computer's
// removal does.
func TestASupervisorOnAComputerThatHasNotListedYetIsNotGone(t *testing.T) {
	s, fd, todo, list := unlistedTask(t, "box/leader01")
	ctx := t.Context()
	next := func() string {
		view, _ := listedTodos(t, s)[todo.ID]["view"].(map[string]any)
		actor, _ := view["next_actor"].(string)
		return actor
	}
	now := time.Now().UTC().Add(supervision.UnlistedStartGrace)
	for _, after := range []time.Duration{0, supervision.StallRecoverWithin + time.Minute} {
		s.superviseWatch(ctx, now.Add(after))
		if got := pendingFaults(s, todo.ID); len(got) != 0 {
			t.Fatalf("at +%s, with its supervisor's computer unknown: %+v", after, got)
		}
	}
	if got := next(); got != assistantwire.TodoNextActorSupervisor {
		t.Fatalf("next actor = %q with its supervisor's computer unknown, want the supervisor", got)
	}
	list(workerRow(todo.Agents[0], proto.StatusIdle, now))
	s.superviseWatch(ctx, now.Add(10*time.Minute))
	if st, stalled := s.supervise.stalls.Of(todo.ID); !stalled || st.Reason != supervision.StallSupervisorGone {
		t.Fatalf("a list without its supervisor: %+v %v, want supervisor_gone", st, stalled)
	}
	if got := next(); got != assistantwire.TodoNextActorOwner {
		t.Fatalf("next actor = %q with its supervisor gone, want the owner", got)
	}
	fd.mu.Lock()
	delete(fd.machines, "box")
	fd.order = []string{"server"}
	fd.mu.Unlock()
	if got := next(); got != assistantwire.TodoNextActorOwner {
		t.Fatalf("next actor = %q with its supervisor's computer removed, want the owner", got)
	}
}

// A computer that stays away and has never listed keeps its worker unknown only until the to-do counts as given up: Main
// is told then, for a to-do nobody supervises too.
func TestAnUnsupervisedWorkerOnAComputerThatNeverListsIsTold(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	fd := newFleetDevs()
	fd.add("server", "server")
	box := fd.add("box", "box")
	box.away, box.unlisted = true, true
	s.devs = fd
	f.mu.Lock()
	f.devices = []Device{{ID: "server", Name: "server", Online: true, Reachable: true}, {ID: "box", Name: "box"}}
	f.mu.Unlock()
	freezeDigestTimers(t.Context(), s)
	todo, err := s.createTodo(t.Context(), "Nobody supervises it", "Do the work.", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgentWithSource(t.Context(), todo.ID, "box", "worker01", todo.Title, "/code/app", "claude", "", sourceWorker, ""); err != nil {
		t.Fatal(err)
	}
	start, told := time.Now().UTC().Add(supervision.UnlistedStartGrace), time.Duration(-1)
	for after := time.Duration(0); after <= time.Hour && told < 0; after += time.Minute {
		s.orphanWatch(t.Context(), start.Add(after))
		s.superviseWatch(t.Context(), start.Add(after))
		if len(pendingFaults(s, todo.ID)) > 0 {
			told = after
		}
	}
	if told < 5*time.Minute || told > 20*time.Minute {
		t.Fatalf("Main was told after %s, want once the computer has been away for about ten minutes", told)
	}
}

// A manager hot-swap wipes in-memory RunStartedAt and RunBook state while a supervisor Agent is mid-turn reviewing a
// task. Because the supervisor's session row is still StatusWorking, StallFacts.Busy stays true so no false
// task_stalled (no worker for 1m) fires mid-review; once the supervisor goes idle with nothing moving the task,
// stallWatch detects the real stall normally.
func TestWorkingSupervisorSuppressesFalseTaskStalledAfterHotSwap(t *testing.T) {
	s, _, todo, list := unlistedTask(t, "box/leader01")
	ctx := t.Context()
	now := time.Now().UTC().Add(supervision.UnlistedStartGrace)
	worker := todo.Agents[0]
	supervisor := proto.Session{
		SessionID: "leader01",
		MachineID: "box",
		Cwd:       "/code/app",
		Agent:     "claude",
		Status:    proto.StatusWorking,
		UpdatedAt: now,
	}
	// Simulate post-hot-swap state: worker is idle, NextCheckAt is nil, and in-memory RunStartedAt is nil,
	// while the supervisor Agent is actively working on its review turn.
	list(workerRow(worker, proto.StatusIdle, now.Add(-2*time.Minute)), supervisor)
	for _, after := range []time.Duration{0, time.Minute, 2 * time.Minute} {
		s.superviseWatch(ctx, now.Add(after))
		if got := pendingFaults(s, todo.ID); len(got) != 0 {
			t.Fatalf("at +%s while supervisor is StatusWorking: false stall wake %+v", after, got)
		}
		if st, stalled := s.supervise.stalls.Of(todo.ID); stalled {
			t.Fatalf("at +%s while supervisor is StatusWorking: marked stalled %+v", after, st)
		}
	}
	// Once the supervisor finishes its turn without setting a check or starting a worker, stallWatch fires past grace.
	supervisor.Status = proto.StatusIdle
	afterIdle := now.Add(3 * time.Minute)
	list(workerRow(worker, proto.StatusIdle, now.Add(-2*time.Minute)), supervisor)
	s.superviseWatch(ctx, afterIdle)
	s.superviseWatch(ctx, afterIdle.Add(supervision.StallGrace+time.Second))
	if got := pendingFaults(s, todo.ID)[supervision.FaultTaskStalled]; got.Todo != todo.ID {
		t.Fatalf("after supervisor went idle without acting: want task_stalled, got %+v", pendingFaults(s, todo.ID))
	}
}

// A parent without a direct worker is accounted for by its open parts, then by the review of those parts.
func TestParentGoalWithOpenPartsIsNotFlaggedTaskStalled(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	ctx := t.Context()
	freezeDigestTimers(ctx, s)
	parent, err := s.createTodo(ctx, "Swarm Goal", "Coordinate all parts.", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.superviseTodo(ctx, parent.ID, "conv1", []string{"All parts shipped"}, 15); err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgentWithSource(ctx, parent.ID, "box", "leader01", parent.Title, "/code/app", "claude", "", sourceLeader, ""); err != nil {
		t.Fatal(err)
	}
	part, err := s.createTodo(ctx, "Child Part", "Ship the fix.", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.editTodo(ctx, part.ID, managerstore.TodoEdit{PartOf: &parent.ID}); err != nil {
		t.Fatal(err)
	}
	if err := s.superviseTodo(ctx, part.ID, "box/leader01", []string{"Fix merged"}, 15); err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgentWithSource(ctx, part.ID, "box", "worker01", part.Title, "/code/app", "claude", "", sourceWorker, ""); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Add(supervision.UnlistedStartGrace)
	f.setSessions("box",
		proto.Session{SessionID: "leader01", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusIdle, UpdatedAt: now},
		proto.Session{SessionID: "worker01", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusWorking, UpdatedAt: now},
	)
	for _, after := range []time.Duration{0, time.Minute, 5 * time.Minute, 10 * time.Minute} {
		s.superviseWatch(ctx, now.Add(after))
		if got := pendingFaults(s, parent.ID); len(got) != 0 {
			t.Fatalf("at +%s with open child part running: parent goal flagged stalled %+v", after, got)
		}
		if st, stalled := s.supervise.stalls.Of(parent.ID); stalled {
			t.Fatalf("at +%s with open child part running: parent goal marked stalled %+v", after, st)
		}
	}
	if _, err := s.editTodo(ctx, part.ID, managerstore.TodoEdit{Done: new(true)}); err != nil {
		t.Fatal(err)
	}
	done := now.Add(11 * time.Minute)
	at := done
	s.todos.closeoutNow = func() time.Time { return at }
	check := func(after time.Duration, wake bool) {
		t.Helper()
		at = done.Add(after)
		s.superviseWatch(ctx, at)
		if st, stalled := s.supervise.stalls.Of(parent.ID); stalled || len(pendingFaults(s, parent.ID)) != 0 {
			t.Fatalf("at +%s closeout competed with a stall: %+v", after, st)
		}
		if g, ok := pendingParentCloseout(s, parent.ID); ok != wake {
			t.Fatalf("at +%s want parent wake %v, got %+v", after, wake, g)
		}
	}
	after := time.Duration(0)
	for attempt := range parentcloseout.MaxWakes {
		check(after, true)
		g, _ := pendingParentCloseout(s, parent.ID)
		clearPending(s)
		s.wakesTold(ctx, leaderRef("box", "leader01"), []superviseSignal{g})
		if attempt+1 < parentcloseout.MaxWakes {
			check(after+60*time.Second, false)
			check(after+90*time.Second, false)
		}
		after += parentcloseout.ReraiseAfter
	}

	// The final wake is still being reviewed. Only an unattended parent starts the stall grace.
	edit := s.todos.Edit()
	edit.Item(parent.ID).Supervision.RunStartedAt = new(at)
	edit.Close()
	check(after, false)
	edit = s.todos.Edit()
	edit.Item(parent.ID).Supervision.RunStartedAt = nil
	edit.Close()
	s.superviseWatch(ctx, at)
	s.superviseWatch(ctx, at.Add(supervision.StallGrace-time.Nanosecond))
	if got := pendingFaults(s, parent.ID); len(got) != 0 {
		t.Fatalf("before the unattended grace elapsed: %+v", got)
	}
	s.superviseWatch(ctx, at.Add(supervision.StallGrace))
	if got := pendingFaults(s, parent.ID)[supervision.FaultTaskStalled]; got.Todo != parent.ID {
		t.Fatalf("unattended parent: want task_stalled, got %+v", pendingFaults(s, parent.ID))
	}
}

func TestUnansweredParentCloseoutEscalatesWithoutAReviewLedger(t *testing.T) {
	s, f, parent, parts := seatRequest(t, todoTestDB(t), "Check")
	_, lead := attach(t, s, f, parent.ID)
	ctx := t.Context()
	freezeDigestTimers(ctx, s)
	leadAccepts(t, s, lead, parts[0].ID)
	if todoNow(s, parent.ID).Supervision != nil {
		t.Fatal("the parent must have a supervisor without a ledger")
	}
	at := time.Now()
	s.todos.closeoutNow = func() time.Time { return at }
	for range parentcloseout.MaxWakes {
		s.sweepParentCloseout(ctx)
		g, ok := pendingParentCloseout(s, parent.ID)
		if !ok {
			t.Fatal("expected a parent review request")
		}
		clearPending(s)
		s.wakesTold(ctx, leaderRef(lead.MachineID, lead.SessionID), []superviseSignal{g})
		at = at.Add(parentcloseout.ReraiseAfter)
	}
	f.setSessions(lead.MachineID, workerRow(lead, proto.StatusIdle, at))
	s.superviseWatch(ctx, at)
	s.superviseWatch(ctx, at.Add(supervision.StallGrace))
	if _, ok := pendingFaults(s, parent.ID)[supervision.FaultTaskStalled]; !ok {
		t.Fatal("unanswered review did not reach the stall watch")
	}
	clearPending(s)
	s.superviseWatch(ctx, at.Add(supervision.StallRecoverWithin))
	if g := pendingFaults(s, parent.ID)[supervision.FaultTaskStalled]; !g.SupervisorUp || g.To != "conv1" || todoNow(s, parent.ID).DoneAt != nil {
		t.Fatalf("expected an open parent escalated to Main: %+v", g)
	}
}

func TestWorkerWaitingOnOneShotTimerIsNotStopped(t *testing.T) {
	s, f, todo, w := zeroStallTask(t)
	ctx := t.Context()
	now := time.Now().UTC().Add(time.Minute)
	withTimer := func(spec *proto.TimerSpec) proto.Session {
		row := workerRow(w, proto.StatusDone, now)
		row.Facets = &proto.SessionFacets{
			Turn:   &proto.TurnState{ID: "turn-timer", StartedAt: now.Add(-time.Second)},
			Timers: []proto.TaskFacet{{Status: proto.TaskStatusScheduled, Timer: spec}},
		}
		return row
	}

	// A 90s one-shot timer causes no worker_stopped wake and no stallWatch wake.
	row := withTimer(&proto.TimerSpec{NextAt: now.Add(90 * time.Second), IntervalS: 90, MaxRuns: 1, Prompt: "check build"})
	if s.workerTurnSettledAtNow(ctx, w.MachineID, row, now, now) {
		t.Error("90s one-shot timer triggered worker_stopped")
	}
	f.setSessions(w.MachineID, row)
	s.superviseWatch(ctx, now)
	s.superviseWatch(ctx, now.Add(60*time.Second))
	if live, known := s.supervise.stalls.Live(todo.ID); !known || live != 1 {
		t.Errorf("worker on a one-shot timer: live = %d, known = %t", live, known)
	}
	if got := pendingFaults(s, todo.ID); len(got) != 0 {
		t.Fatalf("90s one-shot timer caused stall fault: %+v", got)
	}

	// Once the timer passes (past late = 5m) with no new turn, the worker settles and wakes the supervisor once,
	// even when at is the historical turn completion timestamp (as watchTurn passes).
	after := now.Add(90*time.Second + 5*time.Minute + time.Second)
	if !s.workerTurnSettledAtNow(ctx, w.MachineID, row, now, after) {
		t.Fatal("expired one-shot timer with no new turn did not settle worker")
	}

	// A repeating cron timer leaves standing patrols reporting each round.
	cronRow := withTimer(&proto.TimerSpec{NextAt: now.Add(5 * time.Minute), Cron: "*/5 * * * *", Prompt: "patrol"})
	if !s.workerTurnSettledAtNow(ctx, w.MachineID, cronRow, now, now) {
		t.Fatal("repeating cron timer should still allow worker_stopped")
	}

	// An archived or owner-stopped session carrying a stale timer does not count as live in stallWatch.
	stopped := withTimer(&proto.TimerSpec{NextAt: now.Add(30 * time.Minute), Prompt: "stale"})
	stopped.Status = proto.StatusOffline
	stopped.Capabilities = &proto.SessionCapabilities{StopCause: proto.StopUser}
	if sessionwait.HasOneShotTimer(&stopped, now) {
		t.Fatal("stopped session with stale timer should not report HasOneShotTimer")
	}
	archived := withTimer(&proto.TimerSpec{NextAt: now.Add(30 * time.Minute), Prompt: "stale"})
	archived.Archived = true
	if sessionwait.HasOneShotTimer(&archived, now) {
		t.Fatal("archived session with stale timer should not report HasOneShotTimer")
	}
}

func TestOneLostWorkerEmitsOneSignalWithSessionError(t *testing.T) {
	s, f, todo, w := zeroStallTask(t)
	ctx := t.Context()
	now := time.Now().UTC()
	working := workerRow(w, proto.StatusWorking, now)
	lost := workerRow(w, proto.StatusOffline, now)
	lost.TurnError = "upstream gateway closed stream"

	s.setSessions(w.MachineID, []proto.Session{working})
	s.setSessions(w.MachineID, []proto.Session{lost})
	fleetSettled(s)

	faults := pendingFaults(s, todo.ID)
	g, ok := faults[supervision.StallWorkerOffline]
	if !ok || !strings.Contains(g.Detail, "upstream gateway closed stream") {
		t.Fatalf("pending faults = %+v, want worker_offline carrying session TurnError", faults)
	}
	// A subsequent orphan check and stallWatch pass must not emit a second supervisor wake for the same loss.
	clearPending(s)
	f.setSessions(w.MachineID, lost)
	s.orphanWatch(ctx, now)
	s.orphanWatch(ctx, now.Add(10*time.Minute))
	if sig, ok := s.orphanSignal(todoNow(s, todo.ID)); ok {
		t.Fatalf("orphanSignal emitted duplicate fault after workerLostIf: %+v", sig)
	}
	s.superviseWatch(ctx, now.Add(30*time.Second))
	if dup := pendingFaults(s, todo.ID); len(dup) != 0 {
		t.Fatalf("stallWatch emitted duplicate supervisor fault after workerLostIf: %+v", dup)
	}
}
