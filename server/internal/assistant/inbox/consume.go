package inbox

import (
	"cmp"
	"context"
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// Consumers decides what handles an item's new version (assistant/inboxconsumers): a declarative filing and the
// ledger rows of its deliveries, which the Inbox writes with the item. Received runs on the ingest paths, at times
// under the Inbox's lock: it does no I/O and takes no lock.
type Consumers interface {
	Received(assistantwire.InboxEvent, func(string, time.Duration) bool) managerstore.InboxPlan
}

// inboxArrival is what an item took in (noteReceived) and no write has stored the consumers' plan of yet.
type inboxArrival struct {
	version    string // inboxVersion of the arrival
	planned    bool
	deliveries []managerstore.InboxDelivery
}

// carries says whether row, the item as a write stores it, holds the arrival the consumers planned.
func (a *inboxArrival) carries(row *InboxItem) bool {
	return a != nil && a.planned && a.version == inboxVersion(row)
}

// planArrivals has the consumers plan each of items that took something new in, under b.mu, before it is saved. Their
// filing is applied to the item after touch (a round's roundWrite, so a failed write undoes it). A filed item has
// nothing left to handle.
func (d *Domain) planArrivals(items []*InboxItem, touch func(*InboxItem)) {
	if d.deps.Consumers == nil {
		return
	}
	now := d.deps.Clock.Now()
	for _, it := range items {
		a := it.pendingReceive
		if a == nil || a.planned || a.version != inboxVersion(it) {
			continue
		}
		a.planned = true
		if !it.open() {
			continue
		}
		plan := d.planItem(it, connectorEvent(it, now), now, touch)
		a.deliveries = plan.Deliveries
		if plan.Archive || plan.Tier != "" || plan.Note != "" {
			touch(it)
			d.applyPlan(it, plan, now)
		}
	}
}

// A connector can update a single item in place before its first batch is due.
// Retain that first version only for the windows that fold its repeats. HTTP
// pushes have independent item IDs and only need the end of the interval.
type cooldown struct {
	Until  time.Time                 `json:"until"`
	First  *assistantwire.InboxEvent `json:"first,omitempty"`
	Folded string                    `json:"folded,omitempty"`
}

// planItem runs under the book lock. Keep windows in the same transaction as the item.
func (d *Domain) planItem(it *InboxItem, ev assistantwire.InboxEvent, now time.Time, touch func(*InboxItem)) managerstore.InboxPlan {
	var windows map[string]cooldown
	save := func(key string, w cooldown) {
		if windows == nil {
			windows = map[string]cooldown{}
			for k, v := range it.cooldowns {
				if v.Until.After(now) {
					windows[k] = v
				}
			}
		}
		windows[key] = w
	}
	plan := d.deps.Consumers.Received(ev, func(rule string, window time.Duration) bool {
		fields, _ := json.Marshal([5]string{rule, ev.Source, ev.AdapterID, ev.Sender, ev.Title})
		key := managerstore.BrickDigest(string(fields))
		for _, prior := range d.items {
			if w := prior.cooldowns[key]; w.Until.After(now) {
				if prior == it && w.First != nil {
					w.Folded = ev.Version
					save(key, w)
				}
				return true
			}
		}
		w := cooldown{Until: now.Add(window)}
		if ev.IngestOrigin == assistantwire.InboxFromConnector {
			w.First = &ev
		}
		save(key, w)
		return false
	})
	if windows != nil {
		touch(it)
		if plan.Tier != "" {
			ev.Tier = plan.Tier
		}
		it.cooldowns = windows
	}
	return plan
}

func deliveryEvent(it *InboxItem, version string) assistantwire.InboxEvent {
	for _, w := range it.cooldowns {
		if w.First != nil && w.First.Version == version && w.Folded == inboxVersion(it) {
			return *w.First
		}
	}
	return itemEvent(it)
}

// applyPlan re-tiers, notes and files an item as a declarative rule decided, under b.mu (or before the item is in
// the book). A tier counts as the item's triage of this version.
func (b *inboxBook) applyPlan(it *InboxItem, p managerstore.InboxPlan, now time.Time) {
	if p.Tier != "" {
		it.Tier, it.Reason, it.TriagedAt, it.TriagedBy, it.TriageRev = p.Tier, cmp.Or(p.Note, b.byRules()), it.Last, "rules", inboxTriageRev
		it.Urgent = it.Urgent && p.Tier == TierAction
		b.noteTriaged(it)
	} else if p.Note != "" {
		it.Reason = p.Note
	}
	if p.Tier != "" || p.Note != "" {
		it.RuleOf = ruleSorted(it)
	}
	if p.Archive {
		b.file(it, now, "read")
	}
}

// ruleSorted marks (in RuleOf, which no listing shows) the version of an item that a declarative rule tiered or noted: a
// connector that reports that version again with its own tier leaves it as the rule set it, and a new version is sorted
// anew. It never reads as a Last, so RuleOf's other meaning, tiered by rules, stays as it was.
func ruleSorted(it *InboxItem) string { return "rule:" + inboxVersion(it) }

// connectorEvent is what the consumers see of a connector's item.
func connectorEvent(it *InboxItem, now time.Time) assistantwire.InboxEvent {
	thread, channel := it.ID, ""
	switch {
	case it.Group != nil:
		thread = it.Group.Thread
	case it.Connector != nil:
		thread = it.Connector.Thread
	case it.Mail != nil:
		thread = assistantwire.MailFolderKey(it.Mail.AccountID, it.Mail.Mailbox) + ":" + it.Mail.Thread
	default:
		thread = cmp.Or(migratedThread(it), thread)
	}
	switch {
	case it.Mail != nil:
		channel = "email"
	case it.Lark != nil && it.Lark.IsTopic:
		channel = "im_topic"
	case it.Lark != nil && it.Lark.IsGroup:
		channel = "im_group"
	case it.Lark != nil:
		channel = "im_dm"
	}
	addressed := ""
	if it.Lark != nil && it.Lark.AtMe {
		addressed = "owner" // the value a push's addressed_to says it with
	}
	return assistantwire.InboxEvent{
		ItemID: it.ID, Tier: it.Tier, Version: inboxVersion(it), IngestOrigin: assistantwire.InboxFromConnector, Source: it.Source,
		ThreadKey: "conn:" + it.Source + ":" + thread, Kind: it.Kind,
		ChannelKind: channel, Conversation: &assistantwire.ChannelConversation{ID: thread, Name: it.Where},
		Sender: it.Sender, AddressedTo: addressed, Title: it.Title, Text: cmp.Or(it.Context, it.Preview), URL: sourceLink(it).URL,
		ArrivedAt: now,
	}
}

// pushEvent is what the consumers see of a pushed item. Its source and threads are namespaced apart from the
// connectors', whatever the caller said.
func pushEvent(it *InboxItem, spec assistantwire.InboxHTTPItem) assistantwire.InboxEvent {
	source := assistantwire.InboxPushSource + spec.Source
	origin, namespace, key := assistantwire.InboxFromHTTPPush, source, spec.SenderDisplay
	if spec.AdapterID != "" {
		origin, namespace = assistantwire.InboxFromHTTPAdapter, "adapter:"+spec.AdapterID
	}
	if c := spec.Conversation; c != nil {
		key = c.ID
		if c.ThreadID != "" {
			key += "/" + c.ThreadID
		}
	}
	return assistantwire.InboxEvent{
		ItemID: it.ID, Tier: it.Tier, Version: inboxVersion(it), IngestOrigin: origin, Source: source, AdapterID: spec.AdapterID,
		ThreadKey: namespace + ":" + key, ClaimedTrust: spec.ClaimedTrust,
		Kind: it.Kind, ChannelKind: spec.ChannelKind, Conversation: spec.Conversation, Sender: spec.SenderDisplay,
		AddressedTo: spec.AddressedTo, Title: spec.Title, Text: spec.Body, URL: spec.URL, ArrivedAt: spec.ArrivedAt,
	}
}

// itemEvent is what the consumers see of an item as it is kept.
func itemEvent(it *InboxItem) assistantwire.InboxEvent {
	if it.Source != "http" {
		return connectorEvent(it, it.ArrivedAt)
	}
	// A push's channel fields are in its metadata, where the ingest put them.
	var meta struct {
		Channel *struct {
			AdapterID    string                             `json:"adapter_id"`
			ChannelKind  string                             `json:"channel_kind"`
			AddressedTo  string                             `json:"addressed_to"`
			Conversation *assistantwire.ChannelConversation `json:"conversation"`
		} `json:"channel"`
	}
	if len(it.Meta) > 0 {
		_ = json.Unmarshal(it.Meta, &meta)
	}
	spec := assistantwire.InboxHTTPItem{Source: it.AccountName, SenderDisplay: it.Sender, Title: it.Title, Body: it.Context,
		URL: sourceLink(it).URL, ArrivedAt: it.ArrivedAt}
	if c := meta.Channel; c != nil {
		spec.AdapterID, spec.ChannelKind, spec.Conversation, spec.AddressedTo = c.AdapterID, c.ChannelKind, c.Conversation, c.AddressedTo
	}
	return pushEvent(it, spec)
}

// Event returns the current item or the original alert behind a folded repeat. ok is false
// when there is none. A merged row is the one it was merged into.
func (d *Domain) Event(ctx context.Context, id, version string) (assistantwire.InboxEvent, bool, error) {
	if err := d.Ready(ctx); err != nil {
		return assistantwire.InboxEvent{}, false, err
	}
	b := &d.inboxBook
	b.mu.Lock()
	it := b.items[id]
	if it != nil && it.MergedInto != "" && b.items[it.MergedInto] != nil {
		it = b.items[it.MergedInto]
	}
	if it != nil {
		ev := deliveryEvent(it, version)
		b.mu.Unlock()
		return ev, true, nil
	}
	b.mu.Unlock()
	stored, ok, err := d.readStored(ctx, id)
	if !ok || err != nil {
		return assistantwire.InboxEvent{}, false, err
	}
	return deliveryEvent(&stored, version), true, nil
}

// RecentArrivals is the version of each item that took something in since: the flow's received items. Persona's own
// posts and the members a merged row hides are not among them.
func (d *Domain) RecentArrivals(ctx context.Context, since time.Time) (map[string]string, error) {
	if err := d.Ready(ctx); err != nil {
		return nil, err
	}
	b := &d.inboxBook
	b.mu.Lock()
	defer b.mu.Unlock()
	out := map[string]string{}
	for id, it := range b.items {
		if it.Source != inboxPostSource && it.MergedInto == "" && !it.ArrivedAt.Before(since) {
			out[id] = inboxVersion(it)
		}
	}
	return out, nil
}
