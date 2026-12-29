package assistant

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// pushedMover reads the row sent to the web, including any roll-up of the goal.
func pushedMover(t *testing.T, s *Service, id string) string {
	t.Helper()
	rows, _, err := s.todoRows(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.ID == id {
			var row listedTodo
			if err := json.Unmarshal(r.Row, &row); err != nil {
				t.Fatal(err)
			}
			return row.View.NextActor
		}
	}
	t.Fatalf("missing web row %s", id)
	return ""
}

func TestStoppedRolloutAfterMainClosesTheClick(t *testing.T) {
	ctx := t.Context()
	s, f, root, _ := seatRequest(t, nil)
	var logs logBuffer
	s.logf = logs.logf
	freezeDigestTimers(ctx, s)
	verify := planWithTool(t, s, f, part(root.ID, "verify", nil))
	workerFinishes(t, s, f, verify.ID)
	click := planWithTool(t, s, f, part(root.ID, "confirm", nil))
	reservePiece(s, click.ID)
	_, lead := attach(t, s, f, root.ID)
	// The preceding delivery consumed the supervisor's scheduled check.
	if _, _, err := s.updateSupervision(ctx, verify.ID, func(v *Supervision) bool {
		v.NextCheckAt, v.CheckNote = nil, ""
		return true
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	f.setSessions("box", workerRow(lead, proto.StatusIdle, now), workerRow(verify.Agents[0], proto.StatusIdle, now), workerRow(click.Agents[0], proto.StatusIdle, now))
	// Settle the confirmation worker through the same node turn-end path as agentTurn.
	s.taskTurnEnded(ctx, "box", click.Agents[0].SessionID)
	if todoNow(s, click.ID).ReviewState() != reviewPending {
		t.Fatal("confirmation worker did not deliver")
	}
	s.sendDigest(ctx)
	leadAccepts(t, s, lead, click.ID)
	s.sendDigest(ctx)
	if got := pushedMover(t, s, click.ID); got != "main" {
		t.Errorf("verified click is with %q, want main", got)
	}
	before := len(sendsTo(f, "box", lead.SessionID))
	mainAcceptsVerified(t, s, click.ID)
	s.sendDigest(ctx)
	got := sendsTo(f, "box", lead.SessionID)[before:]
	if len(got) != 1 || !hasSignal(got[0], sigAccepted) || !strings.Contains(got[0], click.ID) {
		t.Fatalf("handoff = %q", got)
	}
	if got := pushedMover(t, s, verify.ID); got != "supervisor" {
		t.Fatalf("remaining review is with %q", got)
	}
	// The handoff arrived but nothing changed. The supervisor ended its turn and Main stayed silent.
	s.TurnEnded(ctx, SessionRef{MachineID: "box", SessionID: lead.SessionID})
	start := time.Now()
	for elapsed := superviseTick; elapsed <= 2*time.Minute; elapsed += superviseTick {
		s.superviseWatch(ctx, start.Add(elapsed))
		if elapsed == supervision.StallGrace && !strings.Contains(logs.String(), "seat=box/"+lead.SessionID) {
			t.Error("turn end did not start the grace period")
		}
	}
	if _, stalled := s.supervise.stalls.Of(verify.ID); !stalled {
		v := todoNow(s, verify.ID).Supervision
		t.Errorf("an owed review hid the stall: state=%s, check=%v, run=%v, pending=%v", v.State, v.NextCheckAt, v.RunStartedAt, stopPending(s, verify.ID))
	}
	if !strings.Contains(logs.String(), "seat=box/"+lead.SessionID+" todos="+verify.ID+" level=1") {
		t.Errorf("no count within two minutes: %s", logs.String())
	}
	for i := 1; i <= 5; i++ {
		s.superviseWatch(ctx, start.Add(supervision.StallGrace+time.Duration(i)*supervision.StallRecoverWithin))
	}
	assertReminderCounts(t, logs.String(), verify.ID, "box/"+lead.SessionID, "main")
	if st, _ := s.supervise.stalls.Of(verify.ID); st.Escalated {
		t.Error("counting marked an undelivered escalation as sent")
	}
	if len(pendingFaults(s, verify.ID)) != 0 || len(sendsTo(f, "box", lead.SessionID)) != before+1 {
		t.Error("counting delivered an extra reminder")
	}
}

func TestMainOwesASubmittedGoalAfterItsTurn(t *testing.T) {
	ctx := t.Context()
	s, f := newQuietService(t)
	var logs logBuffer
	s.logf = logs.logf
	freezeDigestTimers(ctx, s)
	goal := planWithTool(t, s, f, map[string]any{"title": "Rollout", "prompt": "Confirm rollout", "machine": "box", "cwd": "/code", "done_when": []string{"Confirmed"}})
	lead := TodoAgent{MachineID: "box", SessionID: "lead"}
	if err := s.linkTodoAgentWithSource(ctx, goal.ID, "box", "lead", "Supervisor", "/work", "codex", "", sourceLeader, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.updateSupervision(ctx, goal.ID, func(v *Supervision) bool { v.Supervisor = "box/lead"; return true }); err != nil {
		t.Fatal(err)
	}
	f.setSessions("box", workerRow(lead, proto.StatusIdle, time.Now()), workerRow(goal.Agents[0], proto.StatusIdle, time.Now()))
	leadAccepts(t, s, lead, goal.ID)
	s.sendDigest(ctx)
	if got := pushedMover(t, s, goal.ID); got != "main" {
		t.Errorf("submitted goal is with %q, want main", got)
	}
	s.TurnEnded(ctx, SessionRef{MachineID: "server", SessionID: "conv1"})
	now := time.Now().Add(supervision.StallGrace)
	for i := range 5 {
		s.superviseWatch(ctx, now.Add(time.Duration(i)*supervision.StallRecoverWithin))
	}
	assertReminderCounts(t, logs.String(), goal.ID, "main")
	if len(pendingFaults(s, goal.ID)) != 0 {
		t.Error("sent a reminder while counting")
	}
}

func assertReminderCounts(t *testing.T, logs, id string, seats ...string) {
	t.Helper()
	var got, want []string
	for line := range strings.SplitSeq(logs, "\n") {
		if entry, ok := strings.CutPrefix(line, "supervise: would remind "); ok && strings.Contains(entry, id) {
			got = append(got, entry)
		}
	}
	for _, seat := range seats {
		for level := 1; level <= 2; level++ {
			want = append(want, fmt.Sprintf("seat=%s todos=%s level=%d", seat, id, level))
		}
	}
	want = append(want, "seat=owner todos="+id+" level=1")
	if !slices.Equal(got, want) {
		t.Errorf("reminders = %v, want %v", got, want)
	}
}

func TestOnlyAnIdleScheduledSeatWithoutAMessageIsCounted(t *testing.T) {
	ctx := t.Context()
	s, f := newQuietService(t)
	var logs logBuffer
	s.logf = logs.logf
	freezeDigestTimers(ctx, s)
	seat := proto.Session{SessionID: "routine", MachineID: "server", Assistant: true, Status: proto.StatusWorking}
	f.known[seat.SessionID] = true
	f.setSessions("server", seat)
	s.originSet(ctx, "server", seat.SessionID, OriginTask, "routine-1", "")
	goal, err := s.createTaskTodo(ctx, "Check report", "Verify the report", seat.SessionID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.superviseTodo(ctx, goal.ID, seat.SessionID, []string{"Verified"}, 0); err != nil {
		t.Fatal(err)
	}
	s.reviewStoppedWorkers(ctx, todoNow(s, goal.ID))
	start := time.Now()
	count := func(after time.Duration) { s.countNextMoves(ctx, start.Add(after), machineSessions{}) }
	count(0)
	count(supervision.StallGrace)
	seat.Status = proto.StatusIdle
	f.setSessions("server", seat)
	g := superviseSignal{Todo: goal.ID, Kind: sigParentCloseout, Key: "closed"}
	b := &s.supervise
	b.mu.Lock()
	b.Pending = map[string]superviseSignal{g.id(): g}
	b.mu.Unlock()
	count(2 * supervision.StallGrace)
	b.mu.Lock()
	b.InFlight, b.Pending = b.Pending, nil
	b.mu.Unlock()
	count(3 * supervision.StallGrace)
	b.mu.Lock()
	b.InFlight = nil
	b.mu.Unlock()
	if strings.Contains(logs.String(), "would remind") {
		t.Fatalf("busy seat or message on the way: %s", logs.String())
	}
	count(4 * supervision.StallGrace)
	if !strings.Contains(logs.String(), "seat=routine todos="+goal.ID+" level=1") {
		t.Fatalf("scheduled seat did not receive the count: %s", logs.String())
	}
}
