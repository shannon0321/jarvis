package extmgr

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// sentLedgerStore is keepStore with the ledger in memory (the database's rows, same paging).
type sentLedgerStore struct {
	*keepStore
	mu     sync.Mutex
	rows   []managerstore.SentAsUser // oldest first, as written
	pruned []time.Time               // the cuts PruneSentAsUser was given
}

func newSentLedgerStore() *sentLedgerStore { return &sentLedgerStore{keepStore: newKeepStore()} }

func (s *sentLedgerStore) RecordSentAsUser(_ context.Context, r managerstore.SentAsUser) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r.ID = int64(len(s.rows) + 1)
	s.rows = append(s.rows, r)
	return r.ID, nil
}

func (s *sentLedgerStore) PruneSentAsUser(_ context.Context, before time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruned = append(s.pruned, before)
	return 0, nil
}

func (s *sentLedgerStore) all() []managerstore.SentAsUser {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]managerstore.SentAsUser(nil), s.rows...)
}

func objectOf(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return m
}

// A write that went out is a row with where it went, what it said, the conversation that asked and how it was let
// through: the rule, or the card with its id and who answered it. A write the user declined, and the reply the user
// sent from their own device, are none.
func TestSentLedgerRecordsWhatWentOut(t *testing.T) {
	h := newTestManager(t)
	st := newSentLedgerStore()
	h.store = st
	h.connectors = h.newConnectors([]connector.Rule{{Connector: "example", Action: "example_send", Match: map[string]any{"chat": "auto"}, Decision: connector.Allow}})
	if err := h.addConnector(newThreadsConnector()); err != nil {
		t.Fatal(err)
	}
	yes, no := true, false
	answer := func(r proto.Resolution) { hubOf(h).answer = func(proto.Interaction) proto.Resolution { return r } }
	send := func(by asker, args string) proto.ToolResult {
		return h.callConnector(context.Background(), by, "example_send", json.RawMessage(args))
	}

	// The user allowed it on the phone.
	answer(proto.Resolution{Allow: &yes})
	if r := send(asker{machine: "box", session: "conv1"}, `{"chat":"u1","text":"hi there","reply_to":3}`); r.IsError {
		t.Fatalf("send: %+v", r)
	}
	rows := st.all()
	cards := hubOf(h).asked()
	if len(rows) != 1 || len(cards) != 1 {
		t.Fatalf("rows %+v, cards %+v", rows, cards)
	}
	row := rows[0]
	through := objectOf(t, row.LetThrough)
	if row.Connector != "example" || row.Action != "example_send" || row.Text != "hi there" || row.At.IsZero() ||
		!strings.HasPrefix(row.Summary, "发给示例用户") || strings.Contains(row.Summary, "\n") {
		t.Fatalf("row %+v", row)
	}
	if target := objectOf(t, row.Target); target["chat"] != "u1" || target["reply_to"] != float64(3) || len(target) != 2 {
		t.Fatalf("target %s", row.Target)
	}
	if origin := objectOf(t, row.Origin); origin["machine_id"] != "box" || origin["session_id"] != "conv1" || len(origin) != 2 {
		t.Fatalf("origin %s", row.Origin)
	}
	if through["kind"] != "card" || through["interaction_id"] != cards[0].ID || through["answered_by"] != nil || len(through) != 2 {
		t.Fatalf("let through %s, the card was %s", row.LetThrough, cards[0].ID)
	}

	// The assistant answered the card for the user.
	answer(proto.Resolution{Allow: &yes, AnsweredBy: proto.AnsweredByAssistant})
	send(asker{machine: "box"}, `{"chat":"u1","text":"second"}`)
	rows = st.all()
	if len(rows) != 2 || objectOf(t, rows[1].LetThrough)["answered_by"] != proto.AnsweredByAssistant || objectOf(t, rows[1].Origin)["session_id"] != nil {
		t.Fatalf("answered by the assistant: %+v", rows)
	}

	// A rule allowed it: no card, the rule is the reason.
	asked := len(hubOf(h).asked())
	send(asker{machine: "box", session: "conv2"}, `{"chat":"auto","text":"routine"}`)
	rows = st.all()
	if len(rows) != 3 || len(hubOf(h).asked()) != asked {
		t.Fatalf("by rule: %d rows, %d cards", len(rows), len(hubOf(h).asked())-asked)
	}
	through = objectOf(t, rows[2].LetThrough)
	rule, _ := through["rule"].(map[string]any)
	if through["kind"] != "rule" || through["interaction_id"] != nil || rule["connector"] != "example" || rule["action"] != "example_send" ||
		rule["decision"] != "allow" || objectOf(t, rows[2].Target)["chat"] != "auto" {
		t.Fatalf("let through by rule %s", rows[2].LetThrough)
	}

	// Declined: nothing went out, nothing is kept.
	answer(proto.Resolution{Allow: &no})
	if r := send(asker{machine: "box"}, `{"chat":"u1","text":"never sent"}`); !r.IsError || len(st.all()) != 3 {
		t.Fatalf("declined: %+v, %d rows", r, len(st.all()))
	}
}

