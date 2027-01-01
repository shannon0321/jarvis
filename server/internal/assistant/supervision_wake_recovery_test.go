package assistant

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/autosupervise"
	"github.com/shannon0321/jarvis/server/internal/assistant/recovery"
	"github.com/shannon0321/jarvis/server/internal/assistant/repositorystore"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// attachedSupervisorFixture builds a supervised to-do with an auto-attached supervisor Agent (lead)
// and an agy-style worker whose native Facets.Turn.ID remains "t0" (Open: true) across subagent wakes.
type attachedSupervisorFixture struct {
	s      *Service
	f      *fakeHub
	d      *fleetDevs
	todo   Todo
	lead   proto.Session
	worker proto.Session
	base   time.Time
}

func newAttachedSupervisorFixture(t *testing.T, criteria ...string) *attachedSupervisorFixture {
	t.Helper()
	return newAttachedSupervisorFixtureOn(t, &memStore{}, criteria...)
}

func newAttachedSupervisorFixtureOn(t *testing.T, store Store, criteria ...string) *attachedSupervisorFixture {
	t.Helper()
	s, f := newQuietServiceOn(t, store)
	d := newFleetDevs()
	d.add("box", "Box")
	s.devs = d
	s.superviseTimes = superviseTimings{gather: time.Nanosecond, every: time.Nanosecond, urgent: time.Nanosecond}
	ctx := t.Context()
	if len(criteria) == 0 {
		criteria = []string{"inventory CLI", "inventory server", "inventory web"}
	}
	td, err := s.createTaskTodo(ctx, "Audit capability gaps", "Read-only audit.", "conv1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.superviseTodo(ctx, td.ID, "conv1", criteria, 30); err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgentWithSource(ctx, td.ID, "box", "agy-worker", "Audit", "/work", "agy", "", "manual", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgentWithSource(ctx, td.ID, "box", "agy-lead", "Supervisor", "/work", "agy", "", sourceLeader, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.updateSupervision(ctx, td.ID, func(v *Supervision) bool {
		v.Supervisor = leaderRef("box", "agy-lead")
		v.SupervisorSource = autosupervise.Auto
		v.Above = "conv1"
		return true
	}); err != nil {
		t.Fatal(err)
	}
	base := time.Now().UTC().Add(-time.Minute)
	lead := proto.Session{
		SessionID: "agy-lead", MachineID: "box", Cwd: "/work", Agent: "agy",
		Status: proto.StatusIdle, State: proto.StateIdle, UpdatedAt: base,
	}
	worker := proto.Session{
		SessionID: "agy-worker", MachineID: "box", Cwd: "/work", Agent: "agy",
		Status: proto.StatusIdle, State: proto.StateIdle, LastText: "Waiting on subagents.",
		UpdatedAt: base,
		Facets:    &proto.SessionFacets{Turn: &proto.TurnState{ID: "t0", StartedAt: base, Open: true}},
	}
	fx := &attachedSupervisorFixture{s: s, f: f, d: d, todo: todoNow(s, td.ID), lead: lead, worker: worker, base: base}
	fx.syncSessions()
	return fx
}

func (fx *attachedSupervisorFixture) syncSessions(extra ...proto.Session) {
	list := append([]proto.Session{fx.lead, fx.worker}, extra...)
	fx.f.setSessions("box", list...)
	fx.d.setSessions("box", list)
}

func (fx *attachedSupervisorFixture) parkFor(t *testing.T, in, note string) time.Time {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{
		"todo_id": fx.todo.ID,
		"wait":    map[string]any{"in": in, "note": note},
	})
	res := fx.s.mcpCall(t.Context(), "box", fx.lead.SessionID, "task_review", raw, false)
	if res.IsError {
		t.Fatalf("task_review wait: %+v", res)
	}
	cur := todoNow(fx.s, fx.todo.ID)
	if cur.Supervision == nil || cur.Supervision.NextCheckAt == nil {
		t.Fatalf("NextCheckAt not set after wait: %+v", cur.Supervision)
	}
	return *cur.Supervision.NextCheckAt
}

func (fx *attachedSupervisorFixture) leaderMessages() []string {
	return sendsTo(fx.f, "box", fx.lead.SessionID)
}

func (fx *attachedSupervisorFixture) flushDigestNow(t *testing.T) {
	t.Helper()
	// These fixtures drive the digest explicitly, including failed attempts.
	fx.s.supervise.mu.Lock()
	fx.s.supervise.Told = nil
	fx.s.supervise.mu.Unlock()
	fx.s.sendDigest(t.Context())
}

// Reproduces 13:16 -> 13:24: queuing sigWorkerStopped must not cancel NextCheckAt before delivery,
// so if the worker resumes and retracts that stop, the scheduled check_due still wakes the supervisor.
func TestQueuedWorkerStopRetractedDoesNotCancelNextCheckAt(t *testing.T) {
	fx := newAttachedSupervisorFixture(t)
	freezeDigestTimers(t.Context(), fx.s)
	ctx := t.Context()

	due := fx.parkFor(t, "8m", "Check whether subagents finished")

	// Worker resumes (clears reviewParked, keeps NextCheckAt) and stops while another turn is about to start.
	fx.worker.Status, fx.worker.State = proto.StatusWorking, proto.StateWorking
	fx.syncSessions()
	fx.s.taskWorking(ctx, "box", fx.worker.SessionID)

	fx.worker.Status, fx.worker.State = proto.StatusIdle, proto.StateIdle
	fx.worker.LastText = "Intermediate subagent update."
	fx.syncSessions()
	fx.s.workerStop(ctx, todoNow(fx.s, fx.todo.ID), fx.worker, fx.s.workerTurnKey(todoNow(fx.s, fx.todo.ID), fx.worker), fx.worker.LastText, false)

	// Before the digest delivers, the worker starts a new turn and retracts the stop.
	fx.s.retractWorkerStops(fx.todo.ID, "box", fx.worker.SessionID, time.Now().Add(time.Second))

	cur := todoNow(fx.s, fx.todo.ID)
	if cur.Supervision.NextCheckAt == nil || !cur.Supervision.NextCheckAt.Equal(due) {
		t.Fatalf("NextCheckAt was lost after undelivered retracted stop: got %v, want %v", cur.Supervision.NextCheckAt, due)
	}

	// Advancing controlled watch time to the due deadline emits check_due and wakes the idle supervisor.
	signals := watchSignals(cur, nil, due.Add(time.Second))
	if len(signals) != 1 || signals[0].Kind != sigCheckDue {
		t.Fatalf("watchSignals at due = %+v, want check_due", signals)
	}
	signals[0].At = time.Now().UTC()
	fx.s.signal(signals[0])
	fx.flushDigestNow(t)

	msgs := fx.leaderMessages()
	if len(msgs) != 1 || !strings.Contains(msgs[0], "check_due") || !strings.Contains(msgs[0], "Check whether subagents finished") {
		t.Fatalf("supervisor messages = %q, want 1 check_due wake", msgs)
	}
	if after := todoNow(fx.s, fx.todo.ID).Supervision.NextCheckAt; after != nil {
		t.Fatalf("NextCheckAt was not cleared after confirmed check_due delivery: %v", after)
	}
}

