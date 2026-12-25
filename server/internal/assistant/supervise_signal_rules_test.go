package assistant

import (
	"context"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestWorkerInputSurvivesReviewUntilTheTaskCloses(t *testing.T) {
	s, _, todo := newSupervisedService(t)
	holdDigest(s)
	ctx := t.Context()
	reportedAt := time.Now().Add(-time.Minute)
	reports := []superviseSignal{
		{Todo: todo.ID, Kind: sigWorkerInput, Report: upReportQuestion, Key: "question", Detail: "Which release?", At: reportedAt},
		{Todo: todo.ID, Kind: sigWorkerInput, Report: upReportBlocked, Key: "blocked", Detail: "Waiting for a decision.", At: reportedAt},
	}
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
		v.Reviews = append(v.Reviews, TaskReview{At: time.Now(), Verdict: reviewRework})
		return true
	}); err != nil {
		t.Fatal(err)
	}
	for _, g := range reports {
		if _, ok := s.digestEntry(ctx, g, ""); !ok {
			t.Fatalf("an open task's %s report was dropped after rework", g.Report)
		}
	}
	if ok, err := s.closeTodo(ctx, todo.ID, reviewClose(false, "Work cancelled"), nil); err != nil || !ok {
		t.Fatalf("close: %v, %v", ok, err)
	}
	for _, g := range reports {
		if _, ok := s.digestEntry(ctx, g, ""); ok {
			t.Fatalf("a closed task's %s report was still active", g.Report)
		}
	}
}

// Steering leaves report evidence and pending requests intact.
func TestSteeringDoesNotRewriteOutstandingReports(t *testing.T) {
	kinds := []string{upReportQuestion, upReportBlocked}
	kept := func(s *Service, todo, session, kind string, at time.Time) bool {
		g := superviseSignal{Todo: todo, Kind: sigWorkerInput, Report: kind, Key: kind, Detail: "words", At: at, Session: session}
		_, ok := s.digestEntry(context.Background(), g, "")
		return ok
	}
	check := func(t *testing.T, s *Service, todo, member string, reportedAt time.Time, message func()) {
		t.Helper()
		for _, kind := range kinds {
			if !kept(s, todo, member, kind, reportedAt) {
				t.Fatalf("%s report dropped before any message", kind)
			}
		}
		message()
		for _, kind := range kinds {
			if !kept(s, todo, member, kind, reportedAt) {
				t.Errorf("%s report was dropped after the supervisor sent a message", kind)
			}
			if !kept(s, todo, "another-member", kind, reportedAt) {
				t.Errorf("%s report of another member dropped by a message to %s", kind, member)
			}
			if !kept(s, todo, member, kind, time.Now().Add(time.Minute)) {
				t.Errorf("%s report made after the message was dropped", kind)
			}
		}
	}
	t.Run("supervisor Agent", func(t *testing.T) {
		s, f, todo, lead := uplinkRequest(t)
		holdDigest(s)
		member := todo.Agents[0].SessionID
		reportedAt := time.Now().Add(-time.Minute)
		check(t, s, todo.ID, member, reportedAt, func() {
			if res := leadCall(s, lead, "agent_send", map[string]any{"todo_id": todo.ID, "text": "use the second branch"}); res.IsError {
				t.Fatalf("agent_send: %+v", res)
			}
			waitFor(t, "the message", func() bool { return len(deliveredTo(f, member)) == 1 })
		})
	})
	t.Run("supervising conversation", func(t *testing.T) {
		s, f, todo := newSupervisedService(t)
		holdDigest(s)
		member := todo.Agents[0].SessionID
		reportedAt := time.Now().Add(-time.Minute)
		f.setSessions("box", proto.Session{SessionID: member, MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusIdle, UpdatedAt: time.Now()})
		check(t, s, todo.ID, member, reportedAt, func() {
			// What agent_send does for a conversation: the supervisory action, then the write to the node.
			ctx, err := s.supervisoryAction(context.Background(), "server", "conv1", "box", member)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.call(ctx, "box", DeviceSessionSend, map[string]any{"session_id": member, "text": "use the second branch"}, nil); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the message", func() bool { return len(deliveredTo(f, member)) == 1 })
		})
	})
}

// holdDigest keeps every gathered signal from coming due while the test looks.
func holdDigest(s *Service) {
	p := s.superviseTimes
	p.gather, p.completion = time.Hour, time.Hour
	setSuperviseTimingsForTest(s, p)
}

func TestSupervisorProgressDoesNotWakeOrigin(t *testing.T) {
	s, f, todo, lead := uplinkRequest(t)
	before := len(f.notices())
	if res := leadCall(s, lead, "report_to_supervisor", map[string]any{"kind": "progress", "text": "Review is underway."}); res.IsError {
		t.Fatalf("supervisor progress: %+v", res)
	}
	current := todoNow(s, todo.ID)
	if progress := current.Supervision.Progress; progress == nil || progress.Kind != upReportProgress {
		t.Fatalf("progress was not recorded on the task: %+v", progress)
	}
	s.sendDigest(t.Context())
	if len(f.notices()) != before {
		t.Fatalf("supervisor progress woke the originating conversation: %v", f.notices())
	}
}
