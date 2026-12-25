package inbox

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	inboxfeishu "github.com/shannon0321/jarvis/server/internal/assistant/inbox/feishu"
	"github.com/shannon0321/jarvis/server/internal/connector"
)

// FeishuConnectorID is the connector a migrated item's reply goes through: the plugin's that took Feishu over
// (the hub answers that it cannot be replied to while none did).
const FeishuConnectorID = "lark"

// migratedThread is the thread of a Feishu item by its block: "chat:<feed>" ("chat:<account>:<feed>" for an account
// other than the primary one), "doc:<notice>", "moment:<post>"; "" for anything else.
func migratedThread(it *InboxItem) string {
	var buf [64]byte
	return string(appendMigratedThread(buf[:0], it))
}

func appendMigratedThread(b []byte, it *InboxItem) []byte {
	switch {
	case it.Lark != nil:
		return inboxfeishu.AppendChatThread(b, it.Lark.FeedID, it.Lark.AccountID)
	case it.Doc != nil:
		return inboxfeishu.AppendDocThread(b, it.Doc.NoticeID)
	case it.Moment != nil:
		return inboxfeishu.AppendMomentThread(b, it.Moment.PostID)
	}
	return b
}

// migratedKey is "<source>\x00<migratedThread>", what applyMigrated finds an item's thread by, built as one string: a
// collection keys every stored item
func migratedKey(it *InboxItem) string {
	var buf [96]byte
	return string(appendMigratedKey(buf[:0], it))
}

func appendMigratedKey(b []byte, it *InboxItem) []byte {
	return appendMigratedThread(append(append(b, it.Source...), 0), it)
}

// inMigratedThread says whether an item's migratedKey is key, without making the string: openFor asks it of each item
// filed under a thread it looks up.
func inMigratedThread(it *InboxItem, key string) bool {
	var buf [96]byte
	return it.Connector == nil && string(appendMigratedKey(buf[:0], it)) == key
}

// applyMigrated binds the Feishu migration to the current collection write round. Under b.mu.
func (b *inboxBook) applyMigrated(id string, things []connector.InboxThing, now time.Time) []*InboxItem {
	index := b.threads(func(it *InboxItem) (string, bool) {
		if it.Connector != nil {
			return "", false
		}
		return migratedKey(it), true
	})
	index.in = inMigratedThread
	round := &migratedInboxRound{book: b, index: index}
	inboxfeishu.ApplyMigrated(round, id, things, now, inboxWindow)
	return round.changed
}

type migratedInboxRound struct {
	book    *inboxBook
	index   *threadIndex
	changed []*InboxItem
}

func (r *migratedInboxRound) Thread(key string) (inboxfeishu.MigratedItem, *inboxfeishu.FinishedThread) {
	open, done := r.index.openFor(key)
	if open != nil {
		return migratedInboxItem{round: r, item: open, key: key}, nil
	}
	if done != nil {
		return nil, &inboxfeishu.FinishedThread{Last: done.Last, UpdatedAt: done.UpdatedAt}
	}
	return nil, nil
}

func (r *migratedInboxRound) HasItem(id string) bool { return r.book.has(id) }

func (r *migratedInboxRound) AddItem(connectorID, source, id string, t connector.InboxThing, started time.Time) {
	it := &InboxItem{ID: id, Source: source, Account: t.Extra.Account, AccountName: t.Extra.AccountName, StartedAt: started}
	fillMigrated(it, t)
	r.book.noteReceived(it, inboxSeen{}, nil)
	if t.Tier != "" {
		r.book.noteTriaged(it)
	}
	r.book.add(connectorID, it)
	r.book.roundNew(it)
	r.index.note(it)
	r.changed = append(r.changed, it)
}

type migratedInboxItem struct {
	round *migratedInboxRound
	item  *InboxItem
	key   string
}

func (m migratedInboxItem) Current() inboxfeishu.MigratedVersion {
	it := m.item
	return inboxfeishu.MigratedVersion{Last: it.Last, Tier: it.Tier, Reason: it.Reason, Read: it.Read}
}

func (m migratedInboxItem) Settle(t connector.InboxThing, now time.Time) {
	if m.round.book.settleThing(m.item, t, now) {
		m.round.changed = append(m.round.changed, m.item)
	}
}

