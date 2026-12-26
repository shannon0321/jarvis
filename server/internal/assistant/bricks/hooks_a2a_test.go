package bricks

import (
	"slices"
	"strings"
	"testing"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
)

// Refusing or questioning a send only narrows; refusing an external Agent's report keeps its news from whoever asked,
// so it waits on the owner's card, and the card says so.
func TestA2ARulesWaitOnTheCardWhereTheyHoldNewsBack(t *testing.T) {
	r := newHookRig(t)
	for _, rule := range []string{
		`{"id":"no-secrets","event":"A2ASend","match":{"text_regex":"secret"},"handler":{"type":"declarative","action":"deny"}}`,
		`{"id":"deploys","event":"A2ASend","match":{"peer_kinds":["internal"]},"handler":{"type":"declarative","action":"ask_owner"}}`,
	} {
		if got := r.set(rule); len(got.Saved) != 1 || len(r.cards) != 0 {
			t.Fatalf("a narrowing send rule: %+v, %d cards", got, len(r.cards))
		}
	}
	const report = `{"id":"no-injections","event":"A2AReceived","match":{"peer_kinds":["external"],"text_regex":"ignore"},` +
		`"handler":{"type":"declarative","action":"deny"}}`
	dry := r.report(`{"action":"set","key":"hooks","dry_run":true,"value":` + report + `}`)
	if dry.RequiresApproval == nil || !*dry.RequiresApproval || !slices.Equal(dry.Reasons, []hookReason{{ID: "no-injections", Why: whyCutsOff}}) {
		t.Fatalf("dry run %+v", dry)
	}
	if res := r.call(`{"action":"set","key":"hooks","value":` + report + `}`); res.IsError || res.Content[0].Text != approvalops.WaitingText {
		t.Fatalf("saved without the card: %+v", res)
	}
	if summary := r.cards[0].ix.Summary; !strings.Contains(summary, "A2AReceived") ||
		!strings.Contains(summary, "refuses matching reports from external Agents") {
		t.Fatalf("card %q", summary)
	}
	if _, err := r.answer(true); err != nil {
		t.Fatal(err)
	}
	if _, in := r.rules()["no-injections"]; !in {
		t.Fatal("allowed, and not in force")
	}
	// Taking the guard away waits on the card too, and so does a handler that reads each send.
	cards := len(r.cards)
	if res := r.call(`{"action":"remove","key":"hooks","id":"no-injections"}`); res.Content[0].Text != approvalops.WaitingText {
		t.Fatalf("removed without the card: %+v", res)
	}
	if res := r.call(`{"action":"set","key":"hooks","value":{"id":"log","event":"A2ASend","mode":"observe",` +
		`"handler":{"type":"command","command":["/usr/local/bin/log"]}}}`); res.Content[0].Text != approvalops.WaitingText ||
		len(r.cards) != cards+2 {
		t.Fatalf("a command saved without the card: %+v, %d cards", res, len(r.cards))
	}
}
