package inbox

import (
	"encoding/json"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// InboxGroup is an event's place: the connector that writes it and the conversation (thread) it is in.
type InboxGroup struct {
	Connector string `json:"connector"`
	Thread    string `json:"thread"`
}

// GroupEvent is an event as the events tool lists it, and as the model's answer may name it.
type GroupEvent struct {
	ID      string          `json:"id"`
	Title   string          `json:"title"`
	Summary string          `json:"summary,omitempty"`
	Tier    string          `json:"tier,omitempty"`
	Version string          `json:"version"`
	Done    bool            `json:"done"`
	Meta    json.RawMessage `json:"meta"`
}

// GroupEvents projects the selected events using the current book version.
func (d *Domain) groupEvents(connectorID, thread, query string) []GroupEvent {
	b := &d.inboxBook
	b.mu.Lock()
	defer b.mu.Unlock()
	q := strings.ToLower(strings.TrimSpace(query))
	var candidates []GroupCandidate
	for _, it := range b.items {
		if it.Group == nil || it.Group.Connector != connectorID || it.MergedInto != "" {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(it.Title+"\n"+it.Summary+"\n"+string(it.Meta)), q) {
			continue
		}
		candidates = append(candidates, groupingCandidate(it))
	}
	ids := GroupCandidateIDs(connectorID, thread, d.deps.Clock.Now(), candidates)
	out := make([]GroupEvent, 0, len(ids))
	for _, id := range ids {
		it := b.items[id]
		out = append(out, GroupEvent{ID: id, Title: it.Title, Summary: it.Summary, Tier: it.Tier, Version: inboxVersion(it),
			Done: it.DoneAt != nil, Meta: it.Meta})
	}
	return out
}

func groupingCandidate(it *InboxItem) GroupCandidate {
	c := GroupCandidate{ID: it.ID, Kind: it.Kind, Tier: it.Tier, UpdatedAt: it.UpdatedAt,
		DoneAt: it.DoneAt, Open: it.open(), Count: it.Count}
	if it.Group != nil {
		c.Connector, c.Thread = it.Group.Connector, it.Group.Thread
	}
	return c
}

// keepsWords reports whether the handling conversation or the user owns the item's title and summary. Grouping still
// advances the tier, reason and urgency, but leaves those words and their provenance alone.
func keepsWords(it *InboxItem) bool {
	return it.TitleBy == TitleByAssistant || it.TitleBy == TitleByUser || it.TitleBy == TitleByMerged
}

// putEvent keeps an event the connector wrote (or the hub composed), under the item's id: the model's title, summary
// and tier, or under the fallback a new event's title and rule tier with "By rule". Fallback messages joining an
// existing event leave its title, summary, urgency and triager unchanged and never lower its tier. The batch's rule
// floor may raise it, except that noise stays noise and a processing conversation keeps deciding its event's tier;
// only an actual rise replaces the reason with "By rule".
// A done existing event reopens by default; reopen:false or a matching mute keeps it done while its messages advance.
// It is triaged at this version either way. Its count is the hub's (the messages it put in it; extra.count is not read
// for an event) and its start is set when it is made. An answer at the version the item has already is a repeat:
// nothing is stored or announced again (nil).
func (d *Domain) putEvent(c assistantwire.InboxSource, thread string, e Assignment, thing connector.InboxThing, byModel bool) *InboxItem {
	b := &d.inboxBook
	b.mu.Lock()
	defer b.mu.Unlock()
	it := b.items[thing.ID]
	if it != nil && it.Last == thing.Last {
		return nil
	}
	wasDone := it != nil && it.DoneAt != nil
	var prev inboxSeen
	if it != nil {
		prev = seenOf(it)
	}
	if it == nil {
		it = &InboxItem{ID: thing.ID, Source: c.ID, Account: c.ID, AccountName: c.Name, StartedAt: thing.At}
		if x := thing.Extra; x != nil {
			if x.Source != "" {
				it.Source = x.Source
			}
			it.Account, it.AccountName = x.Account, x.AccountName
			if !x.StartedAt.IsZero() {
				it.StartedAt = x.StartedAt
			}
		}
	}
	count, started, title := it.Count, it.StartedAt, it.Title
	doneAt, doneBy := it.DoneAt, it.DoneBy
	summary, tier, reason, triagedBy, urgent := it.Summary, it.Tier, it.Reason, it.TriagedBy, it.Urgent
	if thing.Extra != nil {
		fillMigrated(it, thing)
	} else {
		thing.Tier = connector.Tier(EventRuleTier(thing)) // the rule tier, not a decision: set below
		fillConnectorItem(it, thing)
	}
	// The hub assigns the messages, so it keeps the count (the connector's meta may hold only the newest ones): the
	// event had count, it takes these. Its start is set once, when it is made.
	it.Count, it.StartedAt = count+len(e.Messages), started
	m := mutedBy(b.mutes, it)
	reopened := wasDone && (e.Reopen == nil || *e.Reopen) && m == nil
	keepDone := wasDone && !reopened
	it.Meta, it.Group = thing.Meta, &InboxGroup{Connector: c.ID, Thread: thread}
	if !keepDone {
		it.Read = false
	}
	b.noteReceived(it, prev, nil)
	if reopened {
		it.DoneAt, it.DoneBy = nil, ""
		b.chainAdd(it, InboxChainEntry{Kind: ChainReopened, Via: it.Source,
			Text: i18n.T(b.userLang(), "assistant-inbox_chain.reopened")})
	}
	tierBefore := it.Tier
	fallbackFloorRaised := false
	raiseFallbackFloor := func() {
		if tier == TierNoise {
			return
		}
		floor := EventRuleTier(thing)
		if e.DMJoined {
			joinedFloor := e.RuleFloor
			if e.RuleFloorDefault || joinedFloor == "" {
				joinedFloor = HigherTier(joinedFloor, b.fallbackEventTier(thing, it))
			}
			if e.DMAssigned {
				// An ordinary assignment merged into the rewrite contributes the returned thing's floor too.
				if floor == "" {
					floor = b.fallbackEventTier(thing, it)
				}
				floor = HigherTier(floor, joinedFloor)
			} else {
				floor = joinedFloor
			}
		} else if floor == "" {
			floor = b.fallbackEventTier(thing, it)
		}
		if HigherTier(tier, floor) != tier {
			// The existing triager and urgency deliberately stay unchanged.
			it.Tier, it.Reason = floor, b.byRules()
			fallbackFloorRaised = true
		}
	}
	switch {
	case keepDone:
		// A wrap-up-only update advances the messages without retriaging or reopening the event. A fallback append still
		// takes its rule floor, including when a mute keeps the target done; a model closeout has no rule floor.
		it.Title, it.Summary, it.Tier, it.Reason, it.TriagedBy = title, summary, tier, reason, triagedBy
		it.Urgent = urgent
		it.DoneAt, it.DoneBy = doneAt, doneBy
		tierBefore = tier
		if !byModel {
			raiseFallbackFloor()
		}
	case byModel:
		if keepsWords(it) {
			it.Title, it.Summary = title, summary
		} else {
			it.Title, it.Summary, it.TitleBy = textfmt.Clip(textfmt.OneLine(e.Title), 40), textfmt.Clip(textfmt.OneLine(e.Summary), 80), TitleByModel
		}
		it.Tier, it.Reason, it.TriagedBy = e.Tier, textfmt.Clip(textfmt.OneLine(e.Reason), 30), "model"
		it.Urgent = e.Urgent && e.Tier == TierAction
		it.TriageRev = inboxTriageRev // decided now; a fallback append keeps the tier it had, and that tier's criteria
	case prev.last != "":
		// The fallback adds messages to an existing event; its structural title is only for new events. The saved tier,
		// not the fill's provisional rule tier, is the original against which this batch's floor may raise it.
		it.Title, it.Summary, it.Tier, it.Reason, it.TriagedBy = title, summary, tier, reason, triagedBy
		it.Urgent = urgent
		tierBefore = tier
		raiseFallbackFloor()
	default:
		tier := e.Tier
		if tier == "" {
			tier = b.fallbackEventTier(thing, it)
		}
		if t := FallbackEventTitle(e.Title, it.Where); t != "" {
			it.Title = t
		}
		it.Summary, it.Tier, it.Reason, it.TriagedBy, it.TitleBy = "", tier, b.byRules(), "rules", TitleByRules
		it.TriageRev = inboxTriageRev
	}
	policyChanged := false
	if !keepDone {
		policyChanged = b.applyPolicyTier(it)
	}
	it.TriagedAt = it.Last
	switch {
	case fallbackFloorRaised && !policyChanged && HigherTier(tierBefore, it.Tier) != tierBefore:
		// Only an actual final rise from this batch's fallback rule floor bypasses noteTriaged's same-text dedup: a
		// conversation may since have concluded at a lower tier, making this a new decision despite the earlier text.
		b.chainAdd(it, triagedEntry(b.userLang(), it))
	case !keepDone && (tierBefore != it.Tier || prev.last == ""):
		b.noteTriaged(it)
	}
	if e.Continues != "" && e.Continues != it.ID {
		b.offerParent(it, &InboxParent{Kind: ParentInbox, ID: e.Continues, By: ParentByContinues})
	}
	b.offerParent(it, thingParent(thing))
	now := d.deps.Clock.Now()
	if m != nil && it.open() {
		b.fileMuted(it, now, m.Name)
	}
	if byModel && e.Settled != "" && !keepDone && it.open() && it.Tier != TierAction {
		b.settleItem(it, e.Settled, textfmt.Clip(textfmt.OneLine(e.Reason), 30), "", "", now)
	}
	b.items[it.ID] = it
	return it
}

// fallbackEventTier resolves the same tier a fallback-new event takes when its connector supplied no explicit rule tier.
func (b *inboxBook) fallbackEventTier(thing connector.InboxThing, it *InboxItem) string {
	tier := EventRuleTier(thing)
	if tier == "" {
		tier = b.ruleTier(it)
	}
	if tier == "" { // nothing says: the user looks (when unsure, pick action)
		tier = TierAction
	}
	return tier
}

func (d *Domain) groupingCandidates(source, thread string) []connector.GroupEvent {
	events := d.groupEvents(source, thread, "")
	out := make([]connector.GroupEvent, 0, len(events))
	for _, e := range events {
		out = append(out, connector.GroupEvent{ID: e.ID, Meta: e.Meta, Done: e.Done})
	}
	return out
}