// Reproduces 13:24 -> 13:25:31 -> 13:34:04: when an intermediate stop is dropped as moot because a
// subagent child is still running, neither NextCheckAt nor b.sent may be poisoned for the real final stop
// even when the runtime keeps the same native Facets.Turn.ID ("t0").
func TestMootWorkerStopDoesNotCancelNextCheckAtOrPoisonSameNativeTurnID(t *testing.T) {
	fx := newAttachedSupervisorFixture(t)
	freezeDigestTimers(t.Context(), fx.s)
	ctx := t.Context()

	due := fx.parkFor(t, "8m", "Wait for 4 subagents")
	child := proto.Session{
		SessionID: "agy-sub-4", MachineID: "box", ParentSessionID: fx.worker.SessionID,
		RootSessionID: fx.worker.SessionID, IsSubagent: true, Status: proto.StatusWorking,
	}

	// Turn 3 ends while child subagent is still working; workerStop is queued and then dropped as moot at delivery.
	fx.worker.Status, fx.worker.State = proto.StatusWorking, proto.StateWorking
	fx.syncSessions(child)
	fx.s.taskWorking(ctx, "box", fx.worker.SessionID)

	fx.worker.Status, fx.worker.State = proto.StatusIdle, proto.StateIdle
	fx.worker.LastText = "Still waiting on final subagent."
	fx.syncSessions(child)
	cur := todoNow(fx.s, fx.todo.ID)
	fx.s.workerStop(ctx, cur, fx.worker, fx.s.workerTurnKey(cur, fx.worker), fx.worker.LastText, false)
	fx.flushDigestNow(t)

	if len(fx.leaderMessages()) != 0 {
		t.Fatalf("moot stop while child runs should not wake supervisor: %q", fx.leaderMessages())
	}
	if got := todoNow(fx.s, fx.todo.ID).Supervision.NextCheckAt; got == nil || !got.Equal(due) {
		t.Fatalf("NextCheckAt was lost after moot stop: got %v, want %v", got, due)
	}

	// Child finishes; worker wakes under the SAME native Turn.ID ("t0") and completes its final turn.
	child.Status = proto.StatusDone
	fx.worker.Status, fx.worker.State = proto.StatusWorking, proto.StateWorking
	fx.syncSessions(child)
	fx.s.taskWorking(ctx, "box", fx.worker.SessionID)

	fx.worker.Status, fx.worker.State = proto.StatusIdle, proto.StateIdle
	fx.worker.LastText = "Final full gap audit complete."
	fx.syncSessions(child)
	cur = todoNow(fx.s, fx.todo.ID)
	fx.s.workerStop(ctx, cur, fx.worker, fx.s.workerTurnKey(cur, fx.worker), fx.worker.LastText, false)
	fx.flushDigestNow(t)

	msgs := fx.leaderMessages()
	if len(msgs) != 1 || !strings.Contains(msgs[0], "worker_stopped") || !strings.Contains(msgs[0], "Final full gap audit complete.") {
		t.Fatalf("supervisor was not woken on final completion under same native Turn.ID: %q", msgs)
	}
	if after := todoNow(fx.s, fx.todo.ID).Supervision.NextCheckAt; after != nil {
		t.Fatalf("NextCheckAt was not cleared after confirmed worker_stopped delivery: %v", after)
	}
}

// Reproduces the durable-dedup collision: even if an earlier stop under native Turn.ID "t0" WAS
// delivered to the supervisor (recorded in durable supervision_dedup) and the supervisor called
// task_review(wait), a subsequent reactive subagent turn under the same native Turn.ID "t0" must
// still wake the supervisor when finished.
func TestSameNativeTurnIDWakesSupervisorAfterPriorDeliveryAndWait(t *testing.T) {
	fx := newAttachedSupervisorFixture(t)
	freezeDigestTimers(t.Context(), fx.s)
	ctx := t.Context()

	// Turn 1 starts, finishes, and wakes supervisor (writes b.sent + durable supervision_dedup).
	fx.worker.Status, fx.worker.State = proto.StatusWorking, proto.StateWorking
	fx.syncSessions()
	fx.s.taskWorking(ctx, "box", fx.worker.SessionID)

	fx.worker.Status, fx.worker.State = proto.StatusIdle, proto.StateIdle
	fx.worker.LastText = "First turn done; waiting for follow-up."
	fx.syncSessions()
	cur := todoNow(fx.s, fx.todo.ID)
	fx.s.workerStop(ctx, cur, fx.worker, fx.s.workerTurnKey(cur, fx.worker), fx.worker.LastText, false)
	fx.flushDigestNow(t)
	if len(fx.leaderMessages()) != 1 {
		t.Fatalf("first wake count = %d, want 1", len(fx.leaderMessages()))
	}

	// Supervisor parks with wait="8m".
	fx.parkFor(t, "8m", "Wait for worker completion")

	// Reactive subagent wake starts a new stretch while native Facets.Turn.ID remains "t0".
	fx.worker.Status, fx.worker.State = proto.StatusWorking, proto.StateWorking
	fx.syncSessions()
	fx.s.taskWorking(ctx, "box", fx.worker.SessionID)

	fx.worker.Status, fx.worker.State = proto.StatusIdle, proto.StateIdle
	fx.worker.LastText = "All criteria verified."
	fx.syncSessions()
	cur = todoNow(fx.s, fx.todo.ID)
	fx.s.workerStop(ctx, cur, fx.worker, fx.s.workerTurnKey(cur, fx.worker), fx.worker.LastText, false)
	fx.flushDigestNow(t)

	msgs := fx.leaderMessages()
	if len(msgs) != 2 || !strings.Contains(msgs[1], "All criteria verified.") {
		t.Fatalf("second wake under same native Turn.ID failed: got %d messages: %q", len(msgs), msgs)
	}
}

// Verifies delivery failure + retry boundary: a failed sendToLeader must keep NextCheckAt intact
// until a retry succeeds, and once confirmed, NextCheckAt is cleared.
func TestFailedLeaderDeliveryKeepsNextCheckAtUntilRetrySucceeds(t *testing.T) {
	fx := newAttachedSupervisorFixture(t)
	freezeDigestTimers(t.Context(), fx.s)

	due := fx.parkFor(t, "8m", "Check after failure")
	signals := watchSignals(todoNow(fx.s, fx.todo.ID), nil, due.Add(time.Second))
	if len(signals) != 1 {
		t.Fatalf("watchSignals = %+v", signals)
	}
	signals[0].At = time.Now().UTC()
	fx.s.signal(signals[0])

	// First delivery fails transiently.
	failSends(fx.f, errors.New("temporary transport error"))
	fx.flushDigestNow(t)
	if got := todoNow(fx.s, fx.todo.ID).Supervision.NextCheckAt; got == nil || !got.Equal(due) {
		t.Fatalf("NextCheckAt cleared on failed delivery: got %v, want %v", got, due)
	}
	failedAttempts := len(fx.leaderMessages())
	if failedAttempts != 1 {
		t.Fatalf("expected 1 failed attempt recorded, got %d", failedAttempts)
	}

	// Transport recovers and retry succeeds.
	failSends(fx.f, nil)
	fx.flushDigestNow(t)
	msgs := fx.leaderMessages()
	if len(msgs) != failedAttempts+1 || !strings.Contains(msgs[len(msgs)-1], "check_due") {
		t.Fatalf("retry did not deliver check_due: %q", msgs)
	}
	if after := todoNow(fx.s, fx.todo.ID).Supervision.NextCheckAt; after != nil {
		t.Fatalf("NextCheckAt still set after confirmed retry: %v", after)
	}
}

