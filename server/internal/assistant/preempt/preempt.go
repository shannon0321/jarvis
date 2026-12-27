// Package preempt keeps which background round each conversation is on, so the owner's own message to a conversation
// on a round they did not start can move the foreground command there to the background (docs/assistant/assistant.md
// "Interjecting while it answers", #4926). The marks are in memory only: after a restart the setting decides until the
// next background round, which is what best effort already means here.
//
// A mark per conversation says which message started the round it is on. It is set when the manager sends a
// background message into a conversation not seen working, and it lasts as long as that round: every message of the
// owner's during it is preempting, not only the first. It ends when a session list shows the conversation stopped
// (Seen), or when another message of the manager's starts a round there.
//
// A background message sent into a working conversation joins the round in flight, whose starter stands, unless Claude
// has no tool boundary left to take it in at: then it runs as a turn of its own when that round ends. The manager
// cannot tell which from the list, so the message is remembered (next) and becomes the mark when the round is seen
// to end; the mark is dropped again if the conversation then stays stopped, or if the owner speaks before it is seen
// working (their message starts the round).
package preempt

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Keep is how long a background round's mark is kept when no session list ever says it stopped.
const Keep = 24 * time.Hour

// StartWait is how long a mark waits for a session list to show its round working before it is taken for a round that
// never ran, or ran and ended between two lists.
const StartWait = time.Minute

// Notice is the mark's kind for a task's notice, which carries no message source of its own.
const Notice = "notice"

// Round is one conversation's mark.
type Round struct {
	Kind    string    // the kind of message that started the round it is on; "" while that is no background one (only Next is set)
	At      time.Time // when that message was sent, or the round before it was seen to end (queued)
	Running bool      // a session list has shown the conversation working since
	Queued  bool      // its message was sent into a working conversation, and the round it waited behind has ended
	Next    string    // the kind of a background message sent while the conversation was working, "" when none
}

// Book is the marks, by conversation id. A zero Book is ready to use.
type Book struct {
	mu     sync.Mutex
	rounds map[string]Round
}

// Kind is the kind of round text with source starts when it is one the owner did not start, else "". Persona
// continuing the owner's own work (a usage limit that reset, a wake for what it waits on) is not one, as it is no
// background round in the apps ("Background rounds").
func Kind(text string, source *proto.MessageSource) string {
	if source == nil {
		if in := prompts.ParseInjected(text); in != nil && in.Kind == proto.InjectedTaskNotice {
			return Notice
		}
		return ""
	}
	switch source.Kind {
	case proto.SourceRollover, proto.SourceSupervision, proto.SourceConversation, proto.SourcePatrol, proto.SourceInbox:
		return source.Kind
	case proto.SourceFollowup:
		if in := prompts.ParseInjected(text); in != nil && (in.State == "limit_continue" || in.State == "wake") {
			return ""
		}
		return source.Kind
	}
	return ""
}

// Sent: a message of kind ("" when it is no background message) to conversation id was accepted, joins saying the last
// session list showed it working. A message into a conversation not seen working starts its round, and the mark is
// that round's; a background one into a working conversation is remembered for when that round ends.
func (b *Book) Sent(id, kind string, joins bool, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for k, m := range b.rounds {
		if now.Sub(m.At) > Keep {
			delete(b.rounds, k)
		}
	}
	if b.rounds == nil {
		b.rounds = map[string]Round{}
	}
	switch m, marked := b.rounds[id]; {
	case joins && kind == "":
	case joins:
		if !marked {
			m = Round{At: now, Running: true} // the round in flight is not a background one
		}
		m.Next = kind
		b.rounds[id] = m
	case kind == "":
		delete(b.rounds, id)
	default:
		b.rounds[id] = Round{Kind: kind, At: now}
	}
}

// Seen takes a node's session list: a marked conversation it shows working is on its round, and one it shows stopped
// after that has ended it. A background message that waited behind the ended round may start the next one. A mark
// never seen working is dropped after StartWait.
func (b *Book) Seen(list []proto.Session, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.rounds) == 0 {
		return
	}
	for i := range list { // by index: a range value copies every (large) session it passes
		id, status := list[i].SessionID, list[i].Status
		m, marked := b.rounds[id]
		if !marked {
			continue
		}
		switch {
		case status == proto.StatusWorking:
			if !m.Running {
				m.Running = true
				b.rounds[id] = m
			}
		case status != proto.StatusDone && status != proto.StatusIdle && status != proto.StatusInterrupted:
			// offline, unknown: nothing said about its round (a reconnect can come back to the same turn)
		case m.Running && m.Next != "":
			b.rounds[id] = Round{Kind: m.Next, At: now, Queued: true}
		case m.Running || now.Sub(m.At) > StartWait:
			delete(b.rounds, id)
		}
	}
}

// Preempts: the owner's message is about to go to conversation id; the kind of the round there when it is one the
// owner did not start, else "". Read only: the mark stands for the owner's later messages in the same round, and for
// this one sent again.
func (b *Book) Preempts(id string, now time.Time) string {
	b.mu.Lock()
	m, ok := b.rounds[id]
	b.mu.Unlock()
	if !ok || m.Kind == "" || (!m.Running && now.Sub(m.At) > StartWait) {
		return ""
	}
	return m.Kind
}

// OwnerSent: the owner's message to conversation id is on its way. A mark whose message waited behind another round
// and has not been seen working since is dropped: the list shows the conversation stopped, so the owner's message
// starts the round.
func (b *Book) OwnerSent(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if m, ok := b.rounds[id]; ok && m.Queued && !m.Running {
		delete(b.rounds, id)
	}
}

// Age makes conversation id's mark older by d (tests).
func (b *Book) Age(id string, d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if m, ok := b.rounds[id]; ok {
		m.At = m.At.Add(-d)
		b.rounds[id] = m
	}
}

// Start is an assistant.send read before it is sent: of kind ("" when it is no background message) to
// conversation id ("" for a new conversation, named by the node's answer), which the last session list showed
// working (joins) or not.
type Start struct {
	id, kind string
	joins    bool
}

// Starting captures the conversation round before sending.
func Starting(id, kind string, joins bool) *Start {
	return &Start{id: id, kind: kind, joins: joins}
}

// Sent: the send was accepted with res (see preempt.Book.Sent).
func (r *Start) Sent(b *Book, res json.RawMessage, at time.Time) {
	if r == nil {
		return
	}
	id := r.id
	if id == "" {
		var out struct {
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal(res, &out) != nil || out.SessionID == "" {
			return
		}
		id = out.SessionID
	}
	b.Sent(id, r.kind, r.joins, at)
}

func TraceSend(logf func(string, ...any), params any, ok bool) {
	fields, _ := params.(map[string]any)
	if id, _ := fields["client_msg_id"].(string); id != "" {
		logf("send_timing trace=%s phase=completed component=manager ok=%t", proto.SendTraceID(id), ok)
	}
}
