package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// inboxStore is the database's inbox (table inbox_items); a store without it keeps the inbox in memory. It keeps the
// done items for inboxKeepHistory (GET /api/v1/inbox/done pages them); the manager holds the open ones and those done
// within inboxForget.
type Store interface {
	PutInboxItem(ctx context.Context, id string, data []byte, updatedAt time.Time, doneAt *time.Time) error
	// InboxItems hands each open item, and each one done since doneSince, to each (raw is valid only during the call).
	InboxItems(ctx context.Context, doneSince time.Time, each func(raw []byte) error) error
	DoneInboxItemsByID(ctx context.Context, ids []string) ([][]byte, error)
	PurgeInboxItems(ctx context.Context, doneBefore time.Time) (int64, error)
	DeleteInboxSource(ctx context.Context, source string, ids []string) ([]string, error)
}

// inboxBatchStore is an inboxStore that writes many items in one round trip (the database's PutInboxItems), each
// with its ledger rows in the same transaction.
type batchStore interface {
	PutInboxItems(ctx context.Context, rows []managerstore.InboxRow) error
}

// deliveryPurger is an inboxStore that keeps the delivery ledger of the items (the database's).
type deliveryPurger interface {
	PurgeInboxDeliveries(ctx context.Context, settledBefore, attentionBefore time.Time) (int64, error)
}

var _ interface {
	batchStore
	deliveryPurger
} = (*managerstore.Store)(nil)

type conversationInboxStore interface {
	PutConversationInboxItems(ctx context.Context, machine, session string, rows []managerstore.InboxRow) error
}

// ErrUnavailable: what the inbox keeps could not be read (CodeInboxUnavailable).
var ErrUnavailable = &rpc.Error{Code: assistantwire.CodeInboxUnavailable, Message: "inbox storage unavailable"}

// Ready loads what the inbox keeps (its items and mutes) the first time anything needs it. A load that failed
// (the database did not answer) is ErrUnavailable and is tried again the next time: until one goes through
// nothing is taken or written, so the items and mutes stored are not overwritten with what memory has.
func (d *Domain) Ready(ctx context.Context) error {
	b := &d.inboxBook
	b.init()
	if b.loaded.Load() {
		return nil
	}
	b.loadMu.Lock()
	defer b.loadMu.Unlock()
	if b.loaded.Load() {
		return nil
	}
	if !d.loadInbox(ctx) {
		return ErrUnavailable
	}
	b.loaded.Store(true)
	d.TellNeedsYou() // the hub was told none while it was unread
	return nil
}

// loadInbox reads the items still remembered and the mutes; false when the database could not be read.
func (d *Domain) loadInbox(ctx context.Context) bool {
	b := &d.inboxBook
	if !d.loadInboxMutes(ctx) || !d.loadInboxPolicies(ctx) {
		return false
	}
	st := d.deps.Store()
	if st == nil {
		return true
	}
	now := d.deps.Clock.Now()
	d.purgeInboxHistory(ctx, st, now)
	// Each row is decoded straight from the driver's buffer (json.Unmarshal copies every string and json.RawMessage it
	// keeps), so the rows' bytes are never all held besides the items; nothing is taken in until the read has ended.
	var loaded []*InboxItem
	err := st.InboxItems(ctx, now.Add(-inboxForget), func(raw []byte) error {
		var it InboxItem
		if decodeInboxRow(raw, &it) == nil && it.ID != "" {
			loaded = append(loaded, &it)
		}
		return nil
	})
	if err != nil {
		d.deps.Logf("inbox: load: %v", err)
		return false
	}
	cfg := d.inboxConfig(ctx)
	b.knowExtensions(cfg.Extensions)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.larkAccount = cfg.LarkAccount
	for _, it := range loaded {
		if _, have := b.items[it.ID]; have {
			continue // newer in memory than in the database
		}
		b.stored(it)
		b.items[it.ID] = it
	}
	return true
}

// The storage record alone carries gate state. It never goes into the
// public item JSON, including exports and detailed views.
type storedInboxRow struct {
	*InboxItem
	Cooldowns map[string]cooldown `json:"cooldowns,omitempty"`
}

func encodeInboxRow(it *InboxItem) ([]byte, error) {
	return json.Marshal(storedInboxRow{InboxItem: it, Cooldowns: it.Cooldowns})
}

// decodeInboxRow preserves task links and sent-reply markers from rows written with the old agent object.
func decodeInboxRow(raw []byte, it *InboxItem) error {
	row := struct {
		storedInboxRow
		Agent struct {
			TodoID string `json:"todo_id"`
			SentOf string `json:"sent_of"`
		} `json:"agent"`
	}{storedInboxRow: storedInboxRow{InboxItem: it}}
	if err := json.Unmarshal(raw, &row); err != nil {
		return err
	}
	it.Cooldowns = row.Cooldowns
	if it.TodoID == "" {
		it.TodoID = row.Agent.TodoID
	}
	if it.SentOf == "" {
		it.SentOf = row.Agent.SentOf
	}
	return nil
}