// Verifies that bumping Supervision.UpdatedAt (e.g. worker criterion report or reviewStoppedWorkers)
// between signal emission and delivery does not prevent clearing the delivered check, while a newer
// NextCheckAt set after g.At IS preserved.
func TestCheckDueDeliveryConsumesExactCheckEvenAfterUpdatedAtBump(t *testing.T) {
	fx := newAttachedSupervisorFixture(t)
	freezeDigestTimers(t.Context(), fx.s)
	ctx := t.Context()

	due := fx.parkFor(t, "8m", "Check criteria")
	signals := watchSignals(todoNow(fx.s, fx.todo.ID), nil, due.Add(time.Second))
	if len(signals) != 1 {
		t.Fatalf("watchSignals = %+v", signals)
	}
	signals[0].At = time.Now().UTC()
	fx.s.signal(signals[0])

	// Worker reports progress/criteria after signal emission, bumping Supervision.UpdatedAt without changing NextCheckAt.
	_, _, err := fx.s.updateSupervisionAt(ctx, fx.todo.ID, signals[0].At.Add(2*time.Second), func(v *Supervision) bool {
		v.Criteria[0].State = "met"
		return true
	})
	if err != nil {
		t.Fatal(err)
	}

	fx.flushDigestNow(t)
	if len(fx.leaderMessages()) != 1 {
		t.Fatalf("expected 1 check_due wake, got %q", fx.leaderMessages())
	}
	if after := todoNow(fx.s, fx.todo.ID).Supervision.NextCheckAt; after != nil {
		t.Fatalf("delivered check_due left stale NextCheckAt after UpdatedAt bump: %v", after)
	}

	// Now verify a newly set NextCheckAt after worker_stopped emission is preserved on delivery.
	fx.worker.Status, fx.worker.State = proto.StatusWorking, proto.StateWorking
	fx.syncSessions()
	fx.s.taskWorking(ctx, "box", fx.worker.SessionID)
	fx.worker.Status, fx.worker.State = proto.StatusIdle, proto.StateIdle
	fx.worker.LastText = "Done stretch."
	fx.syncSessions()
	cur := todoNow(fx.s, fx.todo.ID)
	fx.s.workerStop(ctx, cur, fx.worker, fx.s.workerTurnKey(cur, fx.worker), fx.worker.LastText, false)

	// Supervisor sets a newer wait BEFORE the queued stop is delivered.
	newer := fx.parkFor(t, "12m", "Newer check")
	fx.flushDigestNow(t)
	if got := todoNow(fx.s, fx.todo.ID).Supervision.NextCheckAt; got == nil || !got.Equal(newer) {
		t.Fatalf("newer NextCheckAt was clobbered by older signal delivery: got %v, want %v", got, newer)
	}
}

// Verifies worker_fault -> wait -> recovery -> final completion under same native Turn.ID ("t0")
// reliably wakes the supervisor and clears prior fault state.
func TestWorkerFaultRecoveryStillWakesSupervisorUnderSameNativeTurnID(t *testing.T) {
	fx := newAttachedSupervisorFixture(t)
	freezeDigestTimers(t.Context(), fx.s)
	ctx := t.Context()

	// Prior worker_fault delivered to supervisor.
	fx.worker.Status, fx.worker.State = proto.StatusInterrupted, proto.StateIdle
	fx.worker.TurnError = "upstream timeout"
	fx.syncSessions()
	fx.s.workerTurnFault(ctx, todoNow(fx.s, fx.todo.ID), "box", fx.worker.SessionID, "upstream timeout")
	fx.flushDigestNow(t)
	if len(fx.leaderMessages()) != 1 || !strings.Contains(fx.leaderMessages()[0], "worker_fault") {
		t.Fatalf("expected worker_fault wake, got %q", fx.leaderMessages())
	}

	// Supervisor parks with wait="8m".
	fx.parkFor(t, "8m", "Wait for retry")

	// Worker recovers under the same native Turn.ID ("t0") and completes cleanly.
	fx.worker.Status, fx.worker.State, fx.worker.TurnError = proto.StatusWorking, proto.StateWorking, ""
	fx.syncSessions()
	fx.s.taskWorking(ctx, "box", fx.worker.SessionID)

	fx.worker.Status, fx.worker.State = proto.StatusIdle, proto.StateIdle
	fx.worker.LastText = "Recovered and finished."
	fx.syncSessions()
	cur := todoNow(fx.s, fx.todo.ID)
	fx.s.workerStop(ctx, cur, fx.worker, fx.s.workerTurnKey(cur, fx.worker), fx.worker.LastText, false)
	fx.flushDigestNow(t)

	msgs := fx.leaderMessages()
	if len(msgs) != 2 || !strings.Contains(msgs[1], "worker_stopped") || !strings.Contains(msgs[1], "Recovered and finished.") {
		t.Fatalf("post-fault completion did not wake supervisor: %q", msgs)
	}
}

func TestMidToolStopUsesTheSupervisorsInterrupt(t *testing.T) {
	for _, tc := range []struct {
		name      string
		interrupt bool
		refused   bool
		applied   bool
		recovered bool
	}{
		{name: "intentional interrupt", interrupt: true, applied: true},
		{name: "unexpected stop"},
		{name: "refused interrupt", interrupt: true, refused: true},
		{name: "already idle", interrupt: true},
		{name: "recovered interrupt", applied: true, recovered: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newAttachedSupervisorFixtureOn(t, &planMemStore{memStore: &memStore{}})
			s, ctx := fx.s, t.Context()
			freezeDigestTimers(ctx, s)
			fx.worker.Status, fx.worker.State = proto.StatusWorking, proto.StateWorking
			fx.syncSessions()
			s.taskWorking(ctx, "box", fx.worker.SessionID)
			fx.f.setItems(
				proto.Item{Seq: 1, Kind: proto.KindText, Role: "user", Text: "Inspect the test output."},
				proto.Item{Seq: 2, Kind: proto.KindToolUse, Role: "assistant", ToolName: "run_command", ToolUseID: "tool1"},
			)

			settle := func(interrupted bool) {
				fx.worker.Status, fx.worker.State = proto.StatusIdle, proto.StateIdle
				fx.worker.Rev++
				fx.worker.UpdatedAt, fx.worker.LastText = time.Now(), ""
				fx.worker.TurnInterrupted = interrupted
				fx.syncSessions()
				s.stopTurnEnded("box", fx.worker.SessionID, time.Now())
				key := supervision.AwaitingKey{MachineID: "box", SessionID: fx.worker.SessionID}
				grace := supervision.AwaitingAnswerGrace
				s.tasks.awaiting.Hold(key, s.taskStretch(fx.todo), time.Now().Add(-grace), grace, nil)
				if tc.recovered && interrupted {
					if !s.recoverTurn(ctx, fx.todo, fx.worker) {
						t.Fatal("confirmed interrupt was not recovered")
					}
				} else if got := s.settleTurn(ctx, "box", fx.worker.SessionID, ""); got != settleTaken {
					t.Fatalf("settleTurn = %v, want settleTaken", got)
				}
				fx.flushDigestNow(t)
			}
			if tc.interrupt {
				fx.f.mu.Lock()
				fx.f.beforeInterrupt = func() { settle(tc.applied) }
				fx.f.mu.Unlock()
				fx.f.answerNode("session.interrupt", func(string, json.RawMessage) (any, error) {
					if tc.refused {
						return nil, errors.New("interrupt refused")
					}
					return map[string]bool{"settled": true}, nil
				})
				res := s.mcpCall(ctx, "box", fx.lead.SessionID, "agent_send",
					mustMarshalJSON(t, map[string]any{"todo_id": fx.todo.ID, "interrupt": true}), false)
				if res.IsError != tc.refused {
					t.Fatalf("agent_send: %+v", res)
				}
				if got := fx.f.interrupted(); !slices.Equal(got, []string{"box/" + fx.worker.SessionID}) {
					t.Fatalf("interrupt calls = %v", got)
				}
			} else {
				settle(tc.applied)
			}

			faults := func() []string {
				return slices.DeleteFunc(fx.leaderMessages(), func(text string) bool {
					return !hasSignal(text, sigWorkerFault)
				})
			}
			if tc.applied {
				if got := faults(); len(got) != 0 {
					t.Fatalf("intentional interrupt emitted worker_fault: %q", got)
				}
				if mark := s.quietMarks("box")[fx.worker.SessionID]; mark.kind != proto.TurnErrorStopped || !mark.holds(fx.worker) {
					t.Fatalf("ended turn disposition = %+v, want stopped", mark)
				}
				if receipt := receiptOf(t, s, "conv1", fx.todo.ID, 1); receipt.Cause != recovery.CauseStopped {
					t.Fatalf("interrupt receipt = %+v, want cause stopped", receipt)
				}
				// Reuse the native turn ID on a new work stretch with an independent tool-only end.
				fx.worker.Status, fx.worker.State, fx.worker.TurnInterrupted = proto.StatusWorking, proto.StateWorking, false
				fx.syncSessions()
				s.taskWorking(ctx, "box", fx.worker.SessionID)
				fx.f.setItems(
					proto.Item{Seq: 3, Kind: proto.KindText, Role: "user", Text: "Inspect the next test output."},
					proto.Item{Seq: 4, Kind: proto.KindToolUse, Role: "assistant", ToolName: "run_command", ToolUseID: "tool2"},
				)
				settle(false)
			}
			detail := i18n.T(s.lang(ctx), "assistant-tasks.silent_after_tools")
			if got := faults(); len(got) != 1 || !strings.Contains(got[0], "turn_error") || !strings.Contains(got[0], detail) {
				t.Fatalf("unexpected tool-only stop: got %q, want one worker_fault/turn_error with %q", got, detail)
			}
		})
	}
}

