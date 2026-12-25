package inbox

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
)

const (
	inboxGroupStateSource = "example-chat"
	inboxGroupStateThread = "chat:room"
	inboxGroupStateLast   = "m10"
)

var inboxGroupStateAt = time.Date(2026, 11, 13, 6, 30, 0, 0, time.UTC)

// inboxGroupStateContent is the event content a state report must never replace.
type inboxGroupStateContent struct {
	Title   string
	Summary string
	Reason  string
	Tier    string
	Count   int
	Meta    string
	Rules   string
	Preview string
	Sender  string
}

func inboxGroupStateContentOf(it *InboxItem) inboxGroupStateContent {
	return inboxGroupStateContent{Title: it.Title, Summary: it.Summary, Reason: it.Reason, Tier: it.Tier,
		Count: it.Count, Meta: string(it.Meta), Rules: it.Rules, Preview: it.Preview, Sender: it.Sender}
}

func assertInboxGroupStateContent(t *testing.T, before inboxGroupStateContent, it *InboxItem) {
	t.Helper()
	after := inboxGroupStateContentOf(it)
	for _, check := range []struct{ name, before, after string }{
		{"title", before.Title, after.Title},
		{"summary", before.Summary, after.Summary},
		{"reason", before.Reason, after.Reason},
		{"tier", before.Tier, after.Tier},
		{"count", strconv.Itoa(before.Count), strconv.Itoa(after.Count)},
		{"meta", before.Meta, after.Meta},
		{"rules", before.Rules, after.Rules},
		{"preview", before.Preview, after.Preview},
		{"sender", before.Sender, after.Sender},
	} {
		if check.before != check.after {
			t.Errorf("%s changed from %q to %q", check.name, check.before, check.after)
		}
	}
}

func inboxGroupStateTestItem(h *inboxHub, id string) *InboxItem {
	now := time.Date(2026, 11, 13, 6, 0, 0, 0, time.UTC)
	it := &InboxItem{
		ID: id, Source: inboxGroupStateSource, Kind: KindGroup,
		Title: "Original title", Sender: "Original sender", Preview: "Original preview",
		Count: 7, StartedAt: now.Add(-time.Hour), UpdatedAt: now,
		Tier: TierAction, Summary: "Original summary", Reason: "Original reason",
		Last: inboxGroupStateLast, TriagedAt: inboxGroupStateLast, TriagedBy: "model",
		Context: "Original context", Rules: "Original source rules",
		Meta:     json.RawMessage(`{"messages":["m10"],"owner":"original"}`),
		Group:    &InboxGroup{Connector: inboxGroupStateSource, Thread: inboxGroupStateThread},
		Chain:    []InboxChainEntry{{ID: "c1", At: now, Kind: ChainReceived, Text: "Original received step"}},
		ChainSeq: 1,
	}
	h.mu.Lock()
	h.items[id] = it
	h.mu.Unlock()
	return it
}

// inboxGroupStateReport deliberately carries replacement content: only read, done, at and last may be read.
func inboxGroupStateReport(it *InboxItem, read bool, done string) connector.InboxThing {
	thread := ""
	if it.Group != nil {
		thread = it.Group.Thread
	}
	return connector.InboxThing{
		Thread: thread, Kind: KindGroup, ID: it.ID,
		Group: &connector.ThingGroup{Batch: "", New: []string{}},
		Read:  read, Done: done, At: inboxGroupStateAt, Last: it.Last,
		Title: "Replacement title", Sender: "Replacement sender", Preview: "Replacement preview",
		Context: "Replacement context", Tier: connector.TierNoise, Why: "Replacement reason",
		Rules: "Replacement source rules", Meta: json.RawMessage(`{"replacement":true}`),
		Extra: &connector.ThingExtra{Count: 99},
	}
}

func inboxGroupStateTestSource() assistantwire.InboxSource {
	return assistantwire.InboxSource{ID: inboxGroupStateSource, Name: "Example chat", Group: true}
}

func inboxGroupStateSelfReplies(it *InboxItem) []InboxChainEntry {
	var out []InboxChainEntry
	for _, entry := range it.Chain {
		if entry.Kind == ChainSelfReplied {
			out = append(out, entry)
		}
	}
	return out
}

