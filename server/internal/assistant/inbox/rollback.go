package inbox

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"time"
)

// inboxWrite is one item's change on its way to the database.
type inboxWrite struct {
	it                        *InboxItem
	prev                      []byte // the item's stored form before the change; nil for an item the change created
	prevSignal, appliedSignal inboxTaskSignal
	applied                   []byte // the stored form the change left (settle); nil while a round's step is changing it (roundWrite)
	gen                       uint64 // the mutation stamp settle took
	undone                    bool   // its row failed and the change was undone (saveWrites)
}

// itemState is an item's stored form, leaving out the arrival stamp the save itself sets (arrived). Under b.mu.
func itemState(it *InboxItem) []byte {
	c := *it
	c.ArrivedOf, c.ArrivedAt = "", time.Time{}
	raw, _ := json.Marshal(&c)
	return raw
}

// beginWrite snapshots an item before a change; newWrite stands for an item the change creates. Under b.mu.
func beginWrite(it *InboxItem) *inboxWrite {
	return &inboxWrite{it: it, prev: itemState(it), prevSignal: it.taskSignal}
}

func newWrite(it *InboxItem) *inboxWrite { return &inboxWrite{it: it} }

// settle records what the change left and stamps the item. Under b.mu, right after the change.
func (b *inboxBook) settle(w *inboxWrite) {
	w.applied = itemState(w.it)
	w.appliedSignal = w.it.taskSignal
	w.gen = b.touched(w.it.ID)
}

// holds says the item is still the one this change left. Under b.mu.
func (b *inboxBook) holds(w *inboxWrite) bool {
	return b.items[w.it.ID] == w.it && b.mark[w.it.ID] == w.gen && bytes.Equal(itemState(w.it), w.applied)
}

// restore undoes a failed write and retains pointers to unchanged values. Under b.mu.
func (b *inboxBook) restore(w *inboxWrite) {
	if w.prev == nil {
		delete(b.items, w.it.ID)
		return
	}
	var p InboxItem
	if err := json.Unmarshal(w.prev, &p); err != nil {
		return
	}
	cur := w.it
	if cur.taskSignal == w.appliedSignal {
		cur.taskSignal = w.prevSignal
	}
	cv, pv := reflect.ValueOf(cur).Elem(), reflect.ValueOf(&p).Elem()
	for i := range cv.NumField() {
		switch name := cv.Type().Field(i).Name; name {
		case "ArrivedOf", "ArrivedAt", "taskSignal", "pendingReceive": // state outside the stored snapshot
		default:
			if !reflect.DeepEqual(cv.Field(i).Interface(), pv.Field(i).Interface()) {
				cv.Field(i).Set(pv.Field(i))
			}
		}
	}

}

// roundWrite is called before the running round changes an item, under b.mu; outside a round it does nothing.
func (b *inboxBook) roundWrite(it *InboxItem) {
	r := b.batch
	if r == nil {
		return
	}
	if w := r.writes[it.ID]; w != nil && w.it == it {
		if w.applied == nil { // this step changed it already
			return
		}
		if b.roundHolds(w) {
			w.applied = nil
			return
		}
	}
	r.writes[it.ID] = beginWrite(it)
}

// roundNew stands for an item the running round creates, under b.mu: undone, it is forgotten.
func (b *inboxBook) roundNew(it *InboxItem) {
	if r := b.batch; r != nil {
		r.writes[it.ID] = newWrite(it)
	}
}

// settleRound settles what the running round's step changed, under b.mu, before the step lets it go.
func (b *inboxBook) settleRound() {
	if r := b.batch; r != nil {
		for _, w := range r.writes {
			if w.applied == nil {
				b.settle(w)
			}
		}
	}
}

// roundHolds is holds for a write of the running round, whose new plugin items wait in its batch. Under b.mu.
func (b *inboxBook) roundHolds(w *inboxWrite) bool {
	if r := b.batch; r != nil && r.items[w.it.ID] == w.it {
		return b.mark[w.it.ID] == w.gen && bytes.Equal(itemState(w.it), w.applied)
	}
	return b.holds(w)
}

// roundMuted takes the filings of the round's mutes (applyMutes) into its writes, under b.mu, for its last step: an
// item the round changed already keeps the round's write, whose snapshot is from before both.
func (b *inboxBook) roundMuted(ws []*inboxWrite) []*InboxItem {
	r := b.batch
	out := make([]*InboxItem, 0, len(ws))
	for _, w := range ws {
		if cur := r.writes[w.it.ID]; cur == nil || cur.it != w.it || cur.applied != nil {
			w.applied = nil
			r.writes[w.it.ID] = w
		}
		out = append(out, w.it)
	}
	return out
}

// roundSaved is the running round's writes of the items it saves now, once settled; under b.mu. The new plugin
// items that wait for the model are admission's to write (admit).
func (b *inboxBook) roundSaved(changed []*InboxItem) []*inboxWrite {
	r := b.batch
	var ws []*inboxWrite
	taken := map[*inboxWrite]bool{}
	for _, it := range changed {
		if w := r.writes[it.ID]; w != nil && w.it == it && !taken[w] {
			taken[w] = true
			ws = append(ws, w)
		}
	}
	return ws
}

// saveWrites persists the items of settled writes and restores, inside the saving window (saveInboxUndo), each one
// whose row failed while it still holds what its change left; what names the change in the log. It returns the
// failed ids.
func (d *Domain) saveWrites(ctx context.Context, ws []*inboxWrite, what string) map[string]bool {
	if len(ws) == 0 {
		return nil
	}
	return d.saveInboxUndo(ctx, itemsOf(ws), d.undoWrites(ws, what))
}

// undoWrites is saveInboxUndo's undo for writes saved along with other items.
func (d *Domain) undoWrites(ws []*inboxWrite, what string) func(failed map[string]bool) {
	b := &d.inboxBook
	return func(failed map[string]bool) {
		for _, w := range ws {
			if failed[w.it.ID] && b.holds(w) {
				b.restore(w)
				w.undone = true
				d.deps.Logf("inbox: %s: %s could not be saved; it is undone and comes again on the next pass", w.it.ID, what)
			}
		}
	}
}
