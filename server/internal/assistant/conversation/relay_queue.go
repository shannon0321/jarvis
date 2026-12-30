package conversation

import (
	"iter"
	"time"
)

type RelayHoldPolicy struct {
	Presence, DecisionMax, TurnStart, TurnMax, Handover time.Duration
}

type RelayHoldInput struct {
	Due, TurnAt, SpokeAt, DecisionSince                                            time.Time
	OwnerInput, TurnArmed, TurnWorking, MidTurn, BypassPresence, Present, Decision bool
	// HandingOver: the conversation is being replaced by its next segment, which takes what is not the owner's.
	HandingOver bool
}

// RelayHold gives owner input priority over notices while respecting the maximum delay for decisions.
func RelayHold(now time.Time, policy RelayHoldPolicy, input RelayHoldInput) (wait time.Duration, turnExpired bool) {
	if input.HandingOver {
		return policy.Handover, false
	}
	if !input.Due.IsZero() && input.Due.After(now) {
		return input.Due.Sub(now), false
	}
	if input.OwnerInput {
		return 0, false
	}
	if input.TurnArmed && !(input.MidTurn && input.TurnWorking) {
		limit := policy.TurnStart
		if input.TurnWorking {
			limit = policy.TurnMax
		}
		if wait := input.TurnAt.Add(limit).Sub(now); wait > 0 {
			return wait, false
		}
		// Expiry releases the owner turn immediately, even while the presence window is still open.
		return 0, true
	}
	if input.BypassPresence || !input.Present {
		return 0, false
	}
	until := input.SpokeAt.Add(policy.Presence)
	if input.Decision {
		if latest := input.DecisionSince.Add(policy.DecisionMax); latest.Before(until) {
			until = latest
		}
	}
	return max(until.Sub(now), 0), false
}

type RelayCandidate struct {
	Rank  int
	Wait  time.Duration
	Stuck bool
}

// PickRelay takes the first ready relay at the highest priority, leaving a stuck relay until no other relay is ready.
func PickRelay(candidates iter.Seq2[int, RelayCandidate]) (int, time.Duration) {
	selected, stuck, rank := -1, -1, 0
	var wait time.Duration
	for i, candidate := range candidates {
		if candidate.Wait > 0 {
			if wait == 0 || candidate.Wait < wait {
				wait = candidate.Wait
			}
			continue
		}
		if candidate.Stuck && stuck < 0 {
			stuck = i
			continue
		}
		if selected < 0 || candidate.Rank < rank {
			selected, rank = i, candidate.Rank
		}
	}
	if selected < 0 {
		selected = stuck
	}
	if selected >= 0 {
		wait = 0
	}
	return selected, wait
}
