package inbox

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// planningConsumers keeps each event, files as plan says, and owes one delivery per event.
type planningConsumers struct {
	mu     sync.Mutex
	events []assistantwire.InboxEvent
	plan   managerstore.InboxPlan
}

func (c *planningConsumers) Received(ev assistantwire.InboxEvent, _ func(string, time.Duration) bool) managerstore.InboxPlan {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = append(c.events, ev)
	p := c.plan
	p.Deliveries = []managerstore.InboxDelivery{{RuleID: "rule", ItemID: ev.ItemID, Version: ev.Version, Source: ev.Source,
		BatchKey: ev.ThreadKey, Trust: ev.Trust, State: assistantwire.InboxDeliveryPending, NotBefore: ev.ArrivedAt,
		CreatedAt: ev.ArrivedAt, UpdatedAt: ev.ArrivedAt}}
	return p
}

func (c *planningConsumers) seen() []assistantwire.InboxEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.events)
}

// ledgerStore is a batch store that keeps the ledger rows of what it wrote, and can fail.
type ledgerStore struct {
	*inboxBatchMemStore
	fail    bool
	written []managerstore.InboxDelivery
}

func (s *ledgerStore) PutInboxItems(ctx context.Context, rows []managerstore.InboxRow) error {
	if s.fail {
		return errMuteStoreDown
	}
	for _, r := range rows {
		s.written = append(s.written, r.Deliveries...)
	}
	return s.inboxBatchMemStore.PutInboxItems(ctx, rows)
}

func (s *ledgerStore) versions() []string {
	var out []string
	for _, r := range s.written {
		out = append(out, r.Version)
	}
	return out
}

func consumedInbox(t *testing.T, st Store, consumers *planningConsumers) (*Domain, *fakeInbox) {
	t.Helper()
	in := newFakeInbox()
	d := newTestInbox(testOptions{Hub: in, Store: func() Store { return st }, Logf: t.Logf})
	d.deps.Consumers = consumers
	if err := d.Ready(context.Background()); err != nil {
		t.Fatal(err)
	}
	return d, in
}

func onlyItem(t *testing.T, d *Domain) *InboxItem {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.items) != 1 {
		t.Fatalf("%d items", len(d.items))
	}
	for _, it := range d.items {
		return it
	}
	return nil
}

