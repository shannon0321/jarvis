package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// A worker's completed turn is still undelivered when its offline leader's resume is not confirmed. A manager restart
// must not consume the persisted turn signal.
func TestOfflineLeaderReviewSurvivesManagerRestart(t *testing.T) {
	checkLeaderReviewDelivery(t, false)
}

func TestOfflineLeaderReviewIsToldAfterConfirmation(t *testing.T) {
	checkLeaderReviewDelivery(t, true)
}

func checkLeaderReviewDelivery(t *testing.T, confirmed bool) {
	t.Helper()
	ctx := context.Background()
	database := todoTestDB(t)
	s, f := newQuietServiceOn(t, database)
	running, stop := context.WithCancel(t.Context())
	defer stop()
	s.running.Store(&running)
	s.superviseTimes.urgent = time.Hour // no second try before the restart
	f.judge = `{"verdict":"done","reason":"PR 已合并"}`
	startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	worker := w.Agents[0].SessionID
	// Initialize the persisted turn ledger before the worker's turn, as the
	// manager's normal supervision sweep does.
	s.superviseWatch(ctx, time.Now())

	f.setSessions("box",
		proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusIdle},
		proto.Session{SessionID: worker, MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusWorking, State: proto.StateWorking, UpdatedAt: time.Now()})
	s.taskWorking(ctx, "box", worker)
	stopLeader(f, worker)
	f.setSessions("box",
		proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusOffline, Capabilities: &proto.SessionCapabilities{Read: true, Terminal: true}, UpdatedAt: time.Now()},
		proto.Session{SessionID: worker, MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusDone, State: proto.StateUnread, LastText: "做完了，PR https://github.com/o/r/pull/7 已合并", UpdatedAt: time.Now()})
	entered, release := make(chan struct{}), make(chan struct{})
	releaseSend := sync.OnceFunc(func() { close(release) })
	defer releaseSend()
	f.mu.Lock()
	f.beforeSend = func() {
		close(entered)
		<-release
	}
	f.mu.Unlock()
	if confirmed {
		failSends(f, nil)
	} else {
		failSends(f, &rpc.Error{Code: "peer_unconfirmed", Message: "not taken", Data: json.RawMessage(`{"delivered":"unknown"}`)})
	}
	s.taskTurnEnded(ctx, "box", worker)
	turnsQuiet(t, s, w.ID)
	pendingStop := func(m *Service) bool {
		for _, g := range storedSupervisePending(t, m) {
			if g.Todo == w.ID && g.Kind == sigWorkerStopped {
				return true
			}
		}
		return false
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("offline leader did not start resuming")
	}
	s.supervise.dedupMu.Lock()
	s.supervise.dedupMu.Unlock()
	if !pendingStop(s) {
		t.Fatal("the in-flight stop is missing from the durable outbox")
	}
	var history map[string]superviseFingerprint
	if _, err := database.Setting(ctx, superviseDedupKey, &history); err != nil {
		t.Fatal(err)
	}
	for key := range history {
		if strings.Contains(key, w.ID) && strings.Contains(key, `"worker_stopped"`) {
			t.Fatalf("the in-flight review was recorded in persistent deduplication: %s", key)
		}
	}
	releaseSend()
	if confirmed {
		waitFor(t, "the confirmed stop's durable acknowledgment", func() bool { return !pendingStop(s) })
		if got := deliveredTo(f, "s1"); len(got) != 1 {
			t.Fatalf("the leader should have received the review once: %q", got)
		}
		return
	}
	waitFor(t, "the first send to the leader", func() bool { return len(sendsTo(f, "box", "s1")) > 0 })
	// Wait for the digest to finish its bookkeeping.
	s.supervise.dedupMu.Lock()
	s.supervise.dedupMu.Unlock()
	if got := deliveredTo(f, "s1"); len(got) != 0 {
		t.Fatalf("setup: the refused leader received a message: %q", got)
	}

	// Stop and join the old digest before another manager opens its outbox.
	stop()
	s.supervise.digestMu.Lock()
	s.supervise.mu.Lock()
	if s.supervise.Timer != nil {
		s.supervise.Timer.Stop()
		s.supervise.Timer = nil
	}
	s.supervise.mu.Unlock()
	s.supervise.digestMu.Unlock()
	if !pendingStop(s) {
		t.Fatal("an unconfirmed delivery acknowledged the worker stop")
	}

	// Restore from SQLite with the worker and supervisor already listed. A
	// partial in-memory fixture can dispatch the pending stop before either exists.
	hub := newFakeHub().withMachine()
	hub.known["conv1"] = true
	hub.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	hub.setSessions("box",
		proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusIdle, UpdatedAt: time.Now()},
		proto.Session{SessionID: worker, MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusDone, State: proto.StateUnread, LastText: "做完了，PR https://github.com/o/r/pull/7 已合并", UpdatedAt: time.Now()})
	restarted := newServiceOn(t, hub, database)
	shortSupervise(t, restarted)
	if err := restarted.ensureTodosLoaded(ctx); err != nil {
		t.Fatal(err)
	}
	restarted.superviseWatch(ctx, time.Now())
	turnsQuiet(t, restarted, w.ID)
	restarted.sendDigest(ctx)
	waitFor(t, "the restarted manager to deliver the undelivered review", func() bool {
		for _, m := range deliveredTo(hub, "s1") {
			if strings.Contains(m, "the worker ended its turn") && strings.Contains(m, w.ID) {
				return true
			}
		}
		return false
	})
}

