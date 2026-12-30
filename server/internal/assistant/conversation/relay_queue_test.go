package conversation

import (
	"slices"
	"testing"
	"time"
)

func TestRelaySelectionLeavesFailedHeadBehindAnotherReadyRelay(t *testing.T) {
	t.Parallel()
	candidates := []RelayCandidate{{Rank: 0, Stuck: true}, {Rank: 1, Wait: time.Minute}, {Rank: 2}, {Rank: 2}}
	if id, wait := PickRelay(slices.All(candidates)); id != 2 || wait != 0 {
		t.Fatalf("selection = (%d, %v), want first ready peer at index 2", id, wait)
	}
	if id, wait := PickRelay(slices.All(candidates[:2])); id != 0 || wait != 0 {
		t.Fatalf("selection = (%d, %v), want failed head once all other relays wait", id, wait)
	}
	if id, wait := PickRelay(slices.All(candidates[1:2])); id != -1 || wait != time.Minute {
		t.Fatalf("selection = (%d, %v), want an owner-presence wait", id, wait)
	}
}

func TestRelayHoldWaitsOutAHandoverFirst(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)
	policy := RelayHoldPolicy{Handover: time.Second}
	for name, input := range map[string]RelayHoldInput{
		"nothing else holds": {},
		"not due yet":        {Due: now.Add(time.Hour)},
		"mid-turn notice":    {TurnArmed: true, TurnWorking: true, MidTurn: true, TurnAt: now},
		"expired owner turn": {TurnArmed: true, TurnAt: now.Add(-time.Hour)},
		"native follow-up":   {OwnerInput: true},
	} {
		input.HandingOver = true
		if wait, expired := RelayHold(now, policy, input); wait != time.Second || expired {
			t.Errorf("%s: wait=%v expired=%t", name, wait, expired)
		}
	}
}

func TestRelayHoldExpiresOwnerTurnBeforePresence(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)
	policy := RelayHoldPolicy{Presence: 2 * time.Minute, DecisionMax: 5 * time.Minute, TurnStart: time.Minute, TurnMax: 30 * time.Minute}
	input := RelayHoldInput{TurnAt: now.Add(-time.Minute), TurnArmed: true, SpokeAt: now.Add(-time.Minute), Present: true}
	if wait, expired := RelayHold(now.Add(-time.Second), policy, input); wait != time.Second || expired {
		t.Fatalf("before limit: wait=%v expired=%t", wait, expired)
	}
	if wait, expired := RelayHold(now, policy, input); wait != 0 || !expired {
		t.Fatalf("at limit: wait=%v expired=%t", wait, expired)
	}
}