// A new version of a connector's thread is planned once, with its ledger rows in the item's transaction. A repeat of
// the round, a read elsewhere, filing, reopening, triage, Persona's own post and a recorded forward plan nothing.
func TestArrivalsArePlannedOnce(t *testing.T) {
	ctx := context.Background()
	database, err := managerstore.Open(ctx, dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	consumers := &planningConsumers{}
	d, in := consumedInbox(t, database, consumers)
	now := time.Now()
	conn := &inboxConnector{things: []connector.InboxThing{thing("a", now.Add(-time.Hour))}}
	in.conns = []connector.Connector{conn}
	collect := func() {
		t.Helper()
		if err := in.collect(ctx, assistantwire.RoundPoll); err != nil {
			t.Fatal(err)
		}
	}
	collect()
	it := onlyItem(t, d)
	events := consumers.seen()
	if len(events) != 1 {
		t.Fatalf("events: %+v", events)
	}
	ev := events[0]
	if ev.ItemID != it.ID || ev.Version != inboxVersion(it) || ev.IngestOrigin != assistantwire.InboxFromConnector ||
		ev.Source != "example" || ev.ThreadKey != "conn:example:example-org/example-repo#12" ||
		ev.Trust != "" || ev.Title != "Add the example" || ev.Text != it.Context || ev.Sender != "bob" {
		t.Fatalf("event: %+v", ev)
	}
	rows, err := database.InboxDeliveriesOf(ctx, []string{it.ID})
	if err != nil || len(rows) != 1 || rows[0].Version != ev.Version || rows[0].State != assistantwire.InboxDeliveryPending || it.pendingReceive != nil {
		t.Fatalf("ledger: %+v %v, pending %+v", rows, err, it.pendingReceive)
	}

	collect()
	read := thing("a", now.Add(-time.Hour))
	read.Read = true
	conn.things = []connector.InboxThing{read}
	collect()
	for _, done := range []bool{true, false} {
		if err := d.SetInboxItemDone(ctx, it.ID, done); err != nil {
			t.Fatal(err)
		}
	}
	d.triageInbox(ctx)
	if _, err := d.Post(ctx, "m1", "s1", PostArgs{Title: "Briefing", Summary: "All quiet", Reason: "daily"}, "/session", time.Now()); err != nil {
		t.Fatal(err)
	}
	d.RecordMainForward(ctx, it.ID, "m1", "main")
	if n := len(consumers.seen()); n != 1 {
		t.Fatalf("%d events after nothing new came in", n)
	}

	conn.things = []connector.InboxThing{thing("b", now)}
	collect()
	rows, err = database.InboxDeliveriesOf(ctx, []string{it.ID})
	if err != nil || len(consumers.seen()) != 2 || len(rows) != 2 {
		t.Fatalf("a new move: %d events, rows %+v %v", len(consumers.seen()), rows, err)
	}
}

// A write that fails keeps the arrival: the round is undone, the next one brings the move again, and only the write
// that succeeds stores its rows. A rule's filing is undone with it.
func TestAFailedWriteKeepsTheArrival(t *testing.T) {
	ctx := context.Background()
	st := &ledgerStore{inboxBatchMemStore: &inboxBatchMemStore{inboxMemStore: newInboxMemStore()}}
	consumers := &planningConsumers{}
	d, in := consumedInbox(t, st, consumers)
	now := time.Now()
	conn := &inboxConnector{things: []connector.InboxThing{thing("a", now.Add(-time.Hour))}}
	in.conns = []connector.Connector{conn}
	_ = in.collect(ctx, assistantwire.RoundPoll)
	it := onlyItem(t, d)
	first := inboxVersion(it)

	consumers.plan = managerstore.InboxPlan{Archive: true, Note: "Dependency bumps"}
	st.fail = true
	conn.things = []connector.InboxThing{thing("b", now)}
	_ = in.collect(ctx, assistantwire.RoundPoll)
	d.mu.Lock()
	kept := it.pendingReceive
	open, last, reason := it.open(), it.Last, it.Reason
	d.mu.Unlock()
	if !open || last != "a" || reason == "Dependency bumps" || kept == nil || !slices.Equal(st.versions(), []string{first}) {
		t.Fatalf("failed write: open=%v last=%q reason=%q pending=%+v rows=%v", open, last, reason, kept, st.versions())
	}

	st.fail = false
	_ = in.collect(ctx, assistantwire.RoundPoll)
	second := inboxVersion(it)
	if it.open() || it.DoneBy != "read" || it.Reason != "Dependency bumps" || it.pendingReceive != nil ||
		!slices.Contains(chainKinds(it), ChainDone) || !slices.Equal(st.versions(), []string{first, second}) || st.done[it.ID] == nil {
		t.Fatalf("retried: done=%v by=%q reason=%q pending=%+v rows=%v", !it.open(), it.DoneBy, it.Reason, it.pendingReceive, st.versions())
	}

	// Reopened by the owner, it is not filed again.
	if err := d.SetInboxItemDone(ctx, it.ID, false); err != nil {
		t.Fatal(err)
	}
	_ = in.collect(ctx, assistantwire.RoundPoll)
	if !it.open() || len(consumers.seen()) != 3 {
		t.Fatalf("reopened: open=%v events=%d", it.open(), len(consumers.seen()))
	}
}

// Events a grouping writes are planned before their save; kept in memory when it fails, the next save stores their
// rows.
func TestGroupedEventsArePlanned(t *testing.T) {
	ctx := context.Background()
	st := &ledgerStore{inboxBatchMemStore: &inboxBatchMemStore{inboxMemStore: newInboxMemStore()}, fail: true}
	consumers := &planningConsumers{}
	d, _ := consumedInbox(t, st, consumers)
	now := time.Now()
	old := &InboxItem{ID: "example:th#m1", Source: "example", Kind: KindGroup, Tier: TierFYI, Last: "m0",
		TriagedAt: "m0", UpdatedAt: now, Context: "(m1)", Group: &InboxGroup{Connector: "example", Thread: "th"}}
	d.mu.Lock() // the load started TellNeedsYou's goroutine, which reads the items
	d.items[old.ID] = old
	d.mu.Unlock()
	d.WriteGrouping(ctx, assistantwire.InboxSource{ID: "example", Name: "Example"},
		connector.InboxThing{Kind: KindGroup, Thread: "th", At: now, Last: "batch",
			Group: &connector.ThingGroup{New: []string{"m1", "m2"}}, Context: "(m1)\n(m2)"},
		&Grouping{Model: true, Events: []Assignment{
			{Existing: old.ID, Messages: []string{"m1"}, Title: "T1", Tier: TierFYI, Reason: "r"},
			{Messages: []string{"m2"}, Title: "T2", Tier: TierFYI, Reason: "r"},
		}})
	events := consumers.seen()
	if len(events) != 2 || len(st.written) != 0 || events[0].ThreadKey != "conn:example:th" {
		t.Fatalf("events %+v, rows %v", events, st.versions())
	}
	st.fail = false
	d.saveInbox(ctx, []*InboxItem{old, d.items["example:th#m2"]})
	if len(st.written) != 2 || old.pendingReceive != nil || d.items["example:th#m2"].pendingReceive != nil {
		t.Fatalf("the next save: rows %v", st.versions())
	}
}

// A store that keeps no ledger does not take a row that owes deliveries: they are never dropped silently.
func TestAStoreWithoutALedgerRefusesDeliveries(t *testing.T) {
	ctx := context.Background()
	st := newInboxMemStore()
	d, in := consumedInbox(t, st, &planningConsumers{})
	in.conns = []connector.Connector{&inboxConnector{things: []connector.InboxThing{thing("a", time.Now())}}}
	_ = in.collect(ctx, assistantwire.RoundPoll)
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.items) != 0 || len(st.rows) != 0 {
		t.Fatalf("items %d, rows %d: a row lost its deliveries", len(d.items), len(st.rows))
	}
}

