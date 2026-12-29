package inboxingest

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// The response of a push is what it was before the ledger: the receipt changes no byte of it.
func TestPushResponsesAreUnchanged(t *testing.T) {
	t.Parallel()
	mux := newTestMux(t, newFakeStore(), &fakeBook{}, &fakeDeliverer{target: MainTarget{MachineID: "m1", SessionID: "s1"}})
	plain := `{"source":"ci","external_id":"run-1","sender":"CI","content":"Build failed"}`
	forwarded := `{"source":"ci","external_id":"run-2","sender":"CI","content":"Deploy failed","deliver_to_main":true}`
	for _, c := range []struct {
		body   string
		status int
		want   string
	}{
		{plain, http.StatusCreated, `{"item_id":"` + ItemID("ci", "run-1") + `","source":"ci","external_id":"run-1","category":"inbox",` +
			`"duplicate":false,"deliver_to_main":false,"main_delivery":{"requested":false,"status":"skipped"}}` + "\n"},
		{plain, http.StatusOK, `{"item_id":"` + ItemID("ci", "run-1") + `","source":"ci","external_id":"run-1","category":"inbox",` +
			`"duplicate":true,"deliver_to_main":false,"main_delivery":{"requested":false,"status":"skipped"}}` + "\n"},
		{forwarded, http.StatusCreated, `{"item_id":"` + ItemID("ci", "run-2") + `","source":"ci","external_id":"run-2","category":"inbox",` +
			`"duplicate":false,"deliver_to_main":true,"main_delivery":{"requested":true,"status":"delivered","machine_id":"m1","session_id":"s1"}}` + "\n"},
		{forwarded, http.StatusOK, `{"item_id":"` + ItemID("ci", "run-2") + `","source":"ci","external_id":"run-2","category":"inbox",` +
			`"duplicate":true,"deliver_to_main":true,"main_delivery":{"requested":true,"status":"delivered","machine_id":"m1","session_id":"s1"}}` + "\n"},
	} {
		rec := postIngest(mux, "full", c.body)
		if rec.Code != c.status || rec.Body.String() != c.want {
			t.Errorf("%d %q\nwant %d %q", rec.Code, rec.Body.String(), c.status, c.want)
		}
	}
}

// A push to the main conversation is written with its receipt, running, and settled by how the send went: once, and
// not again for a repeat.
func TestMainDeliveryReceipt(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		err   error
		state string
		ref   string
		error string
	}{
		"delivered": {nil, assistantwire.InboxDeliveryDelivered, "session:m1/s1", ""},
		"refused":   {errors.New("no main conversation is configured"), assistantwire.InboxDeliveryFailed, "", "no main conversation is configured"},
		"no answer": {UnknownDelivery{Err: context.DeadlineExceeded}, assistantwire.InboxDeliveryUncertain, "", "context deadline exceeded"},
	} {
		st := newFakeStore()
		mux := newTestMux(t, st, &fakeBook{}, &fakeDeliverer{target: MainTarget{MachineID: "m1", SessionID: "s1"}, err: c.err})
		body := `{"source":"ci","external_id":"run-3","sender":"CI","content":"Done","deliver_to_main":true}`
		for range 2 {
			postIngest(mux, "scoped", body)
		}
		item := st.items[ItemID("ci", "run-3")]
		if len(item.Deliveries) != 1 {
			t.Fatalf("%s: claimed with %d ledger rows", name, len(item.Deliveries))
		}
		claimed := item.Deliveries[0]
		rec := st.rows["ci\x00run-3"]
		if claimed.RuleID != assistantwire.InboxRuleDeliverToMain || claimed.ItemID != item.ID || claimed.RunID != rec.OnceID ||
			claimed.State != assistantwire.InboxDeliveryRunning || claimed.LeaseUntil == nil || claimed.Source != "http:ci" ||
			claimed.Trust != "" || claimed.BatchKey != item.ID {
			t.Fatalf("%s: claimed %+v", name, claimed)
		}
		if len(st.settled) != 1 {
			t.Fatalf("%s: settled %d times", name, len(st.settled))
		}
		got := st.settled[0]
		if got.State != c.state || got.OutcomeRef != c.ref || got.Error != c.error || got.FinishedAt == nil || got.Version != claimed.Version {
			t.Fatalf("%s: settled %+v", name, got)
		}
	}
}

// A rule that files a push wins over its deliver_to_main: nothing is sent, no receipt, and a repeat says the same.
func TestAFiledPushDoesNotGoToMain(t *testing.T) {
	t.Parallel()
	st, del := newFakeStore(), &fakeDeliverer{target: MainTarget{MachineID: "m1", SessionID: "s1"}}
	rule := managerstore.InboxDelivery{RuleID: "fold", ItemID: ItemID("ci", "run-4"), Version: "v", State: assistantwire.InboxDeliveryDelivered}
	mux := newTestMux(t, st, &fakeBook{plan: managerstore.InboxPlan{Archive: true, Deliveries: []managerstore.InboxDelivery{rule}}}, del)
	body := `{"source":"ci","external_id":"run-4","sender":"CI","content":"Noise","deliver_to_main":true}`
	const want = `"main_delivery":{"requested":true,"status":"skipped","code":"gate_archived"}}`
	for _, status := range []int{http.StatusCreated, http.StatusOK} {
		rec := postIngest(mux, "scoped", body)
		if rec.Code != status || !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
	}
	item := st.items[ItemID("ci", "run-4")]
	if len(del.calls) != 0 || len(st.settled) != 0 || item.DoneAt == nil || len(item.Deliveries) != 1 || item.Deliveries[0].RuleID != "fold" {
		t.Fatalf("sent %d, settled %d, item %+v", len(del.calls), len(st.settled), item)
	}
}

// The channel facts of a push reach the Inbox only as the handler verified them: a plain push names no adapter and
// claims no trust.
func TestPushChannelFactsAreAttested(t *testing.T) {
	t.Parallel()
	book := &fakeBook{}
	mux := channelMux(t, newFakeStore(), book)
	postAs(mux, `{"source":"github","external_id":"1","sender":"Eve","content":"hi"}`, "scoped", "inbox.ingest")
	postAs(mux, `{"source":"team-bot","external_id":"2","sender":"Bob","content":"hi","adapter_id":"team-bot",
		"channel_kind":"im_group","conversation":{"id":"general","thread_id":"t1"},"addressed_to":"assistant",
		"trust_level":"owner_verified"}`, "scoped", "inbox.ingest", "outbox.dispatch:team-bot")
	if len(book.specs) != 2 {
		t.Fatalf("specs: %d", len(book.specs))
	}
	if s := book.specs[0]; s.AdapterID != "" || s.ChannelKind != "" || s.Conversation != nil || s.ClaimedTrust != "" {
		t.Fatalf("a plain push: %+v", s)
	}
	if s := book.specs[1]; s.AdapterID != "team-bot" || s.ChannelKind != "im_group" || s.AddressedTo != "assistant" ||
		s.Conversation.ID != "general" || s.Conversation.ThreadID != "t1" || s.ClaimedTrust != "owner_verified" {
		t.Fatalf("an adapter's push: %+v", s)
	}
}
