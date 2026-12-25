package extmgr

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// readInbox reads one round's sources: the connectors except on a round of Feishu chats.
func (h *Manager) readInbox(ctx context.Context, round inboxRound) assistantwire.InboxRound {
	r := assistantwire.InboxRound{Round: round.wire(), Sources: []assistantwire.InboxSource{}, Names: map[string]string{}}
	if h.connectors == nil {
		return r
	}
	for _, c := range h.connectors.All() {
		r.Names[c.ID()] = connector.DisplayName(ctx, c)
	}
	if round != roundChats {
		r.Sources = h.readConnectors(ctx)
	}
	return r
}

// readConnectors reads every connector with an inbox: its things and what it can do with them. One the user turned "Add
// to Inbox" off for, not signed in, or a hub.json plugin's waiting for the triage model is read with nothing (nothing
// of it waits); one whose Collect failed is left out (it keeps what it had). One whose Inbox feed was switched to its
// default subscription is not read at all: the subscription hands its rows under its id (#6265).
func (h *Manager) readConnectors(ctx context.Context) []assistantwire.InboxSource {
	out := []assistantwire.InboxSource{}
	h.reconcileIMessageAI(ctx)
	for _, c := range h.connectors.All() {
		in, ok := connector.As[connector.Inbox](c)
		if !ok {
			continue
		}
		src := assistantwire.InboxSource{ID: c.ID(), Name: connector.DisplayName(ctx, c), Extension: fromExtension(c.ID()), Migrated: isMigrated(c.ID()),
			Things: []connector.InboxThing{}}
		state := connector.StatusOf(ctx, c).State
		if !h.connectors.Feeds(c.ID(), connector.FeedInbox) || state != connector.StateOK && state != connector.StateRateLimited {
			src.Off = true
			out = append(out, src)
			continue
		}
		things, err := in.Collect(ctx)
		if err != nil {
			h.logf("inbox: %s: %v", c.ID(), err)
			src.ReadError = readErrorOf(err) // the manager keeps what it had and the apps say it is behind
			out = append(out, src)
			continue
		}
		h.vetThings(c, things)
		src.Things = things
		withAbilities(&src, c)
		out = append(out, src)
	}
	return out
}

// withAbilities gives a connector's round entry what the Inbox does with its things besides taking them: grouping
// (group, meta), settling, and its kinds as it describes them. A built-in read through its default subscription
// gets the same (#6381), so nothing it does is lost at the switch.
func withAbilities(src *assistantwire.InboxSource, c connector.Connector) {
	_, src.Group = connector.As[connector.Grouper](c)
	_, src.Meta = connector.As[connector.EventWriter](c)
	src.MetaDescription = strings.TrimSpace(c.Manifest().MetaDescription)
	_, src.Settles = connector.As[connector.InboxSettler](c)
	for _, kind := range c.Manifest().Kinds {
		if d, ok := extensionKinds.Load(c.ID() + "/" + kind); ok {
			if src.Kinds == nil {
				src.Kinds = map[string]string{}
			}
			src.Kinds[kind] = d.(string)
		}
	}
}

// readErrorOf is a failed Collect as a short code: its text may hold an address or a token, the code does not.
func readErrorOf(err error) string {
	var re *rpc.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return assistantwire.ReadTimeout
	case errors.As(err, &re) && re.Code == "rate_limited":
		return assistantwire.ReadRateLimited
	}
	return assistantwire.ReadFailed
}

func isMigrated(id string) bool { return slices.Contains(connector.MigratableConnectors, id) }

// thingRulesMost is the most of a thing's rules the model gets (runes; the rest is cut): what the convention's
// triage_rules setting allows.
const thingRulesMost = 4000

// vetThings holds a connector's things to its manifest: a tier the inbox does not know is dropped (the model
// decides), a kind it did not declare is logged once (prompts/inbox/kinds/<id>.md may not say what it means); rules
// are cut to thingRulesMost.
func (h *Manager) vetThings(c connector.Connector, things []connector.InboxThing) {
	kinds := c.Manifest().Kinds
	for i := range things {
		t := &things[i]
		t.Rules = clip(strings.TrimSpace(t.Rules), thingRulesMost)
		if t.Tier != "" && !t.Tier.Known() {
			h.logf("inbox: %s: unknown tier %q", c.ID(), t.Tier)
			t.Tier = ""
		}
		if t.Kind != "" && !slices.Contains(kinds, t.Kind) {
			if _, logged := undeclaredKinds.LoadOrStore(c.ID()+"\x00"+t.Kind, true); !logged {
				h.logf("inbox: %s: kind %q is not in its manifest", c.ID(), t.Kind)
			}
		}
	}
}

var undeclaredKinds sync.Map