func (m migratedInboxItem) Update(t connector.InboxThing, changes inboxfeishu.MigratedChanges, now time.Time) {
	b, it := m.round.book, m.item
	wrote := false
	switch {
	case changes.NewMove:
		prev := seenOf(it)
		b.roundWrite(it)
		fillMigrated(it, t)
		b.noteReceived(it, prev, nil)
		if t.Tier != "" {
			b.noteTriaged(it)
		}
		it.Read = false
		wrote = true
	case blocksDiffer(it, t.Extra):
		// Position and document-row changes update the source block at the same move.
		b.roundWrite(it)
		setBlocks(it, t.Extra)
		if where := whereOf(t.Tags); where != "" {
			it.Where = where
		}
		wrote = true
	}
	if wrote {
		m.round.changed = append(m.round.changed, it)
	}
	if changes.Retier {
		if !wrote {
			b.roundWrite(it)
		}
		setRuleTier(it, t)
		b.noteTriaged(it)
	}
	// The lookup already indexed this item. Refile only if an update
	// changed the source thread, such as a corrected account or feed ID.
	if !inMigratedThread(it, m.key) {
		m.round.index.note(it)
	}
	if changes.Read {
		b.roundWrite(it)
		it.Read, it.Count = true, t.Extra.Count
		if changes.FileRead {
			b.file(it, now, "read")
		}
	}
	if (changes.Retier || changes.Read) && !containsItem(m.round.changed, it) {
		m.round.changed = append(m.round.changed, it)
	}
}

// fillMigrated sets an item from a thing with Extra; an open chat item keeps where it started. A thing whose
// connector's rules decided its tier gets it here, as a generic connector item does (fillConnectorItem): the item is
// tiered without the model, and a rule the connector sends again as the tier changes re-tiers it (applyMigrated).
func fillMigrated(it *InboxItem, t connector.InboxThing) {
	it.Kind, it.Title, it.Sender, it.Preview, it.Context = t.Kind, t.Title, t.Sender, t.Preview, t.Context
	it.UpdatedAt, it.Last, it.Rules = t.At, t.Last, t.Rules
	it.Avatar, it.Count = t.Extra.Avatar, max(t.Extra.Count, 1)
	setBlocks(it, t.Extra)
	if where := whereOf(t.Tags); where != "" {
		it.Where = where
	}
	if t.Tier != "" {
		setRuleTier(it, t)
	}
}

// whereOf is the chat tag's display name, or else the repository tag's name or value, trimmed.
func whereOf(tags []connector.Tag) string {
	for _, tag := range tags {
		if tag.Key == connector.TagChat {
			if name := strings.TrimSpace(tag.Name); name != "" {
				return name
			}
		}
	}
	for _, tag := range tags {
		if tag.Key == connector.TagRepo {
			if name := strings.TrimSpace(tag.Name); name != "" {
				return name
			}
			if value := strings.TrimSpace(tag.Value); value != "" {
				return value
			}
		}
	}
	return ""
}

func setBlocks(it *InboxItem, x *connector.ThingExtra) {
	it.Lark, it.Doc, it.Moment = thingBlocks(it, x)
}

// thingBlocks are the blocks a thing's extra carries, as setBlocks sets them on it: a chat's block keeps the item's
// start position.
func thingBlocks(it *InboxItem, x *connector.ThingExtra) (lark *InboxLark, doc *InboxDoc, moment *InboxMoment) {
	start := ""
	if it.Lark != nil {
		start = it.Lark.StartPosition
	}
	if len(x.Lark) > 0 && json.Unmarshal(x.Lark, &lark) == nil && lark != nil && start != "" {
		lark.StartPosition = start
	}
	if len(x.Doc) > 0 {
		_ = json.Unmarshal(x.Doc, &doc)
	}
	if len(x.Moment) > 0 {
		_ = json.Unmarshal(x.Moment, &moment)
	}
	return lark, doc, moment
}

