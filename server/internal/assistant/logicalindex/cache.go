// Package logicalindex caches immutable read projections. Execution and
// authorization always consult the store directly.
package logicalindex

import (
	"context"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

type Store interface {
	LogicalConversations(context.Context) ([]managerstore.LogicalConversation, error)
}

type Index = map[[2]string]*managerstore.LogicalConversation
type Cache struct {
	mu         sync.Mutex
	generation uint64
	at         time.Time
	rows       []managerstore.LogicalConversation
	index      Index
	loading    chan struct{}
}

func (c *Cache) Invalidate() {
	c.mu.Lock()
	c.generation++
	c.index, c.rows, c.loading = nil, nil, nil
	c.mu.Unlock()
}

// Generation returns the monotonic invalidation counter for the cached index.
func (c *Cache) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

func (c *Cache) Read(ctx context.Context, st Store, now func() time.Time) ([]managerstore.LogicalConversation, Index, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		at := now()
		c.mu.Lock()
		if c.index != nil && at.Sub(c.at) < time.Second {
			rows, index := c.rows, c.index
			c.mu.Unlock()
			return rows, index, nil
		}
		if done := c.loading; done != nil {
			c.mu.Unlock()
			select {
			case <-done:
				continue
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			}
		}
		gen, done := c.generation, make(chan struct{})
		c.loading = done
		c.mu.Unlock()

		rows, err := st.LogicalConversations(ctx)
		var index Index
		if err == nil {
			index = make(Index, len(rows))
			for i := range rows {
				r := &rows[i]
				for _, s := range r.Segments {
					index[[2]string{s.MachineID, s.SessionID}] = r
				}
			}
			// Direct keys take precedence over conflicting historical aliases.
			for i := range rows {
				r := &rows[i]
				index[[2]string{r.MachineID, r.SessionID}] = r
			}
		}
		at = now()
		c.mu.Lock()
		close(done)
		if gen != c.generation {
			c.mu.Unlock()
			continue
		}
		c.loading = nil
		if err == nil {
			c.rows, c.index, c.at = rows, index, at
		}
		c.mu.Unlock()
		return rows, index, err
	}
}
