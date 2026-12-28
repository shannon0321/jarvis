package inbox

import (
	"context"
	"testing"
	"time"
)

// A pushing source is counted by what it calls itself, over the items held: not a connector's, not what a hidden
// merged row holds, and nothing older than asked for.
func TestPushSources(t *testing.T) {
	d, _ := consumedInbox(t, newInboxMemStore(), &planningConsumers{})
	now := time.Now()
	d.mu.Lock() // Ready is still counting what needs the owner
	for _, it := range []*InboxItem{
		{ID: "a1", Source: pushedSource, AccountName: "ci", ArrivedAt: now.Add(-time.Hour)},
		{ID: "a2", Source: pushedSource, AccountName: "ci", ArrivedAt: now.Add(-2 * time.Hour)},
		{ID: "b", Source: pushedSource, AccountName: "alerts", ArrivedAt: now.Add(-48 * time.Hour)},
		{ID: "old", Source: pushedSource, AccountName: "gone", ArrivedAt: now.Add(-8 * 24 * time.Hour)},
		{ID: "member", Source: pushedSource, AccountName: "ci", ArrivedAt: now, MergedInto: "a1"},
		{ID: "github", Source: "github", AccountName: "github", ArrivedAt: now},
	} {
		d.items[it.ID] = it
	}
	d.mu.Unlock()
	got, err := d.PushSources(context.Background(), now.Add(-7*24*time.Hour))
	if err != nil || len(got) != 2 || got[0].Name != "alerts" || got[1].Name != "ci" || got[1].Received != 2 ||
		!got[1].LastAt.Equal(now.Add(-time.Hour)) {
		t.Fatalf("%+v %v", got, err)
	}
}
