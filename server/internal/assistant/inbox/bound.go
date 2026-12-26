package inbox

// What bound_todo (assistant/inboxconsumers) reads of the open items, and what it notes on them once it sent one.

import (
	"context"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// InboxTodoForward notes on an item what became of the version sent to a to-do. A version noted as sent is never sent
// again, also once the ledger's rows of it are purged.
type InboxTodoForward = assistantwire.InboxTodoForward

// githubThreadURL: a pull request's or an issue's page on github.com (a comment's anchor allowed), the discussions
// whose new comments and reviews go to the task's agent; not a CI run (/actions…) or any other page.
var githubThreadURL = lazyre.New(`^https://github\.com/[\w.-]+/[\w.-]+/(?:pull|issues)/[1-9][0-9]*(?:[/#?].*)?$`)

// BoundItems are the open items bound_todo reads, all of them or those named, and the owner's own mail addresses.
func (d *Domain) BoundItems(ctx context.Context, ids ...string) ([]assistantwire.InboxBoundItem, []string, error) {
	if err := d.Ready(ctx); err != nil {
		return nil, nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var items []assistantwire.InboxBoundItem
	var own []string
	for _, it := range d.items {
		if it.Mail != nil && strings.Contains(it.AccountName, "@") && !slices.Contains(own, it.AccountName) {
			own = append(own, it.AccountName)
		}
		if it.open() && TaskLinkEligible(it) && (len(ids) == 0 || slices.Contains(ids, it.ID)) {
			items = append(items, boundItem(it))
		}
	}
	return items, own, nil
}

// boundItem is what bound_todo reads of it, under the book's lock.
func boundItem(it *InboxItem) assistantwire.InboxBoundItem {
	b := assistantwire.InboxBoundItem{Event: itemEvent(it), Last: it.Last, TodoID: it.TodoID,
		Title: it.Title, Preview: it.Preview, Body: it.Body, Context: it.Context, Sender: it.Sender, Account: it.AccountName,
		Own: it.Source == inboxPostSource || it.DoneBy == connector.DoneReplied || it.DoneBy == "replied" ||
			it.RepliedOf != "" && it.Last != "" && it.RepliedOf == it.Last || ownSend(it, it.Last)}
	if c := it.Connector; c != nil {
		b.Tags = slices.Clone(c.Tags)
		b.Links = []string{c.URL, c.OpenURL}
		if thread := strings.TrimSpace(c.Thread); it.Source == "github" && inboxRepoThread.MatchString(thread) {
			b.Thread = thread
		}
		// A linked discussion's new messages go to its to-do's worker: not a bot's, nor one Persona replied to, nor the
		// version a linked item already held when it was read (loading it is no news).
		if it.Source == "github" && githubThreadURL.MatchString(c.URL) && it.Kind != KindBot && !ownSend(it, it.Last) &&
			(it.heldAtLoad == "" || it.heldAtLoad != it.Last) {
			b.ThreadPage = c.URL
		}
	}
	if m := it.Mail; m != nil {
		b.Mail = &assistantwire.InboxBoundMail{MessageID: m.MessageID, Author: m.From.Email, AuthorName: m.From.Name}
	}
	if sent := it.TodoForward; sent != nil {
		c := *sent
		b.Sent = &c
	}
	return b
}

// Sent notes on item id what became of a version sent to a to-do, and links an item with no to-do to it. It reports
// whether the note changed; false also when the item is gone.
func (d *Domain) Sent(ctx context.Context, id string, sent InboxTodoForward) bool {
	sent.TodoTitle = textfmt.Clip(textfmt.OneLine(sent.TodoTitle), 120)
	b := &d.inboxBook
	b.mu.Lock()
	it := b.items[id]
	if it == nil {
		b.mu.Unlock()
		return false
	}
	if p := it.TodoForward; p != nil && p.TodoID == sent.TodoID && p.Status == sent.Status && p.Reason == sent.Reason && p.Last == sent.Last {
		b.mu.Unlock()
		return false
	}
	w := beginWrite(it)
	it.TodoForward = &sent
	if it.TodoID == "" {
		it.TodoID = sent.TodoID
	}
	b.settle(w)
	b.mu.Unlock()
	d.saveWrites(ctx, []*inboxWrite{w}, "its deterministic todo forward")
	return true
}