// blocksDiffer: the thing's block says something else than the item's (a chat's start position aside: the item keeps
// its own), as their JSON tells. A collection asks it of every open item its things name, which mostly say the same
// again: blocks with the same values (sameBlocks) encode alike, so only the others are encoded to compare.
func blocksDiffer(it *InboxItem, x *connector.ThingExtra) bool {
	lark, doc, moment := thingBlocks(it, x)
	if sameLark(it.Lark, lark) && sameDoc(it.Doc, doc) && sameMoment(it.Moment, moment) {
		return false
	}
	enc := func(lark *InboxLark, doc *InboxDoc, moment *InboxMoment) []byte {
		b, _ := json.Marshal([]any{lark, doc, moment})
		return b
	}
	return !bytes.Equal(enc(it.Lark, it.Doc, it.Moment), enc(lark, doc, moment))
}

// sameLark, sameDoc and sameMoment say two blocks hold the same values, so their JSON is the same. They can say
// false of two whose JSON is the same all the same (a nil list and an empty one, a time on two zones' clocks, invalid
// UTF-8): blocksDiffer then compares the JSON. A field added to a block's types is compared here too
// (TestBlocksDifferAsJSON finds one left out).
func sameLark(a, b *InboxLark) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func sameDoc(a, b *InboxDoc) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.URL == b.URL && a.Link == b.Link && a.Type == b.Type && a.Notice == b.Notice && a.NoticeID == b.NoticeID && a.Quote == b.Quote &&
		a.Error == b.Error && sameTime(a.ReadAt, b.ReadAt) && (a.Reply == nil) == (b.Reply == nil) &&
		(a.Reply == nil || *a.Reply == *b.Reply) && sameList(a.Rows, b.Rows, sameRow)
}

func sameRow(a, b *DocRow) bool {
	return a.Ref == b.Ref && a.Table == b.Table && a.Title == b.Title && sameValues(a.Fields, b.Fields) &&
		sameList(a.Status, b.Status, func(a, b *DocStatus) bool {
			return a.Field == b.Field && a.Name == b.Name && a.Value == b.Value && sameValues(a.Options, b.Options)
		})
}

func sameMoment(a, b *InboxMoment) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.PostID == b.PostID && a.Notice == b.Notice && a.ReplyTo == b.ReplyTo && a.MyPost == b.MyPost &&
		a.PostText == b.PostText && a.Anonymous == b.Anonymous && sameValues(a.Notices, b.Notices) &&
		sameTime(a.ReadAt, b.ReadAt)
}

// sameTime: the same instant on the same zone offset, which JSON writes alike.
func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	_, ao := a.Zone()
	_, bo := b.Zone()
	return a.Equal(*b) && ao == bo
}

// sameValues and sameList: lists of the same elements, both nil or neither.
func sameValues[T comparable](a, b []T) bool {
	return (a == nil) == (b == nil) && slices.Equal(a, b)
}

func sameList[T any](a, b []T, same func(a, b *T) bool) bool {
	if len(a) != len(b) || (a == nil) != (b == nil) {
		return false
	}
	for i := range a {
		if !same(&a[i], &b[i]) {
			return false
		}
	}
	return true
}

// replyMigrated sends the reply (and a document's status moves) of a Feishu item through the plugin. The client id
// is the one the hub would have used itself, so a retry across the move is still dropped by the Lark gateway.
func (d *Domain) replyMigrated(ctx context.Context, r inboxReplyReq) (bool, error) {
	it := r.item
	b := &d.inboxBook
	clientID := ""
	if it.Lark != nil {
		clientID = r.clientID
		if !validClientID(clientID) {
			clientID = ClientID(r.id + "\n" + r.text)
		}
		b.mu.Lock()
		sent := r.once.repeated(r.live, clientID)
		b.mu.Unlock()
		if sent {
			return true, nil
		}
	}
	var changes []connector.StatusChange
	for _, ch := range r.changes {
		changes = append(changes, connector.StatusChange{Ref: ch.Ref, Field: ch.Field, Value: ch.Value})
	}
	reply, err := inboxfeishu.MigratedReply(migratedThread(&it), it.ID, it.Last, r.text, clientID, it.Doc != nil, changes)
	if err != nil {
		return false, err
	}
	if err := d.deps.Sources.ReplyToSource(ctx, FeishuConnectorID, reply, r.sendID); err != nil {
		return false, err
	}
	if clientID != "" {
		r.once.clientID = clientID
	}
	return false, nil
}

func validClientID(id string) bool { return inboxfeishu.ValidClientID(id) }
