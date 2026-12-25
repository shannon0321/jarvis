package assistant

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A worker that reported done and then exits has finished: its exit is no fault, and its supervisor reviews the report
// once, also when the manager restarted in between. A report that rework followed covers no later exit.
func TestAWorkerThatExitsAfterItsDoneReportFinishedItsWork(t *testing.T) {
	for _, tc := range []struct {
		name            string
		status          string // "": its computer lists it no more
		restart, rework bool
	}{
		{name: "offline", status: proto.StatusOffline},
		{name: "interrupted", status: proto.StatusInterrupted},
		{name: "no longer listed"},
		{name: "the manager restarted", status: proto.StatusOffline, restart: true},
		{name: "sent back since", status: proto.StatusOffline, rework: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, store := t.Context(), todoTestDB(t)
			s, f := newQuietServiceOn(t, store)
			todo := planWithTool(t, s, f, map[string]any{"title": "Check the export", "prompt": "Check it.", "machine": "box",
				"cwd": "/code/app", "done_when": []string{"Export checked"}})
			freezeDigestTimers(ctx, s)
			w, now := todo.Agents[0], time.Now().UTC()
			working := workerRow(w, proto.StatusWorking, now)
			f.setSessions(w.MachineID, working)
			s.setSessions(w.MachineID, []proto.Session{working})
			if res := s.agentTool(ctx, w.MachineID, w.SessionID, "report_to_supervisor",
				mustJSON(map[string]any{"kind": "done", "text": "Export checked", "evidence": []string{"12 rows"}})); res.IsError {
				t.Fatalf("report done: %+v", res)
			}
			if tc.rework {
				if _, err := reviewErr(s, todo.ID, reworkOneGap(todo.ID, "Name the export")); err != nil {
					t.Fatal(err)
				}
			}
			if tc.restart {
				s, f = newQuietServiceOn(t, store)
				reloadTodos(t, s)
				freezeDigestTimers(ctx, s)
			}
			clearPending(s)
			var listed []proto.Session
			if tc.status != "" {
				listed = []proto.Session{workerRow(w, tc.status, now)}
			}
			f.setSessions(w.MachineID, listed...)
			s.setSessions(w.MachineID, listed)
			fleetSettled(s)
			later := now.Add(10 * time.Minute)
			s.superviseWatch(ctx, later)
			s.superviseWatch(ctx, later.Add(time.Minute))
			faults, kinds := pendingFaults(s, todo.ID), pendingKinds(s, todo.ID)
			if tc.rework {
				if len(faults) == 0 {
					t.Fatalf("a lost rework run was not told: %v", kinds)
				}
				return
			}
			if len(faults) != 0 {
				t.Fatalf("its exit was told as a fault: %+v", faults)
			}
			stops := 0
			s.supervise.mu.Lock()
			for _, g := range s.supervise.Pending {
				if g.Todo == todo.ID && g.Kind == sigWorkerStopped && g.ReportSaid == "Export checked" {
					stops++
				}
			}
			s.supervise.mu.Unlock()
			if stops != 1 {
				t.Fatalf("its done report waits for review %d times, want once: %v", stops, kinds)
			}
			s.orphanWatch(ctx, later)
			s.orphanWatch(ctx, later.Add(time.Hour))
			if orphan, lost := s.orphanOf(todo.ID); lost {
				t.Fatalf("a finished task reads as orphaned: %+v", orphan)
			}
		})
	}
}