func newReviewManager(t *testing.T, store Store) (*Service, *fakeHub) {
	f := newFakeHub().withMachine()
	f.ownModels, f.known["conv1"] = true, true
	f.setSessions("server", proto.Session{MachineID: "server", SessionID: "conv1", Assistant: true, Status: proto.StatusIdle})
	f.setSessions("box")
	s := newServiceOn(t, f, store)
	freezeDigestTimers(t.Context(), s)
	setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
	return s, f
}

func parkedWorkerRow(a TodoAgent) proto.Session {
	row := workerRow(a, proto.StatusOffline, time.Now())
	row.Capabilities = &proto.SessionCapabilities{Send: true, StopCause: proto.StopIdle,
		ResumeBy: proto.ResumeActors(proto.StopIdle, true, true)}
	return row
}

func onlySupervisorReadable(f *fakeHub, lead proto.Session) {
	f.answerNode(DeviceSessionGet, func(_ string, raw json.RawMessage) (any, error) {
		var req struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		if req.SessionID != lead.SessionID {
			return nil, context.DeadlineExceeded
		}
		return map[string]any{"session": lead, "ok": true}, nil
	})
}

// A runner transfers a quiet session as offline. The Manager can switch between
// saving a review and publishing its wake, or after that wake entered the outbox.
func TestHandoverResumesTheAssignedSupervisorForOutstandingReview(t *testing.T) {
	for _, phase := range []string{"before outbox", "in outbox", "after restart", "review without report", "resume in flight"} {
		t.Run(phase, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, store := t.Context(), todoTestDB(t)
				s, f := newReviewManager(t, store)
				lead := startTaskLeader(t, s, f).Agents[0]
				part := planWorker(t, s, f, nil)
				id, worker := part.ID, part.Agents[0]
				done := func(publish bool) {
					f.setSessions("box", parkedWorkerRow(lead), workerRow(worker, proto.StatusWorking, time.Now()))
					s.supervise.afterFunc = func(time.Duration, func()) {}
					if res := s.agentTool(ctx, worker.MachineID, worker.SessionID, "report_to_supervisor",
						mustJSON(map[string]string{"kind": "done", "text": "Verified the export"})); res.IsError {
						t.Fatalf("worker report: %+v", res)
					}
					s.reviewStoppedWorkers(ctx, todoNow(s, id))
					if publish {
						s.workerStop(ctx, todoNow(s, id), workerRow(worker, proto.StatusIdle, time.Now()), "", "Finished", false)
					}
				}
				switch phase {
				case "before outbox", "in outbox":
					done(phase == "in outbox")
				case "review without report", "resume in flight":
					s.reviewStoppedWorkers(ctx, todoNow(s, id))
				}
				synctest.Wait()
				s, f = newReviewManager(t, store)
				reloadTodos(t, s)
				if phase == "after restart" {
					done(true)
				}
				f.setSessions("box", parkedWorkerRow(lead), parkedWorkerRow(worker))
				if phase == "resume in flight" {
					row := workerRow(worker, proto.StatusIdle, time.Now())
					row.Facets = &proto.SessionFacets{Turn: &proto.TurnState{ID: "export", StartedAt: time.Now()}}
					f.setSessions("box", parkedWorkerRow(lead), row)
					s.workerStop(ctx, todoNow(s, id), row, "", "Finished", false)
					release := make(chan struct{})
					f.mu.Lock()
					f.beforeSend = func() { <-release }
					f.mu.Unlock()
					<-time.After(time.Millisecond)
					s.sendDigest(ctx)
					synctest.Wait()
					first := storedSupervisePending(t, s)
					s.superviseWatch(ctx, time.Now())
					synctest.Wait()
					pending := storedSupervisePending(t, s)
					close(release)
					synctest.Wait()
					if len(first) != 1 || len(pending) != 1 {
						t.Fatalf("a sweep split the in-flight stop: %+v", pending)
					}
					for slot, g := range pending {
						original := first[slot]
						if g.Key != "export" || g.EventID != original.EventID || g.Delivery == nil || original.Delivery == nil ||
							g.Delivery.ID == "" || g.Delivery.ID != original.Delivery.ID {
							t.Fatalf("the named delivery changed: %+v", g)
						}
					}
				}
				if phase == "in outbox" {
					f.answerNode(DeviceSessionGet, func(string, json.RawMessage) (any, error) { return nil, context.DeadlineExceeded })
					<-time.After(time.Millisecond)
					s.sendDigest(ctx)
					if !stopPending(s, id) || len(storedSupervisePending(t, s)) != 1 {
						t.Fatal("a failed inventory read consumed the restored wake")
					}
					// The supervisor comes back first. Its worker still cannot be read.
					onlySupervisorReadable(f, parkedWorkerRow(lead))
				}
				for range 2 {
					s.superviseWatch(ctx, time.Now())
					<-time.After(time.Millisecond)
					s.sendDigest(ctx)
					synctest.Wait()
				}
				got := sendsTo(f, lead.MachineID, lead.SessionID)
				reported := phase != "review without report" && phase != "resume in flight"
				if len(got) != 1 || !strings.Contains(got[0], id) || reported && !strings.Contains(got[0], "Verified the export") {
					t.Errorf("review wakes = %q, want the worker report once", got)
				}
				if actor := pushedMover(t, s, id); actor != "supervisor" {
					t.Errorf("next actor = %s, want supervisor", actor)
				}
				if pending := storedSupervisePending(t, s); len(pending) != 0 || len(f.notices()) != 0 ||
					supervisorOf(todoNow(s, id)) != leaderRef(lead.MachineID, lead.SessionID) {
					t.Fatalf("pending = %v, Main = %v, supervisor = %s", pending, f.notices(), supervisorOf(todoNow(s, id)))
				}
			})
		})
	}
}

