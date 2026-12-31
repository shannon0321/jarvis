package inboxconsumers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire/eval"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type observeCommand struct {
	result eval.CommandResult
	err    error
	calls  []hookwire.Invocation
}

func (c *observeCommand) RunCommand(_ context.Context, _ hookwire.HandlerConfig, in hookwire.Invocation) (eval.CommandResult, error) {
	c.calls = append(c.calls, in)
	return c.result, c.err
}

func TestInboxObserveWindowBreakerAndOwnerRetry(t *testing.T) {
	ctx := t.Context()
	r := newRig(t, "a", "b", "c", "d", "e", "f", "g", "h", "i")
	rule, err := eval.CheckRule(json.RawMessage(`{"id":"demo/window","event":"InboxReceived","mode":"observe","match":{"sources":["http:demo"]},
		"coalesce":{"by":"source","window_ms":3600000,"max_batch":2},"limits":{"max_concurrent":1},
		"handler":{"type":"command","command":["/example/hook"],"failure_policy":"fail_open"}}`))
	if err != nil {
		t.Fatal(err)
	}
	rawRule, _ := json.Marshal(rule)
	if _, err := r.db.CommitExtensionBrick(ctx, managerstore.BrickHook, rule.ID, string(rawRule), 0); err != nil {
		t.Fatal(err)
	}
	command := &observeCommand{}
	engine := eval.New(eval.Dependencies{Store: rulesSource{[]eval.Stored{{Rule: rule}}}, Commands: command})
	r.deps.Rules = fixedRules{engine}
	engine.Refresh()
	add := func(ids ...string) {
		t.Helper()
		for _, id := range ids {
			ev, _, _ := r.book.Event(ctx, id, "")
			plan := r.Received(ev, nil)
			if len(plan.Deliveries) != 1 {
				t.Fatalf("plan for %s: %+v", id, plan)
			}
			if _, err := r.db.AddInboxDelivery(ctx, plan.Deliveries[0]); err != nil {
				t.Fatal(err)
			}
		}
	}
	add("a")
	r.run()
	if len(command.calls) != 0 {
		t.Fatal("a partial window ran early")
	}
	add("b")
	r.run()
	first := r.row(t, "a")
	second := r.row(t, "b")
	if len(command.calls) != 1 || first.State != "delivered" || second.State != "delivered" || first.RunID != second.RunID {
		t.Fatalf("window early flush: %d calls, %+v %+v", len(command.calls), first, second)
	}
	call := command.calls[0]
	if call.Causal.DispatchGen != 1 || call.Causal.Trust != hookwire.TrustInternal || call.InvocationID != first.RunID {
		t.Fatalf("dispatch lineage: %+v", call.Causal)
	}

	add("c")
	r.clock.add(time.Hour)
	command.err = errors.New("handler failed")
	r.run()
	failed := r.row(t, "c")
	if failed.State != "pending" || !failed.NotBefore.Equal(r.clock.Now().Add(time.Minute)) {
		t.Fatalf("backoff: %+v", failed)
	}
	r.run()
	if len(command.calls) != 2 {
		t.Fatal("backoff ran early")
	}
	r.clock.add(time.Minute)
	command.err = context.DeadlineExceeded
	r.run()
	timedOut := r.row(t, "c")
	if timedOut.State != "uncertain" || timedOut.RunID != failed.RunID {
		t.Fatalf("timeout: %+v", timedOut)
	}
	r.clock.add(time.Hour)
	r.run()
	if len(command.calls) != 3 {
		t.Fatal("uncertain timeout retried")
	}

	command.err = nil
	command.result.ExitCode = 2
	if _, err := r.Retry(ctx, timedOut.RunID); err != nil {
		t.Fatal(err)
	}
	r.run()
	if retried := r.row(t, "c"); retried.State != "failed" || retried.RunID != timedOut.RunID || retried.Attempts != 3 {
		t.Fatalf("owner retry and terminal exit 2: %+v", retried)
	}
	for _, id := range []string{"d", "e"} {
		add(id)
		r.clock.add(time.Hour)
		r.run()
	}
	flow, err := r.Flow(ctx)
	var failures int
	var by string
	stateErr := r.db.QueryRow(ctx, `SELECT failures, paused_by FROM inbox_rule_state WHERE rule_id = $1`, rule.ID).Scan(&failures, &by)
	if err != nil || stateErr != nil || flow.PausedRules != 1 || failures != 5 || by != "breaker" {
		t.Fatalf("breaker: %+v %d %q %v %v", flow, failures, by, err, stateErr)
	}
	add("f", "g")
	r.run()
	if len(command.calls) != 6 {
		t.Fatalf("paused rule ran: %d calls", len(command.calls))
	}
	mux := http.NewServeMux()
	r.RegisterRoutes(func(path string, fn http.HandlerFunc) { mux.HandleFunc(path, fn) })
	pause := func(route, role string, code int) {
		t.Helper()
		_, path, _ := strings.Cut(route, " ")
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"rule_id":"demo/window"}`))
		req.Header.Set(assistantwire.RoleHeader, role)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != code {
			t.Fatalf("%s: %d %s", route, rec.Code, rec.Body)
		}
	}
	pause(assistantwire.InboxRuleResumeRoute, "extension", 403)
	pause(assistantwire.InboxRuleResumeRoute, "full", 200)
	command.result.ExitCode = 0
	r.run()
	if len(command.calls) != 7 || r.row(t, "f").State != "delivered" {
		t.Fatal("owner resume did not start the queued batch")
	}
	pause(assistantwire.InboxRulePauseRoute, "full", 200)
	add("h", "i")
	r.run()
	if len(command.calls) != 7 {
		t.Fatal("owner pause did not stop claims")
	}
}

func TestInboxObserveClaimQuotas(t *testing.T) {
	r := newRig(t)
	ctx := t.Context()
	clock := r.clock.Now()
	var policies []managerstore.InboxBatchRule
	for range 3 {
		id := fmt.Sprintf("observe-%d", len(policies))
		rule := hookwire.RuleConfig{ID: id, Event: hookwire.InboxReceived, Mode: hookwire.ModeObserve,
			Handler: hookwire.HandlerConfig{Type: hookwire.Agent, Target: &hookwire.AgentTargetConfig{Kind: "main"}}}
		rawRule, _ := json.Marshal(rule)
		if _, err := r.db.CommitExtensionBrick(ctx, managerstore.BrickHook, id, string(rawRule), 0); err != nil {
			t.Fatal(err)
		}
		digest := ruleDigest(rule)
		policies = append(policies, managerstore.InboxBatchRule{ID: id, Digest: digest, Concurrent: 1, MaxBatch: 1, Hourly: 30, Agent: true})
		for i := range 31 {
			item := fmt.Sprintf("item-%d", i)
			if _, err := r.db.AddInboxDelivery(ctx, managerstore.InboxDelivery{RuleID: id, RuleDigest: digest, ItemID: item, Version: "v1",
				BatchKey: item, NotBefore: clock, CreatedAt: clock, UpdatedAt: clock, State: "pending"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	at := clock
	claim := func(run string) []managerstore.InboxDelivery {
		t.Helper()
		batch, err := r.db.ClaimInboxBatch(ctx, policies, 1, at, at.Add(lease), run)
		if err != nil {
			t.Fatal(err)
		}
		return batch
	}
	totals := map[string]int{}
	for i := range 60 {
		batch := claim(fmt.Sprintf("run-%d", i))
		if len(batch) != 1 {
			t.Fatalf("claim %d: %+v", i, batch)
		}
		if i == 0 && len(claim("another-writer")) != 0 {
			t.Fatal("running cap exceeded")
		}
		totals[batch[0].RuleID]++
		batch[0] = ended(batch[0], at, "", false, nil)
		if err := r.db.SettleInboxBatch(ctx, batch, breakerFailures); err != nil {
			t.Fatal(err)
		}
	}
	if len(claim("over-quota")) != 0 || totals["observe-0"] != 30 || totals["observe-1"] != 30 {
		t.Fatalf("hourly run quotas: %+v", totals)
	}
	rows, err := r.db.InboxRuleDeliveries(ctx, "observe-2", 31)
	if err != nil || len(rows) != 31 {
		t.Fatalf("global quota ledger: %d rows, %v", len(rows), err)
	}
	for _, row := range rows {
		if row.State != "skipped" || row.Reason != "quota" {
			t.Fatalf("global quota row: %+v", row)
		}
	}
}

type uncertainWorker struct {
	starts   int
	sessions []string
}

func (*uncertainWorker) Computer(context.Context, hookwire.AgentTargetConfig) (string, error) {
	return "box", nil
}
func (*uncertainWorker) Session(_ context.Context, _, id string) (proto.Session, bool, error) {
	return proto.Session{SessionID: id, Cwd: "/work", Status: proto.StatusIdle}, true, nil
}
func (w *uncertainWorker) Start(context.Context, string, hookwire.AgentTargetConfig) (proto.Session, error) {
	w.starts++
	return proto.Session{SessionID: fmt.Sprint(w.starts), Cwd: "/work"}, nil
}
func (w *uncertainWorker) Send(_ context.Context, _, id string, _ hookwire.AgentTargetConfig, _ AgentDeliveryRequest) (bool, error) {
	w.sessions = append(w.sessions, id)
	if len(w.sessions) == 1 {
		return true, context.DeadlineExceeded
	}
	return false, nil
}

func TestInboxRetryStaysWithTheOriginalFreshSession(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := newRig(t, "a")
	rule := hookwire.RuleConfig{ID: "digest", Event: hookwire.InboxReceived, Mode: hookwire.ModeObserve, Match: hookwire.Matcher{Sources: []string{"http:demo"}},
		Handler: hookwire.HandlerConfig{Type: hookwire.Agent, Target: &hookwire.AgentTargetConfig{Kind: "agent", Cwd: "/work", Machine: "box", Title: "Checks"}}}
	raw, _ := json.Marshal(rule)
	if _, err := r.db.CommitExtensionBrick(ctx, managerstore.BrickHook, rule.ID, string(raw), 0); err != nil {
		t.Fatal(err)
	}
	w := &uncertainWorker{}
	r.deps.Specialists = w
	r.deps.Rules = fixedRules{eval.New(eval.Dependencies{Store: rulesSource{[]eval.Stored{{Rule: rule}}}})}
	r.deps.Rules.Refresh()
	ev, _, _ := r.book.Event(ctx, "a", "")
	if _, err := r.db.AddInboxDelivery(ctx, r.Received(ev, nil).Deliveries[0]); err != nil {
		t.Fatal(err)
	}
	r.run()
	first := r.row(t, "a")
	if first.State != "uncertain" || first.OutcomeRef != "session:box/1" {
		t.Fatalf("lost address: %+v", first)
	}
	if _, err := r.Retry(ctx, first.RunID); err != nil {
		t.Fatal(err)
	}
	r.run()
	if got := r.row(t, "a"); got.State != "delivered" || got.RunID != first.RunID || got.OutcomeRef != first.OutcomeRef || w.starts != 1 || strings.Join(w.sessions, ",") != "1,1" {
		t.Fatalf("changed retry: %+v %+v", got, w)
	}
}
