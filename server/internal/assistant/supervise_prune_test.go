package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A worker's fault, stall or progress report queued for Main before Main parked the task is pruned right before
// delivery while the wait holds: it never wakes Main again, and a digest left with nothing is dropped whole. A question
// the review did not answer, and what is raised after it, still go.
func TestSignalsRaisedBeforeMainsReviewArePrunedBeforeTheyWakeMain(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusWorking})
	task, err := s.createTodo(ctx, "Pruned example", "Check the example", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	s.superviseTodo(ctx, task.ID, "conv1", []string{"Verified"}, 0)
	raised := time.Now().Add(-time.Minute)
	stale := []superviseSignal{
		{Todo: task.ID, Kind: sigWorkerFault, FaultKind: "turn_error", Key: "interrupted", Detail: "Capacity unavailable", At: raised},
		{Todo: task.ID, Kind: sigWorkerFault, FaultKind: supervision.FaultTaskStalled, Key: "stalled:worker offline", Detail: "worker offline", At: raised},
		{Todo: task.ID, Kind: sigWorkerInput, Key: "report-1", Detail: "Halfway through the export.", Report: "progress", At: raised},
	}
	if !s.deliverDigest(ctx, s.settings(ctx), "conv1", stale, "", time.Now()) || s.queuedFor("conv1") != 1 {
		t.Fatal("digest not queued")
	}
	if _, err := runJSON(t, s, "conv1", "task_review", withTodo(task.ID, map[string]any{"wait": map[string]any{"in": "2h", "note": "Look again later"}})); err != nil {
		t.Fatal(err)
	}
	drainQueuedDigest(t, s, f)
	if len(f.notices()) != 0 || s.queuedFor("conv1") != 0 {
		t.Fatalf("stale signals woke Main: %q (queued %d)", f.notices(), s.queuedFor("conv1"))
	}
	question := superviseSignal{Todo: task.ID, Kind: sigWorkerInput, Key: "report-2", Detail: "Which region?", Report: "question", At: raised}
	fresh := superviseSignal{Todo: task.ID, Kind: sigWorkerFault, FaultKind: "turn_error", Key: "interrupted-2", Detail: "Capacity unavailable again", At: time.Now()}
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusWorking})
	if !s.deliverDigest(ctx, s.settings(ctx), "conv1", []superviseSignal{question, fresh}, "", time.Now()) {
		t.Fatal("an unanswered question or a signal raised after the review was pruned")
	}
	drainQueuedDigest(t, s, f)
	if n := f.notices(); len(n) != 1 || !strings.Contains(n[0], "Capacity unavailable again") || !strings.Contains(n[0], "Which region?") {
		t.Fatalf("question and fresh fault: %q", n)
	}
}