func TestNewPendingReviewSurvivesAnAlreadyReviewedWorkerReport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, store := t.Context(), todoTestDB(t)
		s, f := newReviewManager(t, store)
		lead := startTaskLeader(t, s, f).Agents[0]
		task := planWorker(t, s, f, nil)
		worker, reported := task.Agents[0], time.Now()
		s.keepDoneReport(ctx, task, worker.MachineID, worker.SessionID, todorecord.DoneReport{At: reported, Turn: "old", Text: "Prior result"})
		<-time.After(time.Second)
		if _, _, err := s.updateSupervision(ctx, task.ID, func(v *Supervision) bool {
			v.Runs = append(v.Runs, SupervisionRun{At: time.Now()})
			return true
		}); err != nil {
			t.Fatal(err)
		}
		<-time.After(time.Second)
		s.reviewStoppedWorkers(ctx, todoNow(s, task.ID))

		// Each handover loses the in-memory send history.
		restore := func() {
			synctest.Wait()
			s, f = newReviewManager(t, store)
			reloadTodos(t, s)
			f.setSessions("box", parkedWorkerRow(lead), parkedWorkerRow(worker))
			s.restoreSupervisePending(ctx)
			s.superviseWatch(ctx, time.Now())
			synctest.Wait()
		}
		restore()
		cur := todoNow(s, task.ID)
		v := cur.Supervision
		if _, ok := cur.FinishedBy(worker.MachineID, worker.SessionID, proto.Session{}); !ok || v.PendingSince == nil || !v.LookedSince(reported) || v.LookedSince(*v.PendingSince) {
			t.Fatal("expected an earlier reviewed report and a later outstanding review")
		}
		want := superviseSignal{Todo: task.ID, Kind: sigWorkerStopped, Key: "review@" + checkKey(*v.PendingSince)}
		first := storedSupervisePending(t, s)
		if len(first) != 1 || first[want.id()].Key != want.Key {
			t.Fatalf("want only %s, got %+v", want.Key, first)
		}
		restore()
		if queued := storedSupervisePending(t, s); len(queued) != 1 || queued[want.id()].EventID != first[want.id()].EventID {
			t.Fatalf("restored review changed: %+v", queued)
		}
		<-time.After(time.Millisecond)
		s.sendDigest(ctx)
		synctest.Wait()
		if got := sendsTo(f, lead.MachineID, lead.SessionID); len(got) != 1 || !strings.Contains(got[0], task.ID) || strings.Contains(got[0], "Prior result") {
			t.Fatalf("expected one current review: %q", got)
		}
		restore()
		if queued := storedSupervisePending(t, s); len(queued) != 0 {
			t.Fatalf("a confirmed review was queued again: %+v", queued)
		}
		<-time.After(time.Millisecond)
		s.sendDigest(ctx)
		synctest.Wait()
		if got := sendsTo(f, lead.MachineID, lead.SessionID); len(got) != 0 {
			t.Fatalf("a confirmed review was sent again: %q", got)
		}
	})
}

