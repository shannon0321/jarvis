package harness

import (
	"context"
	"sync"
)

// DeferredInputs owns sends acknowledged as queued before they reach a runtime.
// Withdrawal and claiming an input for delivery share one linearization point.
type DeferredInputs struct {
	mu      sync.Mutex
	waiting map[*deferredInput]context.CancelFunc
}
type deferredInput struct {
	book    *DeferredInputs
	session string
}
type deferredKey struct{}

// Schedule registers before returning a queue receipt. A send may outlive
// the caller but it must claim its place before writing to the session.
func (q *DeferredInputs) Schedule(parent context.Context, id string, send func(context.Context)) {
	in := &deferredInput{book: q, session: id}
	ctx, cancel := context.WithCancel(context.WithValue(context.WithoutCancel(parent), deferredKey{}, in))
	q.mu.Lock()
	if q.waiting == nil {
		q.waiting = make(map[*deferredInput]context.CancelFunc)
	}
	q.waiting[in] = cancel
	q.mu.Unlock()
	go func() {
		defer cancel()
		defer in.claim()
		send(ctx)
	}()
}

func (in *deferredInput) claim() bool {
	q := in.book
	q.mu.Lock()
	defer q.mu.Unlock()
	_, ok := q.waiting[in]
	delete(q.waiting, in)
	return ok
}

// ClaimDeferred is a no-op for synchronous input.
func ClaimDeferred(ctx context.Context) bool {
	in, ok := ctx.Value(deferredKey{}).(*deferredInput)
	return !ok || in.claim()
}

func (q *DeferredInputs) Withdraw(id string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	count := 0
	for in, cancel := range q.waiting {
		if in.session == id {
			delete(q.waiting, in)
			cancel()
			count++
		}
	}
	return count
}

// AddWithdrawn combines node and runtime counts after the stop returns.
func AddWithdrawn(result *any, n int) {
	if m, ok := (*result).(map[string]any); ok && n > 0 {
		native, _ := m["cancelled_queued"].(int)
		m["cancelled_queued"] = native + n
	}
}
