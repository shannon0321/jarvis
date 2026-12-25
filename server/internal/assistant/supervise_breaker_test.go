package assistant

import (
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A supervisor that keeps answering with text alone changes nothing: after five such runs the to-do's routine wakes
// stop, Main hears it once, and a worker's next completed turn starts them again.
func TestSupervisionStopsWakingAfterRunsThatChangeNothingAndResumesOnProgress(t *testing.T) {
	s, f, todo, w := zeroStallTask(t)
	ctx := t.Context()
	f.setSessions(w.MachineID, workerRow(w, proto.StatusWorking, time.Now()))
	// Just after the Agent was linked, so nothing but the worker's completed turn below is later than the runs.
	start := w.LinkedAt.Add(time.Microsecond)
	textOnlyRun := func(i int) {
		at := start.Add(time.Duration(i) * time.Microsecond)
		s.recordSupervisionRuns(ctx, supervision.RunUpdate{Targets: supervision.Targets{todo.ID: {sigCheckDue}},
			Run: supervision.Run{At: at}, Finished: true, EndedAt: at, Source: "server/conv1"})
	}
	checkDue := func() {
		due := time.Now().UTC().Add(-time.Minute)
		if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool { v.NextCheckAt = &due; return true }); err != nil {
			t.Fatal(err)
		}
		cur := todoNow(s, todo.ID)
		for _, g := range watchSignals(cur, nil, time.Now()) {
			s.queueSignal(g)
		}
		s.sendDigest(ctx)
	}
	for i := range supervision.NoEffectCap {
		textOnlyRun(i)
	}

	now := time.Now().UTC()
	s.superviseWatch(ctx, now)
	stall, ok := s.supervise.stalls.Of(todo.ID)
	if !ok || stall.Reason != supervision.StallSupervisionStopped {
		t.Fatalf("stall = %+v %v, want the breaker open", stall, ok)
	}
	line, ok := pendingFaults(s, todo.ID)[supervision.FaultTaskStalled]
	if !ok || line.To != "conv1" || !line.SupervisorUp {
		t.Fatalf("pending = %+v, want one line to Main", pendingFaults(s, todo.ID))
	}
	s.sendDigest(ctx)
	told := f.noticesTo("conv1")
	if len(told) != 1 || !strings.Contains(told[0], "automatic supervision stopped") {
		t.Fatalf("Main heard %q", told)
	}
	list, err := s.listedTodos(ctx, false)
	if err != nil || len(list) != 1 || list[0].Stalled == nil || list[0].Stalled.Reason != supervision.StallSupervisionStopped {
		t.Fatalf("the to-do list does not show the stop: %+v, %v", list, err)
	}

	// Routine wakes are held, and the watch says nothing more.
	checkDue()
	s.superviseWatch(ctx, now.Add(time.Hour))
	s.sendDigest(ctx)
	if told = f.noticesTo("conv1"); len(told) != 1 {
		t.Fatalf("woken again while stopped: %q", told[1:])
	}

	// The worker finishes a turn: that is progress, and routine wakes go out again.
	finished, done := workerRow(w, proto.StatusIdle, time.Now()), start.Add(10*time.Microsecond)
	finished.CompletedAt = &done // as the manager stamps a listed Agent whose turn ended (sessionread)
	f.setSessions(w.MachineID, finished)
	cur := todoNow(s, todo.ID)
	if _, stopped := supervisionStopped(cur, time.Now(), func() []proto.Session { return s.taskAgents(ctx, cur) }); stopped {
		t.Fatal("a worker's completed turn did not close the breaker")
	}
	s.superviseWatch(ctx, time.Now().UTC())
	if st, ok := s.supervise.stalls.Of(todo.ID); ok && st.Reason == supervision.StallSupervisionStopped {
		t.Fatal("still shown as stopped")
	}
	clearPending(s)
	checkDue()
	if told = f.noticesTo("conv1"); len(told) != 2 {
		t.Fatalf("the check did not go out after progress: %d notices", len(told))
	}
}
