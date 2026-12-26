package inbox

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

var ErrNoItem = i18n.ErrEnglish("inbox-errors.no_item")

// ErrNotPersisted says the item moved in memory but its row could not be written; the in-memory move was
// rolled back, so the request can be retried.
var ErrNotPersisted = i18n.ErrEnglish("inbox-errors.save_failed")

// InboxItemsJSON are the open items and the recently done ones for the owner's Inbox view (assistant/inboxview), each
// as the list shows it with the text and metadata the view reads besides.
func (d *Domain) InboxItemsJSON(ctx context.Context) ([]json.RawMessage, error) {
	if err := d.Ready(ctx); err != nil {
		return nil, err
	}
	var out []json.RawMessage
	items, _ := d.listAs(true, (*InboxItem).viewed)
	for _, it := range items {
		raw, _ := json.Marshal(it)
		out = append(out, raw)
	}
	return out, nil
}

// SetInboxItemDone files (done) or reopens one item for the owner's Inbox view.
func (d *Domain) SetInboxItemDone(ctx context.Context, id string, done bool) error {
	if err := d.Ready(ctx); err != nil {
		return err
	}
	_, err := d.SetDone(ctx, id, done, false)
	return err
}

// List is every open item and the newest of the recently done ones (list_done.go), newest first;
// connectors' only when all (rows stored before Source was set have none, so it is the connector block that tells).
func (d *Domain) List(all bool) []InboxItem {
	out, _ := d.listAt(all)
	return out
}

// ListAt is List and the moment it was read (as_of): everything listed arrived by then.
func (d *Domain) listAt(all bool) ([]InboxItem, time.Time) {
	return d.listAs(all, (*InboxItem).listed)
}

// listAs is listAt with each item as of makes it, which runs under b.mu.
func (d *Domain) listAs(all bool, of func(*InboxItem) InboxItem) ([]InboxItem, time.Time) {
	b := &d.inboxBook
	b.mu.Lock()
	defer b.mu.Unlock()
	now := d.deps.Clock.Now()
	cutoff := now.Add(-inboxKeepDone)
	cut := b.listedDoneCut(cutoff, all)
	out := make([]InboxItem, 0, len(b.items))
	for _, it := range b.items {
		if !inboxShows(it, cutoff, cut, all) {
			continue
		}
		it.arrived(now)
		out = append(out, of(it))
	}
	sort.Slice(out, func(i, j int) bool {
		if c := out[j].UpdatedAt.Compare(out[i].UpdatedAt); c != 0 {
			return c < 0
		}
		return strings.Compare(out[i].ID, out[j].ID) < 0
	})
	return out, now
}

// doneByOf is done_by for the user filing an item: "Done" or "Ignore".
func doneByOf(dismiss bool) string {
	if dismiss {
		return "dismissed"
	}
	return "user"
}

func (d *Domain) SetDone(ctx context.Context, id string, done, dismiss bool) (InboxItem, error) {
	return d.setDone(ctx, id, done, dismiss, "")
}

// Handle files the version an approved delivery handled, leaving a later arrival alone.
func (d *Domain) Handle(ctx context.Context, id, version string) error {
	_, err := d.setDone(ctx, id, true, false, version)
	return err
}

func (d *Domain) setDone(ctx context.Context, id string, done, dismiss bool, version string) (InboxItem, error) {
	if !done {
		d.restoreInbox(ctx, []string{id}) // done past inboxForget: its row comes back to be reopened (history.go)
	}
	b := &d.inboxBook
	b.mu.Lock()
	it, ok := b.items[id]
	if !ok {
		b.mu.Unlock()
		return InboxItem{}, ErrNoItem
	}
	if version != "" && (!it.open() || inboxVersion(it) != version) {
		b.mu.Unlock()
		return InboxItem{}, nil
	}
	w := b.beginFiling(it)
	if done {
		now, why := d.deps.Clock.Now(), doneByOf(dismiss)
		if version != "" {
			why = "handled"
		}
		if it.open() || w.previousWrite != nil && w.previousWrite.filed {
			b.file(it, now, why)
			w.filed = true
		} else {
			it.done(now, why)
		}
	} else {
		it.DoneAt, it.DoneBy = nil, ""
	}
	b.settleFiling(w)
	b.mu.Unlock()
	failed := d.saveInboxFilings(ctx, []*inboxFiling{w})
	if failed[id] {
		return InboxItem{}, ErrNotPersisted
	}
	b.mu.Lock()
	out := it.listed()
	b.mu.Unlock()
	return out, nil
}

// InboxItemJSON is item: one item as it is stored (an extension's inbox_item slot draws it).
func (d *Domain) InboxItemJSON(ctx context.Context, id string) (json.RawMessage, bool) {
	if d.Ready(ctx) != nil {
		return nil, false
	}
	b := &d.inboxBook
	b.mu.Lock()
	defer b.mu.Unlock()
	it := b.items[id]
	if it == nil {
		return nil, false
	}
	raw, _ := json.Marshal(it)
	return raw, true
}

// InboxForget is forget: the user deleted a source's data; its items go too, those kept only as history (done
// past inboxForget) included. It says how many went.
func (d *Domain) InboxForget(ctx context.Context, source string) (int, error) {
	if err := d.Ready(ctx); err != nil {
		return 0, err
	}
	b := &d.inboxBook
	b.saving.Lock()
	b.mu.Lock()
	var ids []string
	for id, it := range b.items {
		if it.Source == source {
			ids = append(ids, id)
		}
	}
	b.mu.Unlock()
	gone := map[string]bool{}
	for _, id := range ids {
		gone[id] = true
	}
	// Persist the deletion first: if it fails the items stay in memory, so a retry collects the same ids and
	// finishes the job (the connector delete contract relies on a retry cleaning up what is left).
	if st := d.deps.Store(); st != nil {
		deleted, err := st.DeleteInboxSource(ctx, source, ids)
		if err != nil {
			b.saving.Unlock()
			return 0, err
		}
		for _, id := range deleted {
			gone[id] = true
		}
	}
	if len(gone) == 0 {
		b.saving.Unlock()
		return 0, nil
	}
	b.mu.Lock()
	for _, id := range ids {
		b.drop(id)
	}
	b.mu.Unlock()
	b.saving.Unlock()
	d.inboxChanged(ctx, nil)
	return len(gone), nil
}

// OpenItem is an item with its context as it opens: a row merged into another opens that one, and a done item
// the memory no longer holds is read from the store (history.go).
func (d *Domain) OpenItem(ctx context.Context, id string) (InboxItem, bool, error) {
	b := &d.inboxBook
	b.mu.Lock()
	it, ok := b.items[id]
	if ok && it.MergedInto != "" {
		if sv := b.items[it.MergedInto]; sv != nil {
			it = sv
		}
	}
	var c InboxItem
	if ok {
		c = it.listed()
		c.Context = it.Context
	}
	b.mu.Unlock()
	if ok {
		return c, true, nil
	}
	return d.storedItem(ctx, id)
}
