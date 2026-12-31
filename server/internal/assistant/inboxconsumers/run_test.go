package inboxconsumers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire/eval"
)

type testClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *testClock) After(time.Duration) <-chan time.Time { return nil }

func (c *testClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

// items is an Inbox of made-up events.
type items struct {
	mu  sync.Mutex
	ids map[string]bool
	// bound and own are what bound_todo reads (bound_todo_test.go).
	bound map[string]assistantwire.InboxBoundItem
	own   []string
}

func (b *items) RecentArrivals(context.Context, time.Time) (map[string]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := map[string]string{}
	for id := range b.ids {
		out[id] = "v1"
	}
	return out, nil
}

func (b *items) Event(_ context.Context, id, _ string) (assistantwire.InboxEvent, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.ids[id] {
		return assistantwire.InboxEvent{}, false, nil
	}
	return assistantwire.InboxEvent{ItemID: id, Version: "v1", Source: "http:demo", ThreadKey: "http:demo:t",
		Title: "Build failed", Text: strings.Repeat("x", maxTextRunes+5)}, true, nil
}

// agents answers each delivery as answer says (delivered when it is nil), waiting for hold first when it is set.
type agents struct {
	handingOver bool
	mu          sync.Mutex
	sent        []AgentDeliveryRequest
	answer      func() (string, bool, error)
	hold        chan struct{}
	started     chan string
	ctxErrs     []error
}

func (a *agents) MainHandingOver(context.Context) bool { return a.handingOver }

func (a *agents) Deliver(ctx context.Context, to AgentTarget, req AgentDeliveryRequest) (string, bool, error) {
	a.mu.Lock()
	a.sent = append(a.sent, req)
	answer, hold, started := a.answer, a.hold, a.started
	a.mu.Unlock()
	if started != nil {
		started <- req.Event.ItemID
	}
	if hold != nil {
		<-hold
	}
	a.mu.Lock()
	a.ctxErrs = append(a.ctxErrs, ctx.Err())
	a.mu.Unlock()
	if to.Kind != TargetMain {
		return "", false, Refused{Err: errors.New("unknown target " + to.Kind)}
	}
	if answer != nil {
		return answer()
	}
	return "session:m1/main", false, nil
}

func (a *agents) requests() []AgentDeliveryRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.sent)
}

type rig struct {
	*Domain
	db     *managerstore.Store
	clock  *testClock
	agents *agents
	book   *items
}

