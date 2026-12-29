package assistant

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/autosupervise"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestDirectReviewCompletionBypassesCooldownAndWaitsForMain(t *testing.T) {
	for _, tc := range []struct {
		name    string
		batch   int
		compact bool
	}{
		{name: "working during cooldown"},
		{name: "compaction with optional batching", batch: 30, compact: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			store, err := db.Open(ctx, dbtest.Path(t), db.ManagerSet)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { store.Close() })
			s, f := newQuietServiceOn(t, store)
			stopHolds(t, s)
			setSettings(t, s, func(v *Settings) {
				v.SupervisionBatchMinutes = &tc.batch
			})
			todo := planWithTool(t, s, f, map[string]any{
				"title": "Inspect build health", "prompt": "Check the build and report findings.",
				"machine": "box", "cwd": "/code/app", "supervisor": false,
				"done_when": []string{"Build logs inspected", "Findings recorded"},
			})

			// Drive the real digest at each boundary without a racing background timer.
			setSuperviseTimingsForTest(s, superviseTimings{gather: time.Nanosecond})
			stopped, cancel := context.WithCancel(ctx)
			cancel()
			s.running.Store(&stopped)
			s.supervise.mu.Lock()
			s.supervise.afterFunc = func(time.Duration, func()) {}
			s.supervise.mu.Unlock()

			linked := todo.Agents[0]
			main := proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle}
			worker := proto.Session{MachineID: linked.MachineID, SessionID: linked.SessionID, Agent: "codex", Cwd: linked.Cwd,
				Status: proto.StatusInterrupted, TurnError: "HTTP 409: model unavailable",
				Facets: &proto.SessionFacets{Turn: &proto.TurnState{ID: "faulted-turn", StartedAt: time.Now()}}}
			f.setSessions("box", worker)
			s.workerTurnFault(ctx, todo, worker.MachineID, worker.SessionID, worker.TurnError)
			s.sendDigest(ctx)
			if got := strings.Join(f.noticesTo("conv1"), "\n"); !hasSignal(got, sigWorkerFault) {
				t.Fatalf("fault wake missing from the main conversation: %q", got)
			}
			worker.Status = proto.StatusIdle
			f.setSessions("box", worker)
			if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{
				"session_id": worker.SessionID, "model": "replacement-model",
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{
				"session_id": worker.SessionID, "text": "Continue the same audit.", "wait_seconds": 0,
			}); err != nil {
				t.Fatal(err)
			}
			worker.Status, worker.TurnError = proto.StatusWorking, ""
			worker.Facets = &proto.SessionFacets{Turn: &proto.TurnState{ID: "resumed-turn", StartedAt: time.Now(), Open: true}}
			f.setSessions("box", worker)
			s.taskWorking(ctx, worker.MachineID, worker.SessionID)

			// An unrelated notice starts the spacing window while the recovered worker is running.
			other, err := s.createTodo(ctx, "Another audit", "Inspect a different build", "conv1", "")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.superviseTodo(ctx, other.ID, "conv1", nil, 0); err != nil {
				t.Fatal(err)
			}
			s.signal(superviseSignal{Todo: other.ID, Kind: sigWorkerInput, Report: upReportBlocked, Key: "other-report", Detail: "Waiting on logs."})
			s.sendDigest(ctx)
			before := len(f.noticesTo("conv1"))
			if before != 2 {
				t.Fatalf("expected fault and unrelated notice, got %d notices", before)
			}

			if !tc.compact {
				main.Status = proto.StatusWorking
			}
			f.setSessions("server", main)
			if tc.compact {
				f.mu.Lock()
				f.failAssistant = &rpc.Error{Code: "compacting", Message: "compaction in progress"}
				f.mu.Unlock()
			}
			args := mustMarshalJSON(t, map[string]any{
				"kind": "done", "text": "Finished inspecting the build logs.",
				"criteria": []map[string]any{
					{"number": 1, "state": "met", "evidence": "Log inspected."},
					{"number": 2, "state": "met", "evidence": "Findings recorded."},
				},
			})
			if res := s.agentTool(ctx, worker.MachineID, worker.SessionID, "report_to_supervisor", args); res.IsError {
				t.Fatalf("report done: %s", resultText(res))
			}
			worker.Status, worker.LastText = proto.StatusIdle, "Build logs checked."
			worker.Facets = &proto.SessionFacets{Turn: &proto.TurnState{ID: "resumed-turn", StartedAt: worker.Facets.Turn.StartedAt}}
			f.setSessions("box", worker)
			s.reviewStoppedWorkers(ctx, todoNow(s, todo.ID))
			cur := todoNow(s, todo.ID)
			if phase := cur.Supervision.ControlPhaseFor(cur); phase != supervision.ReadyForReview {
				t.Fatalf("after the reported turn settled, phase = %s", phase)
			}
			s.workerTurnSettled(ctx, worker.MachineID, worker)
			s.sendDigest(ctx)
			q := queuedRelays(s, "conv1")
			if len(q) != 1 || !hasSignal(q[0].Text, sigWorkerStopped) || !strings.Contains(q[0].Text, todo.ID) {
				t.Fatalf("completion did not enter the durable relay during cooldown: %d queued", len(q))
			}
			if got := len(f.noticesTo("conv1")); got != before {
				t.Fatalf("main received a completion before it was ready: %d notices", got)
			}

			f.mu.Lock()
			f.failAssistant = nil
			f.mu.Unlock()
			main.Status = proto.StatusIdle
			f.setSessions("server", main)
			s.drainRelays("server", []proto.Session{main})
			waitFor(t, "completion delivered at the first idle boundary", func() bool {
				return s.queuedFor("conv1") == 0 && len(f.noticesTo("conv1")) == before+1
			})
			s.workerTurnSettled(ctx, worker.MachineID, worker)
			s.sendDigest(ctx)
			if got := strings.Count(strings.Join(f.noticesTo("conv1"), "\n"), "signal=worker_stopped"); got != 1 {
				t.Fatalf("completion delivered %d times", got)
			}
		})
	}
}