type threadsConnector struct {
	mu   sync.Mutex
	sent []string
}

func newThreadsConnector() *threadsConnector { return &threadsConnector{} }
func (*threadsConnector) ID() string         { return "example" }
func (*threadsConnector) Name() string       { return "Example" }
func (*threadsConnector) Manifest() connector.Manifest {
	return connector.Manifest{Capabilities: []connector.Capability{connector.CapStatus, connector.CapActions}}
}
func (*threadsConnector) Status(context.Context) connector.Status {
	return connector.Status{State: connector.StateOK}
}
func (*threadsConnector) Actions() []proto.Tool { return []proto.Tool{{Name: "example_send"}} }
func (*threadsConnector) Describe(_ context.Context, _ string, args json.RawMessage) (connector.Action, string, error) {
	return connector.Action{Visible: "示例用户"}, "发给示例用户：" + string(args), nil
}
func (c *threadsConnector) Do(_ context.Context, _ string, args json.RawMessage) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent = append(c.sent, string(args))
	return `{"sent":{"id":41}}`, nil
}

// refThreads is threadsConnector that says which message each write made (connector.RefActions).
type refThreads struct {
	*threadsConnector
	ref string
}

func (c *refThreads) DoRef(ctx context.Context, name string, args json.RawMessage) (connector.DoResult, error) {
	text, err := c.threadsConnector.Do(ctx, name, args)
	return connector.DoResult{Text: text, MessageRef: c.ref}, err
}

// The id a connector gives for what it wrote is the row's message_ref, kept as the service wrote it but trimmed, with
// no NUL (Postgres refuses a row that has one); one over 200 characters is not cut (a cut id points at nothing) but
// left empty. A connector that gives none leaves it empty, and the row is written all the same.
func TestSentLedgerKeepsTheMessageRef(t *testing.T) {
	h := newTestManager(t)
	st := newSentLedgerStore()
	h.store = st
	h.connectors = h.newConnectors([]connector.Rule{{Connector: "*", Action: "*", Decision: connector.Allow}})
	c := &refThreads{threadsConnector: newThreadsConnector()}
	if err := h.addConnector(c); err != nil {
		t.Fatal(err)
	}
	send := func(ref string) managerstore.SentAsUser {
		t.Helper()
		c.ref = ref
		before := len(st.all())
		if r := h.callConnector(context.Background(), asker{}, "example_send", json.RawMessage(`{"chat":"u1","text":"hi"}`)); r.IsError {
			t.Fatalf("send: %+v", r)
		}
		rows := st.all()
		if len(rows) != before+1 {
			t.Fatalf("%d rows after %d", len(rows), before)
		}
		return rows[before]
	}
	for _, tc := range []struct{ name, ref, want string }{
		{"a plain id", "41", "41"},
		{"an id of the service's own form", "x:123/45", "x:123/45"},
		{"trimmed and without NUL", " om_\x00a1 \n", "om_a1"},
		{"exactly 200 characters", strings.Repeat("长", 200), strings.Repeat("长", 200)},
		{"over 200 characters is none, not cut", strings.Repeat("长", 201), ""},
		{"none", "", ""},
	} {
		if row := send(tc.ref); row.MessageRef != tc.want || row.Text != "hi" {
			t.Errorf("%s: message_ref %q, want %q", tc.name, row.MessageRef, tc.want)
		}
	}

	// A connector without RefActions: the row is there, with no id.
	h2 := newTestManager(t)
	st2 := newSentLedgerStore()
	h2.store = st2
	h2.connectors = h2.newConnectors([]connector.Rule{{Connector: "*", Action: "*", Decision: connector.Allow}})
	if err := h2.addConnector(newThreadsConnector()); err != nil {
		t.Fatal(err)
	}
	if r := h2.callConnector(context.Background(), asker{}, "example_send", json.RawMessage(`{"chat":"u1","text":"hi"}`)); r.IsError {
		t.Fatalf("send: %+v", r)
	}
	if rows := st2.all(); len(rows) != 1 || rows[0].MessageRef != "" || rows[0].Text != "hi" {
		t.Fatalf("without RefActions: %+v", rows)
	}
}

// Without a database nothing is kept and the write still goes out.
func TestSentLedgerWithoutADatabase(t *testing.T) {
	h := newTestManager(t)
	h.store = newKeepStore()
	h.connectors = h.newConnectors(nil)
	c := newThreadsConnector()
	if err := h.addConnector(c); err != nil {
		t.Fatal(err)
	}
	if r := h.callConnector(context.Background(), asker{}, "example_send", json.RawMessage(`{"chat":"u1","text":"x"}`)); r.IsError || len(c.sent) != 1 {
		t.Fatalf("%+v %v", r, c.sent)
	}
}

