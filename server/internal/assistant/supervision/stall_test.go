package supervision

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestReadVerdictRefusesAnUnknownWaitReason(t *testing.T) {
	t.Parallel()
	if _, err := ReadVerdict(json.RawMessage(`{"todo_id":"t1","wait":{"in":"30m","on":"lunch"}}`)); err == nil || !strings.Contains(err.Error(), "wait.on") {
		t.Fatalf("err = %v, want wait.on refused", err)
	}
	v, err := ReadVerdict(json.RawMessage(`{"todo_id":"t1","wait":{"in":"30m","on":" ci "}}`))
	if err != nil || v.Wait.On != WaitCI || !v.Wait.External() {
		t.Fatalf("verdict = %+v, %v; want on=ci external", v.Wait, err)
	}
}

func TestWorkerLostOnlyFromABusyRunToOfflineOrInterrupted(t *testing.T) {
	t.Parallel()
	stopped := &proto.SessionCapabilities{StopCause: proto.StopIdle}
	crashed := &proto.SessionCapabilities{StopCause: proto.StopTransientError}
	for _, c := range []struct {
		name     string
		was, now proto.Session
		want     string
	}{
		{"working to offline", proto.Session{Status: proto.StatusWorking}, proto.Session{Status: proto.StatusOffline}, StallWorkerOffline},
		{"blocked to interrupted", proto.Session{Status: proto.StatusBlocked}, proto.Session{Status: proto.StatusInterrupted}, StallWorkerInterrupted},
		{"background work to offline", proto.Session{Status: proto.StatusDone, BackgroundWorking: true}, proto.Session{Status: proto.StatusOffline}, StallWorkerOffline},
		{"stopped worker going offline", proto.Session{Status: proto.StatusDone}, proto.Session{Status: proto.StatusOffline}, ""},
		{"normal stop", proto.Session{Status: proto.StatusWorking}, proto.Session{Status: proto.StatusDone}, ""},
		{"stop the hub asked for", proto.Session{Status: proto.StatusWorking}, proto.Session{Status: proto.StatusOffline, Capabilities: stopped}, ""},
		{"archived (retired)", proto.Session{Status: proto.StatusWorking}, proto.Session{Status: proto.StatusOffline, Archived: true}, ""},
		{"a crash nobody asked for", proto.Session{Status: proto.StatusWorking}, proto.Session{Status: proto.StatusInterrupted, Capabilities: crashed}, StallWorkerInterrupted},
	} {
		got, ok := WorkerLost(c.was, c.now)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("%s: WorkerLost = %q %v, want %q", c.name, got, ok, c.want)
		}
	}
}

func TestDebounceLetsOneEventPerCooldown(t *testing.T) {
	t.Parallel()
	var d Debounce
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	if !d.Allow("box/w1", now, LostCooldown) || d.Allow("box/w1", now.Add(time.Minute), LostCooldown) {
		t.Fatal("a second loss within the cooldown was let through")
	}
	if !d.Allow("box/w2", now.Add(time.Minute), LostCooldown) {
		t.Fatal("another session's loss was held")
	}
	if !d.Allow("box/w1", now.Add(LostCooldown), LostCooldown) {
		t.Fatal("a loss after the cooldown was held")
	}
}