// stored brings an item read from the database up to what the inbox holds now, under b.mu: the Lark account the apps
// pass for it, and what rows from before arrivals and chains lack.
func (b *inboxBook) stored(it *InboxItem) {
	b.larkRequestAccount(it)
	if it.ArrivedOf == "" { // stored before arrivals were stamped
		it.ArrivedOf, it.ArrivedAt = it.Last, it.UpdatedAt
	}
	if len(it.Chain) == 0 { // stored before chains: received and triaged, from its fields
		it.Chain = synthesizedChain(b.userLang(), it)
		it.ChainSeq = len(it.Chain)
	}
	// Loading a previously linked item is not a new message; new batches collected after loading still change Last.
	if it.TodoID != "" {
		it.heldAtLoad = it.Last
	}
}

// purgeInboxHistory deletes the items done more than inboxKeepHistory ago: at load, then from the rounds at most every
// inboxPurgeEvery. One that fails is only logged; the next one deletes them.
func (d *Domain) purgeInboxHistory(ctx context.Context, st Store, now time.Time) {
	b := &d.inboxBook
	b.mu.Lock()
	due := now.Sub(b.purgedAt) >= inboxPurgeEvery
	if due {
		b.purgedAt = now
	}
	b.mu.Unlock()
	if !due {
		return
	}
	if _, err := st.PurgeInboxItems(ctx, now.Add(-inboxKeepHistory)); err != nil {
		d.deps.Logf("inbox: purge the done items past %s: %v", inboxKeepHistory, err)
	}
	if ledger, ok := st.(deliveryPurger); ok {
		if _, err := ledger.PurgeInboxDeliveries(ctx, now.Add(-inboxKeepDeliveries), now.Add(-inboxKeepAttention)); err != nil {
			d.deps.Logf("inbox: purge the old deliveries: %v", err)
		}
	}
}

// saveInbox persists changed items and tells the hub (it tells the extensions and the apps). It returns the ids
// whose rows could not be written (the in-memory state of those is the caller's to roll back: with saveInboxUndo).
func (d *Domain) saveInbox(ctx context.Context, changed []*InboxItem) map[string]bool {
	return d.saveInboxUndo(ctx, changed, nil)
}

// saveInboxUndo is saveInbox with the rollback of what could not be written: undo runs with the failed ids, b.mu
// held, before the next save may start. Undone after b.saving, a save queued behind the failed one (the store back
// by then) would write the change first and the undo would leave memory behind the row until a restart (#4924).
func (d *Domain) saveInboxUndo(ctx context.Context, changed []*InboxItem, undo func(failed map[string]bool)) map[string]bool {
	return d.saveInboxPrepared(ctx, changed, nil, undo)
}

// saveInboxPrepared can stage a detached row and publish its committed effects under mu before saving is released.
// prepare runs under mu; finish runs there after the store answers, including when every row succeeded. Every change
// of an item reaches the database here, so this is also where GET /api/v1/inbox forgets the changed items' kept bytes
// (items.go): first, before waiting for another save, so a GET meanwhile lists what memory holds; as the rows
// are taken; and after finish, which may undo a change.
func (d *Domain) saveInboxPrepared(ctx context.Context, changed []*InboxItem, prepare func(*InboxItem) *InboxItem, finish func(map[string]bool)) map[string]bool {
	b := &d.inboxBook
	_, post := ctx.Value(inboxPostConversation{}).([2]string)
	if len(changed) == 0 {
		return nil
	}
	if !b.loaded.Load() { // not read yet: what is stored stays as it is (Ready)
		d.deps.Logf("inbox: %d changed items not saved: what is stored was not read", len(changed))
		return nil
	}
	var told []assistantwire.InboxChangedItem
	b.saving.Lock()
	b.mu.Lock()
	rows := make([]managerstore.InboxRow, 0, len(changed))
	planned := map[*InboxItem]*inboxArrival{} // the arrivals whose deliveries these rows write
	now := d.deps.Clock.Now()
	for i, it := range changed {
		if current := b.items[it.ID]; current != it {
			if !post || prepare == nil || it.Source != inboxPostSource || it.Kind != inboxPostKind {
				continue // generic saves still refuse forgotten/replaced rows; only a typed post stages a detached candidate
			}
		}
		it.arrived(now)
		row := it
		if prepare != nil {
			row = prepare(it)
		} else {
			row, _ = b.filingSnapshot(it, nil)
		}
		if post {
			row.arrived(now) // the staged post, never the previously committed row
		}
		raw, _ := encodeInboxRow(row)
		r := managerstore.InboxRow{ID: row.ID, Data: raw, UpdatedAt: row.UpdatedAt, DoneAt: row.DoneAt}
		if a := row.pendingReceive; a.carries(row) {
			r.Deliveries, planned[it] = a.deliveries, a
		}
		rows = append(rows, r)
		if i < 50 { // a first round's hundreds: the plugin reads the inbox if it wants them all
			told = append(told, assistantwire.InboxChangedItem{ID: it.ID, Source: it.Source, Kind: it.Kind, Title: it.Title})
		}
	}
	b.mu.Unlock()
	if len(rows) == 0 {
		b.saving.Unlock()
		return nil
	}
	var failed map[string]bool
	if st := d.deps.Store(); st != nil {
		failed = d.putInboxRows(ctx, st, rows)
	}
	b.mu.Lock()
	for it, a := range planned {
		if !failed[it.ID] && it.pendingReceive == a {
			it.pendingReceive = nil
		}
	}
	if finish != nil {
		finish(failed)
	}
	b.mu.Unlock()
	b.saving.Unlock()
	if len(failed) > 0 {
		// What was not stored is not announced: the apps would otherwise drop items the database still holds open.
		told = slices.DeleteFunc(told, func(i assistantwire.InboxChangedItem) bool { return failed[i.ID] })
	}
	d.inboxChanged(ctx, told)
	return failed
}

