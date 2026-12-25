package inbox

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/connector"
)

// An older item moved back ("Move back") while a newer one of the same thread is open: the newer one gathers what comes
// next, every collection; the older one keeps what it held (map order picked either before, and the older one
// became a copy of the newer, #3796).
func TestReopenedItemDoesNotTakeTheThread(t *testing.T) {
	now := time.Now()

	t.Run("connector", func(t *testing.T) {
		for range 30 {
			b := newInbox()
			old := &InboxItem{ID: "gh:old", Source: "github", UpdatedAt: now.Add(-2 * time.Hour), Last: "m1", Count: 1,
				Connector: &InboxConnector{Thread: "t1"}}
			cur := &InboxItem{ID: "gh:new", Source: "github", UpdatedAt: now.Add(-time.Hour), Last: "m2", Count: 1,
				Connector: &InboxConnector{Thread: "t1"}}
			b.items[old.ID], b.items[cur.ID] = old, cur
			b.applyConnector("github", "GitHub", []connector.InboxThing{{Thread: "t1", Last: "m3", At: now}}, now)
			if old.Last != "m1" || old.Count != 1 || cur.Last != "m3" || cur.Count != 2 {
				t.Fatalf("moved-back at %q (%d), newer at %q (%d); want m1 (1), m3 (2)", old.Last, old.Count, cur.Last, cur.Count)
			}
		}
	})
}