func TestWorkerSignalsDuringAnInventoryGap(t *testing.T) {
	s, _, task, list := unlistedTask(t, "conv1")
	ctx, w, now := t.Context(), task.Agents[0], time.Now()
	turn := supervision.WorkerTurnKey("export", true, now, task.CreatedAt, true)
	s.keepDoneReport(ctx, task, w.MachineID, w.SessionID, todorecord.DoneReport{At: now, Turn: turn, Text: "Verified"})
	g := superviseSignal{Todo: task.ID, Machine: w.MachineID, Session: w.SessionID, Kind: sigWorkerStopped, Key: turn, At: now}
	check := func(g superviseSignal, current, retry bool) {
		t.Helper()
		if _, got, again := s.digestEntryChecked(ctx, g, testWeb); got != current || again != retry {
			t.Errorf("%s %s current/retry = %t/%t, want %t/%t", g.Kind, g.Key, got, again, current, retry)
		}
	}
	check(g, true, false)
	early := g
	early.Key, early.EarlyReport, early.Epoch = supervision.EarlyReportKey(turn, now), true, task.Supervision.Epoch(task)
	check(early, true, false)
	other := g
	other.Key = supervision.WorkerTurnKey("export", true, now.Add(-time.Minute), task.CreatedAt, true)
	fault := g
	fault.Kind, fault.FaultKind = sigWorkerFault, "turn_error"
	for _, pending := range []superviseSignal{other, fault} {
		check(pending, false, true)
		pending.At = now.Add(-supervision.StallRecoverWithin)
		check(pending, false, false)
	}
	list()
	check(other, false, false)
	check(fault, false, false)
	check(g, true, false)
	row := workerRow(w, proto.StatusOffline, now)
	row.Facets = &proto.SessionFacets{Turn: &proto.TurnState{ID: "another"}}
	list(row)
	check(g, false, false)
	row.Facets = &proto.SessionFacets{Turn: &proto.TurnState{ID: "export"}}
	list(row)
	check(g, true, false)
	s.fleet.mu.Lock()
	s.ixMapLocked()["ask"] = &pending{ix: proto.Interaction{ID: "ask", MachineID: w.MachineID, SessionID: w.SessionID, Kind: proto.IxQuestion}}
	s.fleet.mu.Unlock()
	if c, _, err := s.sessionNow(ctx, w.MachineID, w.SessionID); err != nil || c.PendingInteractions != 1 {
		t.Fatalf("pending interactions = %d, err = %v", c.PendingInteractions, err)
	}
	check(g, false, false)
}

