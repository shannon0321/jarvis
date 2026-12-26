package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func freezeDigestTimers(ctx context.Context, s *Service) {
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	s.running.Store(&stopped)
	setSuperviseTimingsForTest(s, superviseTimings{gather: time.Nanosecond, every: time.Nanosecond, urgent: time.Nanosecond})
}

func TestP21CheckDueHealthyWorkingSilentlyDefersAndSuppressesColdCacheWake(t *testing.T) {
	ctx := t.Context()
	store := todoTestDB(t)
	s, f := newQuietServiceOn(t, store)
	f.setSessions("server", proto.Session{
		SessionID: "conv1",
		MachineID: "server",
		Assistant: true,
		Status:    proto.StatusIdle,
		UpdatedAt: time.Now().UTC().Add(-6 * time.Hour), // cold-cache idle Main conversation
	})

	todo := planWithTool(t, s, f, map[string]any{
		"title":     "Build suite",
		"prompt":    "Run integration build and verify tests.",
		"machine":   "box",
		"cwd":       "/code/app",
		"done_when": []string{"Build succeeds", "Integration tests pass"},
	})
	freezeDigestTimers(ctx, s)

	workerRow := todo.Agents[0]
	base := time.Now().UTC().Add(-20 * time.Minute)
	due := time.Now().UTC().Add(-2 * time.Second)

	// Arm a running check (its worker is at work, so a wait never parks it) with an explicit baseline Rev=10.
	if _, _, err := s.updateSupervisionAt(ctx, todo.ID, base, func(v *Supervision) bool {
		v.ExpectMinutes = 40
		v.NextCheckAt = &due
		v.Control.ResetLiveness([]proto.Session{{
			MachineID: workerRow.MachineID,
			SessionID: workerRow.SessionID,
			Rev:       10,
			UpdatedAt: base,
		}}, base)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	s.tasks.mu.Lock()
	s.tasks.working[todo.ID] = base
	s.tasks.mu.Unlock()

	now := time.Now().UTC()
	// Worker is actively working, transcript seq (Rev) advanced from 10 -> 16, heartbeat fresh.
	f.setSessions(workerRow.MachineID, proto.Session{
		MachineID:    workerRow.MachineID,
		SessionID:    workerRow.SessionID,
		Agent:        "codex",
		Cwd:          workerRow.Cwd,
		Status:       proto.StatusWorking,
		State:        proto.StateWorking,
		Rev:          16,
		OutputTokens: 420,
		UpdatedAt:    now.Add(-30 * time.Second),
	})

	// 1. superviseWatch detects healthy working worker -> silently defers NextCheckAt (one step on), 0 LLM wakes.
	s.superviseWatch(ctx, now)
	s.sendDigest(ctx)

	cur := todoNow(s, todo.ID)
	if cur.Supervision == nil || cur.Supervision.NextCheckAt == nil || !cur.Supervision.NextCheckAt.After(now) {
		t.Fatalf("NextCheckAt was not silently deferred: %+v", cur.Supervision)
	}
	if step := 20 * time.Minute; cur.Supervision.Parking() != nil || cur.Supervision.NextCheckAt.After(now.Add(step)) {
		t.Fatalf("deferred to %v (parking %+v), want a running check at most %s ahead", cur.Supervision.NextCheckAt, cur.Supervision.Parking(), step)
	}
	if cur.Supervision.Control.Liveness == nil || cur.Supervision.Control.Liveness.DeferCount != 1 {
		t.Fatalf("Liveness = %+v, want DeferCount=1", cur.Supervision.Control.Liveness)
	}
	if got := cur.Supervision.Control.Liveness.Samples[workerRow.MachineID+"/"+workerRow.SessionID].Seq; got != 16 {
		t.Fatalf("persisted watermark Seq = %d, want 16", got)
	}
	if len(f.noticesTo("conv1")) != 0 || f.agentCount() != 1 {
		t.Fatalf("healthy check_due woke LLM or launched supervisor: notices=%q agents=%d", f.noticesTo("conv1"), f.agentCount())
	}

	// Verify Liveness watermark persisted to SQLite control_epoch JSON.
	rows, err := store.ListTodoSupervision(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatalf("ListTodoSupervision = %+v, %v", rows, err)
	}
	var persisted supervision.Control
	if err := json.Unmarshal(rows[0].Control, &persisted); err != nil {
		t.Fatalf("unmarshal control: %v", err)
	}
	if persisted.Liveness == nil || persisted.Liveness.DeferCount != 1 || persisted.Liveness.Samples[workerRow.MachineID+"/"+workerRow.SessionID].Seq != 16 {
		t.Fatalf("SQLite persisted Liveness = %+v, want DeferCount=1 Seq=16", persisted.Liveness)
	}

	// 2. Queued/restored check_due hitting sendDigest while worker is still progressing -> suppressed before auto-supervisor or Main wake.
	due2 := now.Add(-time.Second)
	if _, _, err := s.updateSupervisionAt(ctx, todo.ID, now, func(v *Supervision) bool {
		v.NextCheckAt = &due2
		if p := v.Parking(); p != nil {
			p.Until = due2
		}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	cur = todoNow(s, todo.ID)
	f.setSessions(workerRow.MachineID, proto.Session{
		MachineID:    workerRow.MachineID,
		SessionID:    workerRow.SessionID,
		Agent:        "codex",
		Cwd:          workerRow.Cwd,
		Status:       proto.StatusWorking,
		State:        proto.StateWorking,
		Rev:          22,
		OutputTokens: 780,
		UpdatedAt:    now.Add(-5 * time.Second),
	})
	queuedSig := superviseSignal{
		Todo:  todo.ID,
		Kind:  sigCheckDue,
		Key:   supervisionCheckKey(cur.Supervision, cur),
		At:    now,
		Epoch: cur.Supervision.Epoch(cur),
	}
	s.signal(queuedSig)
	s.sendDigest(ctx)

	cur = todoNow(s, todo.ID)
	if cur.Supervision.Control.Liveness == nil || cur.Supervision.Control.Liveness.DeferCount != 2 {
		t.Fatalf("queued check_due was not deferred in sendDigest: %+v", cur.Supervision.Control.Liveness)
	}
	if len(f.noticesTo("conv1")) != 0 || f.agentCount() != 1 {
		t.Fatalf("queued healthy check_due woke cold-cache Main or started supervisor: notices=%q agents=%d", f.noticesTo("conv1"), f.agentCount())
	}

	// 3. Reusing the todo via supervisePlanTask clears historical Control.Liveness.
	if err := s.supervisePlanTask(ctx, todo.ID, "conv1", &PlanTask{
		Title: todo.Title,

		DoneWhen: []string{"Second round passes"},
	}, nil); err != nil {
		t.Fatalf("supervisePlanTask reuse: %v", err)
	}
	reused := todoNow(s, todo.ID)
	if reused.Supervision == nil || reused.Supervision.Control.Liveness != nil {
		t.Fatalf("supervisePlanTask did not reset Control.Liveness on reuse: %+v", reused.Supervision)
	}
}

func TestP21CheckDueAnomaliesWakeSupervisorImmediatelyWithZeroDelay(t *testing.T) {
	cases := []struct {
		name      string
		setup     func(ctx context.Context, s *Service, f *fakeHub, todo Todo, worker TodoAgent, base, now time.Time)
		wantKinds []string
	}{
		{
			name: "seq stalled wakes immediately",
			setup: func(ctx context.Context, s *Service, f *fakeHub, todo Todo, worker TodoAgent, base, now time.Time) {
				f.setSessions(worker.MachineID, proto.Session{
					MachineID:    worker.MachineID,
					SessionID:    worker.SessionID,
					Agent:        "codex",
					Cwd:          worker.Cwd,
					Status:       proto.StatusWorking,
					State:        proto.StateWorking,
					Rev:          10, // unchanged from baseline 10
					OutputTokens: 100,
					UpdatedAt:    now.Add(-10 * time.Second),
				})
			},
			wantKinds: []string{sigCheckDue},
		},
		{
			name: "stale heartbeat wakes immediately",
			setup: func(ctx context.Context, s *Service, f *fakeHub, todo Todo, worker TodoAgent, base, now time.Time) {
				f.setSessions(worker.MachineID, proto.Session{
					MachineID:    worker.MachineID,
					SessionID:    worker.SessionID,
					Agent:        "codex",
					Cwd:          worker.Cwd,
					Status:       proto.StatusWorking,
					State:        proto.StateWorking,
					Rev:          18,
					OutputTokens: 300,
					UpdatedAt:    now.Add(-(supervision.LivenessStaleAfter + time.Minute)),
				})
			},
			wantKinds: []string{sigCheckDue},
		},
		{
			name: "silent turn wakes immediately",
			setup: func(ctx context.Context, s *Service, f *fakeHub, todo Todo, worker TodoAgent, base, now time.Time) {
				f.setSessions(worker.MachineID, proto.Session{
					MachineID:     worker.MachineID,
					SessionID:     worker.SessionID,
					Agent:         "codex",
					Cwd:           worker.Cwd,
					Status:        proto.StatusWorking,
					State:         proto.StateUnread,
					Rev:           18,
					UpdatedAt:     now.Add(-10 * time.Second),
					TurnError:     "turn exited silently",
					TurnErrorKind: proto.TurnErrorNoOutput,
				})
			},
			wantKinds: []string{sigCheckDue},
		},
		{
			name: "upstream stall wakes immediately",
			setup: func(ctx context.Context, s *Service, f *fakeHub, todo Todo, worker TodoAgent, base, now time.Time) {
				f.setSessions(worker.MachineID, proto.Session{
					MachineID:     worker.MachineID,
					SessionID:     worker.SessionID,
					Agent:         "codex",
					Cwd:           worker.Cwd,
					Status:        proto.StatusWorking,
					State:         proto.StateIdle,
					Rev:           18,
					UpdatedAt:     now.Add(-10 * time.Second),
					TurnError:     "upstream unavailable",
					TurnErrorCode: proto.TurnErrorUpstreamUnavailable,
				})
			},
			wantKinds: []string{sigCheckDue},
		},
		{
			name: "silent for the cap wakes even with growing seq",
			setup: func(ctx context.Context, s *Service, f *fakeHub, todo Todo, worker TodoAgent, base, now time.Time) {
				_, _, _ = s.updateSupervisionAt(ctx, todo.ID, base, func(v *Supervision) bool {
					v.Control.Liveness.DeferCount, v.Control.Liveness.FirstDefer = 5, now.Add(-supervision.SilentDeferCap)
					return true
				})
				f.setSessions(worker.MachineID, proto.Session{
					MachineID:    worker.MachineID,
					SessionID:    worker.SessionID,
					Agent:        "codex",
					Cwd:          worker.Cwd,
					Status:       proto.StatusWorking,
					State:        proto.StateWorking,
					Rev:          25,
					OutputTokens: 900,
					UpdatedAt:    now.Add(-10 * time.Second),
				})
			},
			wantKinds: []string{sigCheckDue},
		},
		{
			name: "pending worker_fault prevents deferral and wakes immediately",
			setup: func(ctx context.Context, s *Service, f *fakeHub, todo Todo, worker TodoAgent, base, now time.Time) {
				f.setSessions(worker.MachineID, proto.Session{
					MachineID:    worker.MachineID,
					SessionID:    worker.SessionID,
					Agent:        "codex",
					Cwd:          worker.Cwd,
					Status:       proto.StatusWorking,
					State:        proto.StateWorking,
					Rev:          25,
					OutputTokens: 900,
					UpdatedAt:    now.Add(-10 * time.Second),
				})
				s.signal(superviseSignal{
					Todo:      todo.ID,
					Kind:      sigWorkerFault,
					FaultKind: "start_failed",
					Session:   worker.SessionID,
					Machine:   worker.MachineID,
					Key:       "fault-1",
					Detail:    "worker auxiliary start failed",
					At:        now,
					Epoch:     todoNow(s, todo.ID).Supervision.Epoch(todoNow(s, todo.ID)),
				})
			},
			wantKinds: []string{sigCheckDue, sigWorkerFault},
		},
		{
			name: "pending worker_input prevents deferral and wakes immediately",
			setup: func(ctx context.Context, s *Service, f *fakeHub, todo Todo, worker TodoAgent, base, now time.Time) {
				f.setSessions(worker.MachineID, proto.Session{
					MachineID:    worker.MachineID,
					SessionID:    worker.SessionID,
					Agent:        "codex",
					Cwd:          worker.Cwd,
					Status:       proto.StatusWorking,
					State:        proto.StateWorking,
					Rev:          25,
					OutputTokens: 900,
					UpdatedAt:    now.Add(-10 * time.Second),
				})
				s.signal(superviseSignal{
					Todo:    todo.ID,
					Kind:    sigWorkerInput,
					Report:  upReportBlocked,
					Session: worker.SessionID,
					Machine: worker.MachineID,
					Key:     "input-1",
					Detail:  "Blocked on missing credential",
					At:      now,
					Epoch:   todoNow(s, todo.ID).Supervision.Epoch(todoNow(s, todo.ID)),
				})
			},
			wantKinds: []string{sigCheckDue, sigWorkerInput},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s, f := newQuietServiceOn(t, todoTestDB(t))
			f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})

			todo := planWithTool(t, s, f, map[string]any{
				"title":     "Anomaly check",
				"prompt":    "Verify anomaly wakes immediately.",
				"machine":   "box",
				"cwd":       "/code/app",
				"done_when": []string{"Verified"},
			})
			freezeDigestTimers(ctx, s)

			worker := todo.Agents[0]
			now := time.Now().UTC()
			base := now.Add(-15 * time.Minute)
			due := now.Add(-2 * time.Second)

			if _, _, err := s.updateSupervisionAt(ctx, todo.ID, base, func(v *Supervision) bool {
				v.ExpectMinutes = 20
				v.NextCheckAt = &due
				v.Control.ResetLiveness([]proto.Session{{
					MachineID:    worker.MachineID,
					SessionID:    worker.SessionID,
					Rev:          10,
					OutputTokens: 100,
					UpdatedAt:    base,
				}}, base)
				return true
			}); err != nil {
				t.Fatal(err)
			}
			s.tasks.mu.Lock()
			s.tasks.working[todo.ID] = base
			s.tasks.mu.Unlock()

			tc.setup(ctx, s, f, todo, worker, base, now)

			s.superviseWatch(ctx, now)
			s.sendDigest(ctx)

			joined := strings.Join(f.noticesTo("conv1"), "\n")
			if joined == "" {
				t.Fatal("expected immediate wake notice in conv1, got none")
			}
			for _, kind := range tc.wantKinds {
				if !hasSignal(joined, kind) {
					t.Fatalf("wake notice missing signal %q:\n%s", kind, joined)
				}
			}
		})
	}
}

func TestATaskWithoutASupervisorReportsDoneToMainWithoutCriteria(t *testing.T) {
	ctx := t.Context()
	s, f := newQuietServiceOn(t, todoTestDB(t))
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})

	todo := planWithTool(t, s, f, map[string]any{
		"title":     "Quick status read",
		"prompt":    "Check service version and report.",
		"machine":   "box",
		"cwd":       "/code/app",
		"done_when": []string{"Version checked", "Commit reported"},
	})
	if list, err := s.listedTodos(ctx, false); err != nil || len(list) != 1 || list[0].SupervisorPending {
		t.Fatalf("a task that asks for none must have SupervisorPending=false, got %+v, err=%v", list, err)
	}

	worker := todo.Agents[0]
	args, _ := json.Marshal(map[string]any{
		"kind":     "done",
		"text":     "Service version is v1.2.3.",
		"evidence": []string{"version=v1.2.3"},
	})
	if res := s.agentTool(ctx, worker.MachineID, worker.SessionID, "report_to_supervisor", args); res.IsError {
		t.Fatalf("its done report should succeed without criteria: %q", resultText(res))
	}

	reviewWaits(t, s, todo.ID)
	waitFor(t, "its stop routes directly to Main", func() bool {
		return strings.Contains(strings.Join(f.noticesTo("conv1"), "\n"), sigWorkerStopped)
	})
	if _, hasSup := supervisorAgentOf(s, todo.ID); hasSup || f.agentCount() != 1 {
		t.Fatalf("it must not launch a supervisor: hasSup=%v starts=%d", hasSup, f.agentCount())
	}
}
