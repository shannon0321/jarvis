package inbox

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// inboxTriageRev stamps the tiering revision on each item when rules assign its tier.
const inboxTriageRev = 1

// triageInbox sorts open items whose content changed since they were last looked at using pure deterministic rules
// (ruleTier, user policies, and merged-row lifting), with zero automatic model calls.
func (d *Domain) triageInbox(ctx context.Context) {
	b := &d.inboxBook
	if !b.triaging.TryLock() {
		return
	}
	defer b.triaging.Unlock()
	now := d.deps.Clock.Now()
	b.mu.Lock()
	var writes []*inboxWrite
	for _, it := range b.items {
		if !it.open() || it.tiered() {
			continue
		}
		w := beginWrite(it)
		it.Tier, it.Reason = cmp.Or(b.ruleTier(it), TierFYI), b.byRules()
		b.applyPolicyTier(it)
		b.liftMerged(it)
		it.TriageRev, it.RuleOf = inboxTriageRev, ""
		it.TriagedAt = it.Last
		b.noteTriaged(it)
		if it.Read && it.Tier != TierAction && it.open() {
			b.file(it, now, "read")
		}
		b.settle(w)
		writes = append(writes, w)
	}
	b.mu.Unlock()
	if len(writes) > 0 {
		d.saveWrites(ctx, writes, "its triage")
	}
	d.RouteTasks(ctx)
}

// ruleTier takes source and item facts from the book, under its lock.
func (b *inboxBook) ruleTier(it *InboxItem) string {
	facts := TriageFacts{Kind: it.Kind}
	if it.Connector != nil {
		facts.Connector = true
		facts.RuleTier = it.Connector.RuleTier
		if facts.RuleTier == "" {
			facts.Extension = b.fromExtension(it.Source) || !b.builtinSource(it.Source)
		}
	} else {
		facts.BroadcastOnly = it.Lark != nil && it.Lark.AtAll && !it.Lark.AtMe
		facts.DirectMail = it.Mail != nil && it.Mail.Direct
		if it.Moment != nil {
			facts.Notice = it.Moment.Notice
		}
	}
	return RuleTier(facts)
}

func (b *inboxBook) promptItemIn(it *InboxItem, language string) prompts.InboxItem {
	p := prompts.InboxItem{Language: language, Kind: it.Kind, MailDirect: it.Mail != nil && it.Mail.Direct, Context: it.Context}
	if it.Connector != nil {
		p.Source = it.Source
		p.Described = b.kindWords(it.Source, it.Kind)
	}
	return p
}

// inboxReply serializes the replies to one inbox item and remembers the last one that went out.
type inboxReply struct {
	mu       sync.Mutex
	clientID string
	// keptOpen: the last reply went out but the item stayed open, for what came into it while the reply was out.
	keptOpen bool
	// unsaved: the last reply filed the item but its row could not be written; a repeat of it writes it again.
	unsaved bool
}

// repeated reports whether a reply with key went out last and still stands, so this one is a repeat (pressed on
// phone and watch, a timed-out request retried): the item filed as replied, or kept open by that reply. Without the
// second, a retry after new messages came in would go out again (#1828). Under b.mu, with r.mu held.
func (r *inboxReply) repeated(live *InboxItem, key string) bool {
	return r.clientID == key && (live.DoneBy == "replied" || r.keptOpen && live.open())
}

// inboxReplyReq is one reply: the item as it is in the inbox (live, under b.mu) and a copy taken for the reply, the
// text, the documents' status moves, and the item's replies (held for the whole reply).
type inboxReplyReq struct {
	id   string
	live *InboxItem
	item InboxItem
	text string
	// clientID: the app's id for the send (POST …/reply client_id); empty for one derived from the item and the text.
	clientID string
	changes  []DocChange
	once     *inboxReply
	// sendID names the send for the hub, which sends it once however often it is asked (InboxSent): a retry after
	// the answer was lost (the link dropping, the manager restarting) does not go out twice (replySendID).
	sendID string
}

// replySendID names one reply: the app's id for the send when it gave one, else the item, the text and the status
// moves (the same reply asked again is the same send). Not the message it answers: a retry after new messages came
// into the item (it stayed open, Reply) would go out again (#1828), as the derived Feishu clientId is.
func replySendID(id, text, clientID string, changes []DocChange) string {
	if validClientID(clientID) {
		return ClientID("send\n" + id + "\n" + strings.ToLower(clientID))
	}
	moves, _ := json.Marshal(changes)
	return ClientID("send\n" + id + "\n" + text + "\n" + string(moves))
}

