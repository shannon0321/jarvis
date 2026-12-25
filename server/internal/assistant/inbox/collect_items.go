package inbox

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox/feishu"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// larkRequestAccount sets a Feishu item's OLAccount for the lark.account the hub runs with now.
func (b *inboxBook) larkRequestAccount(it *InboxItem) {
	if it.Lark == nil {
		return
	}
	it.Lark.OLAccount = feishu.RequestAccount(it.Lark.AccountID, b.larkAccount)
}

type inboxCollection struct {
	domain  *Domain
	round   assistantwire.InboxRound
	changed []*InboxItem
}

func (d *Domain) openCollection(ctx context.Context, r assistantwire.InboxRound) *inboxCollection {
	b := &d.inboxBook
	cfg := d.inboxConfig(ctx)
	b.knowExtensions(cfg.Extensions)
	b.srcMu.Lock()
	for id, name := range r.Names {
		b.names[id] = name
	}
	for _, src := range r.Sources {
		b.names[src.ID] = src.Name
		b.builtin[src.ID] = !src.Extension
		if src.Extension {
			b.extensions[src.ID] = true
		}
		for kind, d := range src.Kinds {
			b.kinds[src.ID+"/"+kind] = d
		}
		if src.Via != "" {
			b.vias[src.ID] = inboxVia{connector: src.Via, source: src.ViaSource, chats: src.Chats}
		}
	}
	b.srcMu.Unlock()
	b.mu.Lock()
	b.larkAccount = cfg.LarkAccount
	b.batch = newInboxBatch()
	b.mu.Unlock()
	return &inboxCollection{domain: d, round: r}
}

func (c *inboxCollection) readSource(ctx context.Context, src assistantwire.InboxSource) {
	c.changed = append(c.changed, c.domain.collectSource(ctx, src)...)
}

func (c *inboxCollection) commit(ctx context.Context) {
	d, r, changed := c.domain, c.round, c.changed
	b := &d.inboxBook
	b.mu.Lock()
	readsChanged := b.recordReads(r)
	batch := b.batch
	batch.registered = r.Names
	// Done past inboxForget leaves memory; its row stays as history until purgeInboxHistory (below) deletes it.
	now := d.deps.Clock.Now()
	for id, it := range b.items {
		if it.DoneAt != nil && now.Sub(*it.DoneAt) > inboxForget {
			b.drop(id)
		}
	}
	// The round's last step files and tiers what it changed: those writes are taken up again (roundWrite), and the
	// mutes' filings join them. A row that fails is undone to what it holds, and the sources bring it again (#91).
	for _, it := range changed {
		b.roundWrite(it)
	}
	changed = append(changed, b.roundMuted(b.applyMutes(now))...)
	changed = b.followMerged(append(changed, b.releaseMembers()...), now)
	changed = b.sortBatch(batch, changed, now)
	b.applyRuledPolicies(changed)
	b.settleRound()
	ws := b.roundSaved(changed)
	b.batch = nil
	b.mu.Unlock()
	d.saveInboxUndo(ctx, changed, d.undoWrites(ws, "what the round changed"))
	if st := d.deps.Store(); st != nil {
		d.purgeInboxHistory(ctx, st, now)
	}
	if readsChanged && len(changed) == 0 {
		d.inboxChanged(ctx, nil) // nothing came in, but which sources could be read did (saveInbox tells otherwise)
	}
	if d.deps.Forwarding != nil && d.deps.Forwarding.ForwardEnabled(ctx) {
		d.ForwardSoon(ctx)
	}
	d.triageInbox(ctx)
	if d.feishu != nil {
		d.Settle(ctx)
	} // "Needs you" events the owner answered in the source (pure rules, settle.go)
}

// recordReads keeps which of a round's sources could not be read, under b.mu: a source read now (or off) is cleared,
// one that failed is marked, one the hub no longer has goes, the others keep theirs. The mail accounts are a mail
// round's (those it names as failed; a round without mail keeps them, and they go with mail itself). It says whether
// that changed.
func (b *inboxBook) recordReads(r assistantwire.InboxRound) bool {
	next := map[string]string{}
	for id, code := range b.readErrs {
		if _, there := r.Names[id]; r.Names == nil || there {
			next[id] = code
		}
	}
	for _, src := range r.Sources {
		if src.ReadError != "" {
			next[src.ID] = src.ReadError
		} else {
			delete(next, src.ID)
		}
	}
	changed := len(next) != len(b.readErrs)
	for id, code := range next {
		changed = changed || b.readErrs[id] != code
	}
	b.readErrs = next
	return changed
}

// collectSource applies one connector's things: its batches go to be related to events (in the background), a
// migrated connector's things with extra keep the items' own blocks, the others become generic items; then the open
// items its rules now leave out are filed.
func (d *Domain) collectSource(ctx context.Context, src assistantwire.InboxSource) []*InboxItem {
	b := &d.inboxBook
	b.readSource(src.ID, src.Name)
	if len(src.Things) == 0 && !src.Settles {
		return nil
	}
	// The conversations that wrote into a batch's chat as the user hear of it (chat_reply.go); the batch goes on as it is.
	if d.deps.ObserveSource != nil {
		d.deps.ObserveSource(ctx, src)
	}
	// State reports update their existing events; batches of new messages go to the model, not the list.
	things, changed := d.applyGroupStates(src, src.Things)
	things = d.RelateBatches(ctx, src, things)
	things, own := SeparateThings(src, things)
	b.mu.Lock()
	changed = append(changed, b.applyConnector(src.ID, src.Name, things, d.deps.Clock.Now())...)
	changed = append(changed, b.applyMigrated(src.ID, own, d.deps.Clock.Now())...)
	b.settleRound()
	b.mu.Unlock()
	if src.Settles {
		changed = append(changed, d.settleConnector(ctx, src.ID)...)
	}
	return changed
}

// inboxConfigFor is how long the hub's inbox settings are taken as they were read.
const inboxConfigFor = 5 * time.Second

// inboxConfig is the hub's inbox settings (InboxConfigMethod), read again after a few seconds; while the hub can't
// say, the last ones (none: the zero settings).
func (d *Domain) inboxConfig(ctx context.Context) assistantwire.InboxConfig {
	b := &d.inboxBook
	b.cfgMu.Lock()
	defer b.cfgMu.Unlock()
	if !b.cfgAt.IsZero() && d.deps.Clock.Now().Sub(b.cfgAt) < inboxConfigFor {
		return b.cfg
	}
	if d.deps.Sources == nil {
		return b.cfg
	}
	cfg, err := d.deps.Sources.Config(ctx)
	if err != nil {
		d.deps.Logf("inbox: the hub's settings: %v", err)
		return b.cfg
	}
	b.cfg, b.cfgAt = cfg, d.deps.Clock.Now()
	return cfg
}
