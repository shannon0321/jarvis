package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/hookengine"
	"github.com/shannon0321/jarvis/server/internal/assistant/inbox"
	"github.com/shannon0321/jarvis/server/internal/assistant/inboxconsumers"
	"github.com/shannon0321/jarvis/server/internal/assistant/inboxingest"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire/eval"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// gateClock stands still at its moment until it is moved.
type gateClock struct{ at atomic.Int64 }

func (c *gateClock) Now() time.Time                       { return time.Unix(0, c.at.Load()).UTC() }
func (c *gateClock) After(time.Duration) <-chan time.Time { return nil }
func (c *gateClock) move(d time.Duration)                 { c.at.Add(int64(d)) }

// brittleStore is the database, with writes of items that fail while it is told to.
type brittleStore struct {
	*managerstore.Store
	failing atomic.Bool
}

var errBrittle = errors.New("the disk is full")

func (s *brittleStore) PutInboxItems(ctx context.Context, rows []managerstore.InboxRow) error {
	if s.failing.Load() {
		return errBrittle
	}
	return s.Store.PutInboxItems(ctx, rows)
}

func (s *brittleStore) ClaimInboxHTTPIngest(ctx context.Context, ingest managerstore.InboxHTTPIngest, item managerstore.InboxRow) (managerstore.InboxHTTPIngest, bool, error) {
	if s.failing.Load() {
		return managerstore.InboxHTTPIngest{}, false, errBrittle
	}
	return s.Store.ClaimInboxHTTPIngest(ctx, ingest, item)
}

