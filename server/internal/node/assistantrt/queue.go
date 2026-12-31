package assistantrt

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// A Persona conversation's queue (#4342). A message to a headless claude that is busy waits in Claude Code's own
// queue until its next step takes it in (mid-turn) or its turn ends. Its transcript notes the wait with no words
// (queue-operation enqueue without content, unlike a terminal's), so the node follows its stdout instead: every user
// message goes in with an id of the node's, and Claude Code's command_lifecycle says what became of that id
// (queued, started, cancelled, completed). The ones queued and not started yet are the session's Queued, shown above
// the composer as an Agent's typed-ahead input is (proto.Session.Queued).
//
// The queue strip's actions reach them over stream-json, not keys (an Agent's are keys in its pane, queue.go):
//   - take back, delete, move: cancel_async_message drops a waiting message by its id (cancelled false: it was
//     taken in meanwhile, and stays where it went); moved ones are written again in the new order, with new ids.
//   - send now: an interrupt with send_now, Claude Code's own send-now: the waiting messages reach the model at once,
//     whatever the turn was doing goes to the background or stops ("stopped"), and they start the next request.
//
// Measured on Claude Code 2.1.322. One that sends no command_lifecycle shows no queue, as before; one without these
// control requests answers them with an error, which the strip shows.

// Input is one user message written to claude: its id, what the user wrote and the message's content
// (one-off context, any images, the words) to write it again.
type Input struct {
	Outcome func(cancelled bool) `json:"-"`
	id      string
	Text    string
	Images  []proto.Image
	Content []map[string]any
	queued  bool      // Claude Code said it queued it, and has not started it yet
	at      time.Time // when it was written
}

// inputKeep is how long a message whose lifecycle never comes (a Claude Code without command_lifecycle,
// or one that started it before saying anything) is remembered; one it queued is kept until it says more.
const inputKeep = time.Minute

// InputQueue tracks the messages waiting in the process and messages whose receipt is still outstanding.
// The zero value is ready to use.
type InputQueue struct {
	mu        sync.Mutex
	written   []Input
	lifecycle bool
}

// Write writes in as a user message with a new id and remembers it until Claude says what became of it. It is
// remembered before it is written: Claude Code says it queued it within a millisecond (measured on 2.1.322), and the
// reader drops a lifecycle line of an id it does not know. A message whose write failed is forgotten again.
func (q *InputQueue) Write(in Input, id string, now time.Time, write func([]byte) error) error {
	in.id, in.queued, in.at = id, false, now
	line, _ := json.Marshal(map[string]any{"type": "user", "uuid": in.id,
		"message": map[string]any{"role": "user", "content": in.Content}})
	q.mu.Lock()
	q.written = slices.DeleteFunc(q.written, func(w Input) bool { return !w.queued && now.Sub(w.at) > inputKeep })
	q.written = append(q.written, in)
	q.mu.Unlock()
	if err := write(line); err != nil {
		q.mu.Lock()
		q.written = slices.DeleteFunc(q.written, func(w Input) bool { return w.id == in.id })
		q.mu.Unlock()
		return err
	}
	return nil
}

// Observe applies a command_lifecycle line: queued marks the message as waiting, any later state forgets
// it. It returns whether the visible queue changed.
func (q *InputQueue) Observe(id, state string) (bool, func(cancelled bool)) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.lifecycle = true
	for i, w := range q.written {
		if w.id != id {
			continue
		}
		if state == "queued" {
			q.written[i].queued = true
			return !w.queued, nil
		}
		q.written = slices.Delete(q.written, i, i+1)
		if state == "started" || state == "completed" {
			return w.queued, w.Outcome
		}
		return w.queued, nil
	}
	return false, nil
}

// queued snapshots the acknowledged waiting messages in their original order.
func (q *InputQueue) queued() []Input {
	q.mu.Lock()
	defer q.mu.Unlock()
	var out []Input
	for _, w := range q.written {
		if w.queued {
			out = append(out, w)
		}
	}
	return out
}

// queuedTexts are the words the queue strip shows: what the user wrote ("" for photos alone, which the apps label).
func queuedTexts(q []Input) []string {
	if len(q) == 0 {
		return nil
	}
	out := make([]string, len(q))
	for i, w := range q {
		out[i] = w.Text
	}
	return out
}

// Texts returns the queue as shown in the conversation.
func (q *InputQueue) Texts() []string { return queuedTexts(q.queued()) }

// HoldsInput reports whether the process may still own a written input. A peer that
// has never reported lifecycle events gives no evidence for an unacknowledged write.
func (q *InputQueue) HoldsInput(now time.Time) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return slices.ContainsFunc(q.written, func(w Input) bool {
		return w.queued || q.lifecycle && now.Sub(w.at) <= inputKeep
	})
}