func TestWorkerFactsTellsLostFromStopped(t *testing.T) {
	t.Parallel()
	working := proto.Session{SessionID: "w1", Status: proto.StatusWorking}
	offline := proto.Session{SessionID: "w1", Status: proto.StatusOffline}
	interrupted := proto.Session{SessionID: "w1", Status: proto.StatusInterrupted}
	done := proto.Session{SessionID: "w1", Status: proto.StatusDone}
	background := proto.Session{SessionID: "w1", Status: proto.StatusDone, BackgroundWorking: true}
	for _, c := range []struct {
		name           string
		bound, pending int
		sessions       []proto.Session
		live           int
		lost           string
	}{
		{"working", 1, 0, []proto.Session{working}, 1, ""},
		{"background work", 1, 0, []proto.Session{background}, 1, ""},
		{"just linked, not listed yet", 1, 1, nil, 1, ""},
		{"offline", 1, 0, []proto.Session{offline}, 0, StallWorkerOffline},
		{"its computer does not answer", 1, 0, nil, 0, StallWorkerOffline},
		{"interrupted", 2, 0, []proto.Session{interrupted, offline}, 0, StallWorkerInterrupted},
		{"stopped normally", 1, 0, []proto.Session{done}, 0, ""},
		{"stopped by its owner, now offline", 1, 0, []proto.Session{{SessionID: "w1", Status: proto.StatusOffline,
			Capabilities: &proto.SessionCapabilities{StopCause: proto.StopUser}}}, 0, ""},
		{"archived", 1, 0, []proto.Session{{SessionID: "w1", Status: proto.StatusOffline, Archived: true}}, 0, ""},
		{"no bound worker", 0, 0, nil, 0, ""},
	} {
		live, lost := WorkerFacts(c.bound, c.pending, c.sessions)
		if live != c.live || lost != c.lost {
			t.Errorf("%s: WorkerFacts = %d %q, want %d %q", c.name, live, lost, c.live, c.lost)
		}
	}
}

