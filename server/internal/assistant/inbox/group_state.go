package inbox

import (
	"github.com/shannon0321/jarvis/server/internal/assistant/inbox/feishu"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
)

// applyGroupStates takes the source's state reports out of its batches. A report names an existing grouped event and
// carries only what the owner did in the source; all item content and rules in it are ignored. Normal batches are
// returned untouched for relateBatches.
//
// Reports repeat until the event takes new messages. A reply is therefore recorded once per Last position (RepliedOf,
// which outlives the chain's cap), and a read only while Read is false; group.append clears Read when new messages
// arrive. A read caused by Persona's own reply, or following a reply already recorded at that position, only sets Read.
func (d *Domain) applyGroupStates(src assistantwire.InboxSource, things []connector.InboxThing) ([]connector.InboxThing, []*InboxItem) {
	rest := things[:0:0]
	var states []connector.InboxThing
	for _, t := range things {
		if t.Group != nil && t.Group.Batch == "" && len(t.Group.New) == 0 {
			states = append(states, t)
		} else {
			rest = append(rest, t)
		}
	}
	if len(states) == 0 {
		return rest, nil
	}

	now := d.deps.Clock.Now()
	b := &d.inboxBook
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.settleRound()
	var changed []*InboxItem
	for _, t := range states {
		it := b.items[t.ID]
		if it == nil || !it.open() || it.Group == nil || it.Group.Connector != src.ID ||
			!SameConversation(it.Group.Thread, t.Thread) || t.Last != it.Last {
			continue
		}
		replied := t.Done == connector.DoneReplied
		if !replied && !t.Read {
			continue
		}
		own := ownSend(it, t.Last)
		if replied && own {
			continue // The reply we sent is already recorded.
		}

		if replied {
			if groupStateHasSelfReply(it, t.Last) {
				continue
			}
			b.roundWrite(it)
			b.noteSelfReplied(it, now)
			entry := &it.Chain[len(it.Chain)-1]
			entry.Via = it.Source
			entry.Link.Type = LinkSource
			entry.Link.Position = t.Last
			it.RepliedOf = t.Last
			it.done(now, connector.DoneReplied)
		} else {
			if it.Read {
				continue
			}
			b.roundWrite(it)
			it.Read = true
			if !own && !groupStateHasSelfReply(it, t.Last) && (it.Tier == TierFYI || it.Tier == TierNoise) {
				b.file(it, now, connector.DoneRead)
			}
		}
		if !containsItem(changed, it) {
			changed = append(changed, it)
		}
	}
	return rest, changed
}

// groupStateHasSelfReply says whether this position already has the reply's idempotency marker: RepliedOf, or the
// self_replied entry at it, which is all an item recorded before RepliedOf has (while the chain still keeps it).
func groupStateHasSelfReply(it *InboxItem, last string) bool {
	if feishu.PositionAfter(it.SettledOf, "-1") && !feishu.PositionAfter(last, it.SettledOf) { // a conversation position, not mail: / todo:
		return true // the manager filed it on evidence up to there (settle.go): reopened since, it stays open
	}
	if it.RepliedOf != "" && it.RepliedOf == last {
		return true
	}
	for _, e := range it.Chain {
		if e.Kind == ChainSelfReplied && e.Link != nil && e.Link.Position == last {
			return true
		}
	}
	return false
}