func requireInboxGroupStateChange(t *testing.T, rest []connector.InboxThing, changed []*InboxItem, it *InboxItem) {
	t.Helper()
	if len(rest) != 0 {
		t.Fatalf("state reports left as ordinary things: %+v", rest)
	}
	if len(changed) != 1 || changed[0] != it {
		t.Fatalf("changed = %+v, want only %s", changed, it.ID)
	}
}

func requireInboxGroupStateIgnored(t *testing.T, rest []connector.InboxThing, changed []*InboxItem) {
	t.Helper()
	if len(rest) != 0 {
		t.Fatalf("state reports left as ordinary things: %+v", rest)
	}
	if len(changed) != 0 {
		t.Fatalf("ignored state changed items: %+v", changed)
	}
}

// The reply's position outlives the chain's cap (#8424): once chainMax later steps at the same Last push its
// self_replied entry out of the chain, the same report leaves the reopened item alone.
func TestInboxGroupStateRepliedOnceAfterChainEviction(t *testing.T) {
	h := newInboxHub(t)
	it := inboxGroupStateTestItem(h, "event-replied-evicted")
	report := inboxGroupStateReport(it, false, connector.DoneReplied)
	rest, changed := h.applyGroupStates(inboxGroupStateTestSource(), []connector.InboxThing{report})
	requireInboxGroupStateChange(t, rest, changed, it)
	for range chainMax {
		h.chainAdd(it, InboxChainEntry{Kind: ChainReceived, Text: "Message"})
	}
	if len(inboxGroupStateSelfReplies(it)) != 0 {
		t.Fatal("the reply has not fallen out of the chain")
	}
	it.DoneAt, it.DoneBy = nil, ""
	before := string(rawJSON(it))
	rest, changed = h.applyGroupStates(inboxGroupStateTestSource(), []connector.InboxThing{report})
	requireInboxGroupStateIgnored(t, rest, changed)
	if got := string(rawJSON(it)); got != before {
		t.Fatalf("the repeated report changed the reopened item: %s", got)
	}
}

// New messages clear Read and advance Last. The old read marker must not mark the new version read or wake its chat.
func TestInboxGroupStateRejectsStaleLast(t *testing.T) {
	for _, tc := range []struct {
		name string
		read bool
		done string
	}{
		{name: "replied", read: true, done: connector.DoneReplied},
		{name: "read cleared by a new message", read: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newInboxHub(t)
			it := inboxGroupStateTestItem(h, "event-stale")
			it.Last = "m11"
			it.Read = false // what a new appended message leaves
			before := inboxGroupStateContentOf(it)
			beforeChain := len(it.Chain)
			report := inboxGroupStateReport(it, tc.read, tc.done)
			report.Last = inboxGroupStateLast // the state was observed at m10, before m11 arrived

			rest, changed := h.applyGroupStates(inboxGroupStateTestSource(), []connector.InboxThing{report})
			requireInboxGroupStateIgnored(t, rest, changed)
			if it.Read || len(it.Chain) != beforeChain || len(inboxGroupStateSelfReplies(it)) != 0 {
				t.Fatalf("stale state changed the item: %+v", it)
			}
			assertInboxGroupStateContent(t, before, it)
		})
	}
}

// Without an established processing conversation, a reply records itself and files the event as replied.
func TestInboxGroupStateRepliedRecordsAndFiles(t *testing.T) {
	h := newInboxHub(t)
	it := inboxGroupStateTestItem(h, "event-replied")
	before := inboxGroupStateContentOf(it)
	report := inboxGroupStateReport(it, true, connector.DoneReplied) // replied wins over read-only

	rest, changed := h.applyGroupStates(inboxGroupStateTestSource(), []connector.InboxThing{report})
	requireInboxGroupStateChange(t, rest, changed, it)
	if it.open() || it.DoneAt == nil || it.DoneBy != connector.DoneReplied {
		t.Fatalf("reply filing = %+v, want done_by replied", it)
	}
	entries := inboxGroupStateSelfReplies(it)
	if len(entries) != 1 || entries[0].Via != it.Source || entries[0].Link == nil ||
		entries[0].Link.Type != LinkSource || entries[0].Link.Position != inboxGroupStateLast {
		t.Fatalf("self_replied entries = %+v", entries)
	}

	rest, changed = h.applyGroupStates(inboxGroupStateTestSource(), []connector.InboxThing{report})
	requireInboxGroupStateIgnored(t, rest, changed)
	if len(inboxGroupStateSelfReplies(it)) != 1 {
		t.Fatalf("repeated reply duplicated the chain: %+v", it.Chain)
	}
	assertInboxGroupStateContent(t, before, it)
}

