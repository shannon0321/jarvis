package node

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// What a resident node tells the manager goes out in order, and nobody who tells it waits out a lost connection
// (#10663, #10829's review). While the transport is lost nothing is written until the manager resumes it, for up to a
// minute. An agent waits on every hook; the session state's writes hold a lock each hook takes
// (sessions.State.persistMu); and what a runner says is taken on the one reader of its connection
// (RuntimeHost.event), with its sessions' turns behind it.

// tellWait bounds how long tell waits for its event to be written: a working connection writes it at once, so what the
// caller does next (a hook asks the phone for a card) reaches the manager after it, as when it wrote the event itself.
var tellWait = time.Second

// outbox is events on their way to the manager and their one sender, running while there is something to send.
type outbox struct {
	mu      sync.Mutex
	queue   []*outEvent
	sending chan struct{} // closed when the sender returns; nil while none runs
}

// outEvent is one event on its way.
type outEvent struct {
	peer   *rpc.Peer // whose it is: a runtime's outbox goes on from one connection of the manager to the next
	name   string
	params any
	failed func(error)   // told why it was not written
	done   chan struct{} // closed once it was written, or failed was told
}

// tell sends the manager an event behind those o still holds. It returns once the event is written, after tellWait at
// most; at once while the transport is lost: the event goes when the manager resumes the connection, or failed is told
// that it ended first. nil: the event was written here, or never will be.
func (n *Node) tell(o *outbox, name string, params any, failed func(error)) *outEvent {
	if failed == nil {
		failed = func(error) {}
	}
	if n.resumeWindow <= 0 { // its connection ends with its transport: written here, as it always was
		if err := n.peer.Notify(name, params); err != nil {
			failed(err)
		}
		return nil
	}
	if _, encoded := params.(json.RawMessage); !encoded { // now: what they refer to may change before they go
		b, err := json.Marshal(params)
		if err != nil {
			failed(err)
			return nil
		}
		params = rpc.Marshaled(b)
	}
	e := &outEvent{peer: n.peer, name: name, params: params, failed: failed, done: make(chan struct{})}
	o.add(e)
	select {
	case <-n.peer.Done(): // the connection ended: nothing waits any more, and what failed does is done before tell returns
	default:
		if n.peer.Lost() {
			return e
		}
	}
	select {
	case <-e.done:
	case <-time.After(tellWait):
	}
	return e
}

// add queues e behind the events before it, starting the sender if none runs.
func (o *outbox) add(e *outEvent) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.queue = append(o.queue, e)
	if o.sending == nil {
		o.sending = make(chan struct{})
		go o.send(o.sending)
	}
}

// send writes the queued events one after the other, waiting through a lost transport for the manager to resume it.
func (o *outbox) send(done chan struct{}) {
	defer close(done)
	for {
		o.mu.Lock()
		if len(o.queue) == 0 {
			o.sending = nil
			o.mu.Unlock()
			return
		}
		e := o.queue[0]
		o.queue = o.queue[1:]
		o.mu.Unlock()
		if err := e.peer.Notify(e.name, e.params); err != nil {
			e.failed(err)
		}
		close(e.done)
	}
}

// wait waits, at most d, for the sender to be done: once the connection ended, so that what it could not send is kept
// before the next connection's Node looks for it.
func (o *outbox) wait(d time.Duration) {
	o.mu.Lock()
	done := o.sending
	o.mu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(d):
	}
}

// keepHookEvent puts a hook's event the connection never wrote in the spool, as standby keeps one (spool_standby.go), for
// the next connection's Node to replay (spool_replay.go): req is the hook as it came (hookCall.sent), at when it did.
func (n *Node) keepHookEvent(req sockRequest, in hookInput, at time.Time) {
	if n.spool == nil || !spooled(in, req) {
		return
	}
	if dropped, err := n.spool.add(spoolEntry{ID: identity.NewUUID(), At: at.UTC(), Kind: "hook", Request: req}); err != nil {
		n.logger.Printf("spool: keep a hook event: %v", err)
	} else if dropped > 0 {
		n.logger.Printf("spool: full, dropped the %d oldest", dropped)
	}
}

// hookCall is one hook's request on its way through handleHook: as it came on node.sock, before serveSock resolved its
// session and pane (what the spool keeps of its event; the replay resolves it again), and its event once queued, which a
// card the same hook asks for waits behind (afterHookEvent).
type hookCall struct {
	sent  sockRequest
	event atomic.Pointer[outEvent]
}

type hookCallKey struct{}

// withHookCall carries sent, a hook's request as it came, through its handling.
func withHookCall(ctx context.Context, sent sockRequest) context.Context {
	return context.WithValue(ctx, hookCallKey{}, &hookCall{sent: sent})
}

func hookCallOf(ctx context.Context) *hookCall {
	hc, _ := ctx.Value(hookCallKey{}).(*hookCall)
	return hc
}

// afterHookEvent waits until the event of the hook ctx belongs to was written, kept or dropped: a card the hook asks
// for then reaches the manager after it, whichever lane each goes on and however long the connection waited to be
// resumed, as when the hook wrote its event itself (#10829's review). A call that is not a hook's, or a hook that
// queued no event, does not wait.
func afterHookEvent(ctx context.Context) {
	hc := hookCallOf(ctx)
	if hc == nil {
		return
	}
	if e := hc.event.Load(); e != nil {
		select {
		case <-e.done:
		case <-ctx.Done():
		}
	}
}