func TestNoSupervisorWorkerWakeupSurvivesBlockedMainAndBusyResume(t *testing.T) {
	for _, agent := range []string{"agy", "codex", "claude"} {
		t.Run(agent, func(t *testing.T) {
			ctx := t.Context()
			store, err := db.Open(ctx, filepath.Join(t.TempDir(), "manager.sqlite"), db.ManagerSet)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()

			s, f := newQuietServiceOn(t, store)
			f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})

			todo := planWithTool(t, s, f, map[string]any{
				"title":      "Check health " + agent,
				"prompt":     "Verify build health and report back.",
				"machine":    "box",
				"cwd":        "/code/app",
				"supervisor": false,
				"done_when":  []string{"Build passes"},
			})
			if todo.Supervision == nil || todo.Supervision.AutoSupervisor {
				t.Fatalf("expected auto_supervisor=false, got %+v", todo.Supervision)
			}
			worker := todo.Agents[0]

			// Main asks a blocking native question and transitions to StatusBlocked.
			now := time.Now().UTC()
			mainQ := proto.Interaction{
				ID:                "ix_main_blocked_" + agent,
				MachineID:         "server",
				SessionID:         "conv1",
				Kind:              proto.IxQuestion,
				AssistantQuestion: proto.QuestionWaiting,
				CreatedAt:         now,
				ExpiresAt:         now.Add(time.Hour),
				Questions:         []proto.Question{{Question: "Proceed with cleanup?", Options: []proto.QuestionOption{{Label: "Yes"}, {Label: "No"}}}},
			}
			s.fleet.mu.Lock()
			s.fleet.interactions = map[string]*pending{mainQ.ID: {ix: mainQ, done: make(chan proto.Resolution, 1)}}
			s.fleet.mu.Unlock()
			blockedMain := proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusBlocked}
			f.setSessions("server", blockedMain)
			if !s.blockingInteraction("server", "conv1") || !s.relayBusy("server", blockedMain) {
				t.Fatal("blocked main with waiting native question must be treated as relay-busy")
			}

			// Worker (agy/codex/claude) reports done with all criteria met and goes idle.
			f.setSessions(worker.MachineID, proto.Session{
				SessionID: worker.SessionID, MachineID: worker.MachineID, Agent: agent, Cwd: "/code/app",
				Status: proto.StatusIdle, UpdatedAt: time.Now().UTC(),
			})
			doneArgs, _ := json.Marshal(map[string]any{
				"kind":     "done",
				"text":     "All checks passed.",
				"evidence": []string{"check ok"},
				"criteria": []map[string]any{{"number": 1, "state": "met", "evidence": "build green"}},
			})
			if res := s.agentTool(ctx, worker.MachineID, worker.SessionID, "report_to_supervisor", doneArgs); res.IsError {
				t.Fatalf("report done: %+v", res)
			}
			// The idle worker's report raises the real stop. Only mark its review ready.
			s.reviewStoppedWorkers(ctx, todoNow(s, todo.ID))
			s.sendDigest(ctx)

			// While Main is blocked on its native question, the supervision wakeup must stay queued and never drop.
			waitFor(t, "supervision wakeup queued while main blocked", func() bool {
				return s.queuedFor("conv1") == 1
			})
			if got := f.noticesTo("conv1"); len(got) != 0 {
				t.Fatalf("sent wakeup directly while main was blocked: %q", got)
			}

			// Owner answers the question and Main immediately resumes working.
			workingMain := proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusWorking}
			f.setSessions("server", workingMain)
			s.finishInteraction(mainQ.ID)
			s.drainRelays("server", []proto.Session{workingMain})
			if s.queuedFor("conv1") != 1 || len(f.noticesTo("conv1")) != 0 {
				t.Fatalf("wakeup drained while main was working: queued=%d sent=%q", s.queuedFor("conv1"), f.noticesTo("conv1"))
			}

			// Main finishes its turn and turns idle: supervision wakeup must now be delivered reliably.
			idleMain := proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle}
			f.setSessions("server", idleMain)
			s.drainRelays("server", []proto.Session{idleMain})
			waitFor(t, "worker_stopped supervision wakeup delivered to main", func() bool {
				joined := strings.Join(f.noticesTo("conv1"), "\n")
				return s.queuedFor("conv1") == 0 && strings.Contains(joined, todo.ID) && strings.Contains(joined, "worker_stopped")
			})
			if _, hasSup := supervisorAgentOf(s, todo.ID); hasSup {
				t.Fatal("supervisor agent unexpectedly attached for supervisor:false task")
			}
		})
	}
}

