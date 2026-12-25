package assistant

import (
	"cmp"
	"context"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistant/ownerattention"
	"github.com/shannon0321/jarvis/server/internal/assistant/workerror"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/link"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Persona Link's "Needs you" summary uses the same session state as the web app's badge.
// It includes muted agents and agents waiting on the assistant's decision. It sends an alert
// only when an unmuted agent has a card waiting for the owner to answer.
// The shared cases are in spec/fixtures/attention.

// linkTextMax and linkDetailMax are how long an item's title and place, and its detail, get in runes, the ellipsis
// that marks a cut included.
const (
	linkTextMax   = 80
	linkDetailMax = 60
)

// linkAttention is the summary of the agents and pending interactions (fleetInputs), told the ids of the cards that
// are the user's; without Rev and WebURL: the devices fill them in for each computer. The same input in any order gives the same
// summary: cards and items of the same time are ordered by their ids.
func linkAttention(l i18n.Lang, agents []fleetInput, ixs []proto.Interaction, told map[string]bool) link.Attention {
	handed := func(ix proto.Interaction) bool { return told[ix.ID] && !ix.Delegating } // the user's to answer
	ready := map[agentKey]bool{}
	for _, ix := range ixs {
		if handed(ix) {
			ready[agentKey{ix.MachineID, ix.SessionID}] = true
		}
	}
	cards := slices.Clone(ixs)
	slices.SortStableFunc(cards, func(a, b proto.Interaction) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	// The badge's agents, by the same rows the web app gets: a card read after its row (fleetInputs reads them one after
	// the other) counts only once its row says "Needs you".
	counts := func(a fleetInput) bool {
		return !a.Session.Assistant && !a.Session.Quiet && a.Session.State == proto.StateNeedsYou
	}
	// The card that stands for an agent: its oldest one handed to the user; while it has none, its oldest one (one
	// announce has not decided on, or a question the assistant is still deciding on). Beside a handed card that does
	// not stand (an elicitation), the agent is a screen item.
	stands := func(ix proto.Interaction) bool {
		return cardStands(ix) && (handed(ix) || !ready[agentKey{ix.MachineID, ix.SessionID}])
	}
	needs := needsYou(agents, cards, counts, stands)
	// The newest first: past the cap the oldest go to More, so an agent that just started waiting is always listed,
	// and Persona Link can notify it.
	slices.SortStableFunc(needs, func(a, b needer) int {
		return cmp.Or(waitingSince(b).Compare(waitingSince(a)), cmp.Compare(a.agent.Session.MachineID, b.agent.Session.MachineID),
			cmp.Compare(a.agent.Session.SessionID, b.agent.Session.SessionID))
	})
	out := link.Attention{NeedsYou: len(needs), Items: []link.AttentionItem{}}
	for i, n := range needs {
		if i == link.AttentionMaxItems {
			out.More = len(needs) - i
			break
		}
		it := linkItem(l, n)
		// Notifies once a card of the agent is the user's, as the phone is pushed then: not before its card (a terminal
		// dialog is pushed by the screen card made for it), nor after the last one was answered.
		it.Notify = !n.agent.Muted && ready[agentKey{it.MachineID, it.SessionID}]
		out.Items = append(out.Items, it)
	}
	return out
}

// linkCovers is whether card ix, told, is what Persona Link's summary (linkAttention, as liveLoop works it out next)
// shows for its agent and rings for: the card that stands for the agent, notifying, among the listed items, not in
// More. Only such a card's push may a Persona Link desktop take over from the phone (hub: notifyInteraction): another
// card of the same agent and one past the cap ring nowhere, and one whose row does not say "Needs you" yet is not
// rung for by the next summary.
func (s *Service) linkCovers(ix proto.Interaction) bool {
	agents, ixs, told := s.fleetInputs()
	for _, it := range linkAttention(s.lang(context.Background()), agents, ixs, told).Items {
		if it.InteractionID == ix.ID && it.MachineID == ix.MachineID && it.SessionID == ix.SessionID {
			return it.Notify
		}
	}
	return false
}

// waitingSince is when the agent started waiting: its card's time, else when it went "Needs you" (zero: unknown).
func waitingSince(n needer) time.Time {
	switch {
	case n.card != nil:
		return n.card.CreatedAt
	case !n.agent.Session.StateSince.IsZero():
		return n.agent.Session.StateSince
	}
	return n.agent.Session.UpdatedAt
}

// fit is s in at most n runes, the ellipsis that marks a cut included (clip adds its ellipsis after n runes).
func fit(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return clip(s, n-1)
}

// linkItem is one agent of the summary, by the card that stands for it.
func linkItem(l i18n.Lang, n needer) link.AttentionItem {
	sess := n.agent.Session
	it := link.AttentionItem{MachineID: sess.MachineID, SessionID: sess.SessionID, Title: fit(agentTitle(sess, linkTextMax), linkTextMax),
		Place: fit(agentPlace(n.agent.Machine, sess, linkTextMax), linkTextMax), Kind: proto.IxScreen,
		Detail: i18n.T(l, "assistant-link_attention.screen"), Muted: n.agent.Muted, Route: sessionPath(sess.MachineID, sess.SessionID, false)}
	if ix := n.card; ix != nil {
		it.Kind, it.Detail, it.InteractionID = ix.Kind, fit(oneLine(interactionDetail(l, *ix)), linkDetailMax), ix.ID
	}
	if since := waitingSince(n); !since.IsZero() {
		it.Since = since.UTC().Truncate(time.Second).Format(time.RFC3339)
	}
	return it
}

// projectOwnerAttention acts on a copy of the inventory before publication. The supervision watch keeps the
// original worker state, including waits it still needs to investigate.
func (s *Service) projectOwnerAttention(machine string, list []proto.Session, includeMain bool) {
	if len(list) == 0 {
		return
	}
	var mainID, mainMachine string
	if includeMain {
		cfg := s.settings(context.Background())
		mainID, mainMachine = cfg.Main, s.canonical(cfg.mainRouteMachine())
	}
	var managed map[string]bool
	mainDecision, decidedAt := "", time.Time{}
	todoRead := s.todos.Read()
	for _, t := range todoRead.Entries() {
		if t.Supervision == nil || t.DoneAt != nil {
			continue
		}
		for _, a := range t.Agents {
			if a.MachineID == machine && a.Active() {
				if managed == nil {
					managed = make(map[string]bool)
				}
				managed[a.SessionID] = true
			}
		}
	}
	todoRead.Close()
	if len(managed) == 0 && (mainID == "" || mainMachine != machine) && !slices.ContainsFunc(list, ownerattention.InteractiveBlocked) {
		return
	}
	cards := make(map[string]ownerattention.Cards)
	mainCards, transferred := 0, 0
	s.fleet.mu.Lock()
	for _, p := range s.fleet.interactions {
		if p.claimed {
			continue
		}
		if machine == mainMachine && mainID != "" && p.ownerMain.SessionID == mainID && p.ownerMain.MachineID == machine {
			mainCards++
			transferred++
		}
		if p.ix.MachineID == machine {
			sid := p.ix.SessionID
			c := cards[sid]
			if p.route != nil || !p.told && routable(p.ix) || p.ownerMain.SessionID != "" {
				c.Questions++
			} else {
				c.OwnerOnly++
			}
			cards[sid] = c
			if machine == mainMachine && sid == mainID && p.told && (p.ix.Kind == proto.IxQuestion || p.ix.Kind == proto.IxPermission || p.ix.Kind == proto.IxPlan) {
				mainCards++
			}
		}
	}
	s.fleet.mu.Unlock()
	changed := false
	for i := range list {
		row := &list[i]
		if machine == mainMachine && row.SessionID == mainID {
			changed = ownerattention.Project(row, false, cards[row.SessionID], transferred, mainDecision != "" || mainCards > 0) || changed
			if mainDecision != "" && mainCards == 0 {
				row.AttentionReason, row.StateSince = mainDecision, decidedAt
			}
		} else {
			c := cards[row.SessionID]
			c.OwnerError = workerror.RecoverableBy(row.TurnErrorKind, row.TurnError) == workerror.RecoverOwner
			changed = ownerattention.Project(row, managed[row.SessionID], c, 0, false) || changed
		}
	}
	if changed {
		foldSessions(list, nil).Apply(list)
	}
}

func (s *Service) ownerCard(ix proto.Interaction) proto.Interaction {
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	if p := s.fleet.interactions[ix.ID]; p != nil && p.ownerMain.SessionID != "" {
		ix.MachineID, ix.SessionID = p.ownerMain.MachineID, p.ownerMain.SessionID
		ix.SessionTitle = "Persona"
		ix.FoldedUnder, ix.FoldedAs, ix.FoldedSide = "", "", ""
	}
	return ix
}