// Reproduces 13:30:35: worker calls report_to_supervisor(done) with all criteria met while still
// finishing its turn under the same native Turn.ID ("t0"). With a controlled timer, the early wake
// reaches the supervisor; a wait it then issues rules on that turn, and the wait's check, not the
// turn's settled stop, wakes it again.
func TestWorkerDoneReportWakesEarlyAndTheWaitThatFollowsOwnsTheTurnsEnd(t *testing.T) {
	fx := newAttachedSupervisorFixture(t)
	freezeDigestTimers(t.Context(), fx.s)
	ctx := t.Context()

	var scheduled []func()
	fx.s.supervise.mu.Lock()
	fx.s.supervise.afterFunc = func(_ time.Duration, fn func()) { scheduled = append(scheduled, fn) }
	fx.s.supervise.mu.Unlock()

	fx.parkFor(t, "8m", "Wait for worker report")

	// Worker starts final turn under same native Turn.ID ("t0") and reports done with all 3 criteria met.
	fx.worker.Status, fx.worker.State = proto.StatusWorking, proto.StateWorking
	fx.syncSessions()
	fx.s.taskWorking(ctx, "box", fx.worker.SessionID)

	reportArgs, _ := json.Marshal(map[string]any{
		"kind": "done",
		"text": "Full TPM gap audit complete",
		"criteria": []map[string]any{
			{"number": 1, "state": "met", "evidence": "CLI audited"},
			{"number": 2, "state": "met", "evidence": "Server audited"},
			{"number": 3, "state": "met", "evidence": "Web audited"},
		},
	})
	res := fx.s.agentTool(ctx, "box", fx.worker.SessionID, "report_to_supervisor", reportArgs)
	if res.IsError {
		t.Fatalf("report_to_supervisor(done): %+v", res)
	}
	if len(scheduled) != 1 {
		t.Fatalf("scheduled done-report timers = %d, want 1", len(scheduled))
	}

	// Controlled 1-minute callback fires while worker is still writing its reply -> early wake reaches supervisor.
	scheduled[0]()
	fx.flushDigestNow(t)
	msgs := fx.leaderMessages()
	if len(msgs) != 1 || !strings.Contains(msgs[0], "worker_stopped") || !strings.Contains(msgs[0], "Full TPM gap audit complete") {
		t.Fatalf("early done-report wake did not reach supervisor: %q", msgs)
	}
	if after := todoNow(fx.s, fx.todo.ID).Supervision.NextCheckAt; after != nil {
		t.Fatalf("NextCheckAt was not cleared after early wake delivery: %v", after)
	}

	// Supervisor waits briefly while worker finishes writing: that wait rules on this turn, so its settled stop is no
	// second wake. The check the wait armed is: it wakes the supervisor once it falls due.
	due := fx.parkFor(t, "2m", "Wait for final reply")
	fx.worker.Status, fx.worker.State = proto.StatusIdle, proto.StateIdle
	fx.worker.LastText = "Published full 45k report."
	fx.syncSessions()
	cur := todoNow(fx.s, fx.todo.ID)
	fx.s.workerStop(ctx, cur, fx.worker, fx.s.workerTurnKey(cur, fx.worker), fx.worker.LastText, false)
	fx.flushDigestNow(t)
	if msgs = fx.leaderMessages(); len(msgs) != 1 {
		t.Fatalf("the stop of the turn the wait ruled on woke the supervisor again: %q", msgs)
	}
	if next := todoNow(fx.s, fx.todo.ID).Supervision.NextCheckAt; next == nil || !next.Equal(due) {
		t.Fatalf("the wait's check = %v, want %s", next, due)
	}
	signals := watchSignals(todoNow(fx.s, fx.todo.ID), nil, due.Add(time.Second))
	if len(signals) != 1 {
		t.Fatalf("watchSignals at due = %+v, want check_due", signals)
	}
	signals[0].At = time.Now().UTC()
	fx.s.signal(signals[0])
	fx.flushDigestNow(t)
	if msgs = fx.leaderMessages(); len(msgs) != 2 || !strings.Contains(msgs[1], "check_due") {
		t.Fatalf("the wait's check did not wake the supervisor once the turn ended: %q", msgs)
	}
}

// Verifies the settled fallback of rememberDoneReport: if the worker settles right after calling
// report_to_supervisor(done) and no turn-end edge fired, the timer still wakes the supervisor.
func TestWorkerDoneReportSettledFallbackWakesSupervisor(t *testing.T) {
	fx := newAttachedSupervisorFixture(t)
	freezeDigestTimers(t.Context(), fx.s)
	ctx := t.Context()

	var scheduled []func()
	fx.s.supervise.mu.Lock()
	fx.s.supervise.afterFunc = func(_ time.Duration, fn func()) { scheduled = append(scheduled, fn) }
	fx.s.supervise.mu.Unlock()

	fx.worker.Status, fx.worker.State = proto.StatusWorking, proto.StateWorking
	fx.syncSessions()
	fx.s.taskWorking(ctx, "box", fx.worker.SessionID)

	res := fx.s.agentTool(ctx, "box", fx.worker.SessionID, "report_to_supervisor", json.RawMessage(`{"kind":"done","text":"All done","criteria":[{"number":1,"state":"met","evidence":"ok"}]}`))
	if res.IsError || len(scheduled) != 1 {
		t.Fatalf("report_to_supervisor: %+v, timers=%d", res, len(scheduled))
	}

	// Worker becomes idle without settleTurn/workerTurnSettled firing; fallback timer wakes supervisor.
	fx.worker.Status, fx.worker.State = proto.StatusIdle, proto.StateIdle
	fx.worker.LastText = "All done final text."
	fx.syncSessions()
	scheduled[0]()
	fx.flushDigestNow(t)

	msgs := fx.leaderMessages()
	if len(msgs) != 1 || !strings.Contains(msgs[0], "worker_stopped") || !strings.Contains(msgs[0], "All done") {
		t.Fatalf("settled done-report fallback did not wake supervisor: %q", msgs)
	}
}

