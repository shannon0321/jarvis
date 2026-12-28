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

func TestRuntimeOfflineCacheKeysScopeAndExpiry(t *testing.T) {
	t.Parallel()
	clock := &fakeClock{at: time.Unix(2000, 0)}
	var cache RuntimeOfflineCache
	key := RuntimeOfflineKey{ConnSerial: 1, RowVersion: 1, StateVersion: 2, Transcript: "t1"}
	entry := RuntimeOfflineEntry{Key: key, Row: proto.Session{SessionID: "r1", Title: "Cached"}, Hidden: []string{"t1"}, Forkable: true}
	cache.Put(clock, "home", "r1", entry)

	got, ok := cache.Lookup(clock, "home", "r1", key)
	if !ok || got.Row.Title != "Cached" || !got.Forkable || len(got.Hidden) != 1 {
		t.Fatalf("hit = %+v, %v", got, ok)
	}
	if _, ok := cache.Lookup(clock, "home", "r1", RuntimeOfflineKey{ConnSerial: 1, RowVersion: 2, StateVersion: 2, Transcript: "t1"}); ok {
		t.Fatal("row version bump must miss")
	}
	if _, ok := cache.Lookup(clock, "other", "r1", key); ok {
		t.Fatal("scope change must miss")
	}
	cache.Put(clock, "home", "r1", entry)
	clock.at = clock.at.Add(21 * time.Second)
	if _, ok := cache.Lookup(clock, "home", "r1", key); ok {
		t.Fatal("expired entry must miss")
	}
}
