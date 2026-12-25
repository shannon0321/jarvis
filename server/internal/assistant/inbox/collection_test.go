package inbox

import (
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
)

func TestCollectionDropsStaleRoundsAndKeepsResultsHeldThroughReadFailures(t *testing.T) {
	t.Parallel()
	h := newInboxHub(t)
	source := func(id string) assistantwire.InboxSource {
		return assistantwire.InboxSource{ID: "test", Name: "Test", Things: []connector.InboxThing{{Thread: id, Last: id, Title: id, At: time.Now()}}}
	}
	held := source("held")
	held.ReadError = "test-failure"
	for _, round := range []assistantwire.InboxRound{
		{Epoch: "first", Seq: 2, Sources: []assistantwire.InboxSource{{ID: "failed", ReadError: "test-failure"}, held}},
		{Epoch: "first", Seq: 1, Sources: []assistantwire.InboxSource{source("stale")}},
		{Epoch: "first", Seq: 2, Sources: []assistantwire.InboxSource{source("duplicate")}},
		{Epoch: "second", Seq: 1, Sources: []assistantwire.InboxSource{source("next")}},
		{Epoch: "legacy-unsequenced", Sources: []assistantwire.InboxSource{source("legacy")}},
	} {
		if err := h.Collect(t.Context(), round); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	for _, item := range h.List(true) {
		got = append(got, item.Title)
	}
	slices.Sort(got)
	want := []string{"held", "legacy", "next"}
	if !slices.Equal(got, want) {
		t.Fatalf("items = %v, want %v", got, want)
	}
}