func TestUnverifiedStopWarnsTheIdleSupervisorOnceAtTheReviewDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		s, f := newReviewManager(t, todoTestDB(t))
		lead := startTaskLeader(t, s, f).Agents[0]
		task := planWorker(t, s, f, nil)
		at := time.Now()
		row := workerRow(task.Agents[0], proto.StatusIdle, at)
		row.Facets = &proto.SessionFacets{Turn: &proto.TurnState{ID: "unseen", StartedAt: at}}
		idle := workerRow(lead, proto.StatusIdle, at)
		f.setSessions(lead.MachineID, idle)
		s.reviewStoppedWorkers(ctx, todoNow(s, task.ID))
		s.workerStop(ctx, todoNow(s, task.ID), row, "", "Unverified content", false)
		onlySupervisorReadable(f, idle)
		check := func(after time.Duration, want int) {
			t.Helper()
			<-time.After(time.Until(at.Add(after)))
			s.sendDigest(ctx)
			s.superviseWatch(ctx, time.Now())
			<-time.After(time.Millisecond)
			s.sendDigest(ctx)
			synctest.Wait()
			sent := sendsTo(f, lead.MachineID, lead.SessionID)
			if len(sent) != want || stopPending(s, task.ID) != (want == 0) {
				t.Fatalf("at %v: sends=%q pending=%v", after, sent, stopPending(s, task.ID))
			}
			if want == 1 && (!strings.Contains(sent[0], supervision.FaultTaskStalled) || !strings.Contains(sent[0], DeviceSessionGet) || strings.Contains(sent[0], "Unverified content")) {
				t.Fatalf("expected the failed verification alone: %q", sent)
			}
		}
		check(supervision.StallRecoverWithin-time.Second, 0)
		check(supervision.StallRecoverWithin, 1)
		check(2*supervision.StallRecoverWithin, 1)
		if cur := todoNow(s, task.ID); cur.ReviewState() != reviewPending || supervisorOf(cur) != supervisorOf(task) || len(storedSupervisePending(t, s)) != 0 {
			t.Fatal("the warning must leave the original review and assignment open")
		}
	})
}

