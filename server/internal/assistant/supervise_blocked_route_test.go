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

// A task that waits for something outside starts no supervisor Agent by itself. Its next signal does, and the Agent takes
// it over with the wait and the check it has.
func TestAParkedTaskKeepsItsWaitWhenItsSupervisionChangesHands(t *testing.T) {
	s, f, todo := autoRequest(t)
	until := time.Now().Add(3 * time.Hour).UTC().Truncate(time.Second)
	if _, _, err := s.updateSupervision(t.Context(), todo.ID, func(v *Supervision) bool {
		v.State, v.NextCheckAt = reviewParked, &until
		v.Reviews = append(v.Reviews, TaskReview{At: time.Now().UTC(), Verdict: reviewParked, Reviewer: "conv1", Until: until, WaitingOn: "outside", Reason: "the security scan"})
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if s.reseat(t.Context(), "", ""); s.taskStarting.Load() != 0 || f.agentCount() != 1 {
		t.Fatal("a supervisor Agent was started for a task nobody has to look at")
	}
	if !s.superviseAuto(t.Context(), superviseSignal{Todo: todo.ID, Kind: sigCheckDue, Key: "check@1"}) {
		t.Fatal("its signal does not wait for the supervisor Agent")
	}
	waitFor(t, "the supervisor Agent", func() bool { return isMemberSupervised(todoNow(s, todo.ID)) })
	v := todoNow(s, todo.ID).Supervision
	if p := v.Parking(); p == nil || !p.Until.Equal(until) || v.NextCheckAt == nil || !v.NextCheckAt.Equal(until) {
		t.Fatalf("the wait was lost: %+v", v)
	}
	if first := startsOf(f)[len(startsOf(f))-1]["prompt"].(string); !strings.Contains(first, "waits until") || !strings.Contains(first, "the security scan") {
		t.Fatalf("the supervisor is not told what it waits for:\n%s", first)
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
	res, err := s.reportToOrigin(t.Context(), "box", "s1", root.ID, upReportBlocked, "SAME_BLOCK_AGAIN", nil, now)
	if err != nil || !strings.Contains(res, "is not woken again") {
		t.Fatalf("report: %q %v", res, err)
	}
	if got := pendingSignals(s); got != before {
		t.Fatalf("a parked block queued %d signal(s) for Main", got-before)
	}
	if cur := todoNow(s, root.ID); cur.Supervision.Escalation != nil || cur.Supervision.Progress == nil || !strings.Contains(cur.Supervision.Progress.Text, "SAME_BLOCK_AGAIN") {
		t.Fatalf("the block was escalated or not noted: %+v %+v", cur.Supervision.Escalation, cur.Supervision.Progress)
	}
	if res, err := s.reportToOrigin(t.Context(), "box", "s1", root.ID, upReportQuestion, "A new question for Main", nil, now.Add(time.Second)); err != nil || pendingSignals(s) == before {
		t.Fatalf("a question still has to reach Main: %q %v", res, err)
	}
}
