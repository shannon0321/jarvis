package supervision

import (
	"context"
	"sync"
)

// Reply is what an Agent said last: all of it, "" where not all can be had, and the path of the page that opens at it.
type Reply struct{ Text, Link string }

// ReadReplies puts the whole last reply of each worker that stopped into its pending signal, which until then has the
// first words a session list shows, and where it is. Whoever is told of a stop acts on that reply: given a part of it,
// they spend a round over their whole context on reading the rest. A closeout tells what a supervisor Agent found; of the
// worker's reply it has the place alone. A reply that cannot be read now stays as the list had it, and is read again with
// the next digest while the signal waits. The reads run together, without mu.
func (b *Queue[S]) ReadReplies(ctx context.Context, mu sync.Locker, read func(ctx context.Context, stop Signal) Reply) {
	mu.Lock()
	var stops []S
	for _, g := range b.Pending {
		v := g.SignalValue()
		if v.Kind == "worker_stopped" && v.Session != "" && !v.Handoff && !v.Whole || v.Kind == MainCloseout && v.ReplyLink == "" {
			stops = append(stops, g)
		}
	}
	mu.Unlock()
	var wg sync.WaitGroup
	for _, g := range stops {
		wg.Go(func() {
			id, stop := g.QueueID(), g.SignalValue()
			reply := read(ctx, stop)
			if reply == (Reply{}) {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			cur, waits := b.Pending[id]
			if !waits || cur.SignalValue().Key != stop.Key {
				return // told, taken back or replaced by a later stop meanwhile
			}
			v := cur.SignalValue()
			v.ReplyLink = reply.Link
			if reply.Text != "" && v.Kind != MainCloseout {
				v.Detail, v.Whole = reply.Text, true
			}
			b.Pending[id] = cur.WithSignal(v)
		})
	}
	wg.Wait()
}
