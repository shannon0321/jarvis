package decisions

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func codeOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func TestTheSameStateHashWritesNothingTellsNobodyAndWakesNobody(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	first := f.raise(t, "r-1", "sha256:a", nil)
	writes, changes := f.store.writes(), f.changed()
	for range 3 {
		res, err := f.d.Upsert(ctx, "release-radar", "r-1", UpsertRequest{StateHash: "sha256:a", Card: approvalCard("other text")})
		if err != nil {
			t.Fatal(err)
		}
		if res.Changed || res.Created || res.Decision.ID != first.ID || res.Decision.Card.Title != "Release r-1" {
			t.Fatalf("a refresh with the same hash moved the decision: %+v", res)
		}
	}
	if f.store.writes() != writes || f.changed() != changes || len(f.host.messages()) != 0 {
		t.Fatalf("refresh wrote %d transactions, told the apps %d times, sent %d messages",
			f.store.writes()-writes, f.changed()-changes, len(f.host.messages()))
	}
}

func TestAChangedStateHashUpdatesTheSameCardInPlace(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	first := f.raise(t, "r-1", "h1", nil)
	res, err := f.d.Upsert(ctx, "release-radar", "r-1", UpsertRequest{StateHash: "h2", Card: approvalCard("Release r-1 (node 2)")})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || res.Created || res.Decision.ID != first.ID || res.Decision.State != StatePending ||
		res.Decision.Card.Title != "Release r-1 (node 2)" || res.Decision.StateHash != "h2" {
		t.Fatalf("the refresh did not update the card in place: %+v", res)
	}
	list, _ := f.d.List(ctx)
	if len(list) != 1 {
		t.Fatalf("the refresh made a second card: %d", len(list))
	}
}

func TestAPickOnAnOutdatedCardIsRefusedWithTheCurrentOne(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	shown := f.raise(t, "r-1", "h1", nil)
	f.raise(t, "r-1", "h2", nil)
	_, err := f.d.Resolve(ctx, ResolveRequest{ID: shown.ID, ActionID: "approve", ExpectedStateHash: shown.StateHash})
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeStateChanged || e.Decision == nil || e.Decision.StateHash != "h2" {
		t.Fatalf("an outdated pick got %v", err)
	}
	if got, _ := f.d.Get(ctx, shown.ID); got.State != StatePending {
		t.Fatalf("the refused pick moved the decision to %s", got.State)
	}
	f.d.Deliver(ctx)
	if n := len(f.host.messages()); n != 0 {
		t.Fatalf("a refused pick woke %d conversations", n)
	}
}

func TestConcurrentPicksOnOneCardLetExactlyOneThrough(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	d := f.raise(t, "r-1", "h1", nil)
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok, notPending := 0, 0
	for i := range 8 {
		wg.Go(func() {
			action := []string{"approve", "reject"}[i%2]
			_, err := f.d.Resolve(ctx, ResolveRequest{ID: d.ID, ActionID: action, ExpectedStateHash: d.StateHash})
			mu.Lock()
			defer mu.Unlock()
			switch codeOf(err) {
			case "":
				ok++
			case CodeNotPending:
				notPending++
			default:
				t.Errorf("unexpected refusal: %v", err)
			}
		})
	}
	wg.Wait()
	if ok != 1 || notPending != 7 {
		t.Fatalf("%d picks went through, %d were refused", ok, notPending)
	}
}