func TestSupervisionDirectSendInteractionPendingQueuesAndDrains(t *testing.T) {
	ctx := t.Context()
	store, err := db.Open(ctx, filepath.Join(t.TempDir(), "manager.sqlite"), db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	s, f := newQuietServiceOn(t, store)
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})

	todo := planWithTool(t, s, f, map[string]any{
		"title":      "Inspect race",
		"prompt":     "Run verification and report done.",
		"machine":    "box",
		"cwd":        "/code/app",
		"supervisor": false,
		"done_when":  []string{"Verification completes"},
	})
	worker := todo.Agents[0]

	// Drive the digest synchronously: queue admission precedes registration of the retry timer.
	freezeDigestTimers(ctx, s)

	// Simulate the race where Main looks idle to assistant, but devices/node returns CodeInteractionPending.
	var block atomic.Bool
	block.Store(true)
	f.mu.Lock()
	f.onAssistantSend = func(f *fakeHub, p map[string]any) {
		f.failAssistant = nil
		if p["session_id"] == "conv1" && block.Load() {
			f.failAssistant = &rpc.Error{Code: proto.CodeInteractionPending, Message: "interaction pending", Data: json.RawMessage(`{"delivered":"none"}`)}
		}
	}
	f.mu.Unlock()

	if got := relayFailureOf(&rpc.Error{Code: proto.CodeInteractionPending}); got != relayFailedBusy {
		t.Fatalf("relayFailureOf(CodeInteractionPending) = %v, want relayFailedBusy", got)
	}

	doneArgs, _ := json.Marshal(map[string]any{"kind": "done", "text": "Finished verification.", "evidence": []string{"ok"}})
	if res := s.agentTool(ctx, worker.MachineID, worker.SessionID, "report_to_supervisor", doneArgs); res.IsError {
		t.Fatalf("report done: %+v", res)
	}
	reviewWaits(t, s, todo.ID)
	s.sendDigest(ctx)

	if got := s.queuedFor("conv1"); got != 1 {
		t.Fatalf("queued %d digests after CodeInteractionPending, want 1", got)
	}
	if len(f.noticesTo("conv1")) != 0 {
		t.Fatalf("unexpected delivery while interaction_pending: %q", f.noticesTo("conv1"))
	}

	// Once the interaction clears, a due retry delivers the digest without a fresh sessions.changed event.
	if !expireRelayRetry(s, "conv1") {
		t.Fatal("interaction refusal did not schedule a retry")
	}
	block.Store(false)
	s.drainHeldRelays(ctx, time.Now())
	waitFor(t, "queued supervision digest delivered after interaction clears", func() bool {
		joined := strings.Join(f.noticesTo("conv1"), "\n")
		return s.queuedFor("conv1") == 0 && strings.Contains(joined, todo.ID) && strings.Contains(joined, "worker_stopped")
	})
}