// End-to-end regression through the real settleTurn entry point (tasks_follow.go):
// an intermediate turn settling while a child subagent is running must neither flip to pending_review
// nor cancel NextCheckAt; once the child finishes, the final turn under the same native Turn.ID ("t0")
// wakes the supervisor and consumes NextCheckAt only after confirmed delivery (surviving retry).
func TestSettleTurnWithRunningSubagentPreservesNextCheckAndWakesOnFinalTurn(t *testing.T) {
	fx := newAttachedSupervisorFixture(t)
	freezeDigestTimers(t.Context(), fx.s)
	ctx := t.Context()

	due := fx.parkFor(t, "8m", "Wait for subagents through settleTurn")
	child := proto.Session{
		SessionID: "agy-sub-e2e", MachineID: "box", ParentSessionID: fx.worker.SessionID,
		RootSessionID: fx.worker.SessionID, IsSubagent: true, Status: proto.StatusWorking,
	}

	// Intermediate turn ends while subagent is still working.
	fx.worker.Status, fx.worker.State = proto.StatusWorking, proto.StateWorking
	fx.syncSessions(child)
	fx.s.taskWorking(ctx, "box", fx.worker.SessionID)

	fx.worker.Status, fx.worker.State, fx.worker.Rev = proto.StatusIdle, proto.StateIdle, 10
	fx.worker.LastText = "Waiting on remaining subagent."
	fx.syncSessions(child)
	fx.f.mu.Lock()
	fx.f.items = []proto.Item{
		{ID: "u1", Seq: 1, Role: "user", Kind: proto.KindText, Text: "Audit TPM"},
		{ID: "a1", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "Waiting on remaining subagent."},
	}
	fx.f.mu.Unlock()

	if res := fx.s.settleTurn(ctx, "box", fx.worker.SessionID, ""); res != settleTaken {
		t.Fatalf("intermediate settleTurn = %v, want settleTaken", res)
	}
	if cur := todoNow(fx.s, fx.todo.ID); cur.Supervision.State == reviewPending {
		t.Fatalf("intermediate settleTurn with running child falsely entered pending_review")
	} else if cur.Supervision.NextCheckAt == nil || !cur.Supervision.NextCheckAt.Equal(due) {
		t.Fatalf("intermediate settleTurn lost NextCheckAt: got %v, want %v", cur.Supervision.NextCheckAt, due)
	}
	if pendingSignals(fx.s) != 0 {
		t.Fatalf("intermediate settleTurn queued %d signals while child was running", pendingSignals(fx.s))
	}

	// Child finishes and worker completes final turn under the same native Turn.ID ("t0").
	child.Status = proto.StatusDone
	fx.worker.Status, fx.worker.State = proto.StatusWorking, proto.StateWorking
	fx.syncSessions(child)
	fx.s.taskWorking(ctx, "box", fx.worker.SessionID)

	fx.worker.Status, fx.worker.State, fx.worker.Rev = proto.StatusIdle, proto.StateIdle, 20
	fx.worker.LastText = "Complete TPM capability gap report."
	fx.syncSessions(child)
	fx.f.mu.Lock()
	fx.f.items = []proto.Item{
		{ID: "u1", Seq: 1, Role: "user", Kind: proto.KindText, Text: "Audit TPM"},
		{ID: "a2", Seq: 3, Role: "assistant", Kind: proto.KindText, Text: "Complete TPM capability gap report."},
	}
	fx.f.mu.Unlock()

	if res := fx.s.settleTurn(ctx, "box", fx.worker.SessionID, ""); res != settleTaken {
		t.Fatalf("final settleTurn = %v, want settleTaken", res)
	}
	if cur := todoNow(fx.s, fx.todo.ID); cur.Supervision.State != reviewPending {
		t.Fatalf("final settleTurn state = %q, want pending_review", cur.Supervision.State)
	} else if cur.Supervision.NextCheckAt == nil || !cur.Supervision.NextCheckAt.Equal(due) {
		t.Fatalf("NextCheckAt cleared before delivery: got %v, want %v", cur.Supervision.NextCheckAt, due)
	}

	// First delivery attempt fails -> NextCheckAt must stay intact; retry confirms delivery and consumes NextCheckAt.
	failSends(fx.f, errors.New("leader transport unavailable"))
	fx.flushDigestNow(t)
	if cur := todoNow(fx.s, fx.todo.ID); cur.Supervision.NextCheckAt == nil || !cur.Supervision.NextCheckAt.Equal(due) {
		t.Fatalf("NextCheckAt cleared on failed worker_stopped delivery: got %v, want %v", cur.Supervision.NextCheckAt, due)
	}

	failSends(fx.f, nil)
	fx.flushDigestNow(t)
	msgs := fx.leaderMessages()
	if len(msgs) != 2 || !strings.Contains(msgs[1], "worker_stopped") || !strings.Contains(msgs[1], "Complete TPM capability gap report.") {
		t.Fatalf("final settleTurn retry did not wake supervisor: %q", msgs)
	}
	if after := todoNow(fx.s, fx.todo.ID).Supervision.NextCheckAt; after != nil {
		t.Fatalf("NextCheckAt not cleared after confirmed worker_stopped delivery: %v", after)
	}
}