// Read-only filing follows the item's tier: FYI and noise close, while an action stays open but read.
func TestInboxGroupStateWithoutConversationReadByTier(t *testing.T) {
	for _, tc := range []struct {
		tier     string
		done     bool
		openTier string
	}{
		{tier: TierFYI, done: true},
		{tier: TierNoise, done: true},
		{tier: TierAction, openTier: TierAction},
	} {
		t.Run(tc.tier, func(t *testing.T) {
			h := newInboxHub(t)
			it := inboxGroupStateTestItem(h, "event-read")
			it.Tier = tc.tier
			before := inboxGroupStateContentOf(it)
			beforeChain := len(it.Chain)
			report := inboxGroupStateReport(it, true, "")

			rest, changed := h.applyGroupStates(inboxGroupStateTestSource(), []connector.InboxThing{report})
			requireInboxGroupStateChange(t, rest, changed, it)
			if !it.Read {
				t.Fatal("read-only report did not set Read")
			}
			if tc.done {
				if it.open() || it.DoneAt == nil || it.DoneBy != connector.DoneRead {
					t.Fatalf("read filing = %+v, want done_by read", it)
				}
			} else if !it.open() || it.DoneAt != nil || it.DoneBy != "" || it.Tier != tc.openTier {
				t.Fatalf("action read = %+v, want open and unchanged tier", it)
			}
			if !tc.done && len(it.Chain) != beforeChain {
				t.Fatalf("an action read added a chain entry: %+v", it.Chain)
			}
			if len(inboxGroupStateSelfReplies(it)) != 0 {
				t.Fatalf("read-only report recorded a reply: %+v", it.Chain)
			}

			rest, changed = h.applyGroupStates(inboxGroupStateTestSource(), []connector.InboxThing{report})
			requireInboxGroupStateIgnored(t, rest, changed)
			assertInboxGroupStateContent(t, before, it)
		})
	}
}

// Invalid targets and reports with no recognized state are consumed but change nothing.
func TestInboxGroupStateRejectsInvalidTargets(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*InboxItem, *connector.InboxThing)
	}{
		{name: "already done", mutate: func(it *InboxItem, _ *connector.InboxThing) {
			doneAt := inboxGroupStateAt
			it.DoneAt, it.DoneBy = &doneAt, "user"
		}},
		{name: "another connector", mutate: func(it *InboxItem, _ *connector.InboxThing) {
			it.Group.Connector = "another-source"
		}},
		{name: "another conversation", mutate: func(_ *InboxItem, report *connector.InboxThing) {
			report.Thread = "chat:another"
		}},
		{name: "conversation prefix followed by a letter", mutate: func(it *InboxItem, _ *connector.InboxThing) {
			it.Group.Thread = inboxGroupStateThread + "mate"
		}},
		{name: "conversation prefix followed by a digit", mutate: func(it *InboxItem, _ *connector.InboxThing) {
			it.Group.Thread = inboxGroupStateThread + "2"
		}},
		{name: "conversation prefix followed by underscore", mutate: func(it *InboxItem, _ *connector.InboxThing) {
			it.Group.Thread = inboxGroupStateThread + "_topic"
		}},
		{name: "conversation prefix followed by hyphen", mutate: func(it *InboxItem, _ *connector.InboxThing) {
			it.Group.Thread = inboxGroupStateThread + "-topic"
		}},
		{name: "parent event is not a child of the report", mutate: func(it *InboxItem, _ *connector.InboxThing) {
			it.Group.Thread = "chat"
		}},
		{name: "not a grouped event", mutate: func(it *InboxItem, report *connector.InboxThing) {
			it.Group = nil
			report.Thread = inboxGroupStateThread
		}},
		{name: "unknown item id", mutate: func(_ *InboxItem, report *connector.InboxThing) {
			report.ID = "event-missing"
		}},
		{name: "neither read nor replied", mutate: func(_ *InboxItem, report *connector.InboxThing) {
			report.Read, report.Done = false, ""
		}},
		{name: "unsupported done value", mutate: func(_ *InboxItem, report *connector.InboxThing) {
			report.Read, report.Done = false, connector.DoneRead
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newInboxHub(t)
			it := inboxGroupStateTestItem(h, "event-target")
			report := inboxGroupStateReport(it, true, "")
			tc.mutate(it, &report)
			before := inboxGroupStateContentOf(it)
			beforeJSON := string(rawJSON(it))
			beforeChain := len(it.Chain)
			wasOpen, doneBy := it.open(), it.DoneBy

			rest, changed := h.applyGroupStates(inboxGroupStateTestSource(), []connector.InboxThing{report})
			requireInboxGroupStateIgnored(t, rest, changed)
			if it.Read || it.open() != wasOpen || it.DoneBy != doneBy || len(it.Chain) != beforeChain {
				t.Fatalf("invalid target changed the item: %+v", it)
			}
			if got := string(rawJSON(it)); got != beforeJSON {
				t.Fatalf("invalid target mutated the item:\nbefore: %s\nafter:  %s", beforeJSON, got)
			}
			h.mu.Lock()
			itemCount := len(h.items)
			h.mu.Unlock()
			if itemCount != 1 {
				t.Fatalf("invalid target changed the item set to %d items", itemCount)
			}
			assertInboxGroupStateContent(t, before, it)
		})
	}
}

