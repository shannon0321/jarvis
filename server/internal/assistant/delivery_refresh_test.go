package assistant

import (
	"context"
	"strings"
	"testing"
	"time"
)

func checkDeliveryApproval(t *testing.T, s *Service, id, state, gate, unblock string) {
	t.Helper()
	ctx := context.Background()
	list, err := s.listedTodosOf(ctx, false, map[string]bool{id: true})
	if err != nil || len(list) != 1 {
		t.Fatalf("read task: %d rows, %v", len(list), err)
	}
	if d := list[0].Delivery; d == nil || d.State != state || d.Gate != gate || d.Unblock != unblock {
		t.Errorf("delivery in the task list = %+v, want %s / %q / %s", d, state, gate, unblock)
	}
	if gate != "" && list[0].DoneAt == nil && !strings.Contains(deliverySummary(todoNow(s, id)), gate) {
		t.Errorf("task summary is missing the current gate %q", gate)
	}
}

func TestDeliveryApprovalFollowsPark(t *testing.T) {
	for _, tc := range []struct{ waitingOn, source, reason string }{
		{parkExternalEvent, "https://example.com/releases/42", "Wait for the build to become available"},
		{parkDate, "", "Wait for the scheduled release window"},
	} {
		t.Run(tc.waitingOn, func(t *testing.T) {
			s, _, task := newSupervisedService(t)
			ctx, now := context.Background(), time.Now()
			const oldGate = "Approve the release"
			s.setTaskDelivery(ctx, task.ID, TodoDelivery{State: deliveryPR, Gate: oldGate, Unblock: unblockUser, At: now})
			checkDeliveryApproval(t, s, task.ID, deliveryPR, oldGate, unblockSupervisor) // its supervisor reads it first (#13191)
			wait := map[string]any{"for": tc.reason, "until": now.Add(time.Hour).Format(time.RFC3339)}
			if tc.source != "" {
				wait["source"] = tc.source
			}
			if _, err := reviewErr(s, task.ID, map[string]any{"wait": wait}); err != nil {
				t.Fatal(err)
			}
			checkDeliveryApproval(t, s, task.ID, deliveryPR, tc.reason, unblockOther)
		})
	}
}

func TestDeliveryApprovalFollowsRework(t *testing.T) {
	s, f, task := newSupervisedService(t)
	ctx := context.Background()
	waitsForReview(t, s, f, task.ID, "The revised checks are ready for review.")
	const oldGate = "Approve the revised checks"
	s.setTaskDelivery(ctx, task.ID, TodoDelivery{State: deliveryPR, Gate: oldGate, Unblock: unblockUser, At: time.Now().Add(-time.Hour)})
	checkDeliveryApproval(t, s, task.ID, deliveryPR, oldGate, unblockSupervisor) // its supervisor reads it first (#13191)

	reviewTask(t, s, task.ID, reworkOneGap(task.ID, "Add coverage for delayed replies"))
	cur := todoNow(s, task.ID)
	if cur.Supervision.State != reviewRework || listedAsk(t, s, task.ID) != nil {
		t.Fatalf("expected rework with no owner decision: %+v", cur.Supervision)
	}
	checkDeliveryApproval(t, s, task.ID, deliveryPR, "", unblockAgent)
	if summary := deliverySummary(cur); strings.Contains(summary, oldGate) {
		t.Errorf("task summary still shows the previous gate: %q", summary)
	}

	// A later round can renew the same hold without changing what it asks the owner to do.
	s.setTaskDelivery(ctx, task.ID, TodoDelivery{State: deliveryPR, Gate: oldGate, Unblock: unblockUser, At: time.Now()})
	checkDeliveryApproval(t, s, task.ID, deliveryPR, oldGate, unblockSupervisor) // its supervisor reads it first (#13191)
}

// A recorded hold keeps the actor it was recorded with: its gate's words never make it someone else's.
func TestDeliveryApprovalKeepsRecordedActor(t *testing.T) {
	s, _, task := newSupervisedService(t)
	const gate = "等部署集成 Agent 实测"
	s.setTaskDelivery(context.Background(), task.ID, TodoDelivery{State: deliveryMerged, Gate: gate, Unblock: unblockUser, At: time.Now()})
	checkDeliveryApproval(t, s, task.ID, deliveryMerged, gate, unblockSupervisor)
}
