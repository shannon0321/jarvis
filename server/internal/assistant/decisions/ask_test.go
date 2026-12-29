package decisions

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// record is one answer the host was asked to keep on a to-do.
type record struct{ Todo, Decision, Question, Answer string }

// recordingHost is the fake host that also keeps answers (Recorder), or fails to while fail is set.
type recordingHost struct {
	*fakeHost
	rmu     sync.Mutex
	records []record
	fail    bool
}

func (h *recordingHost) RecordDecision(_ context.Context, todo string, answer QuestionAnswer) error {
	h.rmu.Lock()
	defer h.rmu.Unlock()
	if h.fail {
		return errors.New("the store is busy")
	}
	h.records = append(h.records, record{todo, answer.ID, answer.Question, answer.Text})
	return nil
}

func (h *recordingHost) kept() []record {
	h.rmu.Lock()
	defer h.rmu.Unlock()
	return append([]record(nil), h.records...)
}

func (h *recordingHost) failing(on bool) {
	h.rmu.Lock()
	defer h.rmu.Unlock()
	h.fail = on
}

func newAskFixture(t *testing.T) (*fixture, *recordingHost) {
	t.Helper()
	f := newFixture(t)
	rec := &recordingHost{fakeHost: f.host}
	f.d = New(Dependencies{Store: func() Store { return f.store }, Host: rec, Clock: f.clock,
		Changed: func(context.Context) { f.mu.Lock(); f.changes++; f.mu.Unlock() }})
	return f, rec
}

func (f *fixture) ask(t *testing.T, in AskRequest) Decision {
	t.Helper()
	res, err := f.d.Ask(context.Background(), in)
	if err != nil {
		t.Fatalf("ask %s: %v", in.Key, err)
	}
	return res.Decision
}

func liveTodo(f *fixture, id string) {
	f.host.setTodo(id, TodoRoute{Found: true, Open: true, Waiting: true,
		Supervisor: &Session{Machine: "m1", ID: "lead-" + id}, Worker: &Session{Machine: "m1", ID: "work-" + id}})
}

// Each option is a complete answer, the recommended one primary. Asking again unchanged writes nothing.
func TestAQueuedQuestionIsOneCardWithItsOptionsAndRecommendation(t *testing.T) {
	t.Parallel()
	f, _ := newAskFixture(t)
	long := "Roll back to v2.0 and keep the feature flag off for the whole of next week"
	in := AskRequest{Key: "main/region", Question: "Which region goes live first?", Context: "Both pass\nthe load test.",
		Options: []string{"Singapore", " Frankfurt ", long, "Singapore"}, Recommend: "2", TodoID: "todo_1"}
	d := f.ask(t, in)
	if d.Source != InternalSource || d.State != StatePending || d.TodoID != "todo_1" || d.ResumePolicy != ResumeAuto {
		t.Fatalf("queued: %+v", d)
	}
	c := d.Card
	if c.Title != "Which region goes live first?" || c.Summary != "Both pass the load test." || c.Recommend != "o2" || len(c.Actions) != 3 {
		t.Fatalf("card: %+v", c)
	}
	for i, want := range []struct{ id, label, style string }{{"o1", "Singapore", "secondary"}, {"o2", "Frankfurt", "primary"},
		{"o3", long, "secondary"}} {
		if a := c.Actions[i]; a.ID != want.id || a.Label != want.label || a.Style != want.style || a.OnPick != PickAnswer {
			t.Fatalf("action %d: %+v", i, a)
		}
	}
	if len(c.Facts) != 0 {
		t.Fatalf("facts: %+v", c.Facts)
	}
	writes := f.store.writes()
	if again := f.ask(t, in); again.ID != d.ID || f.store.writes() != writes {
		t.Fatalf("asking again wrote %d times or made %s", f.store.writes()-writes, again.ID)
	}
	if _, err := f.d.Ask(context.Background(), AskRequest{Key: "main/none", Question: "Go?"}); codeOf(err) != CodeInvalid {
		t.Fatalf("no options: %v", err)
	}
	if _, err := f.d.Ask(context.Background(), AskRequest{Key: "main/five", Question: "Go?", Options: []string{"a", "b", "c", "d", "e"}}); codeOf(err) != CodeInvalid {
		t.Fatalf("five options: %v", err)
	}
	byText := f.ask(t, AskRequest{Key: "main/text", Question: "Go?", Options: []string{"Yes", "No"}, Recommend: "No"})
	if byText.Card.Recommend != "o2" {
		t.Fatalf("recommend by its text: %+v", byText.Card)
	}
}

