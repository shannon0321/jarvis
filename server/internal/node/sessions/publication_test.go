package sessions

import (
	"sync"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestRevisionIndexDropsReplacedSessions(t *testing.T) {
	t.Parallel()
	d := New(Dependencies{NodeLock: &sync.Mutex{}, ListKey: func(list []proto.Session, _ int) string {
		return list[0].SessionID
	}})
	list := []proto.Session{{SessionID: "first", Rev: 9}, {SessionID: "other", Rev: 7}}
	if change, revs := d.TrackInventory(list, true); !change || len(revs) != 2 {
		t.Fatalf("initial list: changed=%v, revs=%v", change, revs)
	}
	if change, revs := d.TrackInventory(list, false); change || revs != nil {
		t.Fatalf("unchanged list: changed=%v, revs=%v", change, revs)
	}
	list[1].Rev++
	if change, revs := d.TrackInventory(list, false); change || len(revs) != 1 || revs["other"] != 8 {
		t.Fatalf("revision update: changed=%v, revs=%v", change, revs)
	}
	for _, id := range []string{"second", "first"} {
		list[0].SessionID = id
		if change, revs := d.TrackInventory(list, false); !change || len(revs) != 1 || revs[id] != 9 {
			t.Fatalf("replaced session %s: changed=%v, revs=%v", id, change, revs)
		}
	}
}