// putInboxRows writes rows in one go when the store can (a round's hundreds are one round trip, not hundreds); when
// that fails, or the store can't, each row is written on its own so one that fails does not keep the others out. A
// batch store writes a lone row as a batch of one, so its ledger rows share its transaction. It returns the ids that
// were not written anywhere.
func (d *Domain) putInboxRows(ctx context.Context, st Store, rows []managerstore.InboxRow) map[string]bool {
	if source, post := ctx.Value(inboxPostConversation{}).([2]string); post {
		if guarded, ok := st.(conversationInboxStore); ok {
			if err := guarded.PutConversationInboxItems(ctx, source[0], source[1], rows); err != nil {
				d.deps.Logf("inbox: save assistant post: %v", err)
				failed := make(map[string]bool, len(rows))
				for _, row := range rows {
					failed[row.ID] = true
				}
				return failed // never retry a rejected post through the unguarded writer
			}
			return nil
		}
	}
	bs, batched := st.(batchStore)
	if batched && len(rows) > 1 {
		err := bs.PutInboxItems(ctx, rows)
		if err == nil {
			return nil
		}
		d.deps.Logf("inbox: save %d items at once: %v (one by one)", len(rows), err)
	}
	var failed map[string]bool
	for _, r := range rows {
		var err error
		switch {
		case batched:
			err = bs.PutInboxItems(ctx, []managerstore.InboxRow{r})
		case len(r.Deliveries) == 0:
			err = st.PutInboxItem(ctx, r.ID, r.Data, r.UpdatedAt, r.DoneAt)
		default:
			err = errors.New("the store keeps no delivery ledger")
		}
		if err != nil {
			d.deps.Logf("inbox: save %s: %v", r.ID, err)
			if failed == nil {
				failed = map[string]bool{}
			}
			failed[r.ID] = true
		}
	}
	return failed
}

// inboxChanged tells the hub what changed (EventInboxChanged): it tells the extensions and the apps.
func (d *Domain) inboxChanged(ctx context.Context, items []assistantwire.InboxChangedItem) {
	if items == nil {
		items = []assistantwire.InboxChangedItem{}
	}
	if d.deps.Publisher != nil {
		d.deps.Publisher.InboxChanged(ctx, assistantwire.InboxChanged{Items: items})
	}
	d.TellNeedsYou()
}

// inboxTeller is TellNeedsYou's state, under inboxBook.needsYouMu: a teller runs (telling), and the inbox changed
// since it last counted (again).
type inboxTeller struct{ telling, again bool }

// TellNeedsYou tells the hub how many open items are in "Needs you" (EventInboxNeedsYou), for the roster's
// inbox_needs_you: after every change (inboxChanged), once what is stored was first read (Ready), and after each
// handshake (BusHub.onHello). Nothing is told while the stored items are unread: the hub then shows no number.
//
// It never waits for the hub: one teller at a time counts and tells on its own goroutine, and a change that comes
// while it does is counted and told by it afterwards. So a save's tail is not held up by a connection that stalls,
// the counts reach the hub in the order they were counted, and the last one told is of the inbox as it is.
func (d *Domain) TellNeedsYou() {
	b := &d.inboxBook
	if d.deps.Publisher == nil || !b.loaded.Load() {
		return
	}
	b.needsYouMu.Lock()
	if b.needsYou.telling {
		b.needsYou.again = true
		b.needsYouMu.Unlock()
		return
	}
	b.needsYou.telling = true
	b.needsYouMu.Unlock()
	go func() {
		for {
			n := 0
			b.mu.Lock()
			for _, it := range b.items {
				if it.status() == StatusAction {
					n++
				}
			}
			b.mu.Unlock()
			d.deps.Publisher.InboxNeedsYou(n) // an error: not connected, told at the handshake
			b.needsYouMu.Lock()
			if !b.needsYou.again {
				b.needsYou.telling = false
				b.needsYouMu.Unlock()
				return
			}
			b.needsYou.again = false
			b.needsYouMu.Unlock()
		}
	}()
}

// RuleSettings persists the owner's Inbox mutes and policies.
type RuleSettings interface {
	Setting(context.Context, string, any) (bool, error)
	PutSetting(context.Context, string, any) error
}
