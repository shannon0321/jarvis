package inbox

import (
	"context"
	"slices"
)

// StoredItem is a done item memory no longer holds, read from its row; false when there is none (or no database).
// It is not taken back into memory.
func (d *Domain) storedItem(ctx context.Context, id string) (InboxItem, bool, error) {
	it, ok, err := d.readStored(ctx, id)
	if !ok || err != nil {
		return InboxItem{}, false, err
	}
	b := &d.inboxBook
	b.mu.Lock()
	c := it.listed()
	b.mu.Unlock()
	c.Context = it.Context
	return c, true, nil
}

// readStored is the done item id as the database keeps it, past what memory holds.
func (d *Domain) readStored(ctx context.Context, id string) (InboxItem, bool, error) {
	st := d.deps.Store()
	if st == nil {
		return InboxItem{}, false, nil
	}
	rows, err := st.DoneInboxItemsByID(ctx, []string{id})
	if err != nil || len(rows) == 0 {
		return InboxItem{}, false, err
	}
	var it InboxItem
	if decodeInboxRow(rows[0], &it) != nil || it.ID != id {
		return InboxItem{}, false, nil
	}
	b := &d.inboxBook
	b.mu.Lock()
	b.stored(&it)
	b.mu.Unlock()
	return it, true, nil
}

// restoreInbox takes the done items of ids that only the database holds (the history past inboxForget) back into
// memory, so a reopen finds them; the ids memory has stay as they are. Only when some are missing does it read their
// rows, holding b.saving as InboxForget does, so a source's data deleted meanwhile does not come back (a reopen of
// items memory has does not wait for the saves under way). The next round forgets one that stays done.
func (d *Domain) restoreInbox(ctx context.Context, ids []string) {
	st := d.deps.Store()
	if st == nil {
		return
	}
	b := &d.inboxBook
	missing := func() []string {
		b.mu.Lock()
		defer b.mu.Unlock()
		var out []string
		for _, id := range ids {
			if !b.has(id) && !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
		return out
	}
	if len(missing()) == 0 {
		return
	}
	b.saving.Lock()
	defer b.saving.Unlock()
	gone := missing()
	if len(gone) == 0 {
		return
	}
	rows, err := st.DoneInboxItemsByID(ctx, gone)
	if err != nil {
		d.deps.Logf("inbox: read %d done items to bring back: %v", len(gone), err)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, raw := range rows {
		var it InboxItem
		if decodeInboxRow(raw, &it) != nil || it.ID == "" || it.DoneAt == nil || b.has(it.ID) {
			continue
		}
		b.stored(&it)
		b.items[it.ID] = &it
	}
}