// sameConversation accepts a nested topic, while the boundary rejection cases above reject mere id prefixes.
func TestInboxGroupStateAcceptsNestedConversation(t *testing.T) {
	h := newInboxHub(t)
	it := inboxGroupStateTestItem(h, "event-topic")
	report := inboxGroupStateReport(it, true, "")
	it.Group.Thread = inboxGroupStateThread + "/topic:1"
	before := inboxGroupStateContentOf(it)

	rest, changed := h.applyGroupStates(inboxGroupStateTestSource(), []connector.InboxThing{report})
	requireInboxGroupStateChange(t, rest, changed, it)
	if !it.Read || !it.open() {
		t.Fatalf("nested conversation read = %+v, want read and open", it)
	}
	assertInboxGroupStateContent(t, before, it)
}

// Source rules on a state report are required by some connectors but are not new triage input for the item.
func TestInboxGroupStateProcessesReportWithRules(t *testing.T) {
	h := newInboxHub(t)
	it := inboxGroupStateTestItem(h, "event-rules")
	before := inboxGroupStateContentOf(it)
	report := inboxGroupStateReport(it, false, connector.DoneReplied)
	report.Rules = "User rules attached by the source; do not replace the item's rules"

	rest, changed := h.applyGroupStates(inboxGroupStateTestSource(), []connector.InboxThing{report})
	requireInboxGroupStateChange(t, rest, changed, it)
	if len(inboxGroupStateSelfReplies(it)) != 1 {
		t.Fatalf("a report with rules was not processed: %+v", it.Chain)
	}
	if it.Rules != "Original source rules" {
		t.Fatalf("item rules changed to %q", it.Rules)
	}
	assertInboxGroupStateContent(t, before, it)
}

// State separation keeps ordinary things and real batches in their original order for the existing connector paths.
func TestInboxGroupStateLeavesOrdinaryThings(t *testing.T) {
	h := newInboxHub(t)
	it := inboxGroupStateTestItem(h, "event-read")
	before := inboxGroupStateContentOf(it)
	report := inboxGroupStateReport(it, true, "")
	ordinary := connector.InboxThing{ID: "ordinary", Thread: "thread:ordinary"}
	batch := connector.InboxThing{Thread: inboxGroupStateThread,
		Group: &connector.ThingGroup{Batch: "batch-11", New: []string{"m11"}}, Last: "m11"}

	rest, changed := h.applyGroupStates(inboxGroupStateTestSource(),
		[]connector.InboxThing{ordinary, report, batch})
	if len(changed) != 1 || changed[0] != it {
		t.Fatalf("changed = %+v, want the read item", changed)
	}
	if len(rest) != 2 || rest[0].ID != ordinary.ID || rest[1].Group == nil || rest[1].Group.Batch != batch.Group.Batch {
		t.Fatalf("ordinary things were not preserved: %+v", rest)
	}
	if !it.Read {
		t.Fatal("the state report among ordinary things was not applied")
	}
	assertInboxGroupStateContent(t, before, it)
}