func TestAskedWithoutWaitingCardDoesNotBlockSupervisionWakeup(t *testing.T) {
	ctx := t.Context()
	store, err := db.Open(ctx, filepath.Join(t.TempDir(), "manager.sqlite"), db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	s, f := newQuietServiceOn(t, store)
	idleMain := proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle}
	f.setSessions("server", idleMain)

	// An ask_later / released question card stays in fleet.interactions with AskedWithoutWaiting() == true.
	now := time.Now().UTC()
	detached := proto.Interaction{
		ID:                "ix_detached_q",
		MachineID:         "server",
		SessionID:         "conv1",
		Kind:              proto.IxQuestion,
		AssistantQuestion: proto.QuestionWaiting,
		CreatedAt:         now,
		ExpiresAt:         now.Add(time.Hour),
		Questions:         []proto.Question{{Question: "Ship tomorrow?", Options: []proto.QuestionOption{{Label: "Yes"}}}},
	}.WithoutWaiting()
	s.fleet.mu.Lock()
	s.fleet.interactions = map[string]*pending{detached.ID: {ix: detached, done: make(chan proto.Resolution, 1)}}
	s.fleet.mu.Unlock()

	if s.blockingInteraction("server", "conv1") || s.relayBusy("server", idleMain) {
		t.Fatal("detached AskedWithoutWaiting card must not block relays on an idle main conversation")
	}

	todo := planWithTool(t, s, f, map[string]any{
		"title":      "Detached card",
		"prompt":     "Run check.",
		"machine":    "box",
		"cwd":        "/code/app",
		"supervisor": false,
		"done_when":  []string{"Check done"},
	})
	worker := todo.Agents[0]
	doneArgs, _ := json.Marshal(map[string]any{"kind": "done", "text": "Done.", "evidence": []string{"ok"}})
	if res := s.agentTool(ctx, worker.MachineID, worker.SessionID, "report_to_supervisor", doneArgs); res.IsError {
		t.Fatalf("report done: %+v", res)
	}
	reviewWaits(t, s, todo.ID)
	s.sendDigest(ctx)
	waitFor(t, "supervision wakeup delivered despite detached ask_later card", func() bool {
		joined := strings.Join(f.noticesTo("conv1"), "\n")
		return strings.Contains(joined, todo.ID) && strings.Contains(joined, "worker_stopped")
	})
}

func TestInteractionFinishedWakesQueuedSupervisionOnIdleMain(t *testing.T) {
	ctx := t.Context()
	store, err := db.Open(ctx, filepath.Join(t.TempDir(), "manager.sqlite"), db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	s, f := newQuietServiceOn(t, store)
	idleMain := proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle}
	f.setSessions("server", idleMain)

	todo := planWithTool(t, s, f, map[string]any{
		"title":      "Wake idle main",
		"prompt":     "Run check.",
		"machine":    "box",
		"cwd":        "/code/app",
		"supervisor": false,
		"done_when":  []string{"Check done"},
	})
	worker := todo.Agents[0]

	// Main is StatusIdle on the node, but has an open manager-owned blocking interaction card.
	now := time.Now().UTC()
	card := proto.Interaction{
		ID:        "ix_mgr_block",
		MachineID: "server",
		SessionID: "conv1",
		Kind:      proto.IxPermission,
		ToolName:  "example_tool",
		CreatedAt: now,
		ExpiresAt: now.Add(time.Hour),
	}
	s.fleet.mu.Lock()
	s.fleet.interactions = map[string]*pending{card.ID: {ix: card, done: make(chan proto.Resolution, 1)}}
	s.fleet.mu.Unlock()

	doneArgs, _ := json.Marshal(map[string]any{"kind": "done", "text": "Done.", "evidence": []string{"ok"}})
	if res := s.agentTool(ctx, worker.MachineID, worker.SessionID, "report_to_supervisor", doneArgs); res.IsError {
		t.Fatalf("report done: %+v", res)
	}
	reviewWaits(t, s, todo.ID)
	s.sendDigest(ctx)
	waitFor(t, "queued while card open", func() bool { return s.queuedFor("conv1") == 1 })
	if len(f.noticesTo("conv1")) != 0 {
		t.Fatalf("unexpected delivery while card open: %q", f.noticesTo("conv1"))
	}

	// Closing the interaction triggers drain even without a new sessions.changed event.
	s.finishInteraction(card.ID)
	waitFor(t, "supervision wakeup delivered when interaction finishes", func() bool {
		joined := strings.Join(f.noticesTo("conv1"), "\n")
		return s.queuedFor("conv1") == 0 && strings.Contains(joined, todo.ID) && strings.Contains(joined, "worker_stopped")
	})
}

