package assistant

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistant/askroute"
	"github.com/shannon0321/jarvis/server/internal/assistant/effectgate"
)

// standingVocabulary is what a card's intent may name (askroute.StandingIntent.Actions): the actions a standing grant
// covers, then those that need none.
var standingVocabulary = []string{effectgate.Merge, effectgate.Push, effectgate.DeployTest, effectgate.DeployProduction,
	effectgate.Send, effectgate.Delete, effectgate.Spend, effectgate.Read, effectgate.Verify, effectgate.Edit}

// standingIntents reads ask_escalate's standing: Main's alone, for cards this call hands to the owner (ids), each naming
// actions of the vocabulary.
func standingIntents(args json.RawMessage, main bool, ids []string) (map[string]askroute.StandingIntent, error) {
	intents, err := askroute.ReadStandingIntents(args)
	if err != nil || len(intents) == 0 {
		return nil, err
	}
	if !main {
		return nil, errors.New("standing is Main's to give when it hands cards to the owner: escalate without it")
	}
	for id, intent := range intents {
		if !slices.Contains(ids, id) {
			return nil, fmt.Errorf("standing names %s, which is not a card of this task waiting with you", id)
		}
		if len(intent.Actions) == 0 {
			return nil, fmt.Errorf("standing for %s names no actions", id)
		}
		for _, action := range intent.Actions {
			if !slices.Contains(standingVocabulary, action) {
				return nil, fmt.Errorf("standing for %s: unknown action %q; actions are %s", id, action, strings.Join(standingVocabulary, ", "))
			}
		}
	}
	return intents, nil
}

// standingCovers: grant covers every one of actions and at least one needs it. Reading, verifying and editing need no
// grant; an irreversible action needs one marked reversible (effectgate.GrantCovers); any other is never covered.
func standingCovers(grant StandingAuthorization, actions []string) bool {
	covered := false
	for _, action := range actions {
		switch action {
		case effectgate.Read, effectgate.Verify, effectgate.Edit:
			continue
		}
		if !effectgate.GrantCovers(grant.Actions, grant.Reversible, action) {
			return false
		}
		covered = true
	}
	return covered
}

// standingAnswered gives the owner's standing authorizations the cards Main named an intent for before the owner hears
// of them, and returns the ids of those they answered. A card leaves its route for that, as one handed to the owner
// does (a standing answer is the owner's, not an adjudicator's), and returns to it when none covers it.
func (s *Service) standingAnswered(ids []string, intents map[string]askroute.StandingIntent) []string {
	var answered []string
	for _, id := range ids {
		intent, ok := intents[id]
		if !ok {
			continue
		}
		s.fleet.mu.Lock()
		p := s.fleet.interactions[id]
		if p == nil || p.claimed || p.told || p.route == nil || p.mcpWorker {
			s.fleet.mu.Unlock()
			continue
		}
		route, delegating, held := p.route, p.ix.Delegating, p.ix.SupervisorPending
		p.route, p.ix.Delegating, p.ix.SupervisorPending = nil, false, false
		ix := p.ix
		s.fleet.mu.Unlock()
		if s.approveStandingInteraction(ix, intent) {
			answered = append(answered, id)
			continue
		}
		s.fleet.mu.Lock()
		if s.fleet.interactions[id] == p && !p.claimed && !p.told && p.route == nil {
			p.route, p.ix.Delegating, p.ix.SupervisorPending = route, delegating, held
		}
		s.fleet.mu.Unlock()
	}
	return answered
}