// Verifies restart durability with no in-memory checkSetAt shadow state:
// old worker signal persisted in outbox -> supervisor sets newer NextCheckAt via task_review(wait) ->
// worker resumes and ends the parked state -> manager restarts and reloads from store ->
// delivering the old signal must NOT clear the newer NextCheckAt.
func TestPersistedOldSignalAfterRestartDoesNotCancelNewerNextCheckAtAfterParkEnded(t *testing.T) {
	st := todoTestDB(t)
	s1, f1 := newQuietServiceOn(t, st)
	d1 := newFleetDevs()
	d1.add("box", "Box")
	s1.devs = d1
	freezeDigestTimers(t.Context(), s1)
	ctx := t.Context()

	td, err := s1.createTaskTodo(ctx, "Restart durability check", "Verify persisted NextCheckAt.", "conv1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s1.superviseTodo(ctx, td.ID, "conv1", []string{"done"}, 30); err != nil {
		t.Fatal(err)
	}
	if err := s1.linkTodoAgentWithSource(ctx, td.ID, "box", "agy-worker", "Worker", "/work", "agy", "", "manual", ""); err != nil {
		t.Fatal(err)
	}
	if err := s1.linkTodoAgentWithSource(ctx, td.ID, "box", "agy-lead", "Supervisor", "/work", "agy", "", sourceLeader, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s1.updateSupervision(ctx, td.ID, func(v *Supervision) bool {
		v.Supervisor = leaderRef("box", "agy-lead")
		v.SupervisorSource = autosupervise.Auto
		v.Above = "conv1"
		return true
	}); err != nil {
		t.Fatal(err)
	}
	base := time.Now().UTC().Add(-2 * time.Minute)
	lead := proto.Session{SessionID: "agy-lead", MachineID: "box", Cwd: "/work", Agent: "agy", Status: proto.StatusIdle, State: proto.StateIdle, UpdatedAt: base}
	worker := proto.Session{SessionID: "agy-worker", MachineID: "box", Cwd: "/work", Agent: "agy", Status: proto.StatusIdle, State: proto.StateIdle, LastText: "Old signal", UpdatedAt: base,
		Facets: &proto.SessionFacets{Turn: &proto.TurnState{ID: "t0", StartedAt: base, Open: true}}}
	f1.setSessions("box", lead, worker)
	d1.setSessions("box", []proto.Session{lead, worker})

	// 1. Old worker signal persisted in durable outbox at T1.
	oldAt := base.Add(10 * time.Second)
	s1.signal(superviseSignal{Todo: td.ID, Machine: "box", Session: "agy-worker", Kind: sigWorkerStopped, Key: "t0", Detail: "Old stop", At: oldAt, Members: true})

	// 2. Supervisor sets newer NextCheckAt at T2 > T1 via task_review(wait).
	raw, _ := json.Marshal(map[string]any{"todo_id": td.ID, "wait": map[string]any{"in": "8m", "note": "Keep after restart"}})
	if res := s1.mcpCall(ctx, "box", "agy-lead", "task_review", raw, false); res.IsError {
		t.Fatalf("task_review wait: %+v", res)
	}
	newerDue := *todoNow(s1, td.ID).Supervision.NextCheckAt

	// Re-persist the older signal in the durable outbox (simulating an in-flight older signal restored on restart).
	s1.updateSupervisePending(func(pending map[string]superviseSignal) {
		g := superviseSignal{Todo: td.ID, Machine: "box", Session: "agy-worker", Kind: sigWorkerStopped, Key: "t0", Detail: "Old stop", At: oldAt, Members: true}
		pending[g.id()] = g
	})

	// 3. Worker resumes so reviewParked ends (ParkEndedAt recorded, State becomes "", NextCheckAt remains newerDue).
	worker.Status, worker.State = proto.StatusWorking, proto.StateWorking
	f1.setSessions("box", lead, worker)
	d1.setSessions("box", []proto.Session{lead, worker})
	s1.supervisedWorking(ctx, todoNow(s1, td.ID))
	if cur := todoNow(s1, td.ID); cur.Supervision.State == reviewParked || cur.Supervision.NextCheckAt == nil {
		t.Fatalf("expected park ended with NextCheckAt kept: %+v", cur.Supervision)
	}

	// 4. Manager restarts on the same SQLite database (zero in-memory state carried over).
	// Settings load the persisted task and launch session reads. Bind the
	// devices and freeze delivery before any reader sees the new service.
	f2, d2 := newFakeHub(), newFleetDevs()
	d2.add("box", "Box")
	f2.hello.Assistant.MachineID = "server"
	f2.known["conv1"] = true
	f2.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	worker.Status, worker.State = proto.StatusIdle, proto.StateIdle
	f2.setSessions("box", lead, worker)
	d2.setSessions("box", []proto.Session{lead, worker})
	f2.settings = &Settings{Main: "conv1", Timezone: "Asia/Shanghai"}
	store := repositorystore.New(st)
	s2 := New(Options{Hub: f2, Store: func() Store { return store }, Logf: testLogf(t), Devices: d2})
	freezeDigestTimers(ctx, s2)
	withSettings(t, f2, s2)

	// 5. Restored old signal delivers -> must NOT cancel newerDue!
	s2.sendDigest(ctx)
	if len(sendsTo(f2, "box", "agy-lead")) != 1 {
		t.Fatalf("expected restored old signal to deliver once, got %q", sendsTo(f2, "box", "agy-lead"))
	}
	after := todoNow(s2, td.ID).Supervision.NextCheckAt
	if after == nil || checkKey(*after) != checkKey(newerDue) {
		t.Fatalf("old restored signal cancelled newer NextCheckAt after restart: got %v, want %v", after, newerDue)
	}
}

// Negative case: a stale done-report callback or cached report from an earlier stretch under the same
// native Turn.ID ("t0") must never attach to or prematurely wake a newer reactive stretch.
func TestStaleDoneReportFromEarlierStretchDoesNotAffectNewReactiveStretch(t *testing.T) {
	fx := newAttachedSupervisorFixture(t)
	freezeDigestTimers(t.Context(), fx.s)
	ctx := t.Context()

	var scheduled []func()
	fx.s.supervise.mu.Lock()
	fx.s.supervise.afterFunc = func(_ time.Duration, fn func()) { scheduled = append(scheduled, fn) }
	fx.s.supervise.mu.Unlock()

	// Stretch 1 calls report_to_supervisor(done) under Turn.ID "t0".
	fx.worker.Status, fx.worker.State = proto.StatusWorking, proto.StateWorking
	fx.syncSessions()
	fx.s.taskWorking(ctx, "box", fx.worker.SessionID)
	res := fx.s.agentTool(ctx, "box", fx.worker.SessionID, "report_to_supervisor", json.RawMessage(`{"kind":"done","text":"Stretch 1 stale report","criteria":[{"number":1,"state":"met","evidence":"s1"}]}`))
	if res.IsError || len(scheduled) != 1 {
		t.Fatalf("stretch 1 report: %+v, timers=%d", res, len(scheduled))
	}

	// Stretch 2 starts under the SAME native Turn.ID "t0" (distinct working timestamp).
	fx.s.tasks.mu.Lock()
	stretch1 := fx.s.tasks.working[fx.todo.ID]
	fx.s.tasks.mu.Unlock()
	fx.s.taskWorking(ctx, "box", fx.worker.SessionID)
	fx.s.tasks.mu.Lock()
	if !fx.s.tasks.working[fx.todo.ID].After(stretch1) {
		fx.s.tasks.working[fx.todo.ID] = stretch1.Add(time.Second)
	}
	fx.s.tasks.mu.Unlock()

	// Firing Stretch 1's delayed callback during Stretch 2 must do nothing.
	scheduled[0]()
	if pendingSignals(fx.s) != 0 {
		t.Fatalf("stale Stretch 1 done-report timer woke Stretch 2: pending=%d", pendingSignals(fx.s))
	}

	// The first report is still in the ledger. The second stretch must not inherit it.
	if r := todoNow(fx.s, fx.todo.ID).Supervision.Control.Reported["box/"+fx.worker.SessionID]; r.Text != "Stretch 1 stale report" {
		t.Fatal("missing prior report in the ledger")
	}

	lead := TodoAgent{MachineID: "box", SessionID: fx.lead.SessionID}
	if review := leadCall(fx.s, lead, "task_review", acceptEveryCriterion(fx.todo)); !review.IsError || !strings.Contains(resultText(review), "report_to_supervisor") {
		t.Fatalf("stale report accepted on a resumed turn: %s", resultText(review))
	}

	fx.worker.Status, fx.worker.State = proto.StatusIdle, proto.StateIdle
	fx.worker.LastText = "Stretch 2 real output."
	fx.syncSessions()
	cur := todoNow(fx.s, fx.todo.ID)
	fx.s.workerStop(ctx, cur, fx.worker, fx.s.workerTurnKey(cur, fx.worker), fx.worker.LastText, false)
	fx.flushDigestNow(t)

	msgs := fx.leaderMessages()
	if len(msgs) != 1 || !strings.Contains(msgs[0], "Stretch 2 real output.") || strings.Contains(msgs[0], "Stretch 1 stale report") {
		t.Fatalf("stretch 2 wake misattributed stretch 1 report: %q", msgs)
	}
}

func TestSupersededEpochCannotConsumeRearmedDeadline(t *testing.T) {
	fx := newAttachedSupervisorFixture(t)
	freezeDigestTimers(t.Context(), fx.s)
	ctx := t.Context()
	due := fx.parkFor(t, "8m", "Check progress")
	first := watchSignals(todoNow(fx.s, fx.todo.ID), nil, due.Add(time.Second))
	if len(first) != 1 {
		t.Fatalf("expected one due check, got %+v", first)
	}
	_, _, err := fx.s.updateSupervision(ctx, fx.todo.ID, func(v *Supervision) bool {
		at := *v.NextCheckAt
		v.NextCheckAt = &at
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	current := todoNow(fx.s, fx.todo.ID)
	second := watchSignals(current, nil, due.Add(time.Second))
	if len(second) != 1 || second[0].Epoch <= first[0].Epoch || second[0].Key == first[0].Key {
		t.Fatalf("rearmed check did not gain a fresh generation: first %+v, second %+v", first, second)
	}
	if _, ok := fx.s.digestEntry(ctx, first[0], ""); ok {
		t.Fatal("superseded deadline remained deliverable")
	}
	fx.s.cancelCheck(ctx, first[0])
	if got := todoNow(fx.s, fx.todo.ID).Supervision.NextCheckAt; got == nil || !got.Equal(due) {
		t.Fatalf("old receipt cleared the new deadline: %v", got)
	}
	_, _, err = fx.s.updateSupervision(ctx, fx.todo.ID, func(v *Supervision) bool {
		return v.Control.SetExecution(assistantwire.ExecutionPause{Machine: fx.todo.Agents[0].MachineID, Session: fx.todo.Agents[0].SessionID, At: time.Now()})
	})
	if err != nil {
		t.Fatal(err)
	}
	waiting := todoNow(fx.s, fx.todo.ID)
	if got := formatTodo(waiting).Supervision.ControlPhase; got != "waiting_human" {
		t.Fatalf("projected phase = %q", got)
	}
	if signals := watchSignals(waiting, nil, due.Add(time.Second)); len(signals) != 0 {
		t.Fatalf("human wait woke the supervisor: %+v", signals)
	}
	if got := supervisionFromRow(waiting.Supervision.Row(waiting.ID)); got.Control.Epoch != waiting.Supervision.Control.Epoch {
		t.Fatalf("epoch did not survive ledger storage: %+v", got.Control)
	}
}

func TestParkedReviewPersistsAppliedDeliveryAndIgnoresNativeReplay(t *testing.T) {
	database, err := managerstore.Open(t.Context(), dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	fx := newAttachedSupervisorFixtureOn(t, database)
	freezeDigestTimers(t.Context(), fx.s)
	ctrl := todoNow(fx.s, fx.todo.ID).Supervision
	fx.worker.Facets.Turn.Open = false
	finished := time.Now().UTC().Add(-time.Second)
	fx.worker.CompletedAt = &finished
	fx.syncSessions()

	signal := supervision.Signal{Todo: fx.todo.ID, Kind: sigWorkerStopped, Key: "native-turn-fixture",
		Machine: "box", Session: fx.worker.SessionID, At: finished}
	receipt := supervision.Receipt(signal, ctrl.Supervisor, ctrl.Revision)
	runKey := fx.s.sessionKey("box", fx.lead.SessionID)
	complete := fx.s.supervise.runs.OfferDelivery(runKey,
		supervision.Targets{fx.todo.ID: {sigWorkerStopped}},
		map[string][]supervision.DeliveryReceipt{fx.todo.ID: {receipt}})
	fx.s.supervise.runs.NativeApplied(runKey, receipt.DeliveryID)
	complete(false)

	due := fx.parkFor(t, "8m", "Wait for the external check")
	rows, err := fx.s.supervisionDB().ListTodoSupervision(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range rows {
		if row.TodoID != fx.todo.ID {
			continue
		}
		found = true
		restored := supervisionFromRow(row)
		if restored.State != reviewParked || restored.NextCheckAt == nil ||
			!restored.NextCheckAt.Equal(due) || !restored.Control.Processed(receipt.EventID) {
			t.Fatalf("review was not stored with its deadline and receipt: %+v", restored.Control)
		}
	}
	if !found {
		t.Fatal("review ledger was not stored")
	}
	for range 3 {
		fx.s.signal(superviseSignal(signal))
		fx.flushDigestNow(t)
	}
	if got := fx.leaderMessages(); len(got) != 0 {
		t.Fatalf("the native event woke the supervisor again: %d deliveries", len(got))
	}
}

func TestMainCloseoutDurableBatchSurvivesBusyMainAndRestart(t *testing.T) {
	store := todoTestDB(t)
	s, f := newQuietServiceOn(t, store)
	ctx := t.Context()
	setSettings(t, s, func(v *Settings) { v.SupervisionBatchMinutes = ptr(1440) })
	s.toldRecipient("conv1", time.Now())
	f.setSessions("server", proto.Session{MachineID: "server", SessionID: "conv1", Assistant: true, Status: proto.StatusWorking})
	type task struct {
		id    string
		lead  TodoAgent
		proof string
	}
	var tasks []task
	for _, name := range []string{"alpha", "beta", "gamma", "delta", "epsilon", "omega"} {
		td, err := s.createTaskTodo(ctx, name, "Review this build", "conv1", "", "")
		if err != nil {
			t.Fatal(err)
		}
		lead := TodoAgent{MachineID: "box", SessionID: "lead-" + name}
		if err := s.superviseTodo(ctx, td.ID, leaderRef("box", lead.SessionID), []string{"verified build"}, 30, autosupervise.Auto); err != nil {
			t.Fatal(err)
		}
		for _, row := range []struct{ session, source string }{{"worker-" + name, "manual"}, {lead.SessionID, sourceLeader}} {
			if err := s.linkTodoAgentWithSource(ctx, td.ID, "box", row.session, name, "/work", "agy", "", row.source, ""); err != nil {
				t.Fatal(err)
			}
		}
		workerReportedDone(t, s, td.ID)
		tasks = append(tasks, task{td.ID, lead, "commit 1234567890abcdef1234567890abcdef12345678 https://example.com/" + name + "/pull/9"})
	}
	results := make(chan error, len(tasks))
	for _, tc := range tasks {
		go func() {
			_, err := s.leaderReview(ctx, tc.lead, reviewRequest{TodoID: tc.id, Verdict: reviewAccepted, Outcome: outcomeDone, Checks: []ReviewCheck{{Met: true, Number: 1, Evidence: tc.proof}}})
			results <- err
		}()
	}
	for range tasks {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	s.sendDigest(ctx)
	if got := s.queuedDigestSignals("conv1"); len(got) != len(tasks) || !anyDecision(got) || len(f.notices()) != 0 {
		t.Fatalf("busy Main received %d, queued %+v", len(f.notices()), got)
	}
	recovered, rf := restartedOn(t, store)
	if err := recovered.ensureTodosLoaded(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tc := range tasks {
		cur := todoNow(recovered, tc.id)
		if !cur.AwaitingMain() || cur.Supervision.OnDone != "" || cur.Supervision.LastReview().Reviewer != leaderRef("box", tc.lead.SessionID) || cur.Supervision.LastReview().Checks[0].Evidence != tc.proof {
			t.Fatalf("reloaded: %+v", cur.Supervision)
		}
	}
	recovered.restoreSupervisePending(ctx)
	drainQueuedDigest(t, recovered, rf)
	recovered.superviseWatch(ctx, time.Now())
	recovered.sendDigest(ctx)
	text := strings.Join(rf.notices(), "\n")
	for _, tc := range tasks {
		if strings.Count(text, tc.proof) != 1 || !strings.Contains(text, tc.id) {
			t.Fatalf("expected one proof per task after restart: %s", text)
		}
	}
	if recovered.queuedFor("conv1") != 0 {
		t.Fatal("the closeout queue did not drain")
	}
}

func TestMainCloseoutRecoversFromLedgerBeforeOutboxAdmission(t *testing.T) {
	store := todoTestDB(t)
	fx := newAttachedSupervisorFixtureOn(t, store, "check output")
	ctx := t.Context()
	id := fx.todo.ID
	// Simulate a crash after the ledger commit and before the first outbox write.
	if _, _, err := fx.s.updateSupervision(ctx, id, func(v *Supervision) bool {
		v.State = supervision.MainCloseout
		v.Control.Closeout = supervision.NewCloseout(v.Supervisor, v.SpecRev, "", nil)
		r := TaskReview{At: time.Now().UTC(), Verdict: v.State, Reviewer: v.Supervisor, Checks: []ReviewCheck{{Criterion: "check output", Met: true, Evidence: "checked once"}}}
		v.Reviews = append(v.Reviews, r)
		applyReviewChecks(v, r.Checks, r.At, "supervisor:"+r.Reviewer)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	s, f := restartedOn(t, store)
	f.setSessions("box", fx.worker)
	setSettings(t, s, func(v *Settings) { v.Main = "" })
	s.superviseWatch(ctx, time.Now())
	s.sendDigest(ctx)
	if len(f.notices()) != 0 {
		t.Fatal("review leaked to dispatcher while Main was unset")
	}
	setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
	s.sendDigest(ctx)
	if got := f.notices(); len(got) != 1 || !strings.Contains(got[0], "checked once") {
		t.Fatalf("lost ledger intent: %q", got)
	}
	if out := mainAcceptsVerified(t, s, id); !strings.Contains(out, "checked once") {
		t.Fatalf("receipt lacks inherited evidence: %s", out)
	}
}

func TestMainCloseoutDoesNotInheritAfterReworkOrSpecChange(t *testing.T) {
	for _, change := range []string{"work", "scope", "rework"} {
		t.Run(change, func(t *testing.T) {
			fx := newAttachedSupervisorFixtureOn(t, newMemRepoStore(), "first")
			s, id := fx.s, fx.todo.ID
			lead, _ := todoSupervisorAgent(fx.todo)
			leadAccepts(t, s, lead, id)
			if !todoNow(s, id).AwaitingMain() {
				t.Fatal("no review")
			}
			switch change {
			case "work":
				s.supervisedWorking(t.Context(), todoNow(s, id))
			case "scope":
				if _, err := runJSON(t, s, "conv1", "todo_update", map[string]any{"id": id, "notes": "Check a different version."}); err != nil {
					t.Fatal(err)
				}
			case "rework":
				if _, err := runJSON(t, s, "conv1", "task_review", reworkOneGap(id, "Check again")); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := runJSON(t, s, "conv1", "task_review", map[string]any{"todo_id": id, "accept": map[string]any{}}); err == nil || todoNow(s, id).DoneAt != nil {
				t.Fatal("inherited stale review")
			}
		})
	}
}

func TestRunningCheckCannotHoldAnotherWorkersQuestion(t *testing.T) {
	for _, kind := range []string{sigWorkerStopped, sigWorkerInput} {
		t.Run(kind, func(t *testing.T) {
			fx := newAttachedSupervisorFixture(t)
			s, ctx := fx.s, t.Context()
			// Drive the scheduler explicitly with the normal deadlines.
			freezeDigestTimers(ctx, s)
			deadlines := superviseTimings{gather: 15 * time.Second, completion: 3 * time.Second, cooldown: 10 * time.Minute}
			setSuperviseTimingsForTest(s, deadlines)
			windowOver := func() { // send what is pending as if the routine window had passed
				setSuperviseTimingsForTest(s, superviseTimings{gather: time.Nanosecond, completion: time.Nanosecond, cooldown: deadlines.cooldown})
				s.sendDigest(ctx)
				setSuperviseTimingsForTest(s, deadlines)
			}
			setSettings(t, s, func(cfg *Settings) { cfg.SupervisionBatchMinutes = ptr(30) })
			peer := proto.Session{MachineID: "box", SessionID: "peer", Agent: "codex", Cwd: "/work", Status: proto.StatusIdle, State: proto.StateIdle, LastText: "Checked the logs."}
			if err := s.linkTodoAgentWithSource(ctx, fx.todo.ID, "box", peer.SessionID, "Peer", peer.Cwd, peer.Agent, "", "manual", ""); err != nil {
				t.Fatal(err)
			}
			peer.Facets = &proto.SessionFacets{Turn: &proto.TurnState{ID: "peer-turn", StartedAt: time.Now()}}
			fx.worker.Agent = "codex"
			fx.worker.Status, fx.worker.State = proto.StatusWorking, proto.StateWorking
			fx.worker.Facets = &proto.SessionFacets{Turn: &proto.TurnState{ID: "primary-turn", StartedAt: time.Now(), Open: true}}
			fx.syncSessions(peer)
			s.workerTurnSettled(ctx, "box", peer)
			windowOver()
			if len(fx.leaderMessages()) != 1 {
				t.Fatalf("peer wake count = %d", len(fx.leaderMessages()))
			}
			due := fx.parkFor(t, "30m", "Follow up on the active worker")
			if v := todoNow(s, fx.todo.ID).Supervision; v.Parking() != nil || time.Until(due) < 29*time.Minute {
				t.Fatalf("active review parked: %v", v.State)
			}
			want := "Which format?"
			if kind == sigWorkerStopped {
				fx.worker.Status, fx.worker.State = proto.StatusIdle, proto.StateIdle
				fx.worker.LastText = want + "\n- CSV\n- JSON"
				fx.worker.Facets = &proto.SessionFacets{Turn: &proto.TurnState{ID: "primary-turn", StartedAt: fx.worker.Facets.Turn.StartedAt}}
				fx.syncSessions(peer)
				s.taskStageSessions(ctx, DeviceSessions{MachineID: "box", Sessions: []proto.Session{peer, fx.worker}})
			} else {
				ix := askOn("ix_format", want, false, "CSV", "JSON")
				ix.MachineID, ix.SessionID, ix.ToolName = "box", fx.worker.SessionID, "request_user_input"
				s.fleet.mu.Lock()
				s.ixMapLocked()[ix.ID] = &pending{ix: ix, done: make(chan proto.Resolution, 1)}
				s.fleet.mu.Unlock()
				s.announce(ix)
			}
			s.supervise.mu.Lock()
			pending := slices.Collect(maps.Values(s.supervise.Pending))
			s.supervise.mu.Unlock()
			if len(pending) != 1 || !pending[0].urgent() || !anyDecision(pending) || pending[0].Session != fx.worker.SessionID {
				t.Fatalf("expected one priority wake: %+v", pending)
			}
			// A native question goes at once; a turn that ends is routine and waits its window, never the 30m batch.
			most := time.Duration(0)
			if kind == sigWorkerStopped {
				most = deadlines.gather
			}
			if delay, ok := digestWaitWithBatch(time.Now(), pending, s.superviseTimings(), 30*time.Minute); !ok || delay > most {
				t.Fatalf("question wait = %v, ok=%v", delay, ok)
			}
			windowOver()
			got := fx.leaderMessages()
			if len(got) != 2 || !strings.Contains(got[1], want) || !strings.Contains(got[1], "signal="+kind) || !strings.Contains(got[1], fx.worker.SessionID) || !strings.Contains(got[1], "agent_send") {
				t.Fatalf("worker wake: %q", got)
			}
		})
	}
}

func TestRepeatedQuietWorkerStopsNeedProgressToWakeLeader(t *testing.T) {
	fx := newAttachedSupervisorFixture(t)
	freezeDigestTimers(t.Context(), fx.s)
	prompt := proto.Item{ID: "prompt", Role: "user", Kind: proto.KindText, Text: "check"}
	answer := proto.Item{ID: "answer", Role: "assistant", Kind: proto.KindText, Text: "unchanged"}
	stop := func(id string, want int, items ...proto.Item) {
		t.Helper()
		fx.f.setItems(items...)
		fx.worker.Facets.Turn = &proto.TurnState{ID: id, StartedAt: time.Now()}
		fx.syncSessions()
		fx.s.workerStop(t.Context(), todoNow(fx.s, fx.todo.ID), fx.worker, id, answer.Text, false)
		fx.flushDigestNow(t)
		if got := len(fx.leaderMessages()); got != want {
			t.Fatalf("turn %s delivered %d messages, want %d", id, got, want)
		}
	}
	stop("one", 1, prompt, answer)
	stop("two", 1, prompt, answer)
	if _, _, err := fx.s.updateSupervision(t.Context(), fx.todo.ID, func(v *Supervision) bool {
		v.Criteria[0].State = "met"
		return true
	}); err != nil {
		t.Fatal(err)
	}
	stop("three", 2, prompt, answer)
	prompt.ID = "next"
	stop("four", 3, prompt, answer)
	stop("five", 4, prompt, proto.Item{Role: "assistant", Kind: proto.KindToolUse}, answer)
}
