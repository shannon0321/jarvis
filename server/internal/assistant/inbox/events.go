package inbox

import (
	"slices"
	"strconv"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// Item statuses (InboxItem.Status, listed for open items only).
const (
	StatusAction = "action" // "Needs you"
	StatusFYI    = "fyi"    // "FYI"
	StatusNoise  = "noise"  // "Folded"
)

// Chain entry kinds (InboxChainEntry.Kind).
const (
	ChainReceived    = "received"
	ChainMerged      = "merged" // rows merged by hand, or split again (merge.go)
	ChainTriaged     = "triaged"
	ChainHandling    = "handling"
	ChainSent        = "sent"
	ChainAgent       = "agent"
	ChainSelfReplied = "self_replied"
	ChainConcluded   = "concluded" // stored Inbox activity
	ChainDone        = "done"
	ChainReopened    = "reopened"
)

// Where a chain entry's step happened (InboxChainEntry.Via): a source's id (the item's Source, or another source's),
// or one of these. Absent on entries from before: the apps go by the kind.
const (
	ViaAssistant = "assistant" // the manager
	ViaUser      = "user"      // the user, in Persona
)

// DoneByMuted is a done chain entry's By value for filing by a mute. It is not a done_by value: muted items keep done_by "read".
const DoneByMuted = "muted"

const (
	chainMax         = ChainLimit
	chainMessagesMax = ChainMessageLimit
	chainMessageText = ChainMessageText
)

// Link types of a chain entry.
const (
	LinkSource  = "source"
	LinkSession = "session"
	LinkItem    = "item"
	LinkTodo    = "todo" // a to-do the row was turned into (task_links.go, #6480)
)

// InboxChainEntry is one key call on an event.
type InboxChainEntry struct {
	ID string    `json:"id"`
	At time.Time `json:"at"`
	// TurnAt is the node's session activity time (the transcript's last activity), written only on agent_stopped.
	// At stays hub-side and nondecreasing for display; the once-per-stop check compares only TurnAt with the node's time.
	TurnAt   *time.Time          `json:"turn_at,omitempty"`
	Kind     string              `json:"kind"`
	Text     string              `json:"text"`
	Edited   bool                `json:"edited,omitempty"`
	Detail   string              `json:"detail,omitempty"`
	Count    int                 `json:"count,omitempty"`
	Sender   string              `json:"sender,omitempty"`
	Messages []InboxChainMessage `json:"messages,omitempty"`
	Link     *InboxChainLink     `json:"link,omitempty"`
	Via      string              `json:"via,omitempty"`
	// By is how a done entry filed the item, as a value rather than words: a done_by, or "muted" (filed by a mute,
	// whose done_by is read). The state key tells done_muted from done_read by it.
	By string `json:"by,omitempty"`
}

// InboxChainMessage is one message of a received batch.
type InboxChainMessage struct {
	Sender string     `json:"sender,omitempty"`
	Text   string     `json:"text"`
	At     *time.Time `json:"at,omitempty"`
}

// InboxChainLink is where tapping an entry goes.
type InboxChainLink struct {
	Type      string `json:"type"`
	Position  string `json:"position,omitempty"`
	UID       uint32 `json:"uid,omitempty"`
	URL       string `json:"url,omitempty"`
	MachineID string `json:"machine_id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	ID        string `json:"id,omitempty"`
}

// InboxRelated is another item related to this one across atoms (another chat, another source): listed so the apps
// jump to it; each goes its own way.
type InboxRelated struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Source string `json:"source"`
}

// chainAdd appends an entry stamped with the next id, keeping the newest chainMax. An item from before chains (none
// yet, but messages and a tier) gets its two synthesized entries first, so they don't vanish. The item changed, so
// GET /api/v1/inbox encodes it again (items.go): many changes put an entry here and make a call before they
// save, or never save (a reply kept open). Under b.mu.
func (b *inboxBook) chainAdd(it *InboxItem, e InboxChainEntry) {
	if len(it.Chain) == 0 && e.Kind != ChainReceived {
		it.Chain = synthesizedChain(b.userLang(), it)
		it.ChainSeq = len(it.Chain)
	}
	if e.At.IsZero() {
		e.At = time.Now().UTC()
	}
	it.ChainSeq++
	e.ID = "c" + strconv.Itoa(it.ChainSeq)
	it.Chain = append(it.Chain, e)
	if n := len(it.Chain); n > chainMax {
		it.Chain = slices.Clone(it.Chain[n-chainMax:])
	}
}

// synthesizedChain is what an item from before chains shows: received and triaged, from its fields.
func synthesizedChain(l i18n.Lang, it *InboxItem) []InboxChainEntry {
	if it.Count == 0 && it.Last == "" {
		return nil
	}
	recv := InboxChainEntry{ID: "c1", At: it.StartedAt.UTC(), Kind: ChainReceived, Count: max(it.Count, 1), Sender: it.Sender,
		Link: firstLink(it), Via: it.Source}
	recv.Text = receivedText(l, it, recv.Count, recv.Sender)
	out := []InboxChainEntry{recv}
	if it.Tier != "" {
		at := it.UpdatedAt.UTC()
		if at.Before(recv.At) {
			at = recv.At
		}
		t := triagedEntry(l, it)
		t.ID, t.At = "c2", at
		out = append(out, t)
	}
	return out
}

// listedChain is the chain as listed: an item from before chains gets its synthesized entries (loadInbox gives
// them in the user's language; one made since always has a received entry). A conclusion has no link (it expands
// inline): one stored with the conversation's link before is listed without it.
func listedChain(it *InboxItem) []InboxChainEntry {
	if len(it.Chain) == 0 {
		return synthesizedChain(i18n.Default, it)
	}
	out := slices.Clone(it.Chain)
	for i := range out {
		out[i].TurnAt = nil // node-side dedup bookkeeping, never sent to the apps
		if out[i].Kind == ChainConcluded {
			out[i].Link = nil
		}
	}
	return out
}

func triagedEntry(l i18n.Lang, it *InboxItem) InboxChainEntry {
	text, detail := TriagedText(l, it.Tier, it.Reason, it.Urgent)
	return InboxChainEntry{Kind: ChainTriaged, Text: text, Detail: detail, Via: ViaAssistant}
}

// noteTriaged records that the item was sorted at its current content. A re-triage that lands on the same tier (and
// urgency) adds nothing: the chain holds key calls, not every pass. Under b.mu.
func (b *inboxBook) noteTriaged(it *InboxItem) {
	entry := triagedEntry(b.userLang(), it)
	for i := len(it.Chain) - 1; i >= 0; i-- {
		e := it.Chain[i]
		if e.Kind == ChainTriaged {
			if e.Text == entry.Text {
				return
			}
			break
		}
	}
	b.chainAdd(it, entry)
}

func receivedText(l i18n.Lang, it *InboxItem, count int, sender string) string {
	return ReceivedText(l, it.Mail != nil, count, sender)
}

// firstLink is where the item's first message is in its source.
func firstLink(it *InboxItem) *InboxChainLink {
	switch {
	case it.Lark != nil && it.Lark.StartPosition != "":
		return &InboxChainLink{Type: LinkSource, Position: it.Lark.StartPosition}
	case it.Mail != nil && len(it.Mail.UIDs) > 0:
		return &InboxChainLink{Type: LinkSource, UID: it.Mail.UIDs[0]}
	}
	return sourceLink(it)
}

// sourceLink is the item's own source page, at its URL when it has one.
func sourceLink(it *InboxItem) *InboxChainLink {
	l := &InboxChainLink{Type: LinkSource}
	switch {
	case it.Connector != nil && it.Connector.URL != "":
		l.URL = it.Connector.URL
	case it.Doc != nil && it.Doc.URL != "":
		l.URL = it.Doc.URL
	}
	return l
}

// inboxSeen is what an item held before a collection moved it: received entries say what came in since.
type inboxSeen struct {
	last  string
	count int
	uids  []uint32
}

func seenOf(it *InboxItem) inboxSeen {
	s := inboxSeen{last: it.Last, count: it.Count}
	if it.Mail != nil {
		s.uids = slices.Clone(it.Mail.UIDs)
	}
	return s
}

// noteReceived records the batch that just came into the item (its Last moved from prev's). A batch immediately after
// another received batch merges into that entry: its count and messages join the earlier ones, its time becomes the
// entry's, and the entry keeps the first batch's id and link. messages, when the caller has them (mail), are the
// batch's; else they are read from the item. Under b.mu.
func (b *inboxBook) noteReceived(it *InboxItem, prev inboxSeen, messages []InboxChainMessage) {
	source := ReceiptSource{Last: it.Last, Sender: it.Sender, UpdatedAt: it.UpdatedAt, Count: it.Count,
		Context: it.Context, Preview: it.Preview, Feishu: it.Lark != nil, Mail: it.Mail != nil}
	if it.Lark != nil {
		source.StartPosition = it.Lark.StartPosition
	}
	if it.Mail != nil {
		source.UIDs = it.Mail.UIDs
	}
	prevState := ReceiptHistory{Last: prev.last, Count: prev.count, UIDs: prev.uids, HasChain: len(it.Chain) > 0}
	if prevState.HasChain {
		prevState.ChainAt = it.Chain[len(it.Chain)-1].At
	}
	lang := b.userLang()
	batch, ok := ReceiveBatch(lang, time.Now(), source, prevState, messages == nil)
	if !ok {
		return
	}
	for _, msg := range batch.Messages {
		messages = append(messages, InboxChainMessage{Sender: msg.Sender, Text: msg.Text})
	}
	if len(messages) == 0 {
		if msg, ok := PreviewMessage(source, batch.Count); ok {
			messages = []InboxChainMessage{{Sender: msg.Sender, Text: msg.Text}}
		}
	}
	messages = messages[max(0, len(messages)-chainMessagesMax):]
	if prevState.HasChain {
		last := &it.Chain[len(it.Chain)-1]
		if last.Kind == ChainReceived {
			merged := MergeReception(lang, source.Mail, Reception{Count: last.Count, Sender: last.Sender}, batch)
			last.Count, last.Sender, last.At, last.Text, last.Via = merged.Count, merged.Sender, merged.At, merged.Text, it.Source
			messages := append(slices.Clone(last.Messages), messages...)
			last.Messages = messages[max(0, len(messages)-chainMessagesMax):]
			return
		}
	}
	link := sourceLink(it)
	if source.Feishu || source.Mail {
		link = &InboxChainLink{Type: LinkSource, Position: batch.Position, UID: batch.UID}
	}
	b.chainAdd(it, InboxChainEntry{Kind: ChainReceived, Count: batch.Count, Sender: batch.Sender, At: batch.At,
		Via: it.Source, Text: batch.Text, Link: link, Messages: messages})
}

// file files an item (done_by by) and records it on the chain. Under b.mu.
func (b *inboxBook) file(it *InboxItem, at time.Time, by string) {
	it.done(at, by)
	key := ""
	switch by {
	case "user":
		key = "done_user"
	case "dismissed":
		key = "done_dismissed"
	case "read":
		key = "done_read"
	case doneByManager:
		key = "done_manager"
	}
	if key != "" {
		b.chainAdd(it, InboxChainEntry{Kind: ChainDone, At: at.UTC(), Text: i18n.T(b.userLang(), "assistant-inbox_chain."+key), By: by})
	}
}

// doneByManager is done_by for an item the manager concluded needs nothing.
const doneByManager = "manager"

// noteSelfReplied records that the user answered in the source itself, not through Persona. Under b.mu.
func (b *inboxBook) noteSelfReplied(it *InboxItem, at time.Time) {
	b.chainAdd(it, InboxChainEntry{Kind: ChainSelfReplied, At: at.UTC(),
		Text: i18n.T(b.userLang(), "assistant-inbox_chain.self_replied", i18n.Args{"source": b.sourceName(it.Source)}), Link: &InboxChainLink{Type: LinkSource}})
}

// noteSent records a message Persona sent for the item. Under b.mu.
func (b *inboxBook) noteSent(it *InboxItem, at time.Time) {
	key := "sent_reply"
	switch {
	case it.Lark != nil:
		key = "sent_lark"
	case it.Mail != nil:
		key = "sent_mail"
	case it.Doc != nil, it.Moment != nil, it.Connector != nil:
		key = "sent_comment"
	}
	b.chainAdd(it, InboxChainEntry{Kind: ChainSent, At: at.UTC(), Text: i18n.T(b.userLang(), "assistant-inbox_chain."+key), Link: sentLink(it)})
}

// sentLink is where a sent message is: Feishu's at the end of the chat (where a reply lands), else the source.
func sentLink(it *InboxItem) *InboxChainLink {
	if it.Mail != nil && len(it.Mail.UIDs) > 0 {
		return &InboxChainLink{Type: LinkSource, UID: it.Mail.UIDs[len(it.Mail.UIDs)-1]}
	}
	if it.Lark != nil && it.Last != "" {
		return &InboxChainLink{Type: LinkSource, Position: it.Last}
	}
	return sourceLink(it)
}

// atomOf is the item's atom: the source's stable key of the thing (a chat, a mail thread, a PR), with its source.
func atomOf(it *InboxItem) string {
	switch {
	case it.Group != nil:
		return it.Group.Connector + "\x00" + it.Group.Thread
	case it.Connector != nil:
		return it.Source + "\x00" + it.Connector.Thread
	case it.Mail != nil:
		return "mail\x00" + assistantwire.MailFolderKey(it.Mail.AccountID, it.Mail.Mailbox) + "\x00" + it.Mail.Thread
	}
	return it.Source + "\x00" + migratedThread(it)
}

// relate records that a and c are related across atoms (each lists the other); same-atom pairs are not. Under b.mu.
func relate(a, c *InboxItem) bool {
	if a == nil || c == nil || a == c || atomOf(a) == atomOf(c) {
		return false
	}
	add := func(x, y *InboxItem) bool {
		for _, r := range x.Related {
			if r.ID == y.ID {
				return false
			}
		}
		if len(x.Related) >= 10 {
			return false
		}
		x.Related = append(x.Related, InboxRelated{ID: y.ID, Title: y.Title, Source: y.Source})
		return true
	}
	one, two := add(a, c), add(c, a)
	return one || two
}

// ownSend reports whether Persona already sent the reply at this source position.
func ownSend(it *InboxItem, last string) bool {
	return it.SentOf != "" && it.SentOf == it.Last && (last == "" || last == it.Last)
}

// status selects the open Inbox section from the item's tier.
func (it *InboxItem) status() string {
	if !it.open() {
		return ""
	}
	if it.Tier == TierNoise {
		return StatusNoise
	}
	if it.Tier == TierFYI {
		return StatusFYI
	}
	return StatusAction
}