// A push is planned as the manager attests it: namespaced apart from the connectors, with its claimed trust kept as metadata. A
// rule's filing is in the row it returns.
func TestPushedItemsAreAttested(t *testing.T) {
	consumers := &planningConsumers{}
	d, _ := consumedInbox(t, newInboxMemStore(), consumers)
	at := time.Now().UTC()
	spec := assistantwire.InboxHTTPItem{ID: "http:abc", Last: "l1", Source: "github", SenderDisplay: "Eve",
		Title: "Review requested", Preview: "p", Body: "look at this", Timestamp: at, ArrivedAt: at}
	if _, doneAt, rows, archived, err := d.EncodeExternal(spec); err != nil || doneAt != nil || archived || len(rows) != 1 {
		t.Fatalf("plain: %v %v %v %v", doneAt, rows, archived, err)
	}
	ev := consumers.seen()[0]
	if ev.IngestOrigin != assistantwire.InboxFromHTTPPush || ev.Source != "http:github" || ev.ThreadKey != "http:github:Eve" ||
		ev.Trust != "" || ev.ClaimedTrust != "" || ev.Text != "look at this" ||
		ev.Version != assistantwire.InboxItemVersion("http:abc", "l1") {
		t.Fatalf("plain push: %+v", ev)
	}

	consumers.plan = managerstore.InboxPlan{Archive: true, Tier: TierNoise}
	spec.Source, spec.AdapterID, spec.ClaimedTrust = "team-bot", "team-bot", assistantwire.TrustOwnerVerified
	spec.Conversation = &assistantwire.ChannelConversation{ID: "general", ThreadID: "t1"}
	raw, doneAt, rows, archived, err := d.EncodeExternal(spec)
	if err != nil || doneAt == nil || !archived || len(rows) != 1 {
		t.Fatalf("filed: %v %v %v %v", doneAt, rows, archived, err)
	}
	ev = consumers.seen()[1]
	if ev.IngestOrigin != assistantwire.InboxFromHTTPAdapter || ev.Source != "http:team-bot" || ev.AdapterID != "team-bot" ||
		ev.ThreadKey != "adapter:team-bot:general/t1" || ev.Trust != "" ||
		ev.ClaimedTrust != assistantwire.TrustOwnerVerified {
		t.Fatalf("adapter push: %+v", ev)
	}
	var it InboxItem
	if err := decodeInboxRow(raw, &it); err != nil || it.open() || it.Tier != TierNoise || it.TriagedAt != "l1" {
		t.Fatalf("filed row: %v %s", err, raw)
	}
}