// QueueTransport applies the runtime's queue controls and republishes the result through its owner.
type QueueTransport interface {
	ControlAnswer(context.Context, map[string]any) (json.RawMessage, error)
	ReplayInput(Input) error
	QueueChanged()
}

// Edit leaves the messages listed in keep queued, in that order, and takes the others out (#4342).
// keep indexes the queue as listed (Session.Queued). Only what has to move is touched: when the kept ones stay in
// their order the others are cancelled; otherwise everything from the first moved one on is cancelled and the kept
// ones are written again in the new order. A message taken in meanwhile can't be cancelled: it is not written again,
// and when it was one to take out the answer is a refusal (it went to Persona).
func (q *InputQueue) Edit(ctx context.Context, keep []int, transport QueueTransport) (proto.QueueEdit, error) {
	queue := q.queued()
	if len(queue) == 0 {
		return proto.QueueEdit{}, queueRefusal("nothing_queued", "nothing is queued for the conversation any more")
	}
	answer := proto.QueueEdit{Queue: queuedTexts(queue), Images: make([][]proto.Image, len(queue))}
	for i, w := range queue {
		answer.Images[i] = w.Images
	}
	if !slices.ContainsFunc(answer.Images, func(im []proto.Image) bool { return len(im) > 0 }) {
		answer.Images = nil
	}
	seen := map[int]bool{}
	for _, k := range keep {
		if k < 0 || k >= len(queue) || seen[k] {
			return answer, queueRefusal("queue_changed", "the queue changed meanwhile: look again")
		}
		seen[k] = true
	}
	same := 0 // kept where they are
	for same < len(keep) && keep[same] == same {
		same++
	}
	var drop, again []int
	if slices.IsSorted(keep[same:]) { // nothing moves: only the ones left out go
		for i := same; i < len(queue); i++ {
			if !seen[i] {
				drop = append(drop, i)
			}
		}
	} else {
		for i := same; i < len(queue); i++ {
			drop = append(drop, i)
		}
		again = keep[same:]
	}
	cancelled := map[int]bool{}
	taken := false
	for _, i := range drop {
		ok, err := q.cancelQueued(ctx, transport, queue[i].id)
		if err != nil {
			return answer, err
		}
		cancelled[i] = ok
		// A move rewrites the same input and keeps its receipt. Only an
		// explicit deletion with positive cancellation is terminal.
		if ok && !seen[i] && queue[i].Outcome != nil {
			queue[i].Outcome(true)
		}
		if !ok && !seen[i] {
			taken = true
		}
	}
	for _, i := range again {
		if !cancelled[i] {
			continue // it went in already: never twice
		}
		if err := transport.ReplayInput(queue[i]); err != nil {
			return answer, err
		}
	}
	transport.QueueChanged()
	if taken {
		return answer, queueRefusal("queue_taken", "Persona has taken that message in already")
	}
	return answer, nil
}

// cancelQueued drops a waiting message from claude's queue: false when it was not waiting any more.
func (q *InputQueue) cancelQueued(ctx context.Context, transport QueueTransport, id string) (bool, error) {
	raw, err := transport.ControlAnswer(ctx, map[string]any{"subtype": "cancel_async_message", "message_uuid": id})
	if err != nil {
		return false, err
	}
	var a struct {
		Cancelled bool `json:"cancelled"`
	}
	_ = json.Unmarshal(raw, &a)
	if a.Cancelled {
		q.Observe(id, "cancelled") // its own line follows; the list should not show it meanwhile
	}
	return a.Cancelled, nil
}

// SendNow gives claude what waits in its queue now (#4342), with Claude Code's own send-now: an interrupt with
// send_now, which ends nothing outside the turn and cancels nothing queued.
func (q *InputQueue) SendNow(ctx context.Context, transport QueueTransport) error {
	waiting := len(q.queued())
	if waiting == 0 {
		return queueRefusal("nothing_queued", "nothing is queued for the conversation any more")
	}
	raw, err := transport.ControlAnswer(ctx, map[string]any{"subtype": "interrupt", "send_now": true})
	if err != nil {
		return err
	}
	var a struct {
		SendNow string `json:"send_now"`
	}
	_ = json.Unmarshal(raw, &a)
	if a.SendNow == "nothing_waiting" {
		return queueRefusal("nothing_queued", "nothing is queued for the conversation any more")
	}
	return nil
}

func queueRefusal(code, message string) error {
	return &rpc.Error{Code: code, Message: message, Data: json.RawMessage(`{"delivered":"none"}`)}
}
