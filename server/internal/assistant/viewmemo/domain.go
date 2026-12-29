// Package viewmemo caches encoded live assistant views for feed snapshots, checking each card's (version, xmin)
// against the database so cross-process writes are always re-read while unchanged cards decode nothing.
package viewmemo

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/shannon0321/jarvis/sdk/go/wire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// DefaultMaxBytes caps the encoded cards kept for feed snapshots; the least recently read conversations go first.
const DefaultMaxBytes = 4 << 20

// Store is what a conversation's live cards are read through; a store without it has none.
type Store interface {
	AssistantView(context.Context, string, string) (*managerstore.AssistantViewRow, error)
	AssistantViews(context.Context, string) ([]managerstore.AssistantViewRow, error)
}

// KeyStore is optional: a store without it reads and decodes every card of the conversation on each feed GET.
type KeyStore interface {
	AssistantViewKeys(context.Context, string) ([]managerstore.AssistantViewKey, error)
	AssistantViewsByID(context.Context, string, []string) ([]managerstore.AssistantViewKeyed, error)
}

// Dependencies configures a viewmemo Domain.
type Dependencies struct {
	Store    func() Store
	MaxBytes int
}

// Domain owns the bounded LRU cache of encoded live cards.
type Domain struct {
	store func() Store

	mu    sync.Mutex
	most  int
	bytes int
	lru   list.List // *memoConversation, most recently read first
	index map[string]*list.Element
}

type memoConversation struct {
	conversation string
	bytes        int
	cards        map[string]memoCard
}

type memoCard struct {
	version int64
	xmin    uint32
	raw     json.RawMessage
}

func (c memoCard) matches(k managerstore.AssistantViewKey) bool {
	return c.version == k.Version && c.xmin == k.Xmin
}

// New constructs a viewmemo Domain.
func New(deps Dependencies) *Domain {
	store := deps.Store
	if store == nil {
		store = func() Store { return nil }
	}
	most := deps.MaxBytes
	if most <= 0 {
		most = DefaultMaxBytes
	}
	return &Domain{store: store, most: most}
}

// StoredView decodes a stored row into a wire.AssistantView.
func StoredView(row managerstore.AssistantViewRow) (wire.AssistantView, error) {
	var v wire.View
	if err := json.Unmarshal(row.View, &v); err != nil {
		return wire.AssistantView{}, err
	}
	return wire.AssistantView{
		ID:           row.ID,
		Conversation: row.Conversation,
		Version:      row.Version,
		View:         v,
		CreatedAt:    row.CreatedAt,
		UpdatedAt:    row.UpdatedAt,
	}, nil
}

// EncodedView is the card as the feed snapshot carries it.
func EncodedView(row managerstore.AssistantViewRow) (json.RawMessage, error) {
	v, err := StoredView(row)
	if err != nil {
		return nil, err
	}
	return json.Marshal(v)
}

// SetMaxBytes updates the cache's byte ceiling (used in eviction tests).
func (d *Domain) SetMaxBytes(n int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if n <= 0 {
		n = DefaultMaxBytes
	}
	d.most = n
}

// Stats returns the cached conversation count, total bytes, and byte limit.
func (d *Domain) Stats() (conversations, bytes, maxBytes int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.index), d.bytes, d.most
}

// CachedCardCount returns how many cards are cached for conversation and whether conversation is present.
func (d *Domain) CachedCardCount(conversation string) (int, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	e, ok := d.index[conversation]
	if !ok {
		return 0, false
	}
	return len(e.Value.(*memoConversation).cards), true
}

func (d *Domain) viewStore() (Store, error) {
	st := d.store()
	if st == nil {
		return nil, errors.New("live views require a durable database")
	}
	return st, nil
}

// ConversationViews is the feed's views snapshot: every live card of the conversation by id, encoded as
// wire.AssistantView. A card that does not decode fails the request and is never cached.
func (d *Domain) ConversationViews(ctx context.Context, conversation string) (map[string]json.RawMessage, error) {
	st, err := d.viewStore()
	if err != nil {
		return map[string]json.RawMessage{}, nil
	}
	keyed, ok := st.(KeyStore)
	if !ok {
		rows, err := st.AssistantViews(ctx, conversation)
		if err != nil {
			return nil, err
		}
		out := make(map[string]json.RawMessage, len(rows))
		for _, row := range rows {
			if out[row.ID], err = EncodedView(row); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	keys, err := keyed.AssistantViewKeys(ctx, conversation)
	if err != nil {
		return nil, err
	}
	out := make(map[string]json.RawMessage, len(keys))
	missing := d.reuse(conversation, keys, out)
	var read map[string]memoCard
	if len(missing) > 0 {
		rows, err := keyed.AssistantViewsByID(ctx, conversation, missing)
		if err != nil {
			return nil, err
		}
		read = make(map[string]memoCard, len(rows))
		for _, row := range rows {
			raw, err := EncodedView(row.AssistantViewRow)
			if err != nil {
				return nil, err
			}
			out[row.ID] = raw
			read[row.ID] = memoCard{version: row.Version, xmin: row.Xmin, raw: raw}
		}
	}
	d.keep(conversation, keys, read)
	return out, nil
}

func (d *Domain) reuse(conversation string, keys []managerstore.AssistantViewKey, out map[string]json.RawMessage) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var cards map[string]memoCard
	if e := d.index[conversation]; e != nil {
		cards = e.Value.(*memoConversation).cards
	}
	var missing []string
	for _, k := range keys {
		if c, ok := cards[k.ID]; ok && c.matches(k) {
			out[k.ID] = c.raw
			continue
		}
		missing = append(missing, k.ID)
	}
	return missing
}

func (d *Domain) keep(conversation string, keys []managerstore.AssistantViewKey, read map[string]memoCard) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.index == nil {
		d.index = map[string]*list.Element{}
	}
	e := d.index[conversation]
	var old map[string]memoCard
	if e != nil {
		d.lru.MoveToFront(e)
		old = e.Value.(*memoConversation).cards
		if len(read) == 0 && len(old) == len(keys) && allMatch(old, keys) {
			return
		}
	}
	cards := make(map[string]memoCard, len(keys))
	size := 0
	for _, k := range keys {
		c, ok := read[k.ID]
		if !ok {
			// Not read this time: keep it only if it still is what the database listed.
			if c, ok = old[k.ID]; !ok || !c.matches(k) {
				continue
			}
		}
		cards[k.ID] = c
		size += len(k.ID) + len(c.raw)
	}
	most := d.most
	if most <= 0 {
		most = DefaultMaxBytes
	}
	if e != nil {
		d.drop(e)
	}
	if len(cards) == 0 || size > most {
		return
	}
	d.index[conversation] = d.lru.PushFront(&memoConversation{conversation: conversation, bytes: size, cards: cards})
	d.bytes += size
	for d.bytes > most {
		d.drop(d.lru.Back())
	}
}

func (d *Domain) drop(e *list.Element) {
	c := d.lru.Remove(e).(*memoConversation)
	delete(d.index, c.conversation)
	d.bytes -= c.bytes
}

func allMatch(cards map[string]memoCard, keys []managerstore.AssistantViewKey) bool {
	for _, k := range keys {
		if c, ok := cards[k.ID]; !ok || !c.matches(k) {
			return false
		}
	}
	return true
}
