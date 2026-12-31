package inboxconsumers

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire/eval"
)

// decidingRules answer as they are told, and count the refreshes.
type decidingRules struct {
	noRules
	payload, reason, rule string
	seen                  []hookwire.Invocation
	refreshes             int
}

func (r *decidingRules) Gate(in hookwire.Invocation, cooling func(string, time.Duration) bool) (hookwire.Decision, string) {
	r.seen = append(r.seen, in)
	if r.rule == "" {
		return hookwire.Decision{Action: hookwire.Pass}, ""
	}
	return hookwire.Decision{Action: hookwire.TransformPayload, TransformPayload: json.RawMessage(r.payload), Reason: r.reason}, r.rule
}

func (r *decidingRules) Refresh() { r.refreshes++ }

func arrived() assistantwire.InboxEvent {
	return assistantwire.InboxEvent{ItemID: "example:1", Version: "v1", IngestOrigin: assistantwire.InboxFromConnector,
		Source: "github", ThreadKey: "conn:github:demo#1", Kind: "review_requested",
		ChannelKind: "im_group", Conversation: &assistantwire.ChannelConversation{ID: "chat:10", Name: "Alerts"}, Sender: "Alice",
		AddressedTo: "owner", Title: "[Dependabot] Bump demo", Text: "disk at 91%", AdapterID: "gw"}
}

// A filing and a tier are a row of the ledger, written as settled with the item; a note alone and a pass write none.
func TestReceivedPlansWhatTheRulesDecide(t *testing.T) {
	at := time.Date(2026, 12, 25, 9, 30, 0, 0, time.UTC)
	row := func(reason string) []managerstore.InboxDelivery {
		return []managerstore.InboxDelivery{{RuleID: "fold", ItemID: "example:1", Version: "v1", Source: "github", AdapterID: "gw",
			BatchKey: "conn:github:demo#1", State: assistantwire.InboxDeliveryDelivered,
			Reason: reason, Outcome: "Fold bumps", NotBefore: at, FinishedAt: &at, CreatedAt: at, UpdatedAt: at}}
	}
	for _, tc := range []struct {
		name, payload, rule string
		want                managerstore.InboxPlan
	}{
		{"an archive", `{"archive":true,"tier":"fyi","note":"bumps\nof deps"}`, "fold",
			managerstore.InboxPlan{Archive: true, Tier: "fyi", Note: "bumps of deps", GateRuleID: "fold", Deliveries: row(assistantwire.InboxReasonGateArchived)}},
		{"a tier", `{"tier":"noise"}`, "fold", managerstore.InboxPlan{Tier: "noise", GateRuleID: "fold", Deliveries: row(assistantwire.InboxReasonGateRetiered)}},
		{"a note", `{"note":"seen"}`, "fold", managerstore.InboxPlan{Note: "seen", GateRuleID: "fold"}},
		{"a pass", "", "", managerstore.InboxPlan{}},
		{"no patch", "", "fold", managerstore.InboxPlan{}},
	} {
		rules := &decidingRules{payload: tc.payload, reason: "Fold bumps", rule: tc.rule}
		d := New(Dependencies{Rules: rules, Clock: &testClock{at: at}})
		if got := d.Received(arrived(), nil); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %+v", tc.name, got)
		}
		if len(rules.seen) != 1 || rules.seen[0].Event != hookwire.InboxReceived || rules.seen[0].Plane != hookwire.Manager {
			t.Errorf("%s: asked %+v", tc.name, rules.seen)
		}
	}
	if got := New(Dependencies{Clock: &testClock{at: at}}).Received(arrived(), nil); !reflect.DeepEqual(got, managerstore.InboxPlan{}) {
		t.Errorf("without hooks: %+v", got)
	}
}

// fixedRules are the gate of an evaluator over rules of the store.
type fixedRules struct{ e *eval.Engine }

func (r fixedRules) Gate(in hookwire.Invocation, cooling func(string, time.Duration) bool) (hookwire.Decision, string) {
	return r.e.InboxGate(in, cooling)
}
func (r fixedRules) Refresh() { r.e.Refresh() }
func (r fixedRules) MatchObserve(in hookwire.Invocation) []hookwire.RuleConfig {
	return r.e.MatchObserve(in)
}
func (r fixedRules) InboxObserveRules() []hookwire.RuleConfig { return r.e.InboxObserveRules() }
func (r fixedRules) Execute(ctx context.Context, rule hookwire.RuleConfig, in hookwire.Invocation) (hookwire.Decision, error) {
	return r.e.Execute(ctx, rule, in)
}

type rulesSource struct{ rules []eval.Stored }

func (s rulesSource) Revision() uint64              { return 1 }
func (s rulesSource) Rules() ([]eval.Stored, error) { return s.rules, nil }

// Every Inbox match key reads the field of an InboxEvent it names, so the two agree on the wire.
func TestReceivedMatchesTheEventTheConsumersSee(t *testing.T) {
	for _, match := range []string{
		`{"sources":["github"]}`, `{"adapter_ids":["gw"]}`, `{"channel_kinds":["im_group"]}`, `{"conversations":["chat:10"]}`,
		`{"conversations":["Alerts"]}`, `{"senders":["Alice"]}`, `{"addressed_to":["owner"]}`, `{"kinds":["review_requested"]}`,
		`{"title_regex":"^\\[Dependabot\\]"}`, `{"text_regex":"disk at"}`,
	} {
		rule, err := eval.CheckRule(json.RawMessage(`{"id":"r","event":"InboxReceived","match":` + match +
			`,"handler":{"type":"declarative","action":"transform_payload","transform_payload":{"archive":true}}}`))
		if err != nil {
			t.Fatal(match, err)
		}
		engine := eval.New(eval.Dependencies{Store: rulesSource{[]eval.Stored{{Rule: rule}}}})
		engine.Refresh()
		d := New(Dependencies{Rules: fixedRules{engine}, Clock: &testClock{}})
		if plan := d.Received(arrived(), nil); !plan.Archive || plan.GateRuleID != "r" {
			t.Errorf("%s missed the event: %+v", match, plan)
		}
	}
}

// The runner keeps the compiled rules current, off every lock.
func TestStepRefreshesTheRules(t *testing.T) {
	rules := &decidingRules{}
	d := New(Dependencies{Rules: rules, Clock: &testClock{}})
	d.Step(context.Background())
	d.Step(context.Background())
	if rules.refreshes != 2 || len(rules.seen) != 0 {
		t.Fatalf("%d refreshes, %d asks", rules.refreshes, len(rules.seen))
	}
}
