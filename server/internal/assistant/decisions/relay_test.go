package decisions

import (
	"context"
	"testing"
)

func TestWakeTodoTakesTheLiveSupervisorThenTheWorkerThenTheMainConversation(t *testing.T) {
	t.Parallel()
	lead, work := &Session{Machine: "m", ID: "lead"}, &Session{Machine: "m", ID: "work"}
	for _, c := range []struct {
		name   string
		route  TodoRoute
		target string
		to     string
	}{
		{"supervisor", TodoRoute{Found: true, Open: true, Supervisor: lead, Worker: work}, "supervisor", "m/lead"},
		{"worker", TodoRoute{Found: true, Open: true, Worker: work}, "worker", "m/work"},
		{"nobody alive", TodoRoute{Found: true, Open: true}, "main", "main"},
		{"closed to-do keeps the news", TodoRoute{Found: true, Supervisor: lead}, "main", "main"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.host.setTodo("todo_1", c.route)
			target, err := f.d.WakeTodo(context.Background(), "todo_1", "news", "once-1")
			msgs := f.host.messages()
			if err != nil || target != c.target || len(msgs) != 1 || msgs[0].To != c.to || msgs[0].Once != "once-1" {
				t.Fatalf("woke %q %+v (%v), want %s at %s", target, msgs, err, c.target, c.to)
			}
		})
	}
}

func TestDecisionEvidenceAppendsALineAndNamesTheBoundTodo(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	d := f.raise(t, "r", "h", func(in *UpsertRequest) { in.TodoID = "todo_9" })
	todo, err := f.d.DecisionEvidence(ctx, d.ID, "[xa2a_1 · peer:helper · completed] Sent.")
	if err != nil || todo != "todo_9" {
		t.Fatalf("evidence answered %q, %v", todo, err)
	}
	got, err := f.d.Get(ctx, d.ID)
	if err != nil || len(got.Evidence) != 1 || got.Evidence[0].Kind != "a2a" || got.Evidence[0].Note != "[xa2a_1 · peer:helper · completed] Sent." {
		t.Fatalf("evidence is %+v (%v)", got.Evidence, err)
	}
	if _, err := f.d.DecisionEvidence(ctx, "odc_missing", "x"); err == nil {
		t.Fatal("evidence on a decision that does not exist was accepted")
	}
}

func TestSendConversationTypesIntoTheSessionOrTheMainConversation(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	if err := f.d.SendConversation(ctx, "m", "s1", "a", "o1"); err != nil {
		t.Fatal(err)
	}
	if err := f.d.SendConversation(ctx, "", "", "b", "o2"); err != nil {
		t.Fatal(err)
	}
	if err := f.d.NoteTodo(ctx, "todo_1", "line"); err != nil {
		t.Fatal(err)
	}
	msgs := f.host.messages()
	if len(msgs) != 2 || msgs[0].To != "m/s1" || msgs[1].To != "main" || msgs[1].Owner || len(f.host.notes["todo_1"]) != 1 {
		t.Fatalf("sent %+v, notes %v", msgs, f.host.notes)
	}
}