// The whole way of an InboxReceived rule: the main conversation asks for it, the owner's card puts it in force at once,
// both ingest seams file by it before anything is written, the ledger and the flow say so, Undo and a re-report keep
// the item while a new version is judged again, a failed write files nothing and comes again, and turning it off stops
// it.
func TestInboxGateFromTheOwnersCardToTheLedger(t *testing.T) {
	ctx := context.Background()
	database, err := managerstore.Open(ctx, dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	store := &brittleStore{Store: database}
	f := newFakeHub().withMachine()
	svc := New(Options{Hub: f, Store: func() Store { return store }, Logf: t.Logf})
	setSettings(t, svc, func(v *Settings) { v.Main = "main-sess" })
	f.setSessions("server", proto.Session{SessionID: "main-sess", Assistant: true, Status: proto.StatusIdle})
	f.mu.Lock()
	f.known["main-sess"] = true
	f.mu.Unlock()
	// The Inbox and its consumers on a clock of the test's, composed as New composes them.
	clock := &gateClock{}
	clock.at.Store(time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC).UnixNano())
	svc.consumers = inboxconsumers.New(inboxconsumers.Dependencies{Store: storeOf[inboxconsumers.Store](svc), Book: inboxReader{svc},
		Agents: inboxAgents{svc}, Rules: &inboxRules{s: svc}, Clock: clock, Logf: t.Logf})
	svc.inbox = svc.newInboxDomain(clock)

	thing := func(n, last, sender, title string) connector.InboxThing {
		return connector.InboxThing{Thread: "demo/repo#" + n, Kind: "notification", Title: title, Sender: sender,
			Preview: title, Context: title, At: clock.Now(), Last: last, Tier: connector.TierFYI, Why: "Subscribed"}
	}
	var seen []connector.InboxThing // what GitHub reports each round
	round := func(add ...connector.InboxThing) {
		t.Helper()
		for _, a := range add {
			seen = slicesWith(seen, a)
		}
		if err := svc.InboxCollected(ctx, assistantwire.InboxRound{Round: assistantwire.RoundPoll, Names: map[string]string{"github": "GitHub"},
			Sources: []assistantwire.InboxSource{{ID: "github", Name: "GitHub", Things: seen}}}); err != nil {
			t.Fatal(err)
		}
	}
	item := func(n string) inbox.InboxItem {
		t.Helper()
		for _, it := range svc.inbox.List(true) {
			if it.Connector != nil && it.Connector.Thread == "demo/repo#"+n {
				return it
			}
		}
		return inbox.InboxItem{}
	}
	rows := func(id string) []managerstore.InboxDelivery {
		t.Helper()
		got, err := database.InboxDeliveriesOf(ctx, []string{id})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	settings := func(value string) proto.ToolResult {
		return svc.mcpCall(ctx, "server", "main-sess", "persona_settings", json.RawMessage(`{"action":"set","key":"hooks","value":`+value+`}`), true)
	}
	// ownerTurn ends the main conversation's turn, which a push delivered to it made untrusted (a turn keeps the lowest
	// trust that joined it, so the owner's word would not lift it), and opens one with the owner's own words.
	ownerTurn := func(id string) {
		t.Helper()
		ref := SessionRef{MachineID: "server", SessionID: "main-sess"}
		svc.TurnEnded(ctx, ref)
		svc.recordDirectOwnerInput(assistantwire.UserSpokeParams{SessionRef: ref, ClientMsgID: id, Text: "File the CI pushes"})
	}
	approve := func(value string) {
		t.Helper()
		if res := onCard(t, svc, "persona_settings", true, func() proto.ToolResult { return settings(value) }); res.IsError {
			t.Fatalf("%+v", res)
		}
	}

	// Nothing is filed before the owner turns the built-in on, and turning it on files nothing already there.
	round(thing("1", "a", "dependabot[bot]", "Bump demo from 1.0 to 1.1"))
	if it := item("1"); it.DoneAt != nil || len(rows(it.ID)) != 0 {
		t.Fatalf("filed while off: %+v %+v", it, rows(it.ID))
	}
	approve(`{"id":"builtin/fold-dependabot","enabled":true}`)
	round()
	if it := item("1"); it.DoneAt != nil {
		t.Fatalf("an item from before was filed: %+v", it)
	}

	// A new item is filed on its way in, with the ledger row in the same write.
	round(thing("2", "a", "dependabot[bot]", "Bump other from 2.0 to 2.1"), thing("3", "a", "bob", "Please review"))
	two := item("2")
	if two.DoneAt == nil || !two.DoneAt.Equal(clock.Now()) || two.DoneBy != "read" || item("3").DoneAt != nil {
		t.Fatalf("2: %+v\n3: %+v", two, item("3"))
	}
	got := rows(two.ID)
	if len(got) != 1 || got[0].RuleID != "builtin/fold-dependabot" || got[0].State != assistantwire.InboxDeliveryDelivered ||
		got[0].Reason != assistantwire.InboxReasonGateArchived || got[0].Outcome != "Dependabot" ||
		got[0].Version != assistantwire.InboxItemVersion(two.ID, "a") || !got[0].CreatedAt.Equal(clock.Now()) {
		t.Fatalf("ledger: %+v", got)
	}

	// Undo keeps it: the same version, reported again, is not filed again.
	clock.move(time.Minute)
	if _, err := svc.inbox.SetDone(ctx, two.ID, false, false); err != nil {
		t.Fatal(err)
	}
	round()
	if it := item("2"); it.DoneAt != nil || len(rows(two.ID)) != 1 {
		t.Fatalf("after Undo: %+v %d rows", it, len(rows(two.ID)))
	}
	// A new message in that thread is judged again.
	round(thing("2", "b", "dependabot[bot] (bot)", "Bump other from 2.1 to 2.2"))
	if it := item("2"); it.DoneAt == nil || len(rows(two.ID)) != 2 {
		t.Fatalf("the new version: %+v %d rows", it, len(rows(two.ID)))
	}
	// A person's comment on the folded pull request comes in: it is theirs, not Dependabot's.
	clock.move(time.Minute)
	round(thing("2", "c", "alice", "Bump other from 2.1 to 2.2"))
	if it := item("2"); it.ID == two.ID || it.DoneAt != nil || len(rows(it.ID)) != 0 {
		t.Fatalf("a person's comment: %+v", it)
	}

	// A write that fails files nothing and keeps the arrival; the next round brings it and it is filed with its row.
	clock.move(time.Minute)
	store.failing.Store(true)
	round(thing("1", "b", "dependabot[bot]", "Bump demo from 1.1 to 1.2"))
	if it := item("1"); it.DoneAt != nil || it.Version != assistantwire.InboxItemVersion(it.ID, "a") || len(rows(it.ID)) != 0 {
		t.Fatalf("failed write: %+v %+v", it, rows(it.ID))
	}
	store.failing.Store(false)
	round()
	if it := item("1"); it.DoneAt == nil || it.Version != assistantwire.InboxItemVersion(it.ID, "b") || len(rows(it.ID)) != 1 {
		t.Fatalf("retried: %+v %d rows", it, len(rows(it.ID)))
	}

	// A push is namespaced apart: calling itself github, it is not the connector's and goes to the main conversation.
	ingest := svc.newInboxIngestDomain()
	push := func(source, externalID, title string) inboxingest.Result {
		t.Helper()
		res, err := ingest.Ingest(ctx, inboxingest.Request{Source: source, ExternalID: externalID, Sender: inboxingest.Sender{Name: "dependabot[bot]"},
			Title: title, Content: "body", DeliverToMain: true})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	spoof := push("github", "s1", "Bump spoofed from 1.0 to 1.1")
	if spoof.MainDelivery.Status != inboxingest.MainStatusDelivered {
		t.Fatalf("spoof: %+v", spoof.MainDelivery)
	}
	if it, _, _ := svc.inbox.Event(ctx, spoof.ItemID, ""); it.Source != "http:github" {
		t.Fatalf("spoof source: %+v", it)
	}

	// A rule that files a push beats its deliver_to_main, in the push's own transaction, and a failed one writes nothing.
	ownerTurn("asks-for-the-ci-rule")
	approve(`{"id":"fold-ci","event":"InboxReceived","match":{"sources":["http:ci-alerts"]},"handler":{"type":"declarative",` +
		`"action":"transform_payload","transform_payload":{"archive":true,"note":"CI noise"}}}`)
	sent := len(assistantSends(f))
	store.failing.Store(true)
	if _, err := ingest.Ingest(ctx, inboxingest.Request{Source: "ci-alerts", ExternalID: "c1", Sender: inboxingest.Sender{Name: "CI"},
		Content: "failed", DeliverToMain: true}); err == nil {
		t.Fatal("a failed write was accepted")
	}
	store.failing.Store(false)
	filed := push("ci-alerts", "c1", "Build failed")
	if d := filed.MainDelivery; d.Status != inboxingest.MainStatusSkipped || d.Code != inboxingest.CodeGateArchived || !d.Requested {
		t.Fatalf("delivery: %+v", d)
	}
	if got := rows(filed.ItemID); len(got) != 1 || got[0].RuleID != "fold-ci" || got[0].Outcome != "CI noise" || len(assistantSends(f)) != sent {
		t.Fatalf("ledger: %+v, %d sends", got, len(assistantSends(f))-sent)
	}

	// The flow counts each arrival once: what a rule filed is muted.
	flow, err := svc.consumers.Flow(ctx)
	if err != nil || flow.Muted != 3 || flow.Received != flow.Muted+flow.Waiting+flow.Delivered+flow.Attention+flow.Unrouted {
		t.Fatalf("%+v %v", flow, err)
	}

	// Turned off, at once and without a card, the built-in files nothing more.
	ownerTurn("asks-to-turn-it-off")
	if res := settings(`{"id":"builtin/fold-dependabot","enabled":false}`); res.IsError || len(svc.pendingInteractions()) != 0 {
		t.Fatalf("off: %+v", res)
	}
	round(thing("4", "a", "dependabot[bot]", "Bump last from 3.0 to 3.1"))
	if it := item("4"); it.ID == "" || it.DoneAt != nil {
		t.Fatalf("filed after it was turned off: %+v", it)
	}
}

// panics is a handler that must never run.
type panics struct{}

func (panics) RunCommand(context.Context, hookwire.HandlerConfig, hookwire.Invocation) (eval.CommandResult, error) {
	panic("a command ran on the way into the Inbox")
}

func (panics) RunHTTP(context.Context, hookwire.HandlerConfig, hookwire.Invocation) ([]byte, error) {
	panic("a request was sent on the way into the Inbox")
}

// A command or webhook rule on InboxReceived is refused as it is read, and neither seam ever runs it, while the
// declarative rule beside it files.
func TestInboxIngestRunsNoHandler(t *testing.T) {
	svc, _, database := mainWithConversation(t)
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, "hooks"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "hooks", "inbox.json"), []byte(`{"version":1,"hooks":[
		{"id":"run","event":"InboxReceived","match":{"sources":["http:ci-alerts","example"]},"handler":{"type":"command","command":["x"]}},
		{"id":"post","event":"InboxReceived","match":{"sources":["http:ci-alerts","example"]},"handler":{"type":"http","url":"https://example.com/h"}},
		{"id":"file","event":"InboxReceived","match":{"sources":["http:ci-alerts","example"]},"handler":{"type":"declarative","action":"transform_payload","transform_payload":{"archive":true}}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	svc.lifecycleHooks = hookengine.New(hookengine.Dependencies{Home: home, Logf: t.Logf, Commands: panics{}, HTTP: panics{}, Store: svc.hookRules})
	res := pushItem(t, svc, "p1", "")
	if rows := ledger(t, svc, database, res.ItemID); len(rows) != 1 || rows[0].RuleID != "file" {
		t.Fatalf("push: %+v", rows)
	}
	if err := svc.InboxCollected(context.Background(), assistantwire.InboxRound{Round: assistantwire.RoundPoll, Names: map[string]string{"example": "Example"},
		Sources: []assistantwire.InboxSource{{ID: "example", Name: "Example", Things: []connector.InboxThing{{Thread: "t", Kind: "notification",
			Title: "Hello", At: time.Now(), Last: "a"}}}}}); err != nil {
		t.Fatal(err)
	}
	for _, it := range svc.inbox.List(true) {
		if it.DoneAt == nil {
			t.Fatalf("not filed: %+v", it)
		}
	}
}

// slicesWith is things with the newest of a's thread in it, as a connector reports them.
func slicesWith(things []connector.InboxThing, a connector.InboxThing) []connector.InboxThing {
	for i, t := range things {
		if t.Thread == a.Thread {
			things[i] = a
			return things
		}
	}
	return append(things, a)
}