func TestConcurrentRaisesOfOneKeyMakeOneCard(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := f.d.Upsert(ctx, "release-radar", "same", UpsertRequest{StateHash: "h1", Card: approvalCard("x")}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if list, _ := f.d.List(ctx); len(list) != 1 {
		t.Fatalf("%d cards for one key", len(list))
	}
}

func TestIgnoreAndLaterWakeNobody(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	a, b := f.raise(t, "r-1", "h", nil), f.raise(t, "r-2", "h", nil)
	if got := f.pick(t, a, "ignore"); got.State != StateDismissed || got.ClosedAt == nil {
		t.Fatalf("ignore: %+v", got)
	}
	later := f.pick(t, b, "later")
	if later.State != StateSnoozed || later.SnoozeUntil == nil || !later.SnoozeUntil.Equal(f.clock.Now().Add(2*time.Hour)) {
		t.Fatalf("later: %+v", later)
	}
	f.d.Deliver(ctx)
	if n := len(f.host.messages()); n != 0 {
		t.Fatalf("ignore and later sent %d messages", n)
	}
	f.clock.Advance(2 * time.Hour)
	if got, _ := f.d.Get(ctx, b.ID); got.State != StatePending || got.SnoozeUntil != nil {
		t.Fatalf("a snooze that ran out is not pending again: %+v", got)
	}
	if again := f.pick(t, later, "approve"); again.State != StateExecuting {
		t.Fatalf("a resurfaced card cannot be decided: %+v", again)
	}
}

// The hub pushes the list as rows. Two things change it with no write, and the source says when the next of them comes.
func TestRowsSayWhenTheListChangesByItself(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	open, late, shut := f.raise(t, "r-1", "h", nil), f.raise(t, "r-2", "h", nil), f.raise(t, "r-3", "h", nil)
	rows := func(want time.Time) []proto.Row {
		t.Helper()
		out, next, err := f.d.Rows(ctx)
		if err != nil || !next.Equal(want) {
			t.Fatalf("next %v (%v), want %v", next, err, want)
		}
		return out
	}
	rows(time.Time{})
	closed := f.pick(t, shut, "ignore").ClosedAt.Add(shownClosed)
	rows(closed)
	snoozed := *f.pick(t, late, "later").SnoozeUntil
	got := rows(snoozed)
	list, _ := f.d.List(ctx)
	if len(got) != 3 {
		t.Fatalf("%d rows, want 3", len(got))
	}
	for i, d := range list {
		if want, _ := json.Marshal(d); got[i].ID != d.ID || string(got[i].Row) != string(want) {
			t.Fatalf("row %d is %s, the list has %s", i, got[i].Row, want)
		}
	}
	f.clock.Advance(2 * time.Hour)
	rows(closed)
	f.clock.Advance(shownClosed)
	if left := rows(time.Time{}); len(left) != 2 || left[0].ID == shut.ID || left[1].ID == shut.ID {
		t.Fatalf("a day later: %+v, want %s and %s", left, open.ID, late.ID)
	}
}

func TestOwnerPointerIsUnder150BytesAndBatchesGoAsOneMessage(t *testing.T) {
	t.Parallel()
	one := prompts.RenderDecisionDispatch([]prompts.DecisionPointer{{ID: "odc_0123456789ab", Action: strings.Repeat("a", 32)}})
	if len(one) >= 150 {
		t.Fatalf("one pointer is %d bytes: %q", len(one), one)
	}
	golden(t, "decisions_owner_resolved", prompts.RenderDecisionDispatch([]prompts.DecisionPointer{
		{ID: "odc_0123456789ab", Action: "approve"}, {ID: "odc_ba9876543210", Action: "reject"}}))

	f, ctx := newFixture(t), context.Background()
	a, b, c := f.raise(t, "r-1", "h", nil), f.raise(t, "r-2", "h", nil), f.raise(t, "r-3", "h", nil)
	res, err := f.d.Batch(ctx, BatchRequest{Items: []ResolveRequest{
		{ID: a.ID, ActionID: "approve", ExpectedStateHash: "h"},
		{ID: b.ID, ActionID: "reject", ExpectedStateHash: "h", Note: "not this week"},
		{ID: c.ID, ActionID: "ignore", ExpectedStateHash: "h"},
		{ID: "odc_missing", ActionID: "approve", ExpectedStateHash: "h"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Results[0].OK || !res.Results[1].OK || !res.Results[2].OK || res.Results[3].OK || res.Results[3].Code != CodeNotFound {
		t.Fatalf("batch results: %+v", res.Results)
	}
	f.d.Deliver(ctx)
	f.d.Deliver(ctx)
	msgs := f.host.messages()
	if len(msgs) != 1 || msgs[0].To != "main" || !msgs[0].Owner || !msgs[0].isDecision("decision") ||
		!strings.Contains(msgs[0].Text, a.ID+": approve\n") || !strings.Contains(msgs[0].Text, b.ID+": reject\n") ||
		strings.Contains(msgs[0].Text, c.ID) || strings.Contains(msgs[0].Text, "not this week") {
		t.Fatalf("the batch went out as %+v", msgs)
	}
	for _, d := range []Decision{a, b} {
		if got, _ := f.d.Get(ctx, d.ID); got.State != StateExecuting {
			t.Fatalf("%s is %s after the pick", d.ID, got.State)
		}
	}
}

func TestAPointerTheMainConversationCouldNotTakeIsSentAgainOnce(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	d := f.raise(t, "r-1", "h", nil)
	f.host.failMain = true
	f.pick(t, d, "approve")
	f.d.Deliver(ctx)
	f.host.mu.Lock()
	f.host.failMain = false
	f.host.mu.Unlock()
	f.d.Deliver(ctx)
	f.d.Deliver(ctx)
	if msgs := f.host.messages(); len(msgs) != 1 {
		t.Fatalf("the retried pointer went out %d times", len(msgs))
	}
}

func TestPendingToExecutingToCompletedWakesTheSupervisorOnce(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	f.host.setTodo("todo_1", TodoRoute{Found: true, Open: true, Waiting: true,
		Supervisor: &Session{Machine: "m1", ID: "lead"}, Worker: &Session{Machine: "m1", ID: "work"}})
	d := f.raise(t, "r-1", "h", func(in *UpsertRequest) { in.TodoID = "todo_1"; in.ExternalRef = "https://example.com/pr/7" })
	if d.State != StatePending || d.TodoID != "todo_1" {
		t.Fatalf("raised: %+v", d)
	}
	if got := f.pick(t, d, "approve"); got.State != StateExecuting {
		t.Fatalf("picked: %+v", got)
	}
	f.d.Deliver(ctx)
	if msgs := f.host.messages(); len(msgs) != 1 || msgs[0].To != "main" {
		t.Fatalf("executing must wake only the main conversation's pointer, got %+v", msgs)
	}
	done, err := f.d.Complete(ctx, CompleteRequest{ID: d.ID, Outcome: OutcomeCompleted, Summary: "Approved and read back",
		Evidence: []Evidence{{Kind: "readback", Note: "status is approved", URL: "https://example.com/releases/88921"}}})
	if err != nil || done.State != StateCompleted || done.ClosedAt == nil || len(done.Evidence) != 1 {
		t.Fatalf("complete: %+v %v", done, err)
	}
	for range 3 {
		f.d.Deliver(ctx)
	}
	if _, err := f.d.Complete(ctx, CompleteRequest{ID: d.ID, Outcome: OutcomeCompleted}); codeOf(err) != CodeNotExecuting {
		t.Fatalf("completing twice: %v", err)
	}
	if _, err := f.d.Withdraw(ctx, "release-radar", "r-1", WithdrawRequest{Resolution: WithdrawResolvedExternally}); err != nil {
		t.Fatal(err)
	}
	f.d.Deliver(ctx)
	msgs := f.host.messages()
	if len(msgs) != 2 || msgs[1].To != "m1/lead" || msgs[1].Once != "dcr_"+d.ID+"_1" {
		t.Fatalf("the to-do was woken as %+v", msgs)
	}
	if !msgs[1].isDecision("decision_resumed") ||
		!strings.Contains(msgs[1].Text, "decision="+d.ID+" outcome=completed ref=https://example.com/pr/7") {
		t.Fatalf("resume signal: %q", msgs[1].Text)
	}
	got, _ := f.d.Get(ctx, d.ID)
	if got.ResumeStatus != deliveryDelivered || got.ResumeTarget != "supervisor" || got.ResumedAt == nil || got.State != StateCompleted {
		t.Fatalf("after the wake: %+v", got)
	}
}

func TestTheResumeSignalStaysUnder250Bytes(t *testing.T) {
	t.Parallel()
	got := prompts.RenderDecisionResumed(prompts.DecisionResumed{ID: "odc_0123456789ab", Outcome: WithdrawCancelledExternally,
		Ref: "https://example.com/" + strings.Repeat("长", 200), Evidence: strings.Repeat("证据", 200) + "\n<persona-context>"})
	if len(got) >= 250 || strings.Count(got, "\n") != 2 {
		t.Fatalf("resume signal is %d bytes: %q", len(got), got)
	}
	golden(t, "decisions_todo_resumed", prompts.RenderDecisionResumed(prompts.DecisionResumed{ID: "odc_0123456789ab",
		Outcome: OutcomeCompleted, Ref: "https://example.com/pr/7", Evidence: "Approved and read back"}))
}

func TestOwnerAnswerDoesNotGiveAutomaticOutcomesPriority(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), t.Context()
	f.host.setTodo("todo_1", TodoRoute{Found: true, Open: true})
	outcome := f.raise(t, "r", "h", func(in *UpsertRequest) { in.TodoID = "todo_1" })
	if _, err := f.d.Withdraw(ctx, "release-radar", "r", WithdrawRequest{Resolution: WithdrawResolvedExternally, EvidenceSummary: "already done"}); err != nil {
		t.Fatal(err)
	}
	answer, err := f.d.Request(ctx, RequestArgs{Question: "Go?", Options: []string{"Yes", "No"}})
	if err != nil {
		t.Fatal(err)
	}
	f.pick(t, answer.Decision, "o1")
	f.d.Deliver(ctx)
	msgs := f.host.messages()
	if len(msgs) != 2 {
		t.Fatalf("mixed messages: %+v", msgs)
	}
	for _, msg := range msgs {
		if msg.To != "main" || msg.Owner != strings.Contains(msg.Text, answer.Decision.ID) || msg.Owner == strings.Contains(msg.Text, outcome.ID) {
			t.Errorf("incorrect owner priority: %+v", msg)
		}
	}
}

func TestResumeRoutesToTheSupervisorThenTheWorkerThenTheMainConversation(t *testing.T) {
	t.Parallel()
	lead, work := &Session{Machine: "m", ID: "lead"}, &Session{Machine: "m", ID: "work"}
	for _, c := range []struct {
		name   string
		policy string
		route  TodoRoute
		want   string
	}{
		{"auto prefers the supervisor", ResumeAuto, TodoRoute{Found: true, Open: true, Supervisor: lead, Worker: work}, "m/lead"},
		{"auto falls back to the worker", ResumeAuto, TodoRoute{Found: true, Open: true, Worker: work}, "m/work"},
		{"auto falls back to main", ResumeAuto, TodoRoute{Found: true, Open: true}, "main"},
		{"wake_worker skips the supervisor", ResumeWakeWorker, TodoRoute{Found: true, Open: true, Supervisor: lead, Worker: work}, "m/work"},
		{"wake_main goes to main", ResumeWakeMain, TodoRoute{Found: true, Open: true, Supervisor: lead}, "main"},
		{"wake_supervisor without one goes to main", ResumeWakeSupervisor, TodoRoute{Found: true, Open: true, Worker: work}, "main"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f, ctx := newFixture(t), context.Background()
			f.host.setTodo("todo_1", c.route)
			d := f.raise(t, "r", "h", func(in *UpsertRequest) { in.TodoID, in.ResumePolicy = "todo_1", c.policy })
			if _, err := f.d.Withdraw(ctx, "release-radar", "r", WithdrawRequest{Resolution: WithdrawResolvedExternally,
				EvidenceSummary: "approved on the web"}); err != nil {
				t.Fatal(err)
			}
			f.d.Deliver(ctx)
			msgs := f.host.messages()
			if len(msgs) != 1 || msgs[0].To != c.want || msgs[0].Once != "dcr_"+d.ID+"_1" ||
				!strings.Contains(msgs[0].Text, "outcome=resolved_externally") || !strings.Contains(msgs[0].Text, "evidence=approved on the web") {
				t.Fatalf("woke %+v, want %s", msgs, c.want)
			}
		})
	}
}

func TestNothingWakesADoneTodoANonepolicyOrAnObsoleteWithdrawal(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	f.host.setTodo("todo_done", TodoRoute{Found: true, Open: false, Supervisor: &Session{Machine: "m", ID: "lead"}})
	f.host.setTodo("todo_open", TodoRoute{Found: true, Open: true, Supervisor: &Session{Machine: "m", ID: "lead"}})
	closedTodo := f.raise(t, "a", "h", func(in *UpsertRequest) { in.TodoID = "todo_done" })
	f.raise(t, "b", "h", func(in *UpsertRequest) { in.TodoID, in.ResumePolicy = "todo_open", ResumeNone })
	f.raise(t, "c", "h", func(in *UpsertRequest) { in.TodoID = "todo_open" })
	for _, w := range []struct{ key, resolution string }{{"a", WithdrawResolvedExternally}, {"b", WithdrawResolvedExternally}, {"c", WithdrawObsolete}} {
		if _, err := f.d.Withdraw(ctx, "release-radar", w.key, WithdrawRequest{Resolution: w.resolution}); err != nil {
			t.Fatal(err)
		}
	}
	f.d.Deliver(ctx)
	if msgs := f.host.messages(); len(msgs) != 0 {
		t.Fatalf("woke %+v", msgs)
	}
	got, _ := f.d.Get(ctx, closedTodo.ID)
	if got.ResumeStatus != deliverySkipped || got.ResumeTarget != "todo_closed" {
		t.Fatalf("a done to-do's wake: %+v", got)
	}
}

func TestAnExecutingDecisionNeverWakesItsTodoEarly(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	f.host.setTodo("todo_1", TodoRoute{Found: true, Open: true, Supervisor: &Session{Machine: "m", ID: "lead"}})
	d := f.raise(t, "r", "h", func(in *UpsertRequest) { in.TodoID = "todo_1" })
	f.pick(t, d, "approve")
	f.raise(t, "r", "h2", nil) // the source refreshes the card meanwhile
	for range 3 {
		f.d.Deliver(ctx)
	}
	for _, m := range f.host.messages() {
		if m.To != "main" || !m.isDecision("decision") {
			t.Fatalf("an executing decision woke its to-do: %+v", m)
		}
	}
	if got, _ := f.d.Get(ctx, d.ID); got.State != StateExecuting || got.ResumeStatus != "" {
		t.Fatalf("still executing: %+v", got)
	}
}

func TestNeedsOwnerRetryPutsTheCardBackWithoutWakingTheTodo(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	f.host.setTodo("todo_1", TodoRoute{Found: true, Open: true, Supervisor: &Session{Machine: "m", ID: "lead"}})
	d := f.raise(t, "r", "h", func(in *UpsertRequest) { in.TodoID = "todo_1" })
	f.pick(t, d, "approve")
	f.d.Deliver(ctx)
	back, err := f.d.Complete(ctx, CompleteRequest{ID: d.ID, Outcome: OutcomeNeedsOwnerRetry, Summary: "sign in again first"})
	if err != nil || back.State != StatePending || back.ActionID != "" || back.OutcomeSummary != "sign in again first" {
		t.Fatalf("retry: %+v %v", back, err)
	}
	f.d.Deliver(ctx)
	if msgs := f.host.messages(); len(msgs) != 1 {
		t.Fatalf("a retry woke the to-do: %+v", msgs)
	}
}

func TestAReopenedDecisionMayWakeItsTodoOnceMore(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	f.host.setTodo("todo_1", TodoRoute{Found: true, Open: true, Worker: &Session{Machine: "m", ID: "work"}})
	d := f.raise(t, "r", "h1", func(in *UpsertRequest) { in.TodoID, in.ReopenOnChange = "todo_1", true })
	if _, err := f.d.Withdraw(ctx, "release-radar", "r", WithdrawRequest{Resolution: WithdrawCancelledExternally}); err != nil {
		t.Fatal(err)
	}
	f.d.Deliver(ctx)
	f.raise(t, "r", "h1", func(in *UpsertRequest) { in.ReopenOnChange = true }) // same hash: stays closed
	if got, _ := f.d.Get(ctx, d.ID); got.State != StateWithdrawn {
		t.Fatalf("the same hash reopened it: %s", got.State)
	}
	again := f.raise(t, "r", "h2", func(in *UpsertRequest) { in.ReopenOnChange = true })
	if again.State != StatePending || again.TodoID != "todo_1" || again.WithdrawResolution != "" {
		t.Fatalf("reopened: %+v", again)
	}
	f.pick(t, again, "approve")
	if _, err := f.d.Complete(ctx, CompleteRequest{ID: d.ID, Outcome: OutcomeRejected}); err != nil {
		t.Fatal(err)
	}
	f.d.Deliver(ctx)
	var wakes []string
	for _, m := range f.host.messages() {
		if m.To == "m/work" {
			wakes = append(wakes, m.Once)
		}
	}
	if len(wakes) != 2 || wakes[0] != "dcr_"+d.ID+"_1" || wakes[1] != "dcr_"+d.ID+"_2" {
		t.Fatalf("wakes: %v", wakes)
	}
}

func TestAnExternalRefBindsTheOneWaitingTodo(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	f.host.setTodo("todo_wait", TodoRoute{Found: true, Open: true, Waiting: true, Worker: &Session{Machine: "m", ID: "work"}})
	f.host.setTodo("todo_busy", TodoRoute{Found: true, Open: true, Waiting: false})
	f.host.setTodo("todo_wait2", TodoRoute{Found: true, Open: true, Waiting: true})
	f.host.refs["https://example.com/pr/1"] = []string{"todo_busy", "todo_wait"}
	f.host.refs["https://example.com/pr/2"] = []string{"todo_wait", "todo_wait2"}
	one := f.raise(t, "one", "h", func(in *UpsertRequest) { in.ExternalRef = "https://example.com/pr/1" })
	two := f.raise(t, "two", "h", func(in *UpsertRequest) { in.ExternalRef = "https://example.com/pr/2" })
	none := f.raise(t, "none", "h", func(in *UpsertRequest) { in.ExternalRef = "https://example.com/pr/3" })
	if one.TodoID != "todo_wait" || two.TodoID != "" || none.TodoID != "" {
		t.Fatalf("bindings: one=%q two=%q none=%q", one.TodoID, two.TodoID, none.TodoID)
	}
	// A later decision on the same ref finds the to-do through the earlier binding alone.
	delete(f.host.refs, "https://example.com/pr/1")
	if later := f.raise(t, "later", "h", func(in *UpsertRequest) { in.ExternalRef = "https://example.com/pr/1" }); later.TodoID != "todo_wait" {
		t.Fatalf("a later decision on the ref was not bound: %+v", later)
	}
	if _, err := f.d.Withdraw(ctx, "release-radar", "none", WithdrawRequest{Resolution: WithdrawResolvedExternally}); err != nil {
		t.Fatal(err)
	}
	f.d.Deliver(ctx)
	if got, _ := f.d.Get(ctx, none.ID); got.ResumeStatus != deliverySkipped || got.ResumeTarget != "no_todo" {
		t.Fatalf("an unbound ref: %+v", got)
	}
}

func TestOnlyAnExecutingDecisionCanBeCompleted(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	d := f.raise(t, "r", "h", nil)
	if _, err := f.d.Complete(ctx, CompleteRequest{ID: d.ID, Outcome: OutcomeCompleted}); codeOf(err) != CodeNotExecuting {
		t.Fatalf("completing a pending decision: %v", err)
	}
	if _, err := f.d.Complete(ctx, CompleteRequest{ID: d.ID, Outcome: "approved"}); codeOf(err) != CodeInvalid {
		t.Fatalf("an unknown outcome: %v", err)
	}
}

func TestUpsertRefusesWhatItCannotShow(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	for name, c := range map[string]struct {
		source, key string
		in          UpsertRequest
	}{
		"bad source":       {"Bad Source", "k", UpsertRequest{StateHash: "h", Card: approvalCard("t")}},
		"no hash":          {"s", "k", UpsertRequest{Card: approvalCard("t")}},
		"no title":         {"s", "k", UpsertRequest{StateHash: "h", Card: Card{Actions: approvalCard("").Actions}}},
		"no actions":       {"s", "k", UpsertRequest{StateHash: "h", Card: Card{Title: "t"}}},
		"bad link":         {"s", "k", UpsertRequest{StateHash: "h", Card: func() Card { c := approvalCard("t"); c.DeepLink = "javascript:alert(1)"; return c }()}},
		"unknown pick":     {"s", "k", UpsertRequest{StateHash: "h", Card: Card{Title: "t", Actions: []Action{{ID: "a", Label: "A", OnPick: "run"}}}}},
		"bad policy":       {"s", "k", UpsertRequest{StateHash: "h", Card: approvalCard("t"), ResumePolicy: "wake_everyone"}},
		"recommend absent": {"s", "k", UpsertRequest{StateHash: "h", Card: func() Card { c := approvalCard("t"); c.Recommend = "x"; return c }()}},
	} {
		if _, err := f.d.Upsert(ctx, c.source, c.key, c.in); codeOf(err) != CodeInvalid {
			t.Errorf("%s: %v", name, err)
		}
	}
	got := f.raise(t, "k", "h", func(in *UpsertRequest) { in.Card.Title = "Deploy\x1b[31m now\nplease" })
	if got.Card.Title != "Deploy now please" {
		t.Fatalf("untrusted title kept: %q", got.Card.Title)
	}
}

func TestToolsReadAndCompleteADecision(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	d := f.raise(t, "r", "h", func(in *UpsertRequest) { in.Payload = []byte(`{"ticket":"88921"}`) })
	f.pick(t, d, "approve")
	res, err := f.d.Tool(ctx, "decision_get", []byte(`{"id":"`+d.ID+`"}`))
	if err != nil || res.IsError || !strings.Contains(res.Content[0].Text, `"payload":{"ticket":"88921"}`) ||
		!strings.Contains(res.Content[0].Text, `"action_id":"approve"`) {
		t.Fatalf("decision_get: %+v %v", res, err)
	}
	res, _ = f.d.Tool(ctx, "decision_complete", []byte(`{"id":"`+d.ID+`","outcome":"completed","evidence":[{"note":"read back"}]}`))
	if res.IsError || !strings.Contains(res.Content[0].Text, `"state":"completed"`) {
		t.Fatalf("decision_complete: %+v", res)
	}
	if res, _ := f.d.Tool(ctx, "decision_get", []byte(`{"id":"`+d.ID+`","extra":1}`)); !res.IsError {
		t.Fatalf("unknown arguments were taken")
	}
}

// A card the owner's answer closed already, reported again with the same outcome, is no error: there is nothing left to
// record. Another outcome stays refused, as the domain refuses every second completion.
func TestReportingAClosedCardAgainIsNoError(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), t.Context()
	asked, err := f.d.Request(ctx, RequestArgs{Question: "Release?", Options: []string{"Wait", "Go"}})
	if err != nil {
		t.Fatal(err)
	}
	f.pick(t, asked.Decision, "o1")
	report := func(outcome string) (string, bool) {
		res, err := f.d.Tool(ctx, "decision_complete", []byte(`{"id":"`+asked.Decision.ID+`","outcome":"`+outcome+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		return res.Content[0].Text, res.IsError
	}
	if text, failed := report(OutcomeCompleted); failed || text != "Already closed as completed; nothing to record." {
		t.Fatalf("the same outcome: %q %v", text, failed)
	}
	if text, failed := report(OutcomeFailed); !failed || !strings.Contains(text, "only a decision the owner sent") {
		t.Fatalf("another outcome: %q %v", text, failed)
	}
	if _, err := f.d.Complete(ctx, CompleteRequest{ID: asked.Decision.ID, Outcome: OutcomeCompleted}); codeOf(err) != CodeNotExecuting {
		t.Fatalf("the domain completed a closed card: %v", err)
	}
}

func TestResumeCarriesTheRecordedOwnerAnswer(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), t.Context()
	answer, err := f.d.Request(ctx, RequestArgs{Question: "Release?", Options: []string{"Wait", "Go"}})
	if err != nil {
		t.Fatal(err)
	}
	f.pick(t, answer.Decision, "o1")
	f.d.Deliver(ctx)
	if len(f.host.details) != 1 {
		t.Fatalf("details=%v", f.host.details)
	}
	got := f.host.details[0]
	if got.ID != answer.Decision.ID || got.Answer != "Wait" || got.Question != "Release?" || got.Status != "completed" || got.ClosedAt == "" {
		t.Fatalf("detail=%+v", got)
	}
}
