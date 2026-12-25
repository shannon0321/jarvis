package sessions

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestOfflineCacheUsesScopeAndDoesNotChangeCachedRows(t *testing.T) {
	t.Parallel()
	clock := &fakeClock{at: time.Unix(2000, 0)}
	var cache OfflineCache
	scans := 0
	scan := func() []proto.Session {
		scans++
		return []proto.Session{{SessionID: "offline"}, {SessionID: "live"}}
	}
	rows := cache.Append(clock, "home", nil, map[string]bool{"live": true}, scan)
	if scans != 1 || len(rows) != 1 {
		t.Fatalf("offline-only rows = %v after %d scans", rows, scans)
	}
	rows[0].SetParentAgentID("local")
	rows = cache.Append(clock, "home", rows[:0], nil, scan)
	if scans != 1 || len(rows) != 2 || rows[0].ParentAgentID() != "" {
		t.Fatalf("cached scan was modified: %v after %d scans", rows, scans)
	}
	cache.Append(clock, "other", nil, nil, scan)
	cache.Invalidate()
	cache.Append(clock, "other", nil, nil, scan)
	clock.at = clock.at.Add(21 * time.Second)
	cache.Append(clock, "other", nil, nil, scan)
	if scans != 4 {
		t.Fatalf("scope change, invalidation and expiry should each rescan, got %d scans", scans)
	}
}
