package sessions

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// OfflineCache snapshots discovered rows across reconnects.
// Its owner serializes discovery, reads and invalidation with the same lock.
type OfflineCache struct {
	key  string
	at   time.Time
	rows []proto.Session
}

func (c *OfflineCache) Append(clock Clock, key string, dst []proto.Session, live map[string]bool, scan func() []proto.Session) []proto.Session {
	if c.key != key || clock.Now().Sub(c.at) > 20*time.Second {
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