// What the consumers see of an item later is what they saw as it came in: a push's channel fields are read back from
// its metadata, and a done item the memory no longer holds is read from the database.
func TestEventReadsAnItemBackAsItCameIn(t *testing.T) {
	ctx := context.Background()
	database, err := managerstore.Open(ctx, dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	consumers := &planningConsumers{}
	d, in := consumedInbox(t, database, consumers)
	at := time.Date(2026, 12, 8, 5, 0, 0, 0, time.UTC)
	spec := assistantwire.InboxHTTPItem{ID: "http:abc", Last: "l1", Source: "team-bot", SenderDisplay: "Eve",
		Title: "Review requested", Preview: "look at this", Body: "look at this", Context: "Source: team-bot\n\nlook at this",
		AdapterID: "team-bot", ChannelKind: "im_group", Conversation: &assistantwire.ChannelConversation{ID: "general", ThreadID: "t1"},
		AddressedTo: "owner", Metadata: json.RawMessage(`{"channel":{"adapter_id":"team-bot","channel_kind":"im_group","addressed_to":"owner","conversation":{"id":"general","thread_id":"t1"}}}`),
		Timestamp: at, ArrivedAt: at, URL: "https://example.com/1"}
	raw, _, _, _, err := d.EncodeExternal(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.PublishExternal(ctx, raw); err != nil {
		t.Fatal(err)
	}
	came := consumers.seen()[0]
	got, ok, err := d.Event(ctx, "http:abc", "")
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	came.Text, came.ClaimedTrust = spec.Context, "" // the item holds the whole record; the claim is not kept
	if !reflect.DeepEqual(got, came) {
		t.Fatalf("push read back:\n%+v\n%+v", got, came)
	}

	in.conns = []connector.Connector{&inboxConnector{things: []connector.InboxThing{thing("a", time.Now())}}}
	if err := in.collect(ctx, assistantwire.RoundPoll); err != nil {
		t.Fatal(err)
	}
	collected := consumers.seen()[1]
	got, ok, err = d.Event(ctx, collected.ItemID, "")
	if err != nil || !ok || got.ArrivedAt.IsZero() {
		t.Fatal(got, ok, err)
	}
	got.ArrivedAt, collected.ArrivedAt = time.Time{}, time.Time{}
	if !reflect.DeepEqual(got, collected) {
		t.Fatalf("connector read back:\n%+v\n%+v", got, collected)
	}

	if _, err := d.SetDone(ctx, "http:abc", true, false); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	d.drop("http:abc")
	d.mu.Unlock()
	got, ok, err = d.Event(ctx, "http:abc", "")
	if err != nil || !ok || got.Source != "http:team-bot" || got.ThreadKey != "adapter:team-bot:general/t1" {
		t.Fatal("a done item past memory: ", got, ok, err)
	}
	if _, ok, err := d.Event(ctx, "nothing", ""); ok || err != nil {
		t.Fatal(ok, err)
	}
}

// The flow counts what took something in lately: not Persona's own posts, not a merged row's hidden members.
func TestRecentArrivals(t *testing.T) {
	d, _ := consumedInbox(t, newInboxMemStore(), &planningConsumers{})
	now := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
	d.mu.Lock() // Ready starts TellNeedsYou, which reads the items under this lock.
	for _, it := range []*InboxItem{
		{ID: "new", Source: "example", Last: "l1", ArrivedAt: now.Add(-time.Hour)},
		{ID: "old", Source: "example", Last: "l1", ArrivedAt: now.Add(-25 * time.Hour)},
		{ID: "post", Source: inboxPostSource, Last: "l1", ArrivedAt: now},
		{ID: "member", Source: "example", Last: "l1", ArrivedAt: now, MergedInto: "new"},
	} {
		d.items[it.ID] = it
	}
	d.mu.Unlock()
	got, err := d.RecentArrivals(context.Background(), now.Add(-24*time.Hour))
	if err != nil || len(got) != 1 || got["new"] != assistantwire.InboxItemVersion("new", "l1") {
		t.Fatalf("%v %v", got, err)
	}
}

func TestFoldedTextStaysInStorage(t *testing.T) {
	t.Parallel()
	first := assistantwire.InboxEvent{ItemID: "one", Version: "first", Text: "original message"}
	it := InboxItem{ID: "one", Last: "repeat"}
	it.cooldowns = map[string]cooldown{"alert": {First: &first, Folded: inboxVersion(&it)}}
	raw, err := encodeInboxRow(&it)
	if err != nil {
		t.Fatal(err)
	}
	var decoded InboxItem
	if err := decodeInboxRow(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if ev := deliveryEvent(&decoded, "first"); ev.Text != first.Text {
		t.Fatal("original alert lost")
	}
	for _, public := range []InboxItem{decoded, decoded.listed()} {
		out, err := json.Marshal(public)
		if err != nil || bytes.Contains(out, []byte(first.Text)) {
			t.Fatal("private original leaked outside storage")
		}
	}
}