func TestDirectWorkerResumesFromWaitAndWakesMain(t *testing.T) {
	for _, tc := range []struct {
		outcome, source string
		interrupt       bool
	}{
		{outcome: "done and turn stopped", interrupt: true},
		{outcome: "early done"},
		{outcome: "turn stopped"},
		{outcome: "question", source: autosupervise.Explicit},
	} {
		t.Run(tc.outcome, func(t *testing.T) {
			ctx := t.Context()
			s, f := newQuietService(t)
			stopHolds(t, s)
			holdDigests(s)
			// A turn that ends waits only the routine window, never the 60-minute batch: make the window pass at once.
			s.superviseTimes.gather = time.Nanosecond
			batch := 60
			setSettings(t, s, func(v *Settings) {
				v.SupervisionBatchMinutes = &batch
			})
			plan := map[string]any{
				"title": "Audit the build", "prompt": "Check and report build integrity.",
				"machine": "box", "cwd": "/code/app", "done_when": []string{"Build checked"},
			}
			todo := planWithTool(t, s, f, plan)
			if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
				v.SupervisorSource = tc.source
				return true
			}); err != nil {
				t.Fatal(err)
			}
			stopped, cancel := context.WithCancel(ctx)
			cancel()
			s.running.Store(&stopped)
			linked := todo.Agents[0]
			worker := proto.Session{MachineID: linked.MachineID, SessionID: linked.SessionID, Agent: "codex",
				Status: proto.StatusIdle, Cwd: linked.Cwd}
			f.setSessions(worker.MachineID, worker)
			f.setSessions("server", proto.Session{MachineID: "server", SessionID: "conv1", Assistant: true, Status: proto.StatusIdle})
			if _, err := runJSON(t, s, "conv1", "task_review", map[string]any{
				"todo_id": todo.ID, "wait": map[string]any{"on": "user", "in": "24h"},
			}); err != nil {
				t.Fatal(err)
			}
			parked := todoNow(s, todo.ID)
			if v := parked.Supervision; v.ControlPhaseFor(parked) != supervision.WaitingExternal || v.NextCheckAt == nil ||
				time.Until(*v.NextCheckAt) < 23*time.Hour {
				t.Fatalf("expected a 24-hour external wait, got %+v", v)
			}

			if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{
				"session_id": worker.SessionID, "interrupt": tc.interrupt, "text": "Review the new build instead.", "wait_seconds": 0,
			}); err != nil {
				t.Fatal(err)
			}
			current := todoNow(s, todo.ID)
			if v := current.Supervision; v.ControlPhaseFor(current) != supervision.Running || v.Parking() != nil ||
				v.NextCheckAt != nil || v.CheckNote != "" || v.Reviews[len(v.Reviews)-1].ParkEndedAt.IsZero() {
				t.Fatalf("resumed worker retained its wait or deadline: %+v", v)
			}
			worker.Status, worker.State = proto.StatusWorking, proto.StateWorking
			worker.Facets = &proto.SessionFacets{Turn: &proto.TurnState{ID: "resumed-turn", StartedAt: time.Now(), Open: true}}
			f.setSessions(worker.MachineID, worker)
			s.taskWorking(ctx, worker.MachineID, worker.SessionID)

			// Use the real outbox and digest. Capture the done-report timer without real waiting.
			var delay time.Duration
			var reportWake func()
			s.supervise.mu.Lock()
			s.supervise.afterFunc = func(d time.Duration, fn func()) { delay, reportWake = d, fn }
			s.supervise.mu.Unlock()
			s.toldRecipient("conv1", time.Now())
			before := len(f.noticesTo("conv1"))
			stop := func() {
				worker.Status, worker.State = proto.StatusIdle, proto.StateIdle
				worker.LastText = "Checked the replacement build."
				worker.Facets = &proto.SessionFacets{Turn: &proto.TurnState{ID: "resumed-turn", StartedAt: worker.Facets.Turn.StartedAt}}
				f.setSessions(worker.MachineID, worker)
				s.workerTurnSettled(ctx, worker.MachineID, worker)
			}
			want := sigWorkerStopped
			switch tc.outcome {
			case "turn stopped":
				if _, err := runJSON(t, s, "conv1", "task_review", map[string]any{
					"todo_id": todo.ID, "wait": map[string]any{"in": "1h"},
				}); err != nil {
					t.Fatal(err)
				}
				if running := todoNow(s, todo.ID); running.Supervision.NextCheckAt == nil || running.Supervision.Parking() != nil {
					t.Fatal("expected a new check on a running worker")
				}
				stop()
			case "done and turn stopped", "early done":
				raw := mustMarshalJSON(t, map[string]any{
					"kind": "done", "text": "Compared the new build to its signed manifest.",
					"criteria": []map[string]any{{"number": 1, "state": "met", "evidence": "Build verified."}},
				})
				if res := s.agentTool(ctx, worker.MachineID, worker.SessionID, "report_to_supervisor", raw); res.IsError {
					t.Fatal(resultText(res))
				}
				if reportWake == nil || delay != time.Minute {
					t.Fatalf("done report fallback = %v, want one minute", delay)
				}
				s.sendDigest(ctx)
				if len(f.noticesTo("conv1")) != before {
					t.Fatal("done report woke Main before the worker settled or the fallback was due")
				}
				if tc.outcome == "done and turn stopped" {
					stop()
					s.sendDigest(ctx)
					notices := f.noticesTo("conv1")
					if len(notices) != before+1 {
						t.Fatalf("worker stop did not wake Main exactly once: %q", notices)
					}
				}
				reportWake()
			case "question":
				want = sigWorkerInput
				raw := mustMarshalJSON(t, map[string]any{"kind": "question", "text": "Which build should I check?"})
				if res := s.agentTool(ctx, worker.MachineID, worker.SessionID, "report_to_supervisor", raw); res.IsError {
					t.Fatal(resultText(res))
				}
			}
			s.sendDigest(ctx)
			notices := f.noticesTo("conv1")
			if len(notices) != before+1 || !hasSignal(notices[before], want) || !strings.Contains(notices[before], todo.ID) {
				t.Fatalf("Main was not woken after the routine window with %s: %q", want, notices)
			}
			if reportWake != nil {
				for _, want := range []string{"Compared the new build to its signed manifest.", "Build verified."} {
					if !strings.Contains(notices[before], want) {
						t.Fatalf("completion wake did not carry %q: %s", want, notices[before])
					}
				}
			}
			if _, attached := supervisorAgentOf(s, todo.ID); attached {
				t.Fatal("a Supervisor Agent was attached to a task that opted out")
			}
		})
	}
}