func newRig(t *testing.T, ids ...string) rig {
	t.Helper()
	store, err := managerstore.Open(context.Background(), dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	r := rig{db: store, clock: &testClock{at: now}, agents: &agents{}, book: &items{ids: map[string]bool{}}}
	for _, id := range ids {
		r.book.ids[id] = true
	}
	r.Domain = New(Dependencies{Store: func() Store { return store }, Book: r.book, Agents: r.agents, Clock: r.clock, Logf: t.Logf})
	return r
}

// run sends what is due and returns once each send is recorded.
func (r rig) run() {
	r.Step(context.Background())
	r.Wait()
}

func (r rig) rows(t *testing.T, id string) []managerstore.InboxDelivery {
	t.Helper()
	rows, err := r.db.InboxDeliveriesOf(context.Background(), []string{id})
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func (r rig) row(t *testing.T, id string) managerstore.InboxDelivery {
	t.Helper()
	rows := r.rows(t, id)
	if len(rows) != 1 {
		t.Fatalf("%s: %d rows", id, len(rows))
	}
	return rows[0]
}

func (r rig) send(t *testing.T, id string) assistantwire.InboxDeliverySummary {
	t.Helper()
	v, err := r.Send(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestOnlyOwnerInboxInputGoesThroughDuringHandover(t *testing.T) {
	r := newRig(t, "owner", "retry", "auto")
	failed := row(assistantwire.InboxRuleDeliverToMain, "retry", assistantwire.InboxDeliveryFailed, "")
	failed.RunID = "owner-retry"
	if _, err := r.db.AddInboxDelivery(t.Context(), failed); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Retry(t.Context(), failed.RunID); err != nil {
		t.Fatal(err)
	}
	r.send(t, "owner")
	rule := hookwire.RuleConfig{ID: "digest", Event: hookwire.InboxReceived, Mode: hookwire.ModeObserve, Match: hookwire.Matcher{Sources: []string{"http:demo"}},
		Handler: hookwire.HandlerConfig{Type: hookwire.Agent, Target: &hookwire.AgentTargetConfig{Kind: TargetMain}}}
	raw, _ := json.Marshal(rule)
	if _, err := r.db.CommitExtensionBrick(t.Context(), managerstore.BrickHook, rule.ID, string(raw), 0); err != nil {
		t.Fatal(err)
	}
	r.deps.Rules = fixedRules{eval.New(eval.Dependencies{Store: rulesSource{[]eval.Stored{{Rule: rule}}}})}
	r.deps.Rules.Refresh()
	ev, _, _ := r.book.Event(t.Context(), "auto", "")
	if _, err := r.db.AddInboxDelivery(t.Context(), r.Received(ev, nil).Deliveries[0]); err != nil {
		t.Fatal(err)
	}
	r.agents.handingOver = true
	r.run()
	if r.row(t, "retry").State != assistantwire.InboxDeliveryDelivered {
		t.Error("an explicit owner retry was held as automatic work")
	}
	if r.row(t, "auto").Attempts != 0 || r.row(t, "owner").State != assistantwire.InboxDeliveryDelivered {
		t.Fatal("the owner must go through while automatic delivery stays due")
	}
	r.agents.handingOver = false
	r.run()
	if r.row(t, "auto").State != assistantwire.InboxDeliveryDelivered || len(r.agents.requests()) != 3 {
		t.Fatal("automatic input did not resume exactly once")
	}
}

func TestSendToMainGoesOncePerVersion(t *testing.T) {
	r := newRig(t, "a")
	queued := r.send(t, "a")
	if queued.State != assistantwire.InboxDeliveryPending || queued.RuleID != assistantwire.InboxRuleOwnerSend || queued.Version != "v1" || queued.RunID != "" {
		t.Fatalf("queued: %+v", queued)
	}
	r.run()
	got := r.row(t, "a")
	if got.State != assistantwire.InboxDeliveryDelivered || got.OutcomeRef != "session:m1/main" || !strings.HasPrefix(got.RunID, "inbox-run-") ||
		got.Source != "http:demo" || got.BatchKey != "http:demo:t" || got.Trust != "" || got.FinishedAt == nil {
		t.Fatalf("delivered: %+v", got)
	}
	sent := r.agents.requests()
	if len(sent) != 1 || sent[0].RunID != got.RunID || len([]rune(sent[0].Event.Text)) != maxTextRunes+1 {
		t.Fatalf("sent %d: %+v", len(sent), sent)
	}
	if again := r.send(t, "a"); again.State != assistantwire.InboxDeliveryDelivered || again.RunID != got.RunID {
		t.Fatalf("asked again: %+v", again)
	}
	r.run()
	if n := len(r.agents.requests()); n != 1 {
		t.Fatalf("sent %d times", n)
	}
}

// A send that did not go is tried again after a wait, three times at most, under one run_id.
func TestRunnerTriesAgainWhatDidNotGo(t *testing.T) {
	r := newRig(t, "a")
	r.agents.answer = func() (string, bool, error) { return "", false, errors.New("the computer is offline") }
	r.send(t, "a")
	var runID string
	for attempt, wait := range []time.Duration{time.Minute, 5 * time.Minute, 0} {
		r.run()
		got := r.row(t, "a")
		if got.Attempts != attempt+1 || got.Error != "the computer is offline" || got.Outcome != "" || (runID != "" && got.RunID != runID) {
			t.Fatalf("attempt %d: %+v", attempt+1, got)
		}
		runID = got.RunID
		if wait == 0 {
			if got.State != assistantwire.InboxDeliveryFailed || got.FinishedAt == nil {
				t.Fatalf("out of attempts: %+v", got)
			}
			break
		}
		if got.State != assistantwire.InboxDeliveryPending || !got.NotBefore.Equal(r.clock.Now().Add(wait)) || got.FinishedAt != nil {
			t.Fatalf("waits %s: %+v", wait, got)
		}
		r.clock.add(wait - time.Second)
		r.run()
		if n := len(r.agents.requests()); n != attempt+1 {
			t.Fatalf("sent before its time: %d", n)
		}
		r.clock.add(time.Second)
	}
	r.clock.add(24 * time.Hour)
	r.run()
	sent := r.agents.requests()
	if len(sent) != 3 || slices.ContainsFunc(sent, func(q AgentDeliveryRequest) bool { return q.RunID != runID }) {
		t.Fatalf("sends: %+v", sent)
	}

	// The owner's retry is one more attempt under the same run_id.
	if _, err := r.Retry(context.Background(), runID); err != nil {
		t.Fatal(err)
	}
	r.agents.answer = nil
	r.run()
	if got := r.row(t, "a"); got.State != assistantwire.InboxDeliveryDelivered || got.RunID != runID || got.Attempts != 4 {
		t.Fatalf("retried: %+v", got)
	}
}

func TestRunnerKeepsARefusalAsFailed(t *testing.T) {
	r := newRig(t, "a")
	r.agents.answer = func() (string, bool, error) { return "", false, Refused{Err: errors.New("no main conversation")} }
	r.send(t, "a")
	r.run()
	if got := r.row(t, "a"); got.State != assistantwire.InboxDeliveryFailed || got.Attempts != 1 || got.Error != "no main conversation" ||
		got.Outcome != "no main conversation" {
		t.Fatalf("%+v", got)
	}
}

// A send that may have arrived is never sent again by itself; the owner's retry keeps its run_id.
func TestRunnerNeverSendsAnUncertainRunAgain(t *testing.T) {
	r := newRig(t, "a")
	r.agents.answer = func() (string, bool, error) { return "", true, context.DeadlineExceeded }
	r.send(t, "a")
	r.run()
	first := r.row(t, "a")
	for range 3 {
		r.clock.add(24 * time.Hour)
		r.run()
	}
	if got := r.row(t, "a"); got.State != assistantwire.InboxDeliveryUncertain || got.Attempts != 1 || len(r.agents.requests()) != 1 {
		t.Fatalf("%+v after %d sends", got, len(r.agents.requests()))
	}
	runs, err := r.Retry(context.Background(), first.RunID)
	if err != nil || len(runs.Runs) != 1 || runs.Runs[0].State != assistantwire.InboxDeliveryPending || runs.Runs[0].RunID != first.RunID {
		t.Fatalf("retry: %+v %v", runs, err)
	}
	r.agents.answer = nil
	r.run()
	sent := r.agents.requests()
	if got := r.row(t, "a"); got.State != assistantwire.InboxDeliveryDelivered || len(sent) != 2 || sent[1].RunID != first.RunID {
		t.Fatalf("%+v %+v", got, sent)
	}
	if runs, err := r.Retry(context.Background(), first.RunID); err != nil || runs.Runs[0].State != assistantwire.InboxDeliveryDelivered {
		t.Fatalf("a delivered run stays: %+v %v", runs, err)
	}
	if _, err := r.Retry(context.Background(), "inbox-run-none"); !errors.Is(err, errNoRun) {
		t.Fatalf("unknown run: %v", err)
	}
}

// A row left running by a sender that is gone (a restart) is uncertain once its lease runs out, and stays so.
func TestRunnerEndsALeaseThatRanOut(t *testing.T) {
	r := newRig(t, "a")
	r.send(t, "a")
	policy := managerstore.InboxBatchRule{ID: assistantwire.InboxRuleOwnerSend, Concurrent: 1, MaxBatch: 1}
	if rows, err := r.db.ClaimInboxBatch(context.Background(), []managerstore.InboxBatchRule{policy}, 1,
		r.clock.Now(), r.clock.Now().Add(lease), "inbox-run-lost"); len(rows) != 1 || err != nil {
		t.Fatal(rows, err)
	}
	r.run()
	if got := r.row(t, "a"); got.State != assistantwire.InboxDeliveryRunning {
		t.Fatalf("within its lease: %+v", got)
	}
	r.clock.add(lease + time.Second)
	r.run()
	r.clock.add(time.Hour)
	r.run()
	if got := r.row(t, "a"); got.State != assistantwire.InboxDeliveryUncertain || got.RunID != "inbox-run-lost" || len(r.agents.requests()) != 0 {
		t.Fatalf("%+v after %d sends", got, len(r.agents.requests()))
	}
}

// An item deleted before its delivery comes up has nothing to send; a rule this build cannot run keeps waiting.
func TestRunnerSkipsWhatIsGoneAndLeavesOtherRules(t *testing.T) {
	r := newRig(t, "a", "b")
	r.send(t, "a")
	delete(r.book.ids, "a")
	later := row("later-rule", "b", assistantwire.InboxDeliveryPending, "")
	if _, err := r.db.AddInboxDelivery(context.Background(), later); err != nil {
		t.Fatal(err)
	}
	r.run()
	if got := r.row(t, "a"); got.State != assistantwire.InboxDeliverySkipped || got.Reason != assistantwire.InboxReasonFiled {
		t.Fatalf("gone: %+v", got)
	}
	if got := r.row(t, "b"); got.State != assistantwire.InboxDeliveryPending || got.Attempts != 0 {
		t.Fatalf("another build's rule: %+v", got)
	}
	if n := len(r.agents.requests()); n != 0 {
		t.Fatalf("sent %d", n)
	}
}

// Sends run at once only as far as the bounds allow, and each row is sent once.
func TestRunnerKeepsItsBounds(t *testing.T) {
	ids := []string{"a", "b", "c", "d", "e"}
	r := newRig(t, ids...)
	r.agents.hold, r.agents.started = make(chan struct{}), make(chan string, 2*len(ids))
	for _, id := range ids {
		r.send(t, id)
	}
	ctx := context.Background()
	r.Step(ctx)
	r.Step(ctx) // a second pass starts no more than the bound
	for range maxRunningPerRule {
		<-r.agents.started
	}
	if n := len(r.agents.requests()); n != maxRunningPerRule || !r.Delivering() {
		t.Fatalf("running %d, delivering %v", n, r.Delivering())
	}
	close(r.agents.hold)
	r.Wait()
	for range len(ids) {
		r.run()
	}
	sent := r.agents.requests()
	seen := map[string]bool{}
	for _, q := range sent {
		seen[q.Event.ItemID] = true
	}
	if len(sent) != len(ids) || len(seen) != len(ids) || r.Delivering() {
		t.Fatalf("sent %d, %d items, delivering %v", len(sent), len(seen), r.Delivering())
	}
}

// Stopping the runner claims no more and waits for what it started, which is recorded although its context ended.
func TestRunStopsOnceItsSendsAreRecorded(t *testing.T) {
	r := newRig(t, "a", "b", "c")
	r.agents.hold, r.agents.started = make(chan struct{}), make(chan string, 3)
	r.send(t, "a")
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		r.Run(ctx)
	}()
	<-r.agents.started
	cancel()
	select {
	case <-stopped:
		t.Fatal("stopped with a send under way")
	default:
	}
	r.send(t, "b")
	close(r.agents.hold)
	<-stopped
	if got := r.row(t, "a"); got.State != assistantwire.InboxDeliveryDelivered {
		t.Fatalf("the send under way: %+v", got)
	}
	if got := r.row(t, "b"); got.State != assistantwire.InboxDeliveryPending {
		t.Fatalf("claimed after the stop: %+v", got)
	}
	if errs := r.agents.ctxErrs; len(errs) != 1 || errs[0] != nil {
		t.Fatalf("the send's context ended with the runner's: %v", errs)
	}
}

// The listing sees the rows of the version an item holds, newest change first; the flow line counts only while a rule
// is paused.
func TestDeliveriesAndSummaryOfTheListing(t *testing.T) {
	r := newRig(t, "a")
	ctx := context.Background()
	old := row(assistantwire.InboxRuleDeliverToMain, "a", assistantwire.InboxDeliveryFailed, "")
	old.Version = "v0"
	for _, x := range []managerstore.InboxDelivery{old, row(assistantwire.InboxRuleDeliverToMain, "a", assistantwire.InboxDeliveryFailed, "")} {
		if _, err := r.db.AddInboxDelivery(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	r.clock.add(time.Minute)
	r.send(t, "a")
	got, err := r.Deliveries(ctx, map[string]string{"a": "v1", "b": "v1"})
	if err != nil || len(got) != 1 || len(got["a"]) != 2 || got["a"][0].RuleID != assistantwire.InboxRuleOwnerSend || got["a"][1].State != assistantwire.InboxDeliveryFailed {
		t.Fatalf("%+v %v", got, err)
	}
	if v, err := r.Summary(ctx); v != nil || err != nil {
		t.Fatalf("no paused rule: %+v %v", v, err)
	}
	if err := r.db.Transaction(ctx, func(tx *db.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO inbox_rule_state (rule_id, paused_at, paused_by, updated_at) VALUES ('x', $1, 'owner', $1)`, now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	v, err := r.Summary(ctx)
	if err != nil || v == nil || *v != (assistantwire.InboxFlowSummary{PausedRules: 1, Attention: 1}) {
		t.Fatalf("%+v %v", v, err)
	}
}

func TestDeliverAndRetryRoutesAreTheOwners(t *testing.T) {
	r := newRig(t, "a")
	mux := http.NewServeMux()
	r.RegisterRoutes(func(pattern string, fn http.HandlerFunc) { mux.HandleFunc(pattern, fn) })
	post := func(path, role string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		if role != "" {
			req.Header.Set(assistantwire.RoleHeader, role)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	for _, role := range []string{"scoped", "extension", "answer"} {
		for _, path := range []string{"/api/v1/inbox/items/a/deliver", "/api/v1/inbox/runs/r/retry"} {
			if code, body := post(path, role); code != http.StatusForbidden {
				t.Errorf("%s %s: %d %s", role, path, code, body)
			}
		}
	}
	for path, code := range map[string]string{"/api/v1/inbox/items/zz/deliver": codeNoItem, "/api/v1/inbox/runs/zz/retry": codeNoRun} {
		if status, body := post(path, "full"); status != http.StatusNotFound || !strings.Contains(body, code) {
			t.Errorf("%s: %d %s", path, status, body)
		}
	}
	status, body := post("/api/v1/inbox/items/a/deliver", "")
	var queued assistantwire.InboxDeliverySummary
	if status != http.StatusOK || json.Unmarshal([]byte(body), &queued) != nil || queued.State != assistantwire.InboxDeliveryPending {
		t.Fatalf("deliver: %d %s", status, body)
	}
	r.agents.answer = func() (string, bool, error) { return "", true, errors.New("no answer") }
	r.run()
	status, body = post("/api/v1/inbox/runs/"+r.row(t, "a").RunID+"/retry", "full")
	var runs assistantwire.InboxFlowRuns
	if status != http.StatusOK || json.Unmarshal([]byte(body), &runs) != nil || len(runs.Runs) != 1 || runs.Runs[0].State != assistantwire.InboxDeliveryPending {
		t.Fatalf("retry: %d %s", status, body)
	}
	broken := New(Dependencies{Book: r.book, Clock: r.clock})
	if _, err := broken.Send(context.Background(), "a"); !errors.Is(err, errNoStore) {
		t.Fatalf("no store: %v", err)
	}
}
