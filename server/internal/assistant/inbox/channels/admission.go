package channels

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/channel"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const seenKeep = 300

var ErrUnread = errors.New("the channels' state could not be read")

type Dependencies struct {
	Receipts      Receipts
	Incoming      Incoming
	Outbound      Outbound
	Conversations Conversations
	Runs          Runs
	Asks          Asks
	Hooks         Hooks
	Now           func() time.Time
}

type Domain struct {
	receipts      Receipts
	incoming      Incoming
	outbound      Outbound
	conversations Conversations
	runs          Runs
	asks          Asks
	now           func() time.Time
	receiving     map[admissionKey]chan struct{} // protected by Receipts
	hooks         Hooks
	passedMu      sync.Mutex
	passed        map[outgoing]string // protected by passedMu
}

func New(deps Dependencies) *Domain {
	return &Domain{receipts: deps.Receipts, incoming: deps.Incoming, outbound: deps.Outbound, conversations: deps.Conversations, runs: deps.Runs, asks: deps.Asks, hooks: deps.Hooks, now: deps.Now}
}

// Receipts serializes the generation, durable receipt and thread queue together.
// Update saves the new receipt before releasing the lock and rolls back the
// queue reservation under that lock on failure.
type Receipts interface {
	UpdateReceipts(id string, update func(uint64, []string) (next []string, rollback func())) error
	LockReceipts()
	UnlockReceipts()
}

type Incoming interface {
	Language(context.Context) i18n.Lang
	CurrentBinding(string, uint64) bool
	RunCommand(context.Context, string, channel.Message, string, uint64) (bool, string)
	Tell(context.Context, string, string, string, string) error
	Logf(string, ...any)
}

type admissionKey struct {
	channel, thread string
	generation      uint64
}

type admission struct {
	key        admissionKey
	prev, done chan struct{}
}

// Receive accepts one owner message and schedules it behind the last message
// accepted for the same thread, or for the channel's own conversation when it
// has none. Authorization and decoding precede durable admission.
func (d *Domain) Receive(ctx context.Context, p assistantwire.ChannelReceive) error {
	var m channel.Message
	if err := json.Unmarshal(p.Message, &m); err != nil {
		return &rpc.Error{Code: assistantwire.CodeBadRequest, Message: err.Error()}
	}
	if m.ID == "" {
		return &rpc.Error{Code: assistantwire.CodeBadRequest, Message: "a message without an id"}
	}
	if m.Owner != nil && !*m.Owner {
		return &rpc.Error{Code: assistantwire.CodeBadRequest, Message: i18n.T(d.incoming.Language(ctx), "assistant-channels_plugin.mention_owner_required")}
	}
	var a *admission
	err := d.receipts.UpdateReceipts(p.Channel, func(generation uint64, seen []string) ([]string, func()) {
		if slices.Contains(seen, m.ID) {
			return nil, nil
		}
		a = d.reserve(p.Channel, m.Thread, generation)
		next := append(seen, m.ID)
		rollback := func() { d.rollback(a) }
		return next[max(0, len(next)-seenKeep):], rollback
	})
	if err != nil {
		return &rpc.Error{Code: assistantwire.CodeTryAgain, Message: err.Error()}
	}
	if a != nil {
		go d.run(a, m, p.Action)
	}
	return nil
}

func (d *Domain) reserve(id, thread string, generation uint64) *admission {
	key := admissionKey{channel: id, thread: strings.TrimSpace(thread), generation: generation}
	if d.receiving == nil {
		d.receiving = map[admissionKey]chan struct{}{}
	}
	a := &admission{key: key, prev: d.receiving[key], done: make(chan struct{})}
	d.receiving[key] = a.done
	return a
}

func (d *Domain) rollback(a *admission) {
	if a.prev == nil {
		delete(d.receiving, a.key)
	} else {
		d.receiving[a.key] = a.prev
	}
}

func (d *Domain) run(a *admission, m channel.Message, action string) {
	defer func() {
		d.receipts.LockReceipts()
		defer d.receipts.UnlockReceipts()
		if d.receiving[a.key] == a.done {
			delete(d.receiving, a.key)
		}
		close(a.done)
	}()
	if a.prev != nil {
		<-a.prev
	}
	d.Route(a.key.channel, m, action, a.key.generation)
}

// PendingThreadsLocked reports the number of threads with messages on their way, the channel's own conversation
// counted as one, under the receipt lock.
func (d *Domain) PendingThreadsLocked() int { return len(d.receiving) }

// Route offers an admitted message to commands, then pending asks, then its conversation.
func (d *Domain) Route(id string, m channel.Message, action string, generation uint64) {
	if !d.incoming.CurrentBinding(id, generation) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	text := strings.TrimSpace(m.Text)
	if strings.HasPrefix(text, "/") && len(m.Images) == 0 && len(m.Files) == 0 {
		handled, rest := d.incoming.RunCommand(ctx, id, m, text, generation)
		if handled {
			return
		}
		// What a command did not take ("/new help me…") goes on without its name: answering a pending ask must not
		// read "/new" as part of the answer. An unknown command returns the text unchanged, so non-command paths
		// are identical.
		text = strings.TrimSpace(rest)
		m.Text = text
	}
	if !d.incoming.CurrentBinding(id, generation) {
		return
	}
	if d.Answer(ctx, id, m, text, action) {
		return
	}
	if err := d.ForwardMessage(ctx, id, m, generation); err != nil && d.incoming.CurrentBinding(id, generation) {
		d.incoming.Logf("channels: %s: send: %v", id, err)
		_ = d.incoming.Tell(ctx, id, m.ID, i18n.T(d.incoming.Language(ctx), "assistant-channels_plugin.not_sent", i18n.Args{"error": textfmt.Clip(textfmt.OneLine(err.Error()), 200)}), channel.OutNote)
	}
}
