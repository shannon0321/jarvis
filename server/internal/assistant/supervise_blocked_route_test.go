package assistant

import (
	"strings"
	"testing"
	"time"
)

// A worker's own blocked report is judged like its stop: with automatic supervision it starts (or reaches) the
// request's supervisor Agent, which checks it before Main hears of it, instead of reaching Main directly first.
func TestAWorkersBlockGoesToItsSupervisorAgentNotStraightToMain(t *testing.T) {
	s, f, todo := autoRequest(t)
	if !s.autoJudgment(superviseSignal{Kind: sigWorkerInput, Report: upReportBlocked}) ||
		s.autoJudgment(superviseSignal{Kind: sigWorkerInput, Report: upReportBlocked, SupervisorUp: true}) ||
		s.autoJudgment(superviseSignal{Kind: sigWorkerInput, Report: upReportProgress}) {
		t.Fatal("only a worker's own block is judged by the supervisor Agent first")
	}
	if _, err := s.reportToSupervisor(t.Context(), "box", "s1", mustJSON(map[string]any{"kind": "blocked", "text": "BLOCKED_ON_MISSING_TOKEN"}), time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the supervisor Agent", func() bool { _, ok := supervisorAgentOf(s, todo.ID); return ok })
	lead, _ := supervisorAgentOf(s, todo.ID)
	listAutoAgents(s, f)
	waitFor(t, "the block in the supervisor's session", func() bool { return strings.Contains(toSession(f, lead), "BLOCKED_ON_MISSING_TOKEN") })
	if got := f.notices(); len(got) != 0 {
		t.Fatalf("Main was told the block before its supervisor checked it: %q", got)
	}
}

// A task Main parked (task_review wait) stays Main's: no supervisor Agent adopts it later from a stop or a fault.
func TestAParkedTaskIsNotAdoptedByAnAutomaticSupervisor(t *testing.T) {
	s, _, todo := autoRequest(t)
	if !s.canAutoSupervise(todoNow(s, todo.ID)) {
		t.Fatal("the fixture's task should be eligible before it is parked")
	}
	now := time.Now().UTC()
	if _, _, err := s.updateSupervision(t.Context(), todo.ID, func(v *Supervision) bool {
		v.State, v.Reviews = reviewParked, append(v.Reviews, TaskReview{At: now, Verdict: reviewParked, Reviewer: "conv1"})
		return true
	}); err != nil {
		t.Fatal(err)
	}
	parked := todoNow(s, todo.ID)
	if s.canAutoSupervise(parked) {
		t.Fatal("a parked task was eligible for an automatic supervisor")
	}
	if take, _ := s.adoptable(t.Context(), parked, "conv1", parked.ID, 0); len(take) != 0 {
		t.Fatalf("a parked task was adoptable: %v", take)
	}
}

// When Main parked a supervised task, a supervisor Agent's later report of a block is noted on the to-do instead of
// waking Main again, and opens no escalation that would refuse Main's wait.
func TestASupervisorsBlockOnATaskMainParkedDoesNotWakeMainAgain(t *testing.T) {
	s, _, root, _ := escalatingLeader(t)
	now := time.Now().UTC()
	if _, _, err := s.updateSupervision(t.Context(), root.ID, func(v *Supervision) bool {
		v.State, v.Reviews = reviewParked, append(v.Reviews, TaskReview{At: now, Verdict: reviewParked, Reviewer: root.Origin})
		return true
	}); err != nil {
		t.Fatal(err)
	}
	before := pendingSignals(s)
	res, err := s.reportToOrigin(t.Context(), "box", "s1", upReportBlocked, "SAME_BLOCK_AGAIN", nil, now)
	if err != nil || !strings.Contains(res, "is not woken again") {
		t.Fatalf("report: %q %v", res, err)
	}
	if got := pendingSignals(s); got != before {
		t.Fatalf("a parked block queued %d signal(s) for Main", got-before)
	}
	if cur := todoNow(s, root.ID); cur.Supervision.Escalation != nil || cur.Supervision.Progress == nil || !strings.Contains(cur.Supervision.Progress.Text, "SAME_BLOCK_AGAIN") {
		t.Fatalf("the block was escalated or not noted: %+v %+v", cur.Supervision.Escalation, cur.Supervision.Progress)
	}
	if res, err := s.reportToOrigin(t.Context(), "box", "s1", upReportQuestion, "A new question for Main", nil, now.Add(time.Second)); err != nil || pendingSignals(s) == before {
		t.Fatalf("a question still has to reach Main: %q %v", res, err)
	}
}