func TestWorkerTurnBeforeLinkBelongsOnlyToTheOriginalLaunch(t *testing.T) {
	for _, kind := range []string{"created", "inline", "inline without session time", "reassigned", "reopened"} {
		for _, path := range []string{"immediate", "timer"} {
			t.Run(kind+"/"+path, func(t *testing.T) {
				o := newSupervisorOutbox(t)
				s, task, ctx := o.s, o.worker, t.Context()
				w := task.Agents[0]
				start := w.LinkedAt.Add(-time.Minute)
				task.CreatedAt = start.Add(-time.Minute)
				row := workerRow(w, proto.StatusIdle, w.LinkedAt.Add(-time.Second))
				row.Facets = &proto.SessionFacets{Turn: &proto.TurnState{ID: "closed", StartedAt: start}}
				row.StartedByPersona, row.LastText = true, "Turn result"
				row.SetStartedAt(start.Add(-time.Second))
				switch kind {
				case "created", "reopened":
					row.SetCreationID(task.ID)
					if kind == "reopened" {
						at := start.Add(time.Second)
						task.ReopenedAt = &at
					}
				case "inline without session time":
					row.SetStartedAt(time.Time{})
				case "reassigned":
					prior := w
					prior.LinkedAt, prior.ReleasedAt = row.StartedAt(), &w.LinkedAt
					putTodo(s, Todo{ID: "prior", CreatedAt: task.CreatedAt, Agents: []TodoAgent{prior}})
				}
				putTodo(s, task)
				o.f.setSessions(w.MachineID, row)
				want := kind == "created" || strings.HasPrefix(kind, "inline")
				if s.assignedWorkerTurn(task, w.MachineID, row) != want {
					t.Fatalf("expected turn ownership %t", want)
				}
				var fire func()
				s.supervise.mu.Lock()
				s.supervise.afterFunc = func(_ time.Duration, fn func()) { fire = fn }
				s.supervise.mu.Unlock()
				g := superviseSignal{Todo: task.ID, Machine: w.MachineID, Session: w.SessionID, At: o.now, Detail: "Current report"}
				s.rememberDoneReport(ctx, task, g, path == "timer")
				if stopPending(s, task.ID) != (want && path == "immediate") {
					t.Fatal("wrong immediate settlement")
				}
				if path == "timer" && fire == nil {
					t.Fatal("missing report timer")
				}
				if fire != nil {
					fire()
				}
				report := todoNow(s, task.ID).Supervision.Control.Reported[s.sessionKey(g.Machine, g.Session)]
				g.Kind, g.Members = sigWorkerStopped, true
				stop, queued := storedSupervisePending(t, s)[g.id()]
				if queued != want || (report.Turn == "closed") != want || report.Text != g.Detail {
					t.Fatalf("queued=%t report=%+v", queued, report)
				}
				if want {
					entry, ok, retry := s.digestEntryChecked(ctx, stop, testWeb)
					if !ok || retry || entry.Last != row.LastText || entry.Said != g.Detail || stop.Key != report.Turn {
						t.Fatalf("first turn lost: deliver=%t retry=%t key=%q", ok, retry, stop.Key)
					}
				}
			})
		}
	}
}

func TestReusedWorkerSignalsBelongToTheAssignedTurn(t *testing.T) {
	o := newSupervisorOutbox(t)
	s, ctx := o.s, t.Context()
	w := o.worker.Agents[0]
	// The next task was queued before the previous assignment finished.
	o.worker.CreatedAt = w.LinkedAt.Add(-time.Hour)
	putTodo(s, o.worker)
	row := workerRow(w, proto.StatusIdle, o.now)
	g := superviseSignal{Todo: o.worker.ID, Machine: w.MachineID, Session: w.SessionID, Kind: sigWorkerStopped, Members: true, Key: "prior", At: o.now}
	observe := func() {
		s.taskStageSessions(ctx, DeviceSessions{MachineID: w.MachineID, Sessions: []proto.Session{row}})
	}
	check := func(turn string, started time.Time, want bool) {
		t.Helper()
		row.Facets = &proto.SessionFacets{Turn: &proto.TurnState{ID: turn, StartedAt: started}}
		o.f.setSessions(w.MachineID, row)
		if _, got, retry := s.digestEntryChecked(ctx, g, testWeb); got != want || retry {
			t.Errorf("revision %d, turn %q: deliver/retry = %t/%t, want %t/false", row.Rev, turn, got, retry, want)
		}
	}
	row.LastText = "Previous result"
	check("prior", w.LinkedAt.Add(-time.Minute), false)
	observe()
	if stopPending(s, g.Todo) {
		t.Fatal("the session update queued the previous assignment's stop")
	}
	var settle func()
	s.supervise.mu.Lock()
	s.supervise.afterFunc = func(_ time.Duration, fn func()) { settle = fn }
	s.supervise.mu.Unlock()
	s.rememberDoneReport(ctx, o.worker, superviseSignal{Todo: g.Todo, Machine: g.Machine, Session: g.Session, At: o.now, Detail: "Current report"}, false)
	if stopPending(s, g.Todo) {
		t.Fatal("the current report woke the supervisor with the previous turn")
	}
	if settle != nil {
		settle()
	}
	report := todoNow(s, g.Todo).Supervision.Control.Reported[s.sessionKey(g.Machine, g.Session)]
	if report.Text != "Current report" || report.Turn == g.Key || stopPending(s, g.Todo) {
		t.Fatalf("a stale session supplied the report's turn or stop: %+v", report)
	}
	row.LastText = "Current result"
	check("next", o.now, false)
	row.Rev++
	g.Key = "next"
	check("next", o.now, true)
	observe()
	if stop := storedSupervisePending(t, s)[g.id()]; stop.Key != g.Key || stop.Detail != row.LastText {
		t.Fatalf("current stop: %+v", stop)
	}
	row.Rev++
	check("next", o.now.Add(time.Second), false)
}