// ReplyInDoubt: the reply may have gone out though no answer said so: the link to the hub dropped while it was out,
// the time ran out, or the hub says a send under its id was cut off before (assistantwire.CodeAssistantInDoubt).
func ReplyInDoubt(err error) bool {
	var re *rpc.Error
	return errors.Is(err, rpc.ErrDropped) || errors.Is(err, context.DeadlineExceeded) ||
		errors.As(err, &re) && re.Code == assistantwire.CodeAssistantInDoubt
}

// Reply sends text as the user's reply to the item's source — in the Feishu chat, a document's comments, a
// Moments (company feed) post (the plugin that took Feishu over), a reply to the newest mail of the thread, a GitHub
// comment… (the hub sends it) — and files the item as done, unless something new came into it while the reply was
// out. clientID is the app's own id for the send (client_id): a retry of the same request is sent once; empty, one is
// derived from the item and the text. fromCard: it is "Send" on a message card (sendFromCard), which does not reply to an
// item filed since (errInboxItemDone). Checked with the copy for the reply, so an item filed after sendFromCard
// looked is not answered and keeps its mark (#4871).
func (d *Domain) Reply(ctx context.Context, id, text, clientID string, changes ...DocChange) (InboxItem, error) {
	b := &d.inboxBook
	b.mu.Lock()
	it, ok := b.items[id]
	var c InboxItem
	if ok {
		c = *it
		if it.Lark != nil { // collection rewrites these fields while the reply is out
			l := *it.Lark
			c.Lark = &l
		}
		if it.Mail != nil {
			m := *it.Mail
			m.UIDs = append([]uint32(nil), it.Mail.UIDs...)
			c.Mail = &m
		}
		if it.Doc != nil {
			d := *it.Doc
			c.Doc = &d
		}
		if it.Moment != nil {
			m := *it.Moment
			c.Moment = &m
		}
		if it.Connector != nil {
			k := *it.Connector
			c.Connector = &k
		}
	}
	b.mu.Unlock()
	if !ok {
		return InboxItem{}, ErrNoItem
	}
	// Phone and watch can both press send, and a timed-out request gets retried: one reply of an item at a time,
	// held until the item is filed (the check for "already sent" relies on it).
	r, _ := b.replies.LoadOrStore(id, &inboxReply{})
	once := r.(*inboxReply)
	once.mu.Lock()
	defer once.mu.Unlock()
	req := inboxReplyReq{id: id, live: it, item: c, text: text, clientID: clientID, changes: changes, once: once,
		sendID: replySendID(id, text, clientID, changes)}
	var already bool
	var err error
	switch {
	case c.Connector == nil && migratedThread(&c) != "": // a plugin took Feishu over (migrate.go)
		already, err = d.replyMigrated(ctx, req)
	case len(changes) > 0:
		return InboxItem{}, i18n.ErrEnglish("inbox-errors.document_only")
	case c.Connector != nil:
		already, err = d.replyConnectorItem(ctx, req)
	default:
		return InboxItem{}, ErrCannotReply
	}
	if err != nil {
		return InboxItem{}, err
	}
	now := d.deps.Clock.Now()
	if already {
		if once.unsaved { // the reply's item was not written: a repeat writes it (#4627)
			d.saveReplied(ctx, it, once)
		}
		b.mu.Lock()
		out := it.listed()
		b.mu.Unlock()
		return out, nil
	}
	b.mu.Lock()
	// The reply answers what the item held when it was sent. A move that came in meanwhile (collection runs while the
	// reply is out) is not answered: the item stays open with it, so it is not filed unseen (#1828). An item filed
	// meanwhile (read elsewhere) is filed as replied.
	kept := it.open() && it.Last != c.Last
	once.keptOpen = kept
	b.noteSent(it, now)
	it.SentOf = c.Last
	if !kept {
		it.done(now, "replied")
	}
	out := it.listed()
	b.mu.Unlock()
	if !kept {
		d.saveReplied(ctx, it, once)
	}
	return out, nil
}

// saveReplied writes the item after filing a reply. The reply went out, so a failed write keeps the item's
// resulting state in memory (rolling it back would let a repeat send the reply again) and is remembered on the item's
// replies: a repeat writes it then, instead of the item returning to its pre-reply state after a restart. With once.mu held.
func (d *Domain) saveReplied(ctx context.Context, it *InboxItem, once *inboxReply) {
	failed := d.saveInbox(ctx, []*InboxItem{it})
	once.unsaved = failed[it.ID]
	if once.unsaved {
		d.deps.Logf("inbox: %s was replied to but its resulting state could not be saved", it.ID)
	}
}

func (d *Domain) draftItem(id, language string) (prompts.InboxItem, bool) {
	b := &d.inboxBook
	b.mu.Lock()
	defer b.mu.Unlock()
	it, ok := b.items[id]
	if !ok {
		return prompts.InboxItem{}, false
	}
	return b.promptItemIn(it, language), true
}
