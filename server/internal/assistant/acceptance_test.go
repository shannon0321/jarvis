package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const deployedReply = "已合入 https://github.com/o/r/pull/9 并已部署到 n37。打开 https://hub.example.com/settings?tab=general 能看到新开关"

// deployedTurn ends the Agent's turn with deployedReply after it reported the work done and live
// (report_to_supervisor's delivery): the report, not the reply's words, says it is deployed.
func deployedTurn(t *testing.T, s *Service, f *fakeHub) {
	t.Helper()
	report := `{"kind":"done","text":"` + deployedReply + `","delivery":"live","pr":"https://github.com/o/r/pull/9"}`
	if _, err := s.reportToSupervisor(context.Background(), "box", "s1", json.RawMessage(report), time.Now()); err != nil && !errors.Is(err, errNoSupervisor) {
		t.Fatal(err)
	}
	agentTurn(s, f, proto.StatusDone, deployedReply, 0)
}

func acceptService(t *testing.T) (*Service, *fakeHub) {
	t.Helper()
	s, f := reportService(t)
	s.ownerVerifiesAll = true
	return s, f
}

func askOf(s *Service, id string) *acceptAsk {
	s.accept.mu.Lock()
	defer s.accept.mu.Unlock()
	a, err := s.readAcceptLocked(context.Background(), id)
	if err != nil || a == nil {
		return nil
	}
	cp := *a
	return &cp
}

func waitAcceptAsk(t *testing.T, s *Service, id string) {
	t.Helper()
	waitFor(t, "the verification ask", func() bool { a := askOf(s, id); return a != nil && !a.AskedAt.IsZero() })
}

func TestUnacceptedInTheMorningBriefing(t *testing.T) {
	s, f := acceptService(t)
	todo := startedTask(t, s, f)
	agentTurn(s, f, proto.StatusWorking, "", 0)
	deployedTurn(t, s, f)
	waitAcceptAsk(t, s, todo.ID)
	ctx := context.Background()
	got := s.briefFactsAt(ctx, time.Now(), "")
	if len(got.Accept) != 1 || got.Changed[todo.ID] != "修登录崩溃" || got.Asks[todo.ID].Link != "https://hub.example.com/settings?tab=general" {
		t.Fatalf("unaccepted %+v, asks %+v", got.Accept, got.Asks)
	}
	sc := snapshotSchedule(s, ctx)
	for i := range sc.tasks {
		if sc.tasks[i].ID == "morning" {
			sc.tasks[i].Time, sc.tasks[i].Enabled = "08:30", true
			sc.tasks[i].Facts = false
		}
	}

	seedSchedule(s, sc)
	if hh, mm := s.briefingClock(ctx); hh != 8 || mm != 30 {
		t.Fatalf("briefing at %d:%02d", hh, mm)
	}
	s.accepted(ctx, todo.ID, "")
	if got := s.awaitingAcceptance(ctx); len(got) != 0 {
		t.Fatalf("still listed after acceptance: %+v", got)
	}
}

func TestAcceptanceAskEndedElsewhere(t *testing.T) {
	cases := []struct {
		name string
		end  func(ctx context.Context, s *Service, id string)
		kept bool
	}{
		{"closed manually", func(_ context.Context, s *Service, id string) {
			done := time.Now()
			todoEdit := s.todos.Edit()
			todoEdit.Item(id).DoneAt, todoEdit.Item(id).DoneBy, todoEdit.Item(id).DoneReason = &done, "", ""
			todoEdit.Close()
		}, false},
		{"closed by a review", func(ctx context.Context, s *Service, id string) {
			if ok, err := s.closeTodo(ctx, id, reviewClose(true, "验收通过"), nil); err != nil || !ok {
				t.Fatalf("review done: %v %v", ok, err)
			}
		}, false},
		{"closed by the auto judge", func(ctx context.Context, s *Service, id string) {
			if ok, err := s.autoDoneTodo(ctx, id, "做完了", time.Now().Add(-time.Minute)); err != nil || !ok {
				t.Fatalf("auto done: %v %v", ok, err)
			}
		}, true},
		{"still open", func(context.Context, *Service, string) {}, true},
	}
	setup := func(t *testing.T) (*Service, string) {
		s, f := acceptService(t)
		todo := startedTask(t, s, f)
		agentTurn(s, f, proto.StatusWorking, "", 0)
		deployedTurn(t, s, f)
		waitAcceptAsk(t, s, todo.ID)
		return s, todo.ID
	}
	for _, c := range cases {
		t.Run(c.name+" sweep", func(t *testing.T) {
			ctx := context.Background()
			s, id := setup(t)
			c.end(ctx, s, id)
			s.retryAcceptance(time.Now())
			if c.kept {
				if askOf(s, id) == nil {
					t.Fatal("active ask was dropped")
				}
			} else if td := onlyTodo(s); td.DoneAt == nil || td.DoneBy == managerstore.DoneByAuto ||
				askOf(s, id) != nil || s.accepted(ctx, id, "") {
				t.Fatalf("ended task was not cleaned: task=%+v ask=%v", td, askOf(s, id) != nil)
			}
		})
		t.Run(c.name+" briefing", func(t *testing.T) {
			ctx := context.Background()
			s, id := setup(t)
			c.end(ctx, s, id)
			total := len(s.awaitingAcceptance(ctx))
			if (total == 1) != c.kept {
				t.Fatalf("total=%d want a briefing row=%v", total, c.kept)
			}
		})
	}
}

func TestAcceptanceSweepKeepsANewRound(t *testing.T) {
	ctx := context.Background()
	s, f := acceptService(t)
	todo := startedTask(t, s, f)
	agentTurn(s, f, proto.StatusWorking, "", 0)
	deployedTurn(t, s, f)
	waitAcceptAsk(t, s, todo.ID)
	first := askOf(s, todo.ID)
	fired := false
	s.acceptSweepHook = func(id string) {
		if fired || id != todo.ID {
			return
		}
		fired = true
		s.askAcceptance(onlyTodo(s), first.MachineID, first.SessionID, deployedReply)
	}
	s.autoDoneTodo(ctx, todo.ID, "做完了", time.Now().Add(-time.Minute))
	s.reopenTodo(ctx, todo.ID)
	start := time.Now()
	s.retryAcceptance(start)
	if a := askOf(s, todo.ID); a == nil || !a.AskedAt.After(start) {
		t.Fatalf("the new round's ask was dropped: %+v", a)
	}
	if rows := s.awaitingAcceptance(ctx); len(rows) != 1 {
		t.Fatalf("the new round is not listed: %+v", rows)
	}
}

// acceptFor is the todo whose "Please verify" card message id is (or the thread it is in), "" when none; earlier when the card
// is one of an earlier round of that task (Earlier).
func (s *Service) acceptFor(ids ...string) (todo string, earlier bool) {
	b := &s.accept
	b.mu.Lock()
	defer b.mu.Unlock()
	asks, err := s.activeAcceptLocked(context.Background())
	if err != nil {
		return "", false
	}
	for todo, a := range asks {
		for _, id := range ids {
			if id != "" && slices.Contains(a.Messages, id) {
				return todo, false
			}
		}
	}
	for todo, a := range asks {
		for _, id := range ids {
			if id != "" && slices.Contains(a.Earlier, id) {
				return todo, true
			}
		}
	}
	return "", false
}