func TestAConfirmedFollowUpCannotEndANewerPark(t *testing.T) {
	s, f := newQuietService(t)
	holdDigests(s)
	ctx := t.Context()
	todo := planWithTool(t, s, f, map[string]any{
		"title": "Check the build", "prompt": "Check the build.", "machine": "box", "cwd": "/code/app", "supervisor": false,
	})
	worker := todo.Agents[0]
	park := func(note string) time.Time {
		if _, err := runJSON(t, s, "conv1", "task_review", map[string]any{
			"todo_id": todo.ID, "wait": map[string]any{"on": "user", "in": "24h", "note": note},
		}); err != nil {
			t.Fatal(err)
		}
		return todoNow(s, todo.ID).Supervision.Parking().At
	}
	first := park("Wait for the first decision")
	send, err := s.noteAgentSend(ctx, "conv1", worker.MachineID, worker.SessionID, "", "Check the new build.")
	if err != nil {
		t.Fatal(err)
	}
	send.sent(ctx, rpc.NotSent(rpc.ErrClosed))
	send.sent(ctx, rpc.ErrClosed)
	send.sent(ctx, nil, agentSendReply{InteractionHeld: true})
	for _, state := range []string{proto.InputHeld, proto.InputUnconfirmed, proto.InputExpired} {
		send.sent(ctx, nil, agentSendReply{Input: proto.InputReceipt{State: state}})
	}
	if p := todoNow(s, todo.ID).Supervision.Parking(); p == nil || !p.At.Equal(first) {
		t.Fatalf("unconfirmed or held send consumed a wait: %+v", p)
	}
	newer := park("Wait for the new decision")
	send.sent(ctx, nil)
	now := todoNow(s, todo.ID)
	if p := now.Supervision.Parking(); p == nil || !p.At.Equal(newer) || now.Supervision.NextCheckAt == nil {
		t.Fatalf("confirmed older send consumed a newer wait: %+v", now.Supervision)
	}
}
