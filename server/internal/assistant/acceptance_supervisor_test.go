package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func deployedForReview(t *testing.T, s *Service, f *fakeHub, todo string) {
	t.Helper()
	s.ownerVerifiesAll = true
	agentTurn(s, f, proto.StatusWorking, "", 0)
	deployedTurn(t, s, f)
	waitFor(t, "the verification ask", func() bool { a := askOf(s, todo); return a != nil && !a.AskedAt.IsZero() })
	f.judge = `{"verdict":"done","reason":"已部署"}`
	agentTurn(s, f, proto.StatusWorking, "", 0)
	deployedTurn(t, s, f)
	waitFor(t, "the review", func() bool { return todoNow(s, todo).Supervision.State == reviewPending })
}

func waitingForOwner(s *Service) int {
	ctx := context.Background()
	return len(s.awaitingAcceptance(ctx))
}

func TestSupervisorAcceptedPassesPleaseVerify(t *testing.T) {
	s, f, todo := conclusionService(t, false)
	deployedForReview(t, s, f, todo.ID)
	res := reviewVerb(t, s, todo.ID, map[string]any{"accept": map[string]any{"evidence": []map[string]any{
		{"criterion": 1, "proof": "https://github.com/o/r/pull/9 merged"},
		{"criterion": 2, "proof": "both screenshots verified"},
	}}})
	if !strings.Contains(res, "marked verified by you") {
		t.Fatalf("the review's answer: %s", res)
	}
	a := askOf(s, todo.ID)
	if a == nil || a.AcceptedAt.IsZero() || !a.BySupervisor {
		t.Fatalf("ask %+v", a)
	}
	if n := waitingForOwner(s); n != 0 {
		t.Fatalf("%d waiting for the owner", n)
	}
	if got := todoNow(s, todo.ID); got.Stage != "verify" {
		t.Fatalf("stage %q", got.Stage)
	}
}

func TestSupervisedBacklogIsPassedBySweep(t *testing.T) {
	s, f, todo := conclusionService(t, false)
	deployedForReview(t, s, f, todo.ID)
	reviewVerb(t, s, todo.ID, acceptArgs(todoNow(s, todo.ID)))
	s.accept.mu.Lock()
	s.accept.asks[todo.ID].AcceptedAt, s.accept.asks[todo.ID].BySupervisor = time.Time{}, false
	s.accept.mu.Unlock()
	if n := waitingForOwner(s); n != 1 {
		t.Fatalf("%d waiting before the sweep", n)
	}
	s.verifySupervisedAsks(context.Background())
	if a := askOf(s, todo.ID); a == nil || a.AcceptedAt.IsZero() || !a.BySupervisor {
		t.Fatalf("ask %+v", a)
	}
	if n := waitingForOwner(s); n != 0 {
		t.Fatalf("%d waiting after the sweep", n)
	}
}

// Each review state only older builds stored loads as a review that waits for the supervisor, who is told once; what an
// older build asked the owner is withdrawn, and the stored row heals.
func TestALegacyReviewStateReturnsToItsSupervisorOnce(t *testing.T) {
	for _, state := range []string{"needs_user", "user_check", "timed_out", "timeout_closing"} {
		t.Run(state, func(t *testing.T) {
			ctx, store := t.Context(), todoTestDB(t)
			s, f, todo := newSupervisedServiceOn(t, store)
			deployedForReview(t, s, f, todo.ID)
			// The first manager is done before the next one opens its store: it would write its own outbox over it.
			waitFor(t, "the first manager's outbox to empty", func() bool { return len(storedSupervisePending(t, s)) == 0 })
			holdDigests(s)
			if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool { v.State = state; return true }); err != nil {
				t.Fatal(err)
			}
			for restart := range 2 {
				restarted := newServiceOn(t, f, store)
				setSettings(t, restarted, func(v *Settings) { v.Main = "conv1" })
				holdDigests(restarted)
				if err := restarted.ensureTodosLoaded(ctx); err != nil {
					t.Fatal(err)
				}
				id := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped}.id()
				told := func() bool { _, ok := storedSupervisePending(t, restarted)[id]; return ok }
				if restart == 0 { // the service may have begun the load itself, and tells last
					waitFor(t, "the supervisor told of the old state", told)
				}
				got := todoNow(restarted, todo.ID)
				if got.DoneAt != nil || got.Supervision.State != reviewPending || got.Supervision.PendingSince == nil && restart == 0 {
					t.Fatalf("restart %d: %+v", restart, got.Supervision)
				}
				rows, err := store.ListTodoSupervision(ctx)
				if err != nil || len(rows) != 1 || rows[0].State != reviewPending {
					t.Fatalf("restart %d: the stored row did not heal: %+v, %v", restart, rows, err)
				}
				if n := waitingForOwner(restarted); n != 0 {
					t.Fatalf("restart %d: %d old questions still wait for the owner", restart, n)
				}
				if restart == 1 && told() {
					t.Fatal("told again after the next restart")
				}
				if restart == 0 { // the signal goes out before the next restart
					restarted.supervise.mu.Lock()
					restarted.forgetSupervisePending(id)
					restarted.supervise.mu.Unlock()
				}
			}
		})
	}
}

func TestSupervisorAcceptsBigFeatureWithoutOwnerPass(t *testing.T) {
	s, f, todo := conclusionService(t, false)
	todoEdit := s.todos.Edit()
	todoEdit.Item(todo.ID).Priority = "high"
	todoEdit.Close()
	deployedForReview(t, s, f, todo.ID)
	reviewVerb(t, s, todo.ID, acceptArgs(todoNow(s, todo.ID)))
	if got := todoNow(s, todo.ID); got.DoneAt == nil || waitingForOwner(s) != 0 {
		t.Fatalf("verified task still awaits the owner: %+v", got)
	}
	if ask := askOf(s, todo.ID); ask == nil || ask.AcceptedAt.IsZero() || !ask.BySupervisor {
		t.Fatalf("the supervisor's verification did not pass the prior ask: %+v", ask)
	}
}

func TestUnsupervisedTaskStillAsksTheOwner(t *testing.T) {
	s, f := acceptService(t)
	todo := startedTask(t, s, f)
	if todo.Supervision != nil && todo.Supervision.Supervisor != "" {
		t.Fatalf("the task has a supervisor: %+v", todo.Supervision)
	}
	agentTurn(s, f, proto.StatusWorking, "", 0)
	deployedTurn(t, s, f)
	waitAcceptAsk(t, s, todo.ID)
	ctx := context.Background()
	if ok, err := s.autoDoneTodo(ctx, todo.ID, "做完了", time.Now().Add(-time.Minute)); err != nil || !ok {
		t.Fatalf("auto done: %v %v", ok, err)
	}
	s.verifySupervisedAsks(ctx)
	if a := askOf(s, todo.ID); a == nil || !a.AcceptedAt.IsZero() || a.BySupervisor {
		t.Fatalf("ask %+v", a)
	}
	if n := waitingForOwner(s); n != 1 {
		t.Fatalf("%d waiting for the owner", n)
	}
}