func TestSupervisorDeliveryWaitPreservesAnActiveAssignment(t *testing.T) {
	o := newSupervisorOutbox(t)
	o.answer = func(int) error { return errUnconfirmed }
	o.deliver(o.s)
	s, ctx := o.s, t.Context()
	lead := proto.Session{MachineID: "box", SessionID: "s1", Status: proto.StatusWorking, Rev: 50, UpdatedAt: o.now}
	worker := workerRow(o.worker.Agents[0], proto.StatusWorking, o.now)
	rows := []proto.Session{worker, {SessionID: "peer", Status: proto.StatusIdle}, lead}
	watch := func(on machineList, after time.Duration) {
		t.Helper()
		s.stallWatch(ctx, o.worker, []proto.Session{worker}, machineSessions{"box": on}, o.now.Add(after), func() time.Duration { return 0 }, false, false)
		if st, shown := s.supervise.stalls.Of(o.worker.ID); shown && st.Reason == supervision.StallSupervisorGone {
			t.Errorf("supervisor marked gone at %v", after)
		}
	}
	watch(machineList{list: rows}, time.Second)
	watch(machineList{list: rows, unlisted: true}, 2*time.Second)
	watch(machineList{unlisted: true}, 3*time.Second)
	watch(machineList{err: context.DeadlineExceeded}, 4*time.Second)
	rows[2].Status = proto.StatusBlocked
	watch(machineList{list: rows}, supervision.StallRecoverWithin-time.Second)
	if got := pendingFaults(s, o.worker.ID); len(got) > 0 {
		t.Fatalf("premature warning: %+v", got)
	}
	rows[2].Status = proto.StatusWorking
	rows[2].Rev++
	rows[2].UpdatedAt = o.now.Add(supervision.StallRecoverWithin - time.Second)
	watch(machineList{list: rows}, supervision.StallRecoverWithin)
	rows[2].Status = proto.StatusIdle
	watch(machineList{list: rows}, supervision.StallRecoverWithin+time.Second)
	alert := pendingFaults(s, o.worker.ID)[supervision.FaultTaskStalled]
	if _, ok := s.digestEntry(ctx, alert, testWeb); !ok || !alert.SupervisorUp || !strings.Contains(alert.Detail, o.report.Detail) || strings.Contains(alert.Detail, "supervisor gone") {
		t.Fatalf("missing or inaccurate delivery warning: %+v", alert)
	}
	if pending, ok := s.waitsForSupervisor(o.worker.ID); !ok || pending.Delivery.ID != o.id(0) || supervisorOf(todoNow(s, o.worker.ID)) != "box/s1" {
		t.Fatal("warning lost the original delivery or assignment")
	}
	clearPending(s)
	worker.Status, worker.State = proto.StatusIdle, proto.StateIdle
	watch(machineList{list: rows}, 6*time.Minute)
	watch(machineList{err: context.DeadlineExceeded}, 7*time.Minute)
}