// Where a write went is read from the arguments the connector was given.
func TestSentTargets(t *testing.T) {
	for _, c := range []struct {
		name, action, args string
		target             string
		brief              string
	}{
		{"a GitHub comment", "github_comment", `{"repo":"example-org/example-repo","number":12,"body":"x"}`,
			`{"ref":"example-org/example-repo#12"}`, "example-org/example-repo#12"},
		{"a GitHub thread reply", "github_comment", `{"chat":"example-org/example-repo#12","text":"x"}`,
			`{"ref":"example-org/example-repo#12"}`, "example-org/example-repo#12"},
		{"an extension's chat", "example_send", `{"chat":"u1","text":"secret words","reply_to":3,"extra":{"a":1}}`,
			`{"chat":"u1","reply_to":3}`, "chat u1, reply_to 3"},
		{"a list of recipients", "example_send", `{"to":["a@example.com","b@example.com"],"body":"x"}`,
			`{"to":["a@example.com","b@example.com"]}`, "to [a@example.com b@example.com]"},
		{"none of the usual fields", "example_post", `{"title":"t","body":"b"}`, `{"arg_keys":["body","title"]}`, ""},
		{"a GitHub write it cannot read", "github_comment", `{"body":"x"}`, `{"arg_keys":["body"]}`, ""},
		{"arguments that are not an object", "example_send", `[1]`, `{}`, ""},
		{"no arguments", "example_send", `{}`, `{}`, ""},
	} {
		target, brief := sentTarget(c.action, json.RawMessage(c.args))
		got, _ := json.Marshal(target)
		if string(got) != c.target || brief != c.brief {
			t.Errorf("%s: %s (%q), want %s (%q)", c.name, got, brief, c.target, c.brief)
		}
	}
}

// What goes into a row is text Postgres takes, and a long value is cut.
func TestSentRowIsCleanAndShort(t *testing.T) {
	long := strings.Repeat("长", sentValueMost+50)
	row := sentRow(connector.Sent{Connector: "example", Action: "example_send", Text: "a\x00b\xffc",
		Args:    json.RawMessage(`{"chat":"c\u0000d","subject":"` + long + `"}`),
		Through: connector.LetThrough{Kind: connector.ThroughCard, Summary: "\n  " + strings.Repeat("字", 500) + "\nsecond line"}}, nil)
	if row.Text != "abc" || strings.Contains(string(row.Target), `\u0000`) || objectOf(t, row.Target)["chat"] != "cd" {
		t.Fatalf("text %q, target %s", row.Text, row.Target)
	}
	if got := []rune(objectOf(t, row.Target)["subject"].(string)); len(got) != sentValueMost {
		t.Fatalf("a long value is %d characters", len(got))
	}
	if n := len([]rune(row.Summary)); n != sentSummaryMost || strings.Contains(row.Summary, "second") {
		t.Fatalf("summary of %d characters: %.30q", n, row.Summary)
	}
	if string(row.Origin) != `{}` || objectOf(t, row.LetThrough)["kind"] != "card" || objectOf(t, row.LetThrough)["interaction_id"] != nil {
		t.Fatalf("origin %s, let through %s", row.Origin, row.LetThrough)
	}
	// A rule's write with no card says what it was and where it went.
	row = sentRow(connector.Sent{Connector: "github", Action: "github_comment", Args: json.RawMessage(`{"repo":"o/r","number":2,"body":"x"}`),
		Through: connector.LetThrough{Kind: connector.ThroughRule, Rule: &connector.Rule{Connector: "github", Action: "*", Decision: connector.Allow}}}, nil)
	if row.Summary != "github_comment o/r#2" {
		t.Fatalf("summary %q", row.Summary)
	}
}

// The ledger is pruned to hub.json's sent_ledger_days: 90 when it says nothing, never when it is below 0. The cut
// is exactly that many days of 24 h back, also right after a DST change (US DST ended 2026-11-01): counted in the
// clock's zone it was an hour off.
func TestSentLedgerPrune(t *testing.T) {
	zone, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Skip("no time zone data:", err)
	}
	now := time.Date(2026, 11, 6, 10, 0, 0, 0, zone) // after the DST change; 7 and 90 days back are before it
	sentLedgerNow = func() time.Time { return now }
	t.Cleanup(func() { sentLedgerNow = time.Now })
	for _, c := range []struct {
		days int
		want int // days the cut is back from now; 0: no cut
	}{{0, 90}, {7, 7}, {-1, 0}} {
		h := newTestManager(t)
		st := newSentLedgerStore()
		h.store = st
		h.cfg.SentLedgerDays = c.days
		h.pruneSentLedger(context.Background())
		if c.want == 0 {
			if len(st.pruned) != 0 {
				t.Errorf("sent_ledger_days %d pruned: %v", c.days, st.pruned)
			}
			continue
		}
		if len(st.pruned) != 1 {
			t.Errorf("sent_ledger_days %d: %d cuts", c.days, len(st.pruned))
			continue
		}
		if back := now.Sub(st.pruned[0]); back != time.Duration(c.want)*24*time.Hour {
			t.Errorf("sent_ledger_days %d cut %v ago, want %v", c.days, back, time.Duration(c.want)*24*time.Hour)
		}
	}
}
