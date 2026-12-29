package sessions

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const offlineCacheTTL = 20 * time.Second

// OfflineCache snapshots discovered rows across reconnects.
// Its owner serializes discovery, reads and invalidation with the same lock.
type OfflineCache struct {
	key  string
	at   time.Time
	rows []proto.Session
}

func (c *OfflineCache) Append(clock Clock, key string, dst []proto.Session, live map[string]bool, scan func() []proto.Session) []proto.Session {
	if c.key != key || clock.Now().Sub(c.at) > offlineCacheTTL {
		c.key, c.at, c.rows = key, clock.Now(), scan()
	}
	for _, row := range c.rows {
		if !live[row.SessionID] {
			dst = append(dst, row)
		}
	}
	return dst
}

func (c *OfflineCache) Invalidate() { c.at = time.Time{} }

// RuntimeOfflineKey identifies every input that determines a cached offline runtime row's merged projection.
type RuntimeOfflineKey struct {
	ConnSerial       int
	RowVersion       uint64
	StateVersion     uint64
	Transcript       string
	AgyRoot          string
	AgyConv          string
	Mode             string
	ModeAt           int64
	Effort           string
	EffortAt         int64
	RowIDsGen        uint64
	ControllerDriven bool
	RunnerDriven     bool
	RunnerStale      bool
	CompactionState  string
	CompactionError  string
	CompactionStart  int64
	CompactionEnd    int64
}

// RuntimeOfflineEntry holds one cached offline runtime row, the transcript/alias IDs it hides from resting scans, and
// its precomputed fork support so subsequent list builds skip disk transcript lookups.
type RuntimeOfflineEntry struct {
	Key            RuntimeOfflineKey
	Row            proto.Session
	Hidden         []string
	Forkable       bool
	TranscriptPath string // scoped path for in-memory turn snapshots on cache hits
}

// RuntimeOfflineCache caches merged offline runtime rows under the same TTL and scope key as OfflineCache.
// Its owner serializes reads, updates and invalidation with the same lock.
type RuntimeOfflineCache struct {
	key     string
	at      time.Time
	entries map[string]RuntimeOfflineEntry
}

func (c *RuntimeOfflineCache) Lookup(clock Clock, key, id string, sig RuntimeOfflineKey) (RuntimeOfflineEntry, bool) {
	if c.key != key || clock.Now().Sub(c.at) > offlineCacheTTL {
		c.entries = nil
		return RuntimeOfflineEntry{}, false
	}
	e, ok := c.entries[id]
	if !ok || e.Key != sig {
		return RuntimeOfflineEntry{}, false
	}
	return e, true
}

func (c *RuntimeOfflineCache) Put(clock Clock, key, id string, entry RuntimeOfflineEntry) {
	now := clock.Now()
	if c.key != key || now.Sub(c.at) > offlineCacheTTL || c.entries == nil {
		c.key, c.at, c.entries = key, now, make(map[string]RuntimeOfflineEntry)
	}
	c.entries[id] = entry
}

func (c *RuntimeOfflineCache) Invalidate() {
	c.at = time.Time{}
	c.entries = nil
}