func TestStalledInvariantHoldsWithAnyOfItsFourLegs(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	ahead := now.Add(20 * time.Minute)
	base := StallFacts{Now: now, Supervised: true, SupervisorLive: true}
	for _, c := range []struct {
		name string
		edit func(*StallFacts)
		want string
	}{
		{"live worker", func(f *StallFacts) { f.Live = 1 }, ""},
		{"external wait", func(f *StallFacts) { f.ExternalWait, f.WaitUntil = true, ahead }, ""},
		{"external wait without a time (prerequisites)", func(f *StallFacts) { f.ExternalWait = true }, ""},
		{"owner wait", func(f *StallFacts) { f.OwnerWait = true }, ""},
		{"check ahead, supervisor live", func(f *StallFacts) { f.NextCheckAt = &ahead }, ""},
		{"lost worker beats a check ahead", func(f *StallFacts) { f.NextCheckAt, f.Lost = &ahead, StallWorkerOffline }, StallWorkerOffline},
		{"lost worker during a legal wait", func(f *StallFacts) {
			f.Lost, f.ExternalWait, f.WaitUntil = StallWorkerInterrupted, true, ahead
		}, ""},
		{"wait overdue", func(f *StallFacts) {
			f.ExternalWait, f.WaitUntil = true, now.Add(-WaitOverdueAfter-time.Second)
		}, StallWaitOverdue},
		{"check ahead, supervisor gone", func(f *StallFacts) { f.NextCheckAt, f.SupervisorLive = &ahead, false }, StallSupervisorGone},
		{"supervisor run with no effect, no check", func(f *StallFacts) { f.NoEffect = 1 }, StallSupervisorIdle},
		{"external park overdue, its NextCheckAt as overdue", func(f *StallFacts) {
			past := now.Add(-WaitOverdueAfter - time.Second)
			f.ExternalWait, f.WaitUntil, f.NextCheckAt = true, past, &past
		}, StallWaitOverdue},
		{"external park just due, its check firing now", func(f *StallFacts) {
			due := now.Add(-time.Minute)
			f.ExternalWait, f.WaitUntil, f.NextCheckAt = true, due, &due
		}, ""},
		{"running check long overdue", func(f *StallFacts) {
			past := now.Add(-WaitOverdueAfter)
			f.NextCheckAt = &past
		}, StallWaitOverdue},
		{"date park ahead does not excuse a lost worker", func(f *StallFacts) { f.NextCheckAt, f.Lost = &ahead, StallWorkerOffline }, StallWorkerOffline},
		{"no bound worker, supervisor idle, no check", func(f *StallFacts) { f.NoEffect = 2 }, StallSupervisorIdle},
		{"nothing at all", func(*StallFacts) {}, StallNoWorker},
		{"unsupervised, stopped worker", func(f *StallFacts) { f.Supervised = false }, ""},
		{"unsupervised, lost worker", func(f *StallFacts) { f.Supervised, f.Lost = false, StallWorkerOffline }, StallWorkerOffline},
		{"the owner asked, nothing else set", func(f *StallFacts) { f.Asked = true }, ""},
		{"the owner asked, after a run with no effect", func(f *StallFacts) { f.Asked, f.NoEffect = true, 2 }, ""},
		{"the owner asked about a task nobody has yet", func(f *StallFacts) { f.Asked, f.Unstarted, f.Supervised = true, true, false }, ""},
		{"the owner asked, lost worker", func(f *StallFacts) { f.Asked, f.Lost = true, StallWorkerOffline }, StallWorkerOffline},
		{"the owner asked, supervisor gone", func(f *StallFacts) { f.Asked, f.SupervisorLive = true, false }, StallSupervisorGone},
		{"the owner asked, the breaker open", func(f *StallFacts) { f.Asked, f.StoppedAt = true, now }, StallSupervisionStopped},
		{"the owner asked, check long overdue", func(f *StallFacts) {
			past := now.Add(-WaitOverdueAfter)
			f.Asked, f.NextCheckAt = true, &past
		}, StallWaitOverdue},
		{"its supervisor in some turn", func(f *StallFacts) { f.SupervisorWorks = true }, StallNoWorker},
		{"delivery retry during a review", func(f *StallFacts) {
			f.SupervisorWorks, f.Undelivered = true, now.Add(-time.Minute)
		}, ""},
		{"delivery outage across a long review", func(f *StallFacts) {
			f.SupervisorWorks, f.Undelivered = true, now.Add(-StallRecoverWithin)
		}, StallWaitOverdue},
		{"delivery overdue without an inventory", func(f *StallFacts) {
			f.SupervisorLive, f.SupervisorUnlisted, f.Undelivered = false, true, now.Add(-StallRecoverWithin)
		}, StallWaitOverdue},
		{"delivery overdue with a complete list missing the supervisor", func(f *StallFacts) {
			f.SupervisorLive, f.Undelivered = false, now.Add(-StallRecoverWithin)
		}, StallSupervisorGone},
	} {
		f := base
		c.edit(&f)
		if got := Stalled(f); got != c.want {
			t.Errorf("%s: Stalled = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestDeliveryDeadlineSurvivesChangesInSupervisorActivity(t *testing.T) {
	t.Parallel()
	var book StallBook
	since := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	f := StallFacts{Supervised: true, SupervisorLive: true, SupervisorWorks: true, Busy: true,
		Live: 1, Undelivered: since, Now: since.Add(StallRecoverWithin)}
	f.LastActive = f.Now
	if st, action := book.Observe("task", f); action != StallEscalateMain || st.Reason != StallWaitOverdue || !st.Since.Equal(since) {
		t.Fatalf("delivery deadline: %+v, action %v", st, action)
	}
	f.SupervisorWorks = false
	f.Now = f.Now.Add(time.Second)
	if st, action := book.Observe("task", f); action != StallHold || st.Reason != StallWaitOverdue || !st.Escalated || !st.Since.Equal(since) {
		t.Fatalf("going idle changed the delivery warning: %+v, action %v", st, action)
	}
}

func TestStallBookWakesTheSupervisorAtOnceForALostWorkerAndEscalatesAfterFiveMinutes(t *testing.T) {
	t.Parallel()
	var b StallBook
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	ahead := now.Add(time.Hour)
	f := StallFacts{Now: now, Supervised: true, SupervisorLive: true, Lost: StallWorkerOffline, NextCheckAt: &ahead}
	if st, act := b.Observe("t1", f); act != StallWakeSupervisor || st.Reason != StallWorkerOffline {
		t.Fatalf("first pass = %+v %v, want an immediate wake bypassing NextCheckAt", st, act)
	}
	f.Now = now.Add(30 * time.Second)
	if _, act := b.Observe("t1", f); act != StallHold {
		t.Fatalf("second pass = %v, want hold (told already)", act)
	}
	f.Now, f.Busy = now.Add(2*time.Minute), true // the supervisor runs, parks again, the worker stays offline
	if _, act := b.Observe("t1", f); act != StallHold {
		t.Fatalf("busy pass = %v, want hold", act)
	}
	if _, ok := b.Of("t1"); ok {
		t.Fatal("a task something carries is shown stalled")
	}
	f.Now, f.Busy = now.Add(StallRecoverWithin), false
	if st, act := b.Observe("t1", f); act != StallEscalateMain || !st.Escalated {
		t.Fatalf("after five minutes = %+v %v, want an escalation to Main", st, act)
	}
	f.Now = f.Now.Add(time.Minute)
	if _, act := b.Observe("t1", f); act != StallHold {
		t.Fatalf("after escalating = %v, want hold (Main is told once)", act)
	}
	f.Live, f.Lost = 1, "" // the worker came back
	if _, act := b.Observe("t1", f); act != StallHold {
		t.Fatalf("recovered = %v", act)
	}
	if _, ok := b.Of("t1"); ok || len(b.All()) != 0 {
		t.Fatal("a recovered task is still stalled")
	}
	if n, known := b.Live("t1"); !known || n != 1 {
		t.Fatalf("Live = %d %v, want 1 true", n, known)
	}
}

func TestStallBookSelfChecksAnIdleSupervisorOnceThenEscalatesOnASecondNoEffectRun(t *testing.T) {
	t.Parallel()
	var b StallBook
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	f := StallFacts{Now: now, Supervised: true, SupervisorLive: true, NoEffect: 1}
	if st, act := b.Observe("t1", f); act != StallHold || st.Reason != StallSupervisorIdle {
		t.Fatalf("first no_effect = %+v %v, want hold: a stall of no length is none", st, act)
	}
	f.Now = now.Add(StallSettleGrace)
	if st, act := b.Observe("t1", f); act != StallWakeSupervisor || st.Reason != StallSupervisorIdle {
		t.Fatalf("first no_effect after the grace = %+v %v, want a self-check wake", st, act)
	}
	f.Now, f.Busy = now.Add(time.Minute), true // its self-check run
	b.Observe("t1", f)
	f.Now, f.Busy, f.NoEffect = now.Add(2*time.Minute), false, 2 // ... changed nothing either
	if _, act := b.Observe("t1", f); act != StallEscalateMain {
		t.Fatalf("second no_effect = %v, want an escalation to Main", act)
	}
}

func TestStallBookGivesAStoppedWorkersSignalAGraceAndEscalatesAGoneSupervisorToMain(t *testing.T) {
	t.Parallel()
	var b StallBook
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	f := StallFacts{Now: now, Supervised: true, SupervisorLive: true}
	if _, act := b.Observe("t1", f); act != StallHold {
		t.Fatalf("a fresh no_worker stall = %v, want hold within StallGrace", act)
	}
	if st, ok := b.Of("t1"); !ok || st.Reason != StallNoWorker {
		t.Fatalf("Of = %+v %v", st, ok)
	}
	f.Now = now.Add(StallGrace)
	if _, act := b.Observe("t1", f); act != StallWakeSupervisor {
		t.Fatalf("after the grace = %v, want a wake", act)
	}
	f.SupervisorLive = false
	gone := f.Now
	for _, after := range []time.Duration{0, StallGrace, StallRecoverWithin - time.Second} {
		f.Now = gone.Add(after)
		if _, act := b.Observe("t2", f); act != StallHold {
			t.Fatalf("a supervisor gone for %s = %v, want hold: it may come back", after, act)
		}
	}
	f.Now = gone.Add(StallRecoverWithin)
	if st, act := b.Observe("t2", f); act != StallEscalateMain || st.Reason != StallSupervisorGone {
		t.Fatalf("gone supervisor = %+v %v, want Main", st, act)
	}
	b.Keep(func(id string) bool { return id == "t2" })
	if all := b.All(); len(all) != 1 || all[0].ID != "t2" {
		t.Fatalf("All after Keep = %+v", all)
	}
}

// Once the owner answered, what comes next is what the supervisor makes of the answer: nothing is amiss before the turn that
// takes it in is over, however long it lasts. No other turn excuses a task that nobody set a next step for, and a stall that
// is known stays in sight whatever its supervisor turns to.
func TestAnAnswerIsTakenInForAsLongAsTheSupervisorsTurnLasts(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	var b StallBook
	pass := func(after time.Duration, asked, works bool) (bool, StallAction) {
		_, act := b.Observe("t1", StallFacts{Now: now.Add(after), Supervised: true, SupervisorLive: true, SupervisorSession: "main", Asked: asked, SupervisorWorks: works})
		_, shown := b.Of("t1")
		return shown, act
	}
	for _, p := range []struct {
		when         string
		after        time.Duration
		asked, works bool
		shown        bool
		act          StallAction
	}{
		{"the owner has the question", 0, true, false, false, StallHold},
		{"the answer goes in", 3 * time.Hour, true, true, false, StallHold},
		{"a long turn on it", 3*time.Hour + 20*time.Minute, false, true, false, StallHold},
		{"that turn left nothing set", 4 * time.Hour, false, false, true, StallHold},
		{"a minute later", 4*time.Hour + StallGrace, false, false, true, StallWakeSupervisor},
		{"a turn on something else", 4*time.Hour + 2*time.Minute, false, true, true, StallHold},
		{"and nothing came of the wake", 4*time.Hour + StallRecoverWithin, false, true, true, StallEscalateMain},
	} {
		if shown, act := pass(p.after, p.asked, p.works); shown != p.shown || act != p.act {
			t.Fatalf("%s: shown %v, %v; want %v, %v", p.when, shown, act, p.shown, p.act)
		}
	}
	b.Keep(func(string) bool { return false })
	if shown, act := pass(5*time.Hour, false, true); !shown || act != StallHold {
		t.Fatalf("a turn that takes in no answer: shown %v, %v", shown, act)
	}
	// Back-to-back unrelated turns: TurnEnded clears the hold even if the next tick sees SupervisorWorks true again.
	b.Keep(func(string) bool { return false })
	if shown, act := pass(6*time.Hour, true, true); shown || act != StallHold {
		t.Fatalf("answer turn started: shown %v, %v", shown, act)
	}
	b.SupervisorTurnEnded("main")
	if shown, act := pass(6*time.Hour+2*time.Minute, false, true); !shown || act != StallHold {
		t.Fatalf("back-to-back unrelated turn after TurnEnded: shown %v, %v; want shown true", shown, act)
	}
}

func TestTrailingNoEffectCountsOnlyTheLatestRuns(t *testing.T) {
	t.Parallel()
	runs := []Run{{Summary: RunSummary{Action: "no_effect"}}, {Summary: RunSummary{Action: "rework"}},
		{Summary: RunSummary{Action: "no_effect"}}, {Summary: RunSummary{Action: "no_effect"}}}
	if n := TrailingNoEffect(runs); n != 2 {
		t.Fatalf("TrailingNoEffect = %d, want 2", n)
	}
	if n := TrailingNoEffect(nil); n != 0 {
		t.Fatalf("TrailingNoEffect(nil) = %d", n)
	}
}

func TestStallDetailIsOneShortEnglishLine(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	got := StallDetail(Stall{Reason: StallWorkerOffline, Since: now.Add(-17 * time.Minute)}, now)
	if !strings.Contains(got, "worker offline for 17m") || strings.Contains(got, "\n") {
		t.Fatalf("StallDetail = %q", got)
	}
	if Ago(now.Add(-3*time.Hour), now) != "3h" || Ago(now.Add(-72*time.Hour), now) != "3d" {
		t.Fatal("Ago")
	}
}

func TestLivenessRefusesFakeActivity(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	now := base.Add(20 * time.Minute)
	prev := SnapshotLiveness([]proto.Session{{MachineID: "box", SessionID: "w1", Rev: 10, UpdatedAt: base}}, base)
	in := func(edit func(*LivenessInput)) LivenessDecision {
		worker := proto.Session{MachineID: "box", SessionID: "w1", Status: proto.StatusWorking, State: proto.StateWorking, Rev: 15, UpdatedAt: now.Add(-time.Minute)}
		li := LivenessInput{Now: now, CheckArmedAt: base, NextCheckAt: now,
			ExpectedAgents: 1, Sessions: []proto.Session{worker}, Previous: prev}
		edit(&li)
		return EvaluateLiveness(li)
	}
	if d := in(func(*LivenessInput) {}); !d.Defer || !d.NextCheckAt.Equal(now.Add(DefaultLivenessStep)) {
		t.Fatalf("healthy = %+v, want a deferral of %s", d, DefaultLivenessStep)
	}
	for _, c := range []struct {
		name string
		edit func(*LivenessInput)
		want string
	}{
		{"heartbeat older than five minutes", func(li *LivenessInput) {
			li.Sessions[0].UpdatedAt = now.Add(-LivenessStaleAfter - time.Second)
		}, "heartbeat_stale"},
		{"no heartbeat at all", func(li *LivenessInput) { li.Sessions[0].UpdatedAt = time.Time{} }, "heartbeat_stale"},
		{"its computer is offline", func(li *LivenessInput) { li.Sessions[0].Status = proto.StatusOffline }, "worker_not_working"},
		{"not listed (computer gone)", func(li *LivenessInput) { li.Sessions = nil }, "no_worker_session"},
		{"explicit park", func(li *LivenessInput) { li.Parked = true }, "explicit_park"},
		{"silent for the cap already", func(li *LivenessInput) {
			p := prev.Clone()
			p.FirstDefer, p.DeferCount = now.Add(-SilentDeferCap), 1
			li.Previous = &p
		}, "silent_defer_cap"},
	} {
		if d := in(c.edit); d.Defer || d.Reason != c.want {
			t.Errorf("%s: %+v, want no deferral (%s)", c.name, d, c.want)
		}
	}
}

func TestSupervisorAliveReadsItsListedSession(t *testing.T) {
	t.Parallel()
	list := []proto.Session{{SessionID: "lead", Status: proto.StatusDone}, {SessionID: "gone", Status: proto.StatusOffline}}
	if !SupervisorAlive(list, "lead") || SupervisorAlive(list, "gone") || SupervisorAlive(list, "other") || SupervisorAlive(nil, "lead") {
		t.Fatal("SupervisorAlive")
	}
	for _, tc := range []struct {
		cause                proto.StopCause
		send, archived, want bool
	}{
		{proto.StopIdle, true, false, true},
		{proto.StopRestart, true, false, true},
		{proto.StopUser, true, false, false},
		{proto.StopUnknown, true, false, false},
		{proto.StopIdle, false, false, false},
		{proto.StopIdle, true, true, false},
	} {
		row := proto.Session{SessionID: "lead", Status: proto.StatusOffline, Archived: tc.archived,
			Capabilities: &proto.SessionCapabilities{Send: tc.send, StopCause: tc.cause, ResumeBy: proto.ResumeActors(tc.cause, true, true)}}
		if got := SupervisorAlive([]proto.Session{row}, "lead"); got != tc.want {
			t.Errorf("offline supervisor %+v: alive = %v", tc, got)
		}
	}
}

func TestPendingParentCloseoutDoesNotReviewDirectWorkers(t *testing.T) {
	t.Parallel()
	pending := map[string]Signal{
		"a": {Todo: "t1", Kind: "check_due"},
		"b": {Todo: "t2", Kind: "parent_closeout"},
		"c": {Todo: "t3", Kind: "accepted"},
	}
	match := func(g Signal) (string, string) { return g.Todo, g.Kind }
	if !HasPendingReview(pending, match, "t1") || HasPendingReview(pending, match, "t2") || HasPendingReview(pending, match, "t3") {
		t.Fatal("only the pending check accounts for the worker")
	}
}

// stopStall is a supervised task whose worker ended its turn at stop, normally, while its supervisor's last run changed
// nothing and set no check: idle supervisor, the shape of the false task_stalled raised before worker_stopped arrived.
func stopStall(stop time.Time) StallFacts {
	return StallFacts{Now: stop, Supervised: true, SupervisorLive: true, NoEffect: 1, LastActive: stop}
}

func TestStallBookRaisesNoTaskStalledWhileAWorkerStopIsSettled(t *testing.T) {
	t.Parallel()
	stop := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	t.Run("the pass seconds after the stop holds, as do passes inside the grace; the first past it wakes", func(t *testing.T) {
		t.Parallel()
		var b StallBook
		f := stopStall(stop)
		f.Now = stop.Add(4 * time.Second) // the pass that used to raise "supervisor idle, no check set for 0m"
		if st, act := b.Observe("t1", f); act != StallHold {
			t.Fatalf("4s after the stop = %+v %v, want hold", st, act)
		}
		if _, ok := b.Of("t1"); ok || len(b.All()) != 0 {
			t.Fatal("a stop being settled is listed as a stall")
		}
		f.Now = stop.Add(StallSettleGrace - time.Second)
		if st, act := b.Observe("t1", f); act != StallHold {
			t.Fatalf("grace-1s = %+v %v, want hold", st, act)
		}
		f.Now = stop.Add(StallSettleGrace + time.Second)
		st, act := b.Observe("t1", f)
		if act != StallWakeSupervisor || st.Reason != StallSupervisorIdle || !st.Since.Equal(stop) {
			t.Fatalf("grace+1s = %+v %v, want a wake for an idle supervisor stalled since the stop", st, act)
		}
		if got := StallDetail(st, f.Now); !strings.Contains(got, "for 26s") || strings.Contains(got, " 0m") || strings.Contains(got, " 0s") {
			t.Fatalf("StallDetail = %q, want the real idle span", got)
		}
	})
	t.Run("the turn's settle time widens the window", func(t *testing.T) {
		t.Parallel()
		var b StallBook
		f := stopStall(stop)
		f.Settle = time.Minute
		for _, at := range []time.Duration{4 * time.Second, StallSettleGrace + time.Second, time.Minute + StallSettleGrace - time.Second} {
			f.Now = stop.Add(at)
			if _, act := b.Observe("t1", f); act != StallHold {
				t.Fatalf("%s after the stop with a 1m settle = %v, want hold", at, act)
			}
		}
		f.Now = stop.Add(time.Minute + StallSettleGrace + time.Second)
		if _, act := b.Observe("t1", f); act != StallWakeSupervisor {
			t.Fatalf("past settle and grace = %v, want a wake", act)
		}
	})
	t.Run("worker_stopped arriving inside the window cancels it", func(t *testing.T) {
		t.Parallel()
		var b StallBook
		f := stopStall(stop)
		f.Now = stop.Add(4 * time.Second)
		b.Observe("t1", f)
		f.Now, f.Busy = stop.Add(5*time.Second), true // worker_stopped is pending, then its supervisor runs
		b.Observe("t1", f)
		f.Now = stop.Add(StallSettleGrace + time.Second)
		if _, act := b.Observe("t1", f); act != StallHold {
			t.Fatalf("still carried past the grace = %v, want hold", act)
		}
		ahead := f.Now.Add(30 * time.Minute)
		f.Busy, f.NextCheckAt = false, &ahead // its supervisor set a check
		if _, act := b.Observe("t1", f); act != StallHold {
			t.Fatalf("with a check ahead = %v, want hold", act)
		}
		if _, ok := b.Of("t1"); ok {
			t.Fatal("a stall worker_stopped answered is still remembered")
		}
	})
	t.Run("a stall first seen past the window waits its own grace, never raised with no span", func(t *testing.T) {
		t.Parallel()
		var b StallBook
		f := stopStall(stop.Add(-time.Hour))
		f.Now = stop
		if _, act := b.Observe("t1", f); act != StallHold {
			t.Fatalf("first sight = %v, want hold", act)
		}
		f.Now = stop.Add(StallSettleGrace)
		st, act := b.Observe("t1", f)
		if act != StallWakeSupervisor || StallDetail(st, f.Now) != StallDetail(Stall{Reason: StallSupervisorIdle, Since: stop}, f.Now) {
			t.Fatalf("after its grace = %+v %v", st, act)
		}
	})
	t.Run("an unsupervised task's lost worker reaches Main only once it lasted the grace", func(t *testing.T) {
		t.Parallel()
		var b StallBook
		f := StallFacts{Now: stop, Lost: StallWorkerOffline, LastActive: stop}
		if _, act := b.Observe("t1", f); act != StallHold {
			t.Fatalf("at once = %v, want hold", act)
		}
		f.Now = stop.Add(StallSettleGrace)
		if st, act := b.Observe("t1", f); act != StallEscalateMain || !strings.Contains(StallDetail(st, f.Now), "for 25s") {
			t.Fatalf("after the grace = %+v %v, want one line to Main", st, act)
		}
	})
}

func TestStallBookWakesOnceWhenPassesAndASettlingStopRace(t *testing.T) {
	t.Parallel()
	stop := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	var b StallBook
	f := stopStall(stop)
	f.Now = stop.Add(4 * time.Second)
	b.Observe("t1", f)
	var (
		wg           sync.WaitGroup
		mu           sync.Mutex
		early, wakes int
	)
	for i := range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			g := f
			switch i % 4 {
			case 0:
				g.Now = stop.Add(StallSettleGrace - time.Second) // a pass still inside the window
			case 1:
				g.Now, g.Busy = stop.Add(StallSettleGrace+time.Second), true // worker_stopped pending
			default:
				g.Now = stop.Add(StallSettleGrace + time.Second)
			}
			_, act := b.Observe("t1", g)
			_ = b.Words("t1", g.Now)
			_ = b.All()
			mu.Lock()
			defer mu.Unlock()
			if act == StallWakeSupervisor {
				wakes++
				if i%4 != 2 && i%4 != 3 {
					early++
				}
			} else if act != StallHold {
				t.Errorf("pass %d = %v", i, act)
			}
		}()
	}
	wg.Wait()
	if early != 0 || wakes != 1 {
		t.Fatalf("wakes = %d (%d inside the window or while carried), want exactly one past it", wakes, early)
	}
}

func TestLastActiveIsTheLatestListedMoveNotAfterNow(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	done := now.Add(-10 * time.Second)
	got := LastActive([]proto.Session{
		{UpdatedAt: now.Add(-time.Hour), StateSince: now.Add(-20 * time.Second)},
		{UpdatedAt: now.Add(time.Hour), CompletedAt: &done}, // a clock ahead says nothing
	}, now)
	if !got.Equal(done) {
		t.Fatalf("LastActive = %s, want %s", got, done)
	}
	if !LastActive(nil, now).IsZero() {
		t.Fatal("LastActive of no session is not zero")
	}
	if Ago(now.Add(-26*time.Second), now) != "26s" || Ago(now.Add(-17*time.Minute), now) != "17m" {
		t.Fatalf("Ago = %q, %q", Ago(now.Add(-26*time.Second), now), Ago(now.Add(-17*time.Minute), now))
	}
}
