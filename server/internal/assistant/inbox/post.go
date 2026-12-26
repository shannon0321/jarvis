package inbox

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// The assistant's own Inbox source (#6430): a row the assistant puts into the
// Inbox for one of its conversations, so a result is not missed behind a quiet unread dot. Only the user's own request
// or a task they set makes one (a task's `inbox` is the user's setting). The source is
// internal, like a push subscription's: the manager writes the rows itself and no connector or hub reads anything.
//
// A row is the generic connector block the apps already draw for a source they do not know (thread, label, the
// conversation's page as url), so an older app shows a normal row and opens the conversation. One conversation has
// one row: a post within inboxPostWindow of the row's last one updates it (and opens it again when handled); a later
// one starts a new row.
//
// A post's text is the assistant's Markdown (a briefing with headings and lists). The row keeps it as it was written in
// body, which the detail draws (#9041); its summary, preview and chain message are the same words without the marks
// on one line, so a list row or an app that does not know body never shows ** or - .
const (
	inboxPostSource = "assistant"
	inboxPostKind   = "assistant_post"
	inboxPostWindow = 30 * time.Minute
	// A post's fields are cut like the Inbox's own: a title and a line for the list, a summary for the detail. The body
	// is the whole text of a long briefing, cut only past a few screens.
	inboxPostTitleMax, inboxPostSummaryMax, inboxPostReasonMax, inboxPostBodyMax = 80, 600, 120, 6000
)

// PostArgs are what a post says: its title, summary, tier and the reason it was made.
type PostArgs struct {
	Title   string `json:"title"`
	Summary string `json:"summary"`
	Tier    string `json:"tier"`
	Reason  string `json:"reason"`
}

// Posted is what a post did.
type Posted struct {
	ID      string
	Updated bool
}

// inboxPostConversation stamps only a post's save: ordinary edits of previously
// derived Inbox rows remain independent of their source conversation.
type inboxPostConversation struct{}

// Post puts machine's conversation session into the Inbox. Under the hood it is a generic connector row of the
// source "assistant", thread = the conversation. A post within inboxPostWindow of the conversation's row updates that
// row, reopened when it was handled; any other makes a new one. The user's own policy for the source still applies.
func (d *Domain) Post(ctx context.Context, machine, session string, a PostArgs, link string, now time.Time) (Posted, error) {
	title := textfmt.Clip(textfmt.OneLine(strings.TrimSpace(a.Title)), inboxPostTitleMax)
	body, summary := inboxPostText(a.Summary)
	tier := a.Tier
	if tier == "" {
		tier = TierFYI
	}
	l := d.userLang()
	label := i18n.T(l, "assistant-inbox_post.label")
	thread := machine + "/" + session
	sum := sha1.Sum([]byte(thread + "\n" + now.UTC().Format(time.RFC3339Nano)))
	thing := connector.InboxThing{Thread: thread, Kind: inboxPostKind, Label: label, Title: title,
		Preview: textfmt.Clip(summary, 120), Context: title + "\n" + body, At: now, Last: hex.EncodeToString(sum[:8]), URL: link,
		Tier: connector.Tier(tier), Why: textfmt.Clip(textfmt.OneLine(strings.TrimSpace(a.Reason)), inboxPostReasonMax)}
	// The chain's received entry says the post in plain words, not the context's Markdown lines.
	said := []InboxChainMessage{{Text: textfmt.Clip(summary, chainMessageText)}}

	b := &d.inboxBook
	// The candidate remains detached until its guarded DB commit succeeds. A
	// reader of the live Book must never see a post that admission can reject.
	it := &InboxItem{ID: inboxPostSource + ":" + hex.EncodeToString(sum[:8]), Source: inboxPostSource,
		Kind: inboxPostKind, Account: inboxPostSource, AccountName: label, StartedAt: now, Count: 1}
	var live *InboxItem
	var before InboxItem
	var updated bool
	var published bool
	apply := func(row *InboxItem) {
		prev := seenOf(row)
		fillConnectorItem(row, thing)
		row.DoneAt, row.DoneBy, row.Read = nil, "", false
		b.noteReceived(row, prev, said)
		row.Summary, row.Body, row.TriagedBy, row.Urgent = summary, body, "rules", false
		b.noteTriaged(row)
		b.applyPolicyTier(row)
	}
	writeCtx := context.WithValue(ctx, inboxPostConversation{}, [2]string{machine, session})
	failed := d.saveInboxPrepared(writeCtx, []*InboxItem{it}, func(row *InboxItem) *InboxItem {
		// Saving is serialized before selecting the target, so concurrent posts
		// still coalesce into the latest committed row for this conversation.
		for _, current := range b.items {
			if current.Source == inboxPostSource && current.Connector != nil && current.Connector.Thread == thread &&
				(live == nil || newerItem(current, live)) {
				live = current
			}
		}
		updated = live != nil && now.Sub(live.UpdatedAt) <= inboxPostWindow
		if updated {
			before = *live
			before.Chain = slices.Clone(live.Chain)
			*row = before
			row.Chain = slices.Clone(before.Chain)
		} else {
			live = nil
		}
		apply(row)
		return row
	}, func(failed map[string]bool) {
		if failed[it.ID] {
			return // nothing private entered the shared Book; there is nothing to roll back
		}
		if live == nil {
			if b.items[it.ID] != nil {
				return
			}
			b.items[it.ID] = it
		} else if b.items[it.ID] == live && reflect.DeepEqual(*live, before) {
			*live = *it // publish the exact committed snapshot when no concurrent edit needs rebasing
		} else if b.items[it.ID] == live {
			// Rebase the committed post on the live item: notes added while IO
			// was pending keep their chain entries, and concurrent user fields
			// (for example Read or DoneAt) remain the user's newer values.
			latest := *live
			live.Chain = slices.Clone(live.Chain)
			apply(live)
			live.ArrivedOf, live.ArrivedAt = it.ArrivedOf, it.ArrivedAt
			value, previous, current := reflect.ValueOf(live).Elem(), reflect.ValueOf(before), reflect.ValueOf(latest)
			for i := range value.NumField() {
				if name := value.Type().Field(i).Name; name == "Chain" || name == "ChainSeq" || name == "heldAtLoad" || name == "pendingReceive" {
					continue // apply appended the post to the chain that already holds the concurrent notes
				}
				if !reflect.DeepEqual(current.Field(i).Interface(), previous.Field(i).Interface()) {
					value.Field(i).Set(current.Field(i))
				}
			}
		} else {
			return // a concurrent removal/replacement owns the live row now
		}
		b.touched(it.ID)
		published = true
	})
	if failed[it.ID] || !published {
		return Posted{}, ErrNotPersisted
	}
	return Posted{ID: it.ID, Updated: updated}, nil
}

// inboxPostText is a post's text as the row keeps it: body, the Markdown as written (cut past inboxPostBodyMax), and
// summary, its words without the marks on one line (cut to inboxPostSummaryMax). Text that is all marks keeps them.
func inboxPostText(text string) (body, summary string) {
	body = textfmt.Clip(strings.TrimSpace(text), inboxPostBodyMax)
	summary = textfmt.OneLine(textfmt.PlainMarkdown(body))
	if summary == "" {
		summary = textfmt.OneLine(body)
	}
	return body, textfmt.Clip(summary, inboxPostSummaryMax)
}
