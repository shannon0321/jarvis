package inbox

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

type InboxTodoForward struct {
	TodoID       string    `json:"todo_id"`
	TodoTitle    string    `json:"todo_title,omitempty"`
	CanonicalURL string    `json:"canonical_url,omitempty"`
	MatchKind    string    `json:"match_kind,omitempty"` // pull_request | issue
	Status       string    `json:"status"`               // forwarded | queued | resumed | fallback | failed
	MachineID    string    `json:"machine_id,omitempty"`
	SessionID    string    `json:"session_id,omitempty"`
	Reason       string    `json:"reason,omitempty"`
	ForwardedAt  time.Time `json:"forwarded_at"`
	Last         string    `json:"last,omitempty"` // internal bookkeeping, omitted from listed()
}

// ForwardItems holds the row identities observed by a forwarding pass.
type ForwardItems struct {
	messages []ForwardMessage
	emails   []string
	rows     map[string]*InboxItem
}

func (d *Domain) ForwardItems() ForwardItems {
	batch := ForwardItems{rows: map[string]*InboxItem{}}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, it := range d.items {
		if it.Mail != nil && strings.Contains(it.AccountName, "@") && !slices.Contains(batch.emails, it.AccountName) {
			batch.emails = append(batch.emails, it.AccountName)
		}
		if it.open() && TaskLinkEligible(it) {
			batch.messages = append(batch.messages, it.ForwardMessage())
			batch.rows[it.ID] = it
		}
	}
	return batch
}

func (b ForwardItems) Messages() ([]ForwardMessage, []string) { return b.messages, b.emails }

// RecordForward updates the Inbox projection if the pass still owns the row.
func (d *Domain) RecordForward(ctx context.Context, batch ForwardItems, receipt ForwardReceipt, title, kind string, committed bool) bool {
	it := batch.rows[receipt.InboxItemID]
	// Persist forwarding metadata on the Inbox item without dropping it.
	b := &d.inboxBook
	var w *inboxWrite
	recordAudit := committed
	b.mu.Lock()
	if it != nil && b.items[receipt.InboxItemID] == it {
		unchangedFailure := !committed && it.TodoForward != nil &&
			it.TodoForward.TodoID == receipt.TodoID &&
			it.TodoForward.Status == receipt.Status &&
			it.TodoForward.Reason == receipt.Reason &&
			it.TodoForward.Last == receipt.Last
		if !unchangedFailure {
			w = beginWrite(it)
			it.TodoForward = &InboxTodoForward{
				TodoID:       receipt.TodoID,
				TodoTitle:    textfmt.Clip(textfmt.OneLine(title), 120),
				CanonicalURL: receipt.CanonicalURL,
				MatchKind:    kind,
				Status:       receipt.Status,
				MachineID:    receipt.MachineID,
				SessionID:    receipt.SessionID,
				Reason:       receipt.Reason,
				ForwardedAt:  receipt.ForwardedAt,
				Last:         receipt.Last,
			}
			if it.TodoID == "" {
				it.TodoID = receipt.TodoID
			}
			// Avoid forwarding the same delivery again through assistant.inbox_signals.
			if committed && it.TodoID == receipt.TodoID && receipt.Last != "" {
				it.taskSignal = inboxTaskSignal{last: receipt.Last, count: it.Count}
			}
			b.settle(w)
			recordAudit = true
		}
	}
	b.mu.Unlock()
	if w != nil {
		d.saveWrites(ctx, []*inboxWrite{w}, "its deterministic todo forward")
	}

	return recordAudit
}

func (it InboxItem) ForwardMessage() ForwardMessage {
	m := ForwardMessage{ID: it.ID, Last: it.Last, Source: it.Source, AccountName: it.AccountName,
		Sender: it.Sender, Title: it.Title, Preview: it.Preview, Body: it.Body, Context: it.Context,
		SelfAuthored: it.Source == inboxPostSource || it.DoneBy == connector.DoneReplied || it.DoneBy == "replied" ||
			it.RepliedOf != "" && it.Last != "" && it.RepliedOf == it.Last || ownSend(&it, it.Last)}
	if c := it.Connector; c != nil {
		m.Tags = slices.Clone(c.Tags)
		m.SourceURLs = []string{c.URL, c.OpenURL}
		if thread := strings.TrimSpace(c.Thread); it.Source == "github" && inboxRepoThread.MatchString(thread) {
			m.GitHubThread = thread
		}
	}
	if mail := it.Mail; mail != nil {
		m.Mail = &ForwardMail{MessageID: mail.MessageID, AuthorEmail: mail.From.Email, AuthorName: mail.From.Name}
	}

	if prior := it.TodoForward; prior != nil {
		m.Prior = &ForwardReceipt{TodoID: prior.TodoID, Status: prior.Status, Last: prior.Last}
	}
	return m
}