// Through collectSource, a real batch still reaches relateBatches while a state report updates its existing event.
func TestInboxGroupStateOrdinaryBatchStillGroups(t *testing.T) {
	batch := groupBatch()
	g := &groupLark{batch: batch, placed: map[string]bool{}, fallback: connector.GroupFallbackResult{
		New: []connector.GroupNew{{Key: "k1", Messages: []string{"m1060", "m1061"}, RuleTier: connector.TierAction}},
	}}
	h, _ := groupHub(t, g, nil)
	it := h.items["lark:F1:1051"]
	before := inboxGroupStateContentOf(it)
	report := inboxGroupStateReport(it, true, "")
	src := sourceOf(g)
	src.Things = []connector.InboxThing{report, *batch}

	changed := h.collectSource(context.Background(), src)
	if len(changed) != 1 || changed[0] != it {
		t.Fatalf("collectSource changed = %+v, want the state report's item", changed)
	}
	h.waitGrouping()
	appends, _, fallbacks := g.counts()
	if appends != 1 || fallbacks != 1 {
		t.Fatalf("ordinary batch did not reach grouping: appends=%d fallbacks=%d", appends, fallbacks)
	}
	h.mu.Lock()
	fresh := h.items["lark:F1:1060"]
	read := it.Read
	h.mu.Unlock()
	if fresh == nil || fresh.Count != 2 {
		t.Fatalf("ordinary batch produced no grouped event: %+v", fresh)
	}
	if !read {
		t.Fatal("the state report was swallowed with the ordinary batch")
	}
	assertInboxGroupStateContent(t, before, it)
}

// A full collection round carries a state change through changed, roundWrite and the normal item save.
func TestInboxGroupStateRoundSavesChange(t *testing.T) {
	h := newInboxHub(t)
	it := inboxGroupStateTestItem(h, "event-save")
	before := inboxGroupStateContentOf(it)
	report := inboxGroupStateReport(it, false, connector.DoneReplied)
	src := inboxGroupStateTestSource()
	src.Things = []connector.InboxThing{report}
	round := assistantwire.InboxRound{Epoch: "state-save", Seq: 1, Round: roundPoll,
		Names: map[string]string{src.ID: src.Name}, Sources: []assistantwire.InboxSource{src}}

	if err := h.Collect(context.Background(), round); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	h.st.imu.Lock()
	raw := append([]byte(nil), h.st.rows[it.ID]...)
	writes := h.st.ids[it.ID]
	h.st.imu.Unlock()
	if len(raw) == 0 || writes != 1 {
		t.Fatalf("saved bytes = %d, writes = %d; want one saved state change", len(raw), writes)
	}
	var saved InboxItem
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatalf("saved item: %v", err)
	}
	if saved.DoneAt == nil || saved.DoneBy != connector.DoneReplied {
		t.Fatalf("saved item = %+v, want done_by replied", &saved)
	}
	entries := inboxGroupStateSelfReplies(&saved)
	if len(entries) != 1 || entries[0].Via != saved.Source || entries[0].Link == nil || entries[0].Link.Position != inboxGroupStateLast {
		t.Fatalf("saved self_replied entries = %+v", entries)
	}
	if saved.RepliedOf != inboxGroupStateLast {
		t.Fatalf("saved replied_of = %q, want %s", saved.RepliedOf, inboxGroupStateLast)
	}
	assertInboxGroupStateContent(t, before, &saved)
}

// A row stored before replied_of has only its self_replied entry, which still marks the position while the chain keeps
// it; replied_of marks only its own position.
func TestGroupStateHasSelfReplyReadsRepliedOf(t *testing.T) {
	var older InboxItem
	raw := `{"id":"event-older","last":"m10","chain":[{"id":"c1","kind":"self_replied","link":{"type":"source","position":"m10"}}]}`
	if err := json.Unmarshal([]byte(raw), &older); err != nil {
		t.Fatal(err)
	}
	if older.RepliedOf != "" || !groupStateHasSelfReply(&older, "m10") || groupStateHasSelfReply(&older, "m11") {
		t.Fatalf("an older row's self_replied entry: replied_of %q", older.RepliedOf)
	}
	it := &InboxItem{RepliedOf: "m10"}
	if !groupStateHasSelfReply(it, "m10") || groupStateHasSelfReply(it, "m11") || groupStateHasSelfReply(&InboxItem{}, "") {
		t.Fatal("replied_of")
	}
}
