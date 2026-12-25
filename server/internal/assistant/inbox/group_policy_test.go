package inbox

import (
	"fmt"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/connector"
)

// Noise is one event per atom: the noise a batch opens joins the conversation's open noise event (one event for it
// all when there is none), and a noise event never takes what is sorted higher.
func TestInboxNoiseOneEventPerAtom(t *testing.T) {
	t.Parallel()
	items := map[string]GroupCandidate{"n1": {ID: "n1", Tier: string(connector.TierNoise), Connector: "lark", Thread: "chat:g", Open: true}}
	plan := &Grouping{Model: true, Events: []Assignment{
		{Messages: []string{"m1"}, Tier: string(connector.TierNoise), Title: "广告"},
		{Messages: []string{"m2"}, Tier: string(connector.TierNoise), Title: "又一条广告"},
		{Existing: "n1", Messages: []string{"m3"}, Tier: string(connector.TierAction), Title: "有人问你"},
		{Messages: []string{"m4"}, Tier: string(connector.TierFYI), Title: "进展"},
	}}
	foldNoise("lark", "chat:g", plan, items)
	if len(plan.Events) != 3 {
		t.Fatalf("events: %+v", plan.Events)
	}
	if e := plan.Events[0]; e.Existing != "n1" || len(e.Messages) != 2 {
		t.Fatalf("noise into the open noise event: %+v", e)
	}
	if e := plan.Events[1]; e.Existing != "" || e.Tier != string(connector.TierAction) {
		t.Fatalf("not escalated into the noise event: %+v", e)
	}
	// Another conversation has no noise event yet: its noise is one new event.
	plan = &Grouping{Model: true, Events: []Assignment{{Messages: []string{"a"}, Tier: string(connector.TierNoise)}, {Messages: []string{"b"}, Tier: string(connector.TierNoise)}}}
	foldNoise("lark", "chat:other", plan, items)
	if len(plan.Events) != 1 || plan.Events[0].Existing != "" || len(plan.Events[0].Messages) != 2 {
		t.Fatalf("one new noise event: %+v", plan.Events)
	}
}

// Noise folding leaves every plan entry aimed at a done event alone: it neither absorbs those messages nor redirects
// them to a new event, while unrelated new noise still folds into the conversation's open noise event.
func TestInboxGroupFoldNoiseSkipsDoneEvents(t *testing.T) {
	t.Parallel()
	items := make(map[string]GroupCandidate)
	add := func(id string, done bool, tier string) {
		items[id] = GroupCandidate{ID: id, Tier: tier, Connector: "lark", Thread: "chat:F1", Open: !done}
	}
	add("open-noise", false, string(connector.TierNoise))
	add("done-noise", true, string(connector.TierNoise))
	add("done-action", true, string(connector.TierAction))
	add("done-noise-high", true, string(connector.TierNoise))
	plan := &Grouping{Events: []Assignment{
		{Existing: "done-noise", Messages: []string{"m1"}, Tier: string(connector.TierNoise)},
		{Messages: []string{"m2"}, Tier: string(connector.TierNoise)},
		{Existing: "done-action", Messages: []string{"m3"}, Tier: string(connector.TierNoise)},
		{Existing: "done-noise-high", Messages: []string{"m4"}, Tier: string(connector.TierAction)},
	}}
	foldNoise("lark", "chat:F1", plan, items)

	if len(plan.Events) != 4 {
		t.Fatalf("folded plan %+v", plan.Events)
	}
	for i, id := range []string{"done-noise", "open-noise", "done-action", "done-noise-high"} {
		if plan.Events[i].Existing != id || len(plan.Events[i].Messages) != 1 || plan.Events[i].Messages[0] != fmt.Sprintf("m%d", i+1) {
			t.Errorf("plan %d %+v, want only %s's own message", i, plan.Events[i], id)
		}
	}
}