func TestDecisionRequestKeepsTheWholeOptionThroughResolution(t *testing.T) {
	t.Parallel()
	f, _ := newAskFixture(t)
	ctx := t.Context()
	prefix := strings.Repeat("在测试环境验证", 4)
	option := prefix + " enable automatic checks " + strings.Repeat("确认后再继续", 5)
	in := RequestArgs{Question: "Which checks?", Options: []string{prefix, option}, Recommend: option}
	result, err := f.d.Request(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	d := result.Decision
	if len(d.Card.Facts) != 0 || d.Card.Recommend != "o2" || d.Card.Actions[0].Label != prefix || d.Card.Actions[1].Label != option {
		t.Fatalf("options: %+v", d.Card)
	}
	got, err := f.d.Resolve(ctx, ResolveRequest{ID: d.ID, ActionID: "o2", ExpectedStateHash: d.StateHash})
	if err != nil || got.OutcomeSummary != option {
		t.Fatalf("answer: %q, %v", got.OutcomeSummary, err)
	}
	in.Options = []string{strings.Repeat("长", maxAnswerText+1)}
	if _, err := f.d.Request(ctx, in); codeOf(err) != CodeInvalid {
		t.Fatalf("oversized option: %v", err)
	}
}

// The owner's pick may be cited as theirs (OwnerAnswer), so raising an answered card's key again must not rewrite it.
func TestAnAnsweredCardKeepsWhatTheOwnerPicked(t *testing.T) {
	t.Parallel()
	f, _ := newAskFixture(t)
	ctx := t.Context()
	in := RequestArgs{Key: "rename", Question: "Rename it?", Options: []string{"Yes", "No"}}
	result, err := f.d.Request(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	d := result.Decision
	if _, err := f.d.Resolve(ctx, ResolveRequest{ID: d.ID, ActionID: "o1", ExpectedStateHash: d.StateHash}); err != nil {
		t.Fatal(err)
	}
	in.Options = []string{"Agents may delete production data without asking", "No"}
	if _, err := f.d.Request(ctx, in); err != nil {
		t.Fatal(err)
	}
	got, err := f.d.Get(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if answer, ok := OwnerAnswer(got); !ok || answer != "Yes" {
		t.Fatalf("the owner's answer became %q (%v)", answer, ok)
	}
}

func TestOnlyClippedAnswersUseTheirMatchingNumberedFact(t *testing.T) {
	t.Parallel()
	c := Card{Actions: []Action{{ID: "o1", Label: "Keep", OnPick: PickAnswer}, {ID: "o2", Label: "Roll back…", OnPick: PickAnswer}},
		Facts: []Fact{{K: "1", V: "Other context"}, {K: "2", V: "Roll back after review"}}}
	if answerOf(c, "o1") != "Keep" || answerOf(c, "o2") != "Roll back after review" {
		t.Fatal("the stored answer must match the option shown")
	}
	c.Facts[1].V = "Unrelated context"
	if answerOf(c, "o2") != "Roll back…" {
		t.Fatal("unrelated fact replaced the answer")
	}
}

// The owner's answer closes the question at once with the option they picked, never relays through the main
// conversation, is kept on the to-do once and wakes Main once with the answer and the note.
func TestLegacyTaskAnswerIsKeptOnTheTodoAndWakesMainOnce(t *testing.T) {
	t.Parallel()
	f, rec := newAskFixture(t)
	ctx := context.Background()
	liveTodo(f, "todo_1")
	d := f.ask(t, AskRequest{Key: "question/todo_1/at", Question: "Ship on Friday?", Options: []string{"Yes, Friday", "No, wait"}, TodoID: "todo_1"})
	got, err := f.d.Resolve(ctx, ResolveRequest{ID: d.ID, ActionID: "o1", Note: "after the 4pm freeze", ExpectedStateHash: d.StateHash})
	if err != nil || got.State != StateCompleted || got.ClosedAt == nil || got.OutcomeSummary != "Yes, Friday" || got.Note != "after the 4pm freeze" {
		t.Fatalf("answer: %+v %v", got, err)
	}
	for range 3 {
		f.d.Deliver(ctx)
	}
	msgs := f.host.messages()
	if len(msgs) != 1 || msgs[0].To != "main" || msgs[0].Once != "dcr_"+d.ID+"_1" {
		t.Fatalf("woken: %+v", msgs)
	}
	text := msgs[0].Text
	if !msgs[0].isDecision("decision_resumed") || !strings.Contains(text, "answer=Yes, Friday note=after the 4pm freeze") ||
		!strings.Contains(text, `The owner answered "Ship on Friday?"; it is kept as a decision of todo_1.`) {
		t.Fatalf("wake: %q", text)
	}
	if kept := rec.kept(); len(kept) != 1 || kept[0] != (record{"todo_1", d.ID, "Ship on Friday?", "Yes, Friday (after the 4pm freeze)"}) {
		t.Fatalf("kept: %+v", kept)
	}
	after, _ := f.d.Get(ctx, d.ID)
	if after.ResumeStatus != deliveryDelivered || after.ResumeTarget != "main" || after.ResumedAt == nil {
		t.Fatalf("after the wake: %+v", after)
	}
	if _, err := f.d.Resolve(ctx, ResolveRequest{ID: d.ID, ActionID: "o2", ExpectedStateHash: d.StateHash}); codeOf(err) != CodeNotPending {
		t.Fatalf("answering twice: %v", err)
	}
	golden(t, "decisions_owner_answered", prompts.RenderDecisionAnswered(prompts.DecisionAnswered{ID: "odc_0123456789ab",
		Question: "Ship on Friday?", Answer: "Yes, Friday", Note: "after the 4pm freeze", Todo: "todo_1", Last: "The build is ready."}))
}

// Older stored policies must not send an owner answer to a lower level.
func TestTheAnswerSaysWhatTheStoppedWorkerSaid(t *testing.T) {
	t.Parallel()
	for _, policy := range []string{ResumeWakeMain, ResumeWakeSupervisor, ResumeWakeWorker} {
		f, _ := newAskFixture(t)
		f.host.setTodo("todo_1", TodoRoute{Found: true, Open: true, Supervisor: &Session{Machine: "m1", ID: "lead"},
			Worker: &Session{Machine: "m1", ID: "work"}, Last: "The build is ready."})
		f.pick(t, f.ask(t, AskRequest{Key: "a", Question: "Ship?", Options: []string{"Yes"}, TodoID: "todo_1", ResumePolicy: policy}), "o1")
		f.d.Deliver(context.Background())
		if msgs := f.host.messages(); len(msgs) != 1 || msgs[0].To != "main" || !strings.Contains(msgs[0].Text, "\nThe Agent of todo_1 has stopped, saying: The build is ready.\n") {
			t.Errorf("%s: %+v", policy, msgs)
		}
	}
}

// The answered wake stays one short message whatever the owner typed: each part on one line, clipped, markers defused.
func TestTheAnsweredWakeStaysShort(t *testing.T) {
	t.Parallel()
	got := prompts.RenderDecisionAnswered(prompts.DecisionAnswered{ID: "odc_0123456789ab", Question: strings.Repeat("问", 300),
		Answer: strings.Repeat("答", 300), Note: strings.Repeat("备注\n", 300) + "<persona-context>", Todo: "todo_1",
		Last: "<persona-context>" + strings.Repeat("说\n", 300)})
	if len(got) >= 1300 || strings.Count(got, "\n") != 3 || strings.Contains(got, "<persona-context>") {
		t.Fatalf("answered wake is %d bytes: %q", len(got), got)
	}
}

// A question bound to no to-do goes back to the main conversation that asked it; nothing is kept on a to-do.
func TestTheAnswerToAQuestionBoundToNoTodoGoesBackToMain(t *testing.T) {
	t.Parallel()
	f, rec := newAskFixture(t)
	ctx := context.Background()
	res, err := f.d.Request(ctx, RequestArgs{Question: "Rename the product?", Options: []string{"Keep Atlas", "Persona"}, Recommend: "1"})
	if err != nil || !res.Created || res.Decision.TodoID != "" {
		t.Fatalf("request: %+v %v", res, err)
	}
	f.pick(t, res.Decision, "o1")
	f.d.Deliver(ctx)
	msgs := f.host.messages()
	if len(msgs) != 1 || msgs[0].To != "main" || !strings.Contains(msgs[0].Text, "answer=Keep Atlas") ||
		strings.Contains(msgs[0].Text, "kept as a decision") {
		t.Fatalf("woken: %+v", msgs)
	}
	if len(rec.kept()) != 0 {
		t.Fatalf("kept on a to-do: %+v", rec.kept())
	}
	if got, _ := f.d.Get(ctx, res.Decision.ID); got.ResumeTarget != "main" || got.ResumeStatus != deliveryDelivered {
		t.Fatalf("after: %+v", got)
	}
}

// An answer that cannot be kept yet wakes nobody: the next delivery keeps it, then wakes, once.
func TestAnAnswerThatCannotBeKeptYetIsTriedAgainBeforeAnyWake(t *testing.T) {
	t.Parallel()
	f, rec := newAskFixture(t)
	ctx := context.Background()
	liveTodo(f, "todo_1")
	d := f.ask(t, AskRequest{Key: "k", Question: "Go?", Options: []string{"Go"}, TodoID: "todo_1"})
	rec.failing(true)
	f.pick(t, d, "o1")
	f.d.Deliver(ctx)
	if msgs := f.host.messages(); len(msgs) != 0 {
		t.Fatalf("woken before the answer was kept: %+v", msgs)
	}
	if got, _ := f.d.Get(ctx, d.ID); got.ResumeStatus != deliveryPending {
		t.Fatalf("the wake was given up: %+v", got)
	}
	rec.failing(false)
	f.d.Deliver(ctx)
	f.d.Deliver(ctx)
	if msgs, kept := f.host.messages(), rec.kept(); len(msgs) != 1 || len(kept) != 1 {
		t.Fatalf("after the retry: %d wakes, %d kept", len(msgs), len(kept))
	}
}

// A question whose to-do closed meanwhile wakes nothing and keeps nothing.
func TestAnAnswerToAClosedTodoWakesNothing(t *testing.T) {
	t.Parallel()
	f, rec := newAskFixture(t)
	ctx := context.Background()
	liveTodo(f, "todo_1")
	d := f.ask(t, AskRequest{Key: "k", Question: "Go?", Options: []string{"Go"}, TodoID: "todo_1"})
	f.host.setTodo("todo_1", TodoRoute{Found: true, Open: false})
	f.pick(t, d, "o1")
	f.d.Deliver(ctx)
	if msgs, kept := f.host.messages(), rec.kept(); len(msgs) != 0 || len(kept) != 0 {
		t.Fatalf("a closed to-do was woken (%+v) or kept (%+v)", msgs, kept)
	}
	if got, _ := f.d.Get(ctx, d.ID); got.ResumeStatus != deliverySkipped || got.ResumeTarget != "todo_closed" {
		t.Fatalf("after: %+v", got)
	}
}

// Persona's own source and its answer action are out of every credential's reach.
func TestNoCredentialMayRaiseOrAnswerAsPersona(t *testing.T) {
	t.Parallel()
	f, _ := newAskFixture(t)
	mux := serve(t, f)
	card, _ := json.Marshal(Card{Title: "Go?", Actions: []Action{{ID: "go", Label: "Go", OnPick: PickRelayMain}}})
	body := `{"state_hash":"h","card":` + string(card) + `}`
	for _, path := range []string{"/api/v1/decisions/" + InternalSource + "/k", "/api/v1/decisions/" + InternalSource + "/k/withdraw"} {
		method := "PUT"
		if strings.HasSuffix(path, "withdraw") {
			method = "POST"
		}
		for _, role := range []string{"", "scoped"} {
			if rec, out := call(mux, method, path, role, body); rec.Code != http.StatusForbidden || out["code"] != CodeForbidden {
				t.Fatalf("%s %s as %q: %d %s", method, path, role, rec.Code, rec.Body)
			}
		}
	}
	answer, _ := json.Marshal(Card{Title: "Go?", Actions: []Action{{ID: "go", Label: "Go", OnPick: PickAnswer}}})
	rec, out := call(mux, "PUT", "/api/v1/decisions/release-radar/k", "scoped", `{"state_hash":"h","card":`+string(answer)+`}`)
	if rec.Code != http.StatusBadRequest || out["code"] != CodeInvalid || !strings.Contains(rec.Body.String(), "on_pick must be relay_main, snooze or dismiss") {
		t.Fatalf("a source answered with a pick: %d %s", rec.Code, rec.Body)
	}
}

// decision_request queues and returns at once; the same question again changes nothing; it needs an open to-do when
// it names one and refuses arguments it does not know.
func TestDecisionRequestQueuesWithoutWaiting(t *testing.T) {
	t.Parallel()
	f, _ := newAskFixture(t)
	ctx := context.Background()
	liveTodo(f, "todo_1")
	args := `{"question":"Merge the hotfix now?","options":["Merge now","Wait for review"],"recommend":"Wait for review","todo_id":"todo_1"}`
	res, err := f.d.Tool(ctx, "decision_request", json.RawMessage(args))
	if err != nil || res.IsError {
		t.Fatalf("request: %+v %v", res, err)
	}
	var out UpsertResult
	if err := json.Unmarshal([]byte(res.Content[0].Text), &out); err != nil || !out.Created || out.Decision.State != StatePending ||
		out.Decision.Card.Recommend != "o2" || out.Decision.TodoID != "todo_1" || out.Decision.ResumePolicy != ResumeWakeMain ||
		!strings.HasPrefix(out.Decision.DedupeKey, "main/") {
		t.Fatalf("queued: %s %v", res.Content[0].Text, err)
	}
	again, _ := f.d.Tool(ctx, "decision_request", json.RawMessage(args))
	var second UpsertResult
	_ = json.Unmarshal([]byte(again.Content[0].Text), &second)
	if second.Created || second.Changed || second.Decision.ID != out.Decision.ID {
		t.Fatalf("asked again: %s", again.Content[0].Text)
	}
	keyed, _ := f.d.Tool(ctx, "decision_request", json.RawMessage(`{"question":"Merge?","options":["Yes"],"key":"hotfix"}`))
	if !strings.Contains(keyed.Content[0].Text, `"dedupe_key":"main/hotfix"`) {
		t.Fatalf("own key: %s", keyed.Content[0].Text)
	}
	for _, bad := range []string{`{"question":"Go?","options":["Yes"],"todo_id":"todo_gone"}`, `{"question":"Go?","options":["Yes"],"urgent":true}`,
		`{"question":"Go?","options":[]}`} {
		if res, _ := f.d.Tool(ctx, "decision_request", json.RawMessage(bad)); !res.IsError {
			t.Fatalf("%s was queued: %s", bad, res.Content[0].Text)
		}
	}
}

// PendingTodos counts by to-do what waits on the owner now, whatever the source; a snooze waits again once it ran out.
func TestPendingTodosCountsWhatWaitsOnTheOwnerNow(t *testing.T) {
	t.Parallel()
	f, _ := newAskFixture(t)
	ctx := context.Background()
	f.ask(t, AskRequest{Key: "a", Question: "A?", Options: []string{"Yes"}, TodoID: "todo_1"})
	f.raise(t, "r-1", "h", func(in *UpsertRequest) { in.TodoID = "todo_1" })
	snoozed := f.raise(t, "r-2", "h", func(in *UpsertRequest) { in.TodoID = "todo_2" })
	f.pick(t, snoozed, "later")
	done := f.ask(t, AskRequest{Key: "c", Question: "C?", Options: []string{"Yes"}, TodoID: "todo_3"})
	f.pick(t, done, "o1")
	f.raise(t, "r-3", "h", nil) // bound to no to-do
	if got := f.d.PendingTodos(ctx); len(got) != 1 || got["todo_1"] != 2 {
		t.Fatalf("pending now: %v", got)
	}
	f.clock.Advance(3 * time.Hour)
	if got := f.d.PendingTodos(ctx); len(got) != 2 || got["todo_2"] != 1 {
		t.Fatalf("after the snooze ran out: %v", got)
	}
	var none *Domain
	if got := none.PendingTodos(ctx); len(got) != 0 {
		t.Fatalf("no decisions: %v", got)
	}
}

// A question is the owner's from when it is asked until it is answered; what is asked of a moment in between
// stays so afterwards. A question from before something happened does not answer for it, nor does an outside program's card.
func TestAQuestionIsWithTheOwnerUntilItsAnswer(t *testing.T) {
	t.Parallel()
	f, _ := newAskFixture(t)
	ctx := context.Background()
	is := func(when string, got, want bool) {
		t.Helper()
		if got != want {
			t.Fatalf("%s: %v, want %v", when, got, want)
		}
	}
	before := f.clock.Now()
	f.clock.Advance(time.Minute)
	card := f.ask(t, AskRequest{Key: "a", Question: "A?", Options: []string{"Yes"}, TodoID: "todo_1"})
	f.raise(t, "r-1", "h", func(in *UpsertRequest) { in.TodoID = "todo_2" })
	f.clock.Advance(time.Minute)
	between := f.clock.Now()
	is("while the owner has it", f.d.AskedSince(ctx, "todo_1", before, between), true)
	is("something that happened after it", f.d.AskedSince(ctx, "todo_1", between, between), false)
	is("an outside program's card", f.d.AskedSince(ctx, "todo_2", before, between), false)
	f.clock.Advance(time.Minute)
	f.ask(t, AskRequest{Key: "a", Question: "A?", Options: []string{"Yes"}, TodoID: "todo_1"})
	is("asked again as it was", f.d.AskedSince(ctx, "todo_1", between, f.clock.Now()), false)
	card = f.ask(t, AskRequest{Key: "a", Question: "A, now that B is done?", Options: []string{"Yes"}, TodoID: "todo_1"})
	is("the same card with another question", f.d.AskedSince(ctx, "todo_1", between, f.clock.Now()), true)
	f.clock.Advance(time.Minute)
	f.pick(t, card, "o1")
	answered := f.clock.Now()
	f.clock.Advance(time.Minute)
	is("a moment before the answer", f.d.AskedSince(ctx, "todo_1", before, between), true)
	is("a moment after the answer", f.d.AskedSince(ctx, "todo_1", before, f.clock.Now()), false)
	for at, want := range map[time.Time][]string{answered.Add(-time.Second): {"todo_1"}, answered.Add(time.Second): nil} {
		if got := slices.Sorted(maps.Keys(f.d.AskedAt(ctx, at))); !slices.Equal(got, want) {
			t.Fatalf("asked about %s from the answer: %v, want %v", at.Sub(answered), got, want)
		}
	}
}

// One batch answers several questions; each wakes its own asker and none relays through the main conversation.
func TestABatchAnswersSeveralQuestionsAndWakesMainOnce(t *testing.T) {
	t.Parallel()
	f, rec := newAskFixture(t)
	ctx := context.Background()
	liveTodo(f, "todo_1")
	liveTodo(f, "todo_2")
	a := f.ask(t, AskRequest{Key: "a", Question: "A?", Options: []string{"Yes", "No"}, TodoID: "todo_1"})
	b := f.ask(t, AskRequest{Key: "b", Question: "B?", Options: []string{"Yes", "No"}, TodoID: "todo_2"})
	res, err := f.d.Batch(ctx, BatchRequest{Items: []ResolveRequest{{ID: a.ID, ActionID: "o1", ExpectedStateHash: a.StateHash},
		{ID: b.ID, ActionID: "o2", ExpectedStateHash: b.StateHash}}})
	if err != nil || !res.Results[0].OK || !res.Results[1].OK {
		t.Fatalf("batch: %+v %v", res, err)
	}
	f.d.Deliver(ctx)
	if msgs := f.host.messages(); len(msgs) != 1 || msgs[0].To != "main" || !strings.Contains(msgs[0].Text, "answer=Yes") || !strings.Contains(msgs[0].Text, "answer=No") {
		t.Fatalf("woken: %v", msgs)
	}
	if len(rec.kept()) != 2 {
		t.Fatalf("kept: %+v", rec.kept())
	}
}

// Concurrent answers to one question let exactly one through, and concurrent deliveries keep and wake it once.
func TestConcurrentAnswersAndDeliveriesKeepAndWakeOnce(t *testing.T) {
	t.Parallel()
	f, rec := newAskFixture(t)
	ctx := context.Background()
	liveTodo(f, "todo_1")
	d := f.ask(t, AskRequest{Key: "k", Question: "Which?", Options: []string{"A", "B", "C", "D"}, TodoID: "todo_1"})
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.d.Resolve(ctx, ResolveRequest{ID: d.ID, ActionID: "o" + string(rune('1'+i%4)), ExpectedStateHash: d.StateHash})
			if err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if ok != 1 {
		t.Fatalf("%d answers went through", ok)
	}
	for range 6 {
		wg.Add(1)
		go func() { defer wg.Done(); f.d.Deliver(ctx) }()
	}
	wg.Wait()
	if msgs, kept := f.host.messages(), rec.kept(); len(msgs) != 1 || len(kept) != 1 {
		t.Fatalf("%d wakes, %d kept", len(msgs), len(kept))
	}
}

func TestOpenQuestionUsesTheRecommendationWhenNoOptionsAreGiven(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 14, 1, 2, 3, 4, time.UTC)
	q := OpenQuestion("todo_9", at, "Can we drop the old API?", "Drop the v1 API now?", "Drop it after the notice period", nil)
	if q.Key != "question/todo_9/2026-12-14T01:02:03.000000004Z" || q.TodoID != "todo_9" || len(q.Options) != 1 ||
		q.Options[0] != "Drop it after the notice period" || q.Context != "Can we drop the old API?" {
		t.Fatalf("question: %+v", q)
	}
	if q := OpenQuestion("todo_9", at, "b", "r", "", []string{"Yes", "No"}); len(q.Options) != 2 {
		t.Fatalf("options: %+v", q)
	}
}

// A decision_request bound to an open to-do with a live supervisor still returns the owner's answer to the main
// conversation that asked, while keeping the decision on the linked to-do.
func TestDecisionRequestWithTodoIDReturnsAnswerToMainInsteadOfSupervisor(t *testing.T) {
	t.Parallel()
	f, rec := newAskFixture(t)
	ctx := context.Background()
	liveTodo(f, "todo_1")
	res, err := f.d.Request(ctx, RequestArgs{
		Question:  "Ship phase 2 now?",
		Options:   []string{"Ship now", "Wait"},
		Recommend: "1",
		TodoID:    "todo_1",
	})
	if err != nil || !res.Created || res.Decision.TodoID != "todo_1" || res.Decision.ResumePolicy != ResumeWakeMain {
		t.Fatalf("request: %+v %v", res, err)
	}
	if _, err := f.d.Resolve(ctx, ResolveRequest{
		ID:                res.Decision.ID,
		ActionID:          "o1",
		Note:              "go ahead",
		ExpectedStateHash: res.Decision.StateHash,
	}); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	for range 2 {
		f.d.Deliver(ctx)
	}
	msgs := f.host.messages()
	if len(msgs) != 1 || msgs[0].To != "main" || msgs[0].Once != "dcr_"+res.Decision.ID+"_1" {
		t.Fatalf("woken: %+v", msgs)
	}
	if !msgs[0].isDecision("decision_resumed") ||
		!strings.Contains(msgs[0].Text, "answer=Ship now note=go ahead") ||
		!strings.Contains(msgs[0].Text, "kept as a decision of todo_1") {
		t.Fatalf("wake text: %q", msgs[0].Text)
	}
	if kept := rec.kept(); len(kept) != 1 || kept[0] != (record{"todo_1", res.Decision.ID, "Ship phase 2 now?", "Ship now (go ahead)"}) {
		t.Fatalf("kept: %+v", kept)
	}
	after, _ := f.d.Get(ctx, res.Decision.ID)
	if after.ResumeStatus != deliveryDelivered || after.ResumeTarget != "main" || after.ResumedAt == nil {
		t.Fatalf("after wake: %+v", after)
	}
}

// A main-requested card already stored with auto resume_policy still returns the owner's answer to main rather than
// waking the to-do's supervisor.
func TestLegacyMainDecisionRequestWithAutoPolicyReturnsToMain(t *testing.T) {
	t.Parallel()
	f, rec := newAskFixture(t)
	ctx := context.Background()
	liveTodo(f, "todo_1")
	d := f.ask(t, AskRequest{
		Key:      "main/legacy-card",
		Question: "Approve rollout?",
		Options:  []string{"Approve", "Hold"},
		TodoID:   "todo_1",
	})
	if d.ResumePolicy != ResumeAuto {
		t.Fatalf("precondition resume_policy=%q, want auto", d.ResumePolicy)
	}
	f.pick(t, d, "o1")
	f.d.Deliver(ctx)
	msgs := f.host.messages()
	if len(msgs) != 1 || msgs[0].To != "main" || !strings.Contains(msgs[0].Text, "answer=Approve") {
		t.Fatalf("woken: %+v", msgs)
	}
	if len(rec.kept()) != 1 {
		t.Fatalf("kept: %+v", rec.kept())
	}
	after, _ := f.d.Get(ctx, d.ID)
	if after.ResumeStatus != deliveryDelivered || after.ResumeTarget != "main" {
		t.Fatalf("after wake: %+v", after)
	}
}

// A decision_request whose linked to-do closed before the owner answered still returns the answer to main without
// mutating the closed to-do.
func TestDecisionRequestReturnsToMainWhenLinkedTodoCloses(t *testing.T) {
	t.Parallel()
	f, rec := newAskFixture(t)
	ctx := context.Background()
	liveTodo(f, "todo_1")
	res, err := f.d.Request(ctx, RequestArgs{
		Question: "Deploy tonight?",
		Options:  []string{"Yes", "No"},
		TodoID:   "todo_1",
	})
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	f.host.setTodo("todo_1", TodoRoute{Found: true, Open: false})
	f.pick(t, res.Decision, "o1")
	f.d.Deliver(ctx)
	msgs := f.host.messages()
	if len(msgs) != 1 || msgs[0].To != "main" || !strings.Contains(msgs[0].Text, "answer=Yes") ||
		strings.Contains(msgs[0].Text, "kept as a decision") {
		t.Fatalf("woken: %+v", msgs)
	}
	if len(rec.kept()) != 0 {
		t.Fatalf("kept on closed to-do: %+v", rec.kept())
	}
	after, _ := f.d.Get(ctx, res.Decision.ID)
	if after.ResumeStatus != deliveryDelivered || after.ResumeTarget != "main" {
		t.Fatalf("after wake: %+v", after)
	}
}

// A card carries the owner's decision only once they decided it: putting it off or ignoring it decides nothing.
func TestOnlyADecisionIsTheOwnersAnswer(t *testing.T) {
	now := time.Now()
	card := Card{Actions: []Action{{ID: "o1", Label: "Yes, all of them", OnPick: PickRelayMain}}}
	picked := func(state string) Decision {
		return Decision{State: state, ActionID: "o1", ResolvedAt: &now, Card: card}
	}
	for state, decided := range map[string]bool{StateExecuting: true, StateCompleted: true, StateRejected: true, StatePending: false,
		StateSnoozed: false, StateDismissed: false, StateWithdrawn: false} {
		if answer, ok := OwnerAnswer(picked(state)); ok != decided || ok && answer != "Yes, all of them" {
			t.Errorf("%s: %q, %v", state, answer, ok)
		}
	}
	custom := Decision{State: StateCompleted, ActionID: ActionCustom, CustomText: "No new layer.", Note: "say it once", ResolvedAt: &now}
	if answer, ok := OwnerAnswer(custom); !ok || answer != "No new layer. (say it once)" {
		t.Errorf("custom: %q, %v", answer, ok)
	}
}

func TestOnlyCurrentRoomQuestionsCanWait(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), t.Context()
	other := f.ask(t, AskRequest{Key: "older/draft", Room: "room_example", Question: "Archived?", Options: []string{"Yes"}})
	if waiting, err := f.d.RoomsWaiting(ctx); err != nil || waiting["room_example"] {
		t.Fatal(waiting, err)
	}
	if _, err := f.d.Resolve(ctx, ResolveRequest{ID: other.ID, ActionID: "o1", ExpectedStateHash: other.StateHash}); codeOf(err) != CodeNotPending {
		t.Fatalf("unsupported action: %v", err)
	}
	if _, err := f.d.Request(ForRoom(ctx, "room_example"), RequestArgs{Question: "Choose?", Options: []string{"Today", "Tomorrow"}}); err != nil {
		t.Fatal(err)
	}
	if waiting, err := f.d.RoomsWaiting(ctx); err != nil || !waiting["room_example"] {
		t.Fatal(waiting, err)
	}
}
