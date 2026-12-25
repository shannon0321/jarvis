package inbox

import (
	"cmp"
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox/feishu"
	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// How an item was settled: the group answer's "settled", the settle model's "state".
const (
	SettledReplied = "replied" // the owner answered in the source
	SettledOver    = "over"    // the other side closed it, or someone else answered
)

// settleItem files an open item handled elsewhere: how is SettledReplied (done_by replied, a self_replied entry at
// position) or SettledOver (done_by manager, a done entry saying so); why is the model's short reason, evidence the
// newest position it looked at ("": the item's own newest). Under b.mu.
func (b *inboxBook) settleItem(it *InboxItem, how, why, position, evidence string, now time.Time) {
	l := b.userLang()
	switch how {
	case SettledReplied:
		link := &InboxChainLink{Type: LinkSource, Position: position}
		b.chainAdd(it, InboxChainEntry{Kind: ChainSelfReplied, At: now.UTC(), Via: it.Source, Detail: why, Link: link,
			Text: i18n.T(l, "assistant-inbox_chain.self_replied", i18n.Args{"source": b.sourceName(it.Source)})})
		it.done(now, "replied")
	case SettledOver:
		it.done(now, doneByManager)
		b.chainAdd(it, InboxChainEntry{Kind: ChainDone, At: now.UTC(), By: doneByManager, Detail: why,
			Text: i18n.T(l, "assistant-inbox_chain.done_over")})
	default:
		return
	}
	it.SettledOf = cmp.Or(evidence, position, it.Last)
}

// settleCandidate reports whether an open "Needs you" group event has a known source message as its anchor.
// Under b.mu.
func settleCandidate(it *InboxItem) bool {
	return it.open() && it.Tier == TierAction && it.Group != nil && it.Lark != nil && it.Lark.ReplyTo != "" && it.Last != ""
}

func (d *Domain) Settle(ctx context.Context) <-chan struct{} {
	return d.feishu.Settle(ctx)
}

type inboxSettlement struct {
	domain *Domain
	items  map[string]*InboxItem
	writes []*inboxWrite
}

type settlementBook struct{ d *Domain }

func (b settlementBook) GroupHistory(ctx context.Context, source string, call connector.GroupToolCall) (string, error) {
	return b.d.deps.Sources.GroupHistory(ctx, source, call)
}

func (b settlementBook) OpenSettlement() feishu.Settlement {
	return &inboxSettlement{domain: b.d, items: make(map[string]*InboxItem)}
}

func (r *inboxSettlement) Candidates() []feishu.Candidate {
	b := &r.domain.inboxBook
	b.mu.Lock()
	defer b.mu.Unlock()
	var candidates []feishu.Candidate
	for _, it := range b.items {
		if settleCandidate(it) {
			r.items[it.ID] = it
			candidates = append(candidates, feishu.Candidate{ID: it.ID, UpdatedAt: it.UpdatedAt})
		}
	}
	return candidates
}

func (r *inboxSettlement) Event(id string) (feishu.Event, bool) {
	b := &r.domain.inboxBook
	it := r.items[id]
	b.mu.Lock()
	defer b.mu.Unlock()
	if !settleCandidate(it) {
		return feishu.Event{}, false
	}
	evidence := feishu.Event{Source: it.Group.Connector, Thread: it.Group.Thread, Anchor: it.Lark.ReplyTo,
		Last: it.Last, Start: it.Lark.StartPosition, SettledOf: it.SettledOf, Group: it.Lark.IsGroup, Context: it.Context}
	for _, o := range b.items {
		if o != it && o.open() && o.Group != nil && o.Group.Connector == evidence.Source && o.Group.Thread == evidence.Thread {
			evidence.OtherEvents = append(evidence.OtherEvents, o.Last)
		}
	}
	return evidence, true
}

func (r *inboxSettlement) File(id, version string, reply feishu.Reply, now time.Time) {
	b := &r.domain.inboxBook
	it := r.items[id]
	b.mu.Lock()
	defer b.mu.Unlock()
	if !settleCandidate(it) || it.Last != version { // moved meanwhile: the next pass looks again
		return
	}
	w := beginWrite(it)
	b.settleItem(it, SettledReplied, "", reply.Position, reply.Through, now)
	b.settle(w)
	r.writes = append(r.writes, w)
}

func (r *inboxSettlement) Commit(ctx context.Context) {
	r.domain.saveWrites(ctx, r.writes, "its filing as handled elsewhere")
}
