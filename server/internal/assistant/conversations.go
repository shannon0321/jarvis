package assistant

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agentguard"
	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/causality"
	"github.com/shannon0321/jarvis/server/internal/assistant/conversation"
	"github.com/shannon0321/jarvis/server/internal/assistant/digestfmt"
	"github.com/shannon0321/jarvis/server/internal/assistant/readsize"
	"github.com/shannon0321/jarvis/server/internal/assistant/rollover"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomagent"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
	"github.com/shannon0321/jarvis/server/internal/assistant/turnctx"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// The assistant manages its own conversations (the user's ask on 2026-11-01):
// list, read, rename, archive, start one and message another. Archiving only hides a conversation (the app's "Archived"
// lists it, nothing is deleted); the set is the assistant's (settings assistant.archived), so Claude and Codex
// conversations are archived alike. Messages between conversations are queued by the assistant while the receiver
// runs and carry where they come from; a chain of them is cut after a few hops and a few per pair in ten minutes, so
// two conversations can't keep each other going. A hop is a request: its answer adds none (hopLocked, #7391).
//
// The main conversation is the owner's dispatch center (#10099): a request from it is never refused for its hop, it
// goes at the last hop (the receiver may answer, not go further), and what it sends to a leader conversation counts
// only per pair, not against its per-sender cap. A scheduled run that wakes a conversation starts a new chain, at most
// once per conversation per conversation.RelayWindow (scheduledWake). conversation_new has its own budget, and a start that fails
// gives its place back.

const (
	archivedKey = "assistant.archived"
	relayKey    = "assistant.relay"
)

// relayRetryGap is how long a conversation that did not take a message (relayBook.failedAt) waits for the next try.
const relayRetryGap = 30 * time.Second

type convArchived struct {
	MachineID string    `json:"machine_id"`
	At        time.Time `json:"at"`
	By        string    `json:"by"` // user | assistant
}

type archiveBook struct {
	mu     sync.Mutex
	loaded bool
	m      map[string]*convArchived // by session id
}

// archivedLocked reads the set once; b.mu is held. A failed read leaves it unloaded (nothing is saved over it).
func (s *Service) archivedLocked(ctx context.Context) bool {
	b := &s.archived
	if b.loaded {
		return true
	}
	m := map[string]*convArchived{}
	if st := s.store(); st != nil {
		if _, err := st.Setting(ctx, archivedKey, &m); err != nil {
			s.logf("load archived conversations: %v", err)
			return false
		}
	}
	if m == nil {
		m = map[string]*convArchived{}
	}
	b.m, b.loaded = m, true
	return true
}

// archivedSet is the archived conversations' machines by id; false while the set could not be read.
func (s *Service) archivedSet() (map[string]string, bool) {
	b := &s.archived
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.archivedLocked(context.Background()) {
		return nil, false
	}
	out := make(map[string]string, len(b.m))
	for id, a := range b.m {
		out[id] = a.MachineID
	}
	return out, true
}

func (s *Service) isArchived(id string) bool {
	set, _ := s.archivedSet()
	_, ok := set[id]
	return ok
}

var errArchiveMain = i18n.Err("assistant-conversations.archive_main")

// setArchived archives (on) or brings back a conversation; by is who did it. It reports whether anything changed.
func (s *Service) setArchived(ctx context.Context, machine, id string, on bool, by string) (bool, error) {
	if err := s.conversationAvailable(ctx, machine, id); err != nil {
		return false, err
	}
	if on && s.settings(ctx).Main == id {
		return false, errArchiveMain
	}
	st := s.store()
	if st == nil {
		return false, errors.New("no database")
	}
	b := &s.archived
	b.mu.Lock()
	if !s.archivedLocked(ctx) {
		b.mu.Unlock()
		return false, errors.New("archived conversations could not be read")
	}
	_, was := b.m[id]
	if was == on {
		b.mu.Unlock()
		return false, nil
	}
	if on {
		b.m[id] = &convArchived{MachineID: machine, At: time.Now().UTC(), By: by}
	} else {
		delete(b.m, id)
	}
	err := st.PutSetting(ctx, archivedKey, b.m)
	if err != nil { // keep memory as the database has it
		if on {
			delete(b.m, id)
		} else {
			b.m[id] = &convArchived{MachineID: machine, At: time.Now().UTC(), By: by}
		}
	}
	b.mu.Unlock()
	if err != nil {
		return false, err
	}
	s.publish(ctx) // the apps get the list with the flag now
	return true, nil
}

// unarchiveOnSend brings an archived conversation back when something is sent to it (the user from the app,
// another conversation): what happens in it should be in the list.
func (s *Service) unarchiveOnSend(machine, id string) bool {
	if !s.isArchived(id) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	changed, err := s.setArchived(ctx, machine, id, false, titleByUser)
	if err != nil {
		s.logf("unarchive %s: %v", short(id), err)
	}
	return changed
}

var sessionIDRe = lazyre.New(`^[A-Za-z0-9._-]{1,128}$`)

func validSessionID(id string) bool { return sessionIDRe.MatchString(id) }

// --- messages between conversations ---

type relayMsg struct {
	reviewReceipt *digestfmt.Delivery

	// ScheduleRunID comes from the sender's turn and survives delivery retries.
	ScheduleRunID string `json:"schedule_run_id,omitempty"`
	// OnceID preserves a supervision relay's delivery identity when its queued text is refreshed.
	OnceID string `json:"once_id,omitempty"`
	// A mandatory review stays visible after a terminal refusal. Only a
	// different Main binding or withdrawal can release it from this queue.
	StoppedFor string `json:"stopped_for,omitempty"`
	// InputProof is saved with a pending supervision relay after logical admission.
	InputProof string `json:"input_proof,omitempty"`
	// Signals is the structured JSON content of a queued supervision message. It stays comparable with the relay and lets
	// /stop remove one task and regather the others after restart; older messages without it use their embedded task ids.
	Signals   string    `json:"signals,omitempty"`
	From      string    `json:"from"`
	FromTitle string    `json:"from_title"`
	Tool      string    `json:"tool"`
	Text      string    `json:"text"`
	Hop       int       `json:"hop"`
	At        time.Time `json:"at"`
	// Withdrawn marks a supervision message whose remaining text must not be sent or retried. A send already in flight
	// still finishes, but its failed queue head and every later restart drain drop it instead (#5732).
	Withdrawn bool `json:"withdrawn,omitempty"`
	// DoubtedAt is when a supervision send whose answer was lost began. It stays with the queued head across restart
	// until that head is removed, so a late-visible original line can still acknowledge its remaining signals (#5732).
	DoubtedAt time.Time `json:"doubted_at,omitzero"`
	// State is a task notice's state (quiet.go: done | needs | interrupted | failed); "" for other relays.
	State string `json:"state,omitempty"`
	// Card: the card a quiet task's needs notice stands for (quietCard), pushed if the notice is refused for good. A
	// version that does not know it drops it on its next save: the task's newest waiting card is pushed then.
	Card string `json:"card,omitempty"`
	// Urgent: a supervision message with a signal that waits on a decision (relay_presence.go). A version that does
	// not know it drops it on its next save: the message then ranks and waits as any other supervision message.
	Urgent bool `json:"urgent,omitempty"`
	// Interject: this supervision message contains a validated decision_reply for a pending round; the node may bring
	// it into a running assistant turn and move foreground work to the background. It is never persisted in the relay queue.
	Interject bool `json:"interject,omitempty"`
	// MainReview skips the owner's presence window once their turn ends.
	MainReview bool `json:"main_review,omitempty"`
	// MidTurn allows negotiated delivery of a question or announcement into Main's running turn.
	MidTurn bool `json:"mid_turn,omitempty"`
	// SentUp: this supervision message carries what a supervisor Agent sends up (signalrule.SentUp), so it goes into the
	// conversation's own input queue while that works. A message queued without it is routine.
	SentUp bool `json:"sent_up,omitempty"`
	// QueuedAt and Depth are when it was first queued and how long the queue was with it then (the queue wait,
	// availability.go): kept by a message that takes its place (queuedAs).
	QueuedAt time.Time `json:"queued_at,omitzero"`
	Depth    int       `json:"depth,omitempty"`
	// DecisionAt is when it began to wait on a decision, where that is later than QueuedAt: it took the place of a
	// queued message that waited on none (replacing, relay_presence.go).
	DecisionAt time.Time `json:"decision_at,omitzero"`
	// Owner: what the owner themselves just did, their answer on the card of a question asked without waiting
	// (ask_later.go). It is not held for their presence (holdLocked): it is what they are waiting to see taken up. A
	// version that does not know it drops it on its next save: the answer is then held as any late answer is.
	Owner bool `json:"owner,omitempty"`
	// Private renews Just me when the message is actually dispatched, including
	// a result that waited in the durable queue or across a manager restart.
	Private bool `json:"private,omitempty"`
	// InboxRun names the Inbox run whose outside content this hands to a supervisor (inbox_api.go): it reads as the
	// Inbox's, and its turn is outside content one dispatch on. A version that does not know it drops it: a plain notice.
	InboxRun string `json:"inbox_run,omitempty"`
	// RoomID keeps a one-way notice untrusted through queueing and restart.
	RoomID string `json:"room_id,omitempty"`
	// Answer: it answers a request the receiver sent (hopLocked, #7391), so it starts no exchange of its own: what
	// the receiver sends next costs a hop.
	Answer bool `json:"answer,omitempty"`
	// Due: past the relay rate it waits for the window (relayAdmit, #10400) and goes in no sooner than this, once.
	Due time.Time `json:"due,omitzero"`
	// TriedAt is the start of the earliest try that may have gone in. Save it before sending from the queue.
	// Looks and LookAfter keep the transcript check budget and schedule across manager restarts.
	TriedAt   time.Time `json:"tried_at,omitzero"`
	Looks     int       `json:"looks,omitempty"`
	LookAfter time.Time `json:"look_after,omitzero"`
	// Quote: the owner's message the sender carried (agent_send / conversation_new quote), as the hub verified
	// it (relay_quote.go, #3822). A version that does not know it drops it on its next save: the message then goes
	// without the owner's words, as before.
	Quote *relayRequest `json:"quote,omitempty"`
	// Chat: what a chat_reply tells (chat_reply.go, #10777), so a later batch of the same chat merges into it. A version
	// that does not know it drops it on its next save: the message then goes as it is, and the next batch queues its own.
	Chat *chatReply `json:"chat,omitempty"`
}

type relayHop struct {
	Hop int       `json:"hop"`
	At  time.Time `json:"at"`
	// From: the conversation whose request this one works on and has not answered yet (#7391); "" when its work is the
	// user's, an answer, or a request it answered already. A version that does not know it drops it on its next
	// save: the answer then costs a hop, as every message did.
	From string `json:"from,omitempty"`
}

// relayState is what is saved: the queued messages and how far each conversation's current work is from the user.
type relayState struct {
	Queue map[string][]relayMsg `json:"queue,omitempty"` // by receiver
	Hops  map[string]relayHop   `json:"hops,omitempty"`  // by conversation: the hop of the message it is working on
	// SupervisePending: gathered supervision signals not yet delivered or admitted to Queue. It closes the restart
	// window for states (notably needs_user) that the watch cannot reconstruct (#5732).
	SupervisePending map[string]superviseSignal `json:"supervise_pending,omitempty"`
	// Spoke: when the owner last sent each conversation a message, kept for ownerPresentFor (relay_presence.go).
	Spoke map[string]time.Time `json:"spoke,omitempty"`
}

type relayBook struct {
	rollover *rollover.Domain // says which conversation hands over (holdLocked)
	mu       sync.Mutex
	loaded   bool
	st       relayState
	rates    conversation.RelayRates
	draining map[string]bool
	doubted  map[string]time.Time   // by relayMsgID: when a try that ended in doubt began, its line not found then (relay_once.go)
	holds    map[string]*time.Timer // by conversation: drains its queue again when the hold for the owner ends
	stuck    map[string]relayMsg    // by conversation: the message that could not go in at the last drain (pickLocked)
	// failedAt: by conversation, when a delivery into it last failed because it did not take the message (it did not
	// start, its computer was away): that message, when nothing else may go, waits relayRetryGap for its next try, so a
	// conversation that cannot start is not cold-started again on every session list (#10194). In memory: a restart
	// tries at once.
	failedAt map[string]time.Time
	// ownerTurns: the conversations whose round the owner is on, in memory only (#6394). While one is set, every
	// queued message waits, whatever its rank: the owner's own message always goes before the queue. A restart falls
	// back on the persisted Spoke presence window (relay_presence.go).
	ownerTurns map[string]ownerTurn
	// limits are how long the queue waits for the owner (nil: relay_presence.go's; tests shorten them).
	limits *conversation.RelayHoldPolicy
}

// ownerTurn is one conversation's owner-turn gate (#6394).
type ownerTurn struct {
	at      time.Time // when the owner last spoke during it; a later message refreshes the safety limits
	working bool      // a session list has shown the conversation working since the owner spoke
}

func (s *Service) relayLocked(ctx context.Context) bool {
	b := &s.relays
	if b.loaded {
		return true
	}
	rs := relayState{}
	if st := s.store(); st != nil {
		if _, err := st.Setting(ctx, relayKey, &rs); err != nil {
			s.logf("load conversation relay: %v", err)
			return false
		}
	}
	if rs.Queue == nil {
		rs.Queue = map[string][]relayMsg{}
	}
	if rs.Hops == nil {
		rs.Hops = map[string]relayHop{}
	}
	if rs.SupervisePending == nil {
		rs.SupervisePending = map[string]superviseSignal{}
	}
	// Old handoffs and escalations use different queue slots. Reindex before acknowledgment.
	for id, g := range rs.SupervisePending {
		if key := g.id(); id != key {
			delete(rs.SupervisePending, id)
			rs.SupervisePending[key] = g
		}
	}
	b.st, b.loaded = rs, true
	// Reloading after an uncertain answer commit must not forget another message's in-flight drain or owner turn.
	if b.draining == nil {
		b.draining, b.holds = map[string]bool{}, map[string]*time.Timer{}
		b.doubted = map[string]time.Time{}
		b.stuck = map[string]relayMsg{}
		b.failedAt = map[string]time.Time{}
		b.ownerTurns = map[string]ownerTurn{}
	}
	return true
}

func (s *Service) saveRelayLocked() error {
	// An uncertain answer commit may have added a durable relay while this cache was invalidated.
	if !s.relays.loaded {
		return errors.New("the relay queue is not loaded")
	}
	st := s.store()
	if st == nil {
		return nil
	}
	for id, hp := range s.relays.st.Hops {
		if time.Since(hp.At) > conversation.RelayHopMemory {
			delete(s.relays.st.Hops, id)
		}
	}
	for id, at := range s.relays.st.Spoke {
		// One with messages still queued is drainHeldRelays' to forget, after it handed them on.
		if time.Since(at) >= s.relays.holdLimits().Presence && len(s.relays.st.Queue[id]) == 0 {
			delete(s.relays.st.Spoke, id)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := st.PutSetting(ctx, relayKey, s.relays.st)
	if err != nil {
		s.logf("save conversation relay: %v", err)
	}
	return err
}

// userSpoke: the user sent a message to the conversation, which works for them again (hop 0); what the system has
// for it waits while they talk (relay_presence.go).
func (s *Service) userSpoke(id string) {
	b := &s.relays
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.relayLocked(context.Background()) {
		return
	}
	b.ownerSpokeLocked(id, time.Now())
	delete(b.st.Hops, id)
	b.rates.OwnerSpoke(id, time.Now()) // the owner is in it again: its round trips count from here (#10400)
	s.saveRelayLocked()
}

func (s *Service) relayAdmit(r conversation.RelayRoute, from, to string, now time.Time) (conversation.RelayAdmission, error) {
	b := &s.relays
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.relayLocked(context.Background()) {
		return conversation.RelayAdmission{}, errors.New("the relay state could not be read")
	}
	hop := b.st.Hops[from]
	admission, err := b.rates.Admit(r, from, to, now, conversation.RelayChain{Hop: hop.Hop, At: hop.At, From: hop.From}, func() int {
		waiting := 0
		for _, m := range b.st.Queue[to] {
			if m.From == from && m.Due.After(now) {
				waiting++
			}
		}
		return waiting
	})
	if admission.Answer {
		hop.From = ""
		b.st.Hops[from] = hop
		s.saveRelayLocked()
	}
	return admission, err
}

// scheduledWake: a scheduled run (a follow-up or routine) went into conversation id, which starts a new chain, as a
// routine run in a fresh conversation does (#10099). Only once per conversation per conversation.RelayWindow: a conversation
// cut off by the hops can't schedule itself a minute ahead again and again to keep a loop going. The per-pair and
// per-sender rates hold either way.
func (s *Service) scheduledWake(id string, now time.Time) {
	b := &s.relays
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.relayLocked(context.Background()) {
		return
	}
	if _, ok := b.st.Hops[id]; !ok {
		return // on the user's own chain already
	}
	if !b.rates.ScheduledWake(id, now) {
		return
	}
	delete(b.st.Hops, id)
	s.saveRelayLocked()
}

// toolName is the tool a receiving conversation is told sent msg: a send to a conversation is stored as
// "conversation_send" (persisted data) and is agent_send to the model.
func (msg relayMsg) toolName() string {
	if msg.Tool == "conversation_send" {
		return "agent_send"
	}
	return msg.Tool
}

// relayText is the message as the receiver gets it (prompts/assistant/relay.md).
func relayText(msg relayMsg) string {
	if msg.RoomID != "" {
		return prompts.RenderRoomNotice(msg.RoomID, msg.Text, msg.Hop, conversation.RelayMaxHops)
	}
	return prompts.RenderRelay(prompts.Relay{FromID: msg.From, FromTitle: nameForModel(msg.FromTitle), Tool: msg.toolName(), Hop: msg.Hop,
		MaxHops: conversation.RelayMaxHops, Text: msg.Text, Quote: relayQuoteOf(msg.Quote)})
}

// queueRelay keeps a message for a conversation until it may go in: its turn ended and the owner is not talking in it
// (relay_presence.go). The queue is kept in the order the messages came; drainRelays picks by rank. A turn held by an
// native question waiting for the owner lets go of it after a while (ask_release.go).
func (s *Service) queueRelay(to string, msg relayMsg) int {
	if next, ok := s.rollover.CutoverTarget(to); ok {
		to = next
	}
	b := &s.relays
	b.mu.Lock()
	if !s.relayLocked(context.Background()) {
		b.mu.Unlock()
		return 0
	}
	if msg.Tool == superviseTool && msg.DoubtedAt.IsZero() {
		msg.DoubtedAt = b.doubted[relayMsgID(to, msg)] // a direct send became doubtful before it was queued
	}
	msg.QueuedAt, msg.Depth = time.Now().UTC(), len(b.st.Queue[to])+1
	previousQueue, hadQueue := b.st.Queue[to]
	previousPending := maps.Clone(b.st.SupervisePending)
	b.st.Queue[to] = append(b.st.Queue[to], msg)
	if msg.Tool == superviseTool {
		if signals, structured := decodeDigestSignals(msg.Signals); structured {
			// Queue admission and outbox acknowledgment share this one durable write (#5732).
			ackSupervisePendingLocked(b.st.SupervisePending, signals)
			if len(b.st.SupervisePending) == 0 {
				b.st.SupervisePending = nil
			}
		}
	}
	err := s.saveRelayLocked()
	if msg.Tool == superviseTool && err != nil {
		// A supervision queue is not admitted until its queue and outbox acknowledgment are durable together. Restore
		// both memory forms so deliverDigest releases its reservation and leaves the turn untold for recovery (#5732).
		if hadQueue {
			b.st.Queue[to] = previousQueue
		} else {
			delete(b.st.Queue, to)
		}
		b.st.SupervisePending = previousPending
		b.mu.Unlock()
		return 0
	}
	n := len(b.st.Queue[to])
	b.mu.Unlock()
	go s.releaseHeldAsks(to)
	return n
}

// queueRelayDurable is the supervision delivery boundary. Unlike best-effort conversation relays, a supervision
// signal is accepted only after its queued message and outbox acknowledgment are saved together. A failed write rolls
// both in-memory forms back so the durable failed-start outbox and ordinary pending scheduler retry the same generation.
func (s *Service) queueRelayDurable(to string, msg relayMsg) (int, error) {
	if next, ok := s.rollover.CutoverTarget(to); ok {
		to = next
	}
	b := &s.relays
	b.mu.Lock()
	if !s.relayLocked(context.Background()) {
		b.mu.Unlock()
		return 0, errors.New("the relay queue cannot be read")
	}
	if msg.Tool == superviseTool && msg.DoubtedAt.IsZero() {
		msg.DoubtedAt = b.doubted[relayMsgID(to, msg)] // a direct send became doubtful before it was queued
	}
	previous := b.st.Queue
	previousPending := maps.Clone(b.st.SupervisePending)
	b.st.Queue = maps.Clone(previous)
	msg.QueuedAt, msg.Depth = time.Now().UTC(), len(previous[to])+1
	b.st.Queue[to] = append(slices.Clone(previous[to]), msg)
	if msg.Tool == superviseTool {
		if signals, structured := decodeDigestSignals(msg.Signals); structured {
			// Queue admission and outbox acknowledgment share this one durable write (#5732).
			ackSupervisePendingLocked(b.st.SupervisePending, signals)
			if len(b.st.SupervisePending) == 0 {
				b.st.SupervisePending = nil
			}
		}
	}
	if err := s.saveRelayLocked(); err != nil {
		b.st.Queue = previous
		b.st.SupervisePending = previousPending
		b.mu.Unlock()
		return 0, err
	}
	n := len(b.st.Queue[to])
	b.mu.Unlock()
	go s.releaseHeldAsks(to)
	return n, nil
}

// rehomeRelayQueue moves queued relays from a rolled-over main session to its successor in order.
func (s *Service) rehomeRelayQueue(ctx context.Context, from, to string) int {
	if from == "" || to == "" || from == to {
		return 0
	}
	b := &s.relays
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.relayLocked(ctx) || len(b.st.Queue[from]) == 0 {
		return 0
	}
	moved := slices.Clone(b.st.Queue[from])
	delete(b.st.Queue, from)
	b.st.Queue[to] = append(b.st.Queue[to], moved...)
	_ = s.saveRelayLocked()
	return len(moved)
}

// queuedRelays are the texts waiting for a conversation (shown above its composer, like typed-ahead input); false
// while they could not be read.
func (s *Service) queuedRelays() (map[string][]string, bool) {
	b := &s.relays
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.relayLocked(context.Background()) {
		return nil, false
	}
	if len(b.st.Queue) == 0 {
		return nil, true
	}
	out := map[string][]string{}
	for id, q := range b.st.Queue {
		for _, msg := range q {
			if msg.nativeFollowUp() {
				continue // retries are transport bookkeeping, not pending chat input
			}
			if msg.Tool == superviseTool { // the tasks to follow up (supervise_digest.go)
				out[id] = append(out[id], "督办消息")
				continue
			}
			if msg.Tool == noticeTool || msg.Tool == askAnswerTool || msg.Tool == taskEndTool || msg.Tool == prFollowupTool || msg.Tool == relayRefusedTool { // a quiet task's notice (quiet.go), a question's answer (ask_todo.go): its title is enough
				out[id] = append(out[id], msg.FromTitle+"的通知")
				continue
			}
			if msg.Tool == chatReplyTool { // a chat's new messages (chat_reply.go): their words stay out of the label
				out[id] = append(out[id], msg.FromTitle+"的新消息") // i18n-ignore: the queue's label, as the task notices'
				continue
			}
			out[id] = append(out[id], "来自「"+msg.FromTitle+"」："+msg.Text)
		}
	}
	return out, true
}

// Supervision always uses the relay queue when a turn is active.
func (msg relayMsg) nativeFollowUp() bool { return msg.Tool == "conversation_send" }

func (msg relayMsg) source() *proto.MessageSource {
	if msg.InboxRun != "" {
		return &proto.MessageSource{Kind: proto.SourceInbox, Title: msg.FromTitle}
	}
	switch msg.Tool {
	case "conversation_send", "conversation_new":
		origin := proto.MessageOrigin{Kind: "agent", Transport: "relay", Visibility: "normal", Notify: "normal"}
		if msg.ScheduleRunID != "" {
			origin.Kind = "schedule"
		}
		return &proto.MessageSource{Kind: proto.SourceConversation, Origin: origin, ConversationID: msg.From, Title: msg.FromTitle, ScheduleRunID: msg.ScheduleRunID}
	case superviseTool:
		return &proto.MessageSource{Kind: proto.SourceSupervision, Origin: proto.MessageOrigin{
			Kind: "supervision", Transport: "relay", Visibility: "internal", Notify: "silent",
		}}
	default:
		return nil
	}
}

// deliverRelay sends one message into an assistant conversation and notes the hop it is working on. A quiet task's
// notice (quiet.go) is its own text, and the work it starts is not a hop of any chain.
func (s *Service) deliverRelay(ctx context.Context, machine, to string, msg relayMsg) error {
	// A handoff can start after queue selection. Direct and reserved sends share this boundary.
	if !msg.Owner && s.rollover.HandingOver(to) {
		return logicalRefusal(ctx, "busy")
	}
	text := relayDeliveryText(to, msg)
	source, onceID := msg.source(), relayMsgID(to, msg)
	if _, ok := s.roomAgent.RoomOf(to); ok {
		text = prompts.RoomAudience(text, false)
	}
	if source != nil {
		source.TurnID = onceID // every try under one intent id, as under one once_id (relay_once.go)
	}
	if strings.TrimSpace(text) != "" && relayWords(text) == "" {
		text = prompts.RelayMessageText(text, source, onceID)
	}
	midTurn := supervision.MidTurn(ctx) // into a running turn: its pushes are neither held nor released here
	params := map[string]any{"session_id": to, "text": text, "message_source": source, "resume_only": true, holdPushesParam: msg.Tool == superviseTool && !midTurn,
		"once_id": onceID} // every try of it under one id: the node sends it once (relay_once.go)
	if msg.Interject {
		params["interject_background"] = true
	}
	supervision.MarkMidTurn(params, midTurn)
	pick, kept, err := s.readModelPick(ctx, machine, to)
	if err != nil {
		return err // unknown is not permission to use a process that still has an older ordinary connection
	}
	if !kept && proto.IsExternalLauncher(pick.Launcher) {
		return i18n.Err("external-adapter.scope_required") // a kept choice on another machine is not a fallback on this one
	}
	if kept {
		if err := s.relayOnPick(ctx, machine, to, params, pick); err != nil {
			return err
		}
	}
	s.availInput(machine, to, relayKind(msg), time.Now()) // a notice has no message source of its own
	var signals []superviseSignal
	if msg.Tool == superviseTool {
		signals, _ = decodeDigestSignals(msg.Signals)
		ctx = s.deliveryContext(ctx, to, signals)
		for _, list := range supervision.DeliveryReceipts(ctx) {
			for i := range list {
				list[i].DeliveryID = onceID
			}
		}
		targets := supervision.RunTargets(ctx)
		if !midTurn {
			s.holdPushes(ctx, to, targets.HoldIDs()...)
		}
	}
	if msg.InboxRun != "" {
		cause, _ := causality.RuleWork(hookwire.CausalContext{RootID: msg.InboxRun, Trust: hookwire.TrustInternal})
		ctx = causality.WithContext(ctx, cause)
	}
	if msg.RoomID != "" {
		ctx = causality.WithContext(ctx, roomagent.ExternalCause(rooms.DeliveryID(msg.RoomID, onceID, "")))
	}
	if q := msg.Quote; q != nil { // the owner's own words, as the hub verified them: the turn they start is the owner's
		ctx = withTurnInput(ctx, turnctx.Input{ID: onceID, Origin: turnctx.Owner, Kind: proto.SourceConversation, Title: source.Title,
			Owner: &turnctx.OwnerInput{MessageID: q.MessageID, Text: q.Text, At: q.At, Conversation: q.Conversation, Via: q.Via}})
	}
	for _, g := range signals {
		if supervision.Signal(g).WorkerReview() {
			s.logf("supervise: dispatch_attempt task=%s signal=%s age_ms=%d queued=%t", g.Todo, g.Kind, time.Since(g.At).Milliseconds(), !msg.QueuedAt.IsZero())
		}
	}
	var reply agentSendReply
	err = s.call(ctx, machine, DeviceAssistantSend, params, &reply)
	if err != nil || reply.Queued || !reply.delivered() {
		state, readErr := s.logicalRelayState(context.WithoutCancel(ctx), machine, to, msg)
		switch {
		case state == "accepted":
			// A receipt for the ID alone cannot override a failed payload check.
			if q := queuedRelay(ctx); q != nil && q.current.InputProof == "" {
				err = errReviewRejected
			} else if msg.Tool == superviseTool && err != nil && !relayInDoubt(err) {
				err = errors.Join(errReviewRejected, err)
			} else {
				err = nil
			}
		case state == "rejected" && msg.Tool == superviseTool && msg.awaitsMain():
			err = errReviewRejected
		case readErr != nil || state != "" && state != "rejected":
			return errLogicalPending
		case err == nil:
			return &rpc.Error{Code: assistantwire.CodeDeliveryUnknown}
		}
	}
	if err != nil {
		if msg.Tool == superviseTool && !midTurn && !relayInDoubt(err) { // in doubt, drainRelays lets go once it knows it did not go in
			s.releasePushes(ctx, to)
		}
		return err
	}
	s.relayDelivered(ctx, to, msg)
	if msg.Tool == superviseTool {
		s.consumeDueChecks(ctx, signals)
	}
	if msg.nativeFollowUp() {
		go s.releaseAsksForInput(to, true)
	}
	return nil
}

// roomConversations are the conversations of the chats shared with colleagues (assistant/rooms/roomagent). A chat's
// lines do not wait in the relay queue: the chat knows what its conversation has not read and tells it again when free.
type roomConversations struct{ s *Service }

func (c roomConversations) Look(ctx context.Context, session string) (roomagent.Seen, error) {
	s := c.s
	if err := s.conversationIDAvailable(ctx, session); err != nil {
		if keptErrCode(err) == "conversation_deleted" {
			return roomagent.Seen{Gone: true}, nil
		}
		return roomagent.Seen{}, err
	}
	machine := s.conversationMachine(ctx, session, "")
	row, ok, err := s.sessionNow(ctx, machine, session)
	if err != nil {
		return roomagent.Seen{}, err
	}
	if !ok {
		// sessionNow rejects missing rows from a connection without a list.
		device, found, err := s.deviceKnown(ctx, machine)
		return roomagent.Seen{Gone: found && device.Online && device.Reachable}, err
	}
	if !supervision.IsAssistantSession(row) || row.IsDeleted() || row.TurnErrorKind == proto.TurnErrorUnrecoverable {
		return roomagent.Seen{Gone: true}, nil
	}
	return roomagent.Seen{Row: &row, Busy: s.relayBusy(machine, row)}, nil
}

// The manager supplies this reference outside node parameters. A caller cannot nominate a room line.
type roomFilesKey struct{}

func roomFiles(ctx context.Context, method string) *rooms.FileRef {
	if method != DeviceAssistantSend {
		return nil
	}
	ref, _ := ctx.Value(roomFilesKey{}).(*rooms.FileRef)
	return ref
}

// attachRoomFiles runs after receipt lookup on the actual execution machine.
// Only the physical message contains file paths and image bytes.
func (s *Service) attachRoomFiles(ctx context.Context, machine string, p map[string]any, ref *rooms.FileRef) error {
	if ref == nil {
		return nil
	}
	attachments, err := s.rooms.Files(ctx, *ref)
	if err != nil {
		return err
	}
	var images []proto.Image
	var files handedAttachments
	for _, f := range attachments {
		if strings.HasPrefix(f.Mime, "image/") {
			data, mime := f.Data, f.Mime
			if len(data) > proto.ImageBytesLimit {
				fit, err := s.remoteImages.Fit(ctx, data, proto.ImageBytesLimit)
				if err != nil {
					return err
				}
				data, mime = fit.Data, fit.Type
			}
			images = append(images, proto.Image{Mime: mime, Data: base64.StdEncoding.EncodeToString(data)})
			continue
		}
		path, err := s.uploadBytesInto(ctx, machine, f.Name, f.Data, proto.UploadDestAttachment)
		if err != nil {
			return err
		}
		files.Files = append(files.Files, path)
	}
	if len(files.Files) > 0 {
		text, _ := p["text"].(string)
		p["text"] = withAttachments(text, files)
	}
	if len(images) > 0 {
		p["images"] = images
	}
	return nil
}

// Start opens an empty conversation. The first user input is sent only
// after the runtime has returned its actual session ID.
func (c roomConversations) Start(ctx context.Context, id, title string) (string, error) {
	sess, err := c.s.startConversation(ctx, startParams{Origin: OriginRoom, NewSessionID: id})
	if err != nil {
		return "", err
	}
	c.s.titleSet(sess.MachineID, sess.SessionID, title, titleByAssistant)
	c.s.mcpChanges.notify() // its list of tools is a chat's
	return sess.SessionID, nil
}

func (c roomConversations) Send(ctx context.Context, session string, m roomagent.Message) error {
	s, ctx := c.s, c.s.roomTurn(ctx, m)
	machine := s.conversationMachine(ctx, session, "")
	params := map[string]any{"session_id": session, "text": m.Text, "message_source": &m.Source, "resume_only": true, "once_id": m.OnceID}
	pick, kept, err := s.readModelPick(ctx, machine, session)
	if err != nil {
		return err
	}
	if !kept && proto.IsExternalLauncher(pick.Launcher) {
		return i18n.Err("external-adapter.scope_required")
	}
	if kept {
		if err := s.relayOnPick(ctx, machine, session, params, pick); err != nil {
			return err
		}
	}
	return s.call(ctx, machine, DeviceAssistantSend, params, nil)
}

func (s *Service) publicRoomTurn(session string) string {
	if t, ok := s.turnCtx.Current(session); ok && t.Kind == proto.SourceRoom {
		return t.TurnID
	}
	return ""
}

// chatModeCalls are the node calls that start a conversation or change how it runs.
var chatModeCalls = map[string]bool{DeviceAssistantSend: true, DeviceSessionSend: true, DeviceSessionSendOnce: true,
	proto.MethodSessionSendUnseen: true, proto.MethodSessionSteer: true, assistantwire.DeviceAssistantAnswerAgain: true,
	"session.modes": true, "session.start": true, "session.resume": true}

// chatMode is the local owner's policy. A historical room session with no live room stays restricted.
func (s *Service) chatMode(ctx context.Context, id string) (string, error) {
	if room, ok := s.roomAgent.RoomOf(id); ok {
		return s.rooms.PermissionMode(ctx, room)
	}
	if id != "" && s.isRoomConversation(ctx, id) {
		return proto.ModeDefault, nil
	}
	return "", nil
}

// applyChatMode keeps an app send, model pick or relay from overriding the room's policy.
func (s *Service) applyChatMode(ctx context.Context, method string, params map[string]any) (bool, error) {
	if !chatModeCalls[method] {
		return false, nil
	}
	var id string
	for _, key := range []string{"session_id", "new_session_id", "resume_session_id"} {
		if id, _ = params[key].(string); id != "" {
			break
		}
	}
	mode, err := s.chatMode(ctx, id)
	if err != nil || mode == "" {
		return false, err
	}
	params["permission_mode"] = mode
	return true, nil
}

// chatModeParams applies the same policy to the app's calls relayed by the hub.
func (s *Service) chatModeParams(ctx context.Context, method string, raw json.RawMessage) (json.RawMessage, error) {
	if !chatModeCalls[method] {
		return nil, nil
	}
	var params map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&params); err != nil {
		return nil, err
	}
	if changed, err := s.applyChatMode(ctx, method, params); !changed || err != nil {
		return nil, err
	}
	if text, ok := params["text"].(string); ok && text != "" {
		params["text"] = prompts.RoomAudience(text, true)
	}
	return json.Marshal(params)
}

// chatConversation: id is the conversation of a chat shared with a colleague, now or once.
func (s *Service) chatConversation(ctx context.Context, id string) bool {
	if id == "" {
		return false
	}
	_, ok := s.roomAgent.RoomOf(id)
	return ok || s.isRoomConversation(ctx, id)
}

// roomTurn is ctx as the turn m starts is: the owner's own words, or what a colleague's words caused.
func (s *Service) roomTurn(ctx context.Context, m roomagent.Message) context.Context {
	if m.OnceID == "" {
		return ctx
	}
	if m.Files != nil {
		ctx = context.WithValue(ctx, roomFilesKey{}, m.Files)
	}
	in := turnctx.Input{ID: m.OnceID, Origin: turnctx.System, Kind: proto.SourceRoom, Title: m.Source.Title}
	if m.Owner != nil {
		in.Origin, in.Owner = turnctx.Owner, &turnctx.OwnerInput{MessageID: m.Owner.ID, Text: m.Owner.Text}
	} else if m.Cause.Trust != "" {
		ctx = causality.WithContext(ctx, m.Cause)
	}
	return withTurnInput(ctx, in)
}

// relayDeliveryText is what a relayed message says in the conversation: a notice, a supervision message and an answer
// are their own text; a message from another conversation says where it comes from.
func relayDeliveryText(to string, msg relayMsg) string {
	if msg.Tool == superviseTool {
		return msg.Text
	}
	if msg.Tool == noticeTool || msg.Tool == askAnswerTool || msg.Tool == taskEndTool || msg.Tool == prFollowupTool ||
		msg.Tool == chatReplyTool || msg.Tool == relayRefusedTool {
		return msg.Text
	}
	return relayText(msg)
}

// relayDelivered notes a message that went into conversation to: the hop it is working on, or the report turn a
// notice starts.
func (s *Service) relayDelivered(ctx context.Context, to string, msg relayMsg) {
	if msg.Tool == superviseTool {
		return
	}
	if msg.Tool == taskEndTool || msg.Tool == prFollowupTool || msg.Tool == relayRefusedTool {
		return // a record for the conversation that planned the task (or a closed task's PR follow-up): no hop of any chain, no push of its own
	}
	if msg.Tool == chatReplyTool {
		s.chatReplyDelivered(to, msg) // others' words: no hop of any chain; the next one about that chat waits its gap
		return
	}
	if msg.Tool == noticeTool || msg.Tool == askAnswerTool {
		if msg.Tool == askAnswerTool {
			s.noteExpiredAnswerDelivery(ctx, msg)
		}
		s.noteReportTurn(to) // the answer to a task's notice (or to the owner's late call) is pushed however quick it was (#3438)
		return
	}
	now := time.Now().UTC()
	b := &s.relays
	b.mu.Lock()
	if s.relayLocked(ctx) {
		hp := relayHop{Hop: msg.Hop, At: now, From: msg.From} // a request: its first message back is the answer (hopLocked)
		if msg.Answer {
			// The answer to a question of its own: a request it works on is still to be answered.
			hp.From = ""
			if old, ok := b.st.Hops[to]; ok && now.Sub(old.At) <= conversation.RelayHopMemory {
				hp.From = old.From
			}
		}
		b.st.Hops[to] = hp
		s.saveRelayLocked()
	}
	b.mu.Unlock()
}

// sameRelayHeadContent compares the message generation, ignoring only the attempt progress the draining writer saves
// before and during its own send. Text, signals, withdrawal and every other content field still have to match exactly.
func sameRelayHeadContent(a, b relayMsg) bool {
	a.TriedAt, b.TriedAt = time.Time{}, time.Time{}
	a.Looks, b.Looks = 0, 0
	a.LookAfter, b.LookAfter = time.Time{}, time.Time{}
	a.DoubtedAt, b.DoubtedAt = time.Time{}, time.Time{}
	return a == b
}

// relayDeliveryCoversHead reports a narrowly narrowed in-flight supervision head: the original send is still live, the
// current head was withdrawn by a confirmation, and every remaining signal was already in that original send. A new or
// changed signal is never covered. The original delivered text proves all of them, so the narrowed head may leave too.
func relayDeliveryCoversHead(id string, current, sent relayMsg) bool {
	if sent.Tool != superviseTool || sent.Withdrawn || !current.Withdrawn || relayMsgID(id, current) != relayMsgID(id, sent) {
		return false
	}
	remaining, currentStructured := decodeDigestSignals(current.Signals)
	delivered, sentStructured := decodeDigestSignals(sent.Signals)
	if !currentStructured || !sentStructured {
		return false
	}
	for _, g := range remaining {
		if !slices.ContainsFunc(delivered, func(old superviseSignal) bool { return old.id() == g.id() && old.Key == g.Key }) {
			return false
		}
	}
	return true
}

// takeRelayHeadLocked removes msg when it is still the queue head and returns the withdrawn signals to replay.
// relays.mu is held; the outbox update and queue removal are saved together by the caller.
func (s *Service) takeRelayHeadLocked(id string, msg relayMsg, replayOK bool) (replay []superviseSignal) {
	b := &s.relays
	q := b.st.Queue[id]
	if len(q) == 0 {
		return nil
	}
	covered := relayDeliveryCoversHead(id, q[0], msg)
	if !sameRelayHeadContent(q[0], msg) && !covered {
		return nil // another writer changed the head: this copy neither removed it nor owns its replay
	}
	if covered {
		// A confirmation re-durable-ized the remaining signals in case the in-flight original never landed. It did land,
		// so its original structured payload acknowledges those retained stretches with the head removal (#5732).
		if signals, structured := decodeDigestSignals(msg.Signals); structured {
			ackSupervisePendingLocked(b.st.SupervisePending, signals)
			if len(b.st.SupervisePending) == 0 {
				b.st.SupervisePending = nil
			}
		}
	}
	if replayOK && msg.Withdrawn {
		if signals, structured := decodeDigestSignals(msg.Signals); structured {
			// A withdrawn head never delivered this copy. Restore only its remaining signals, atomically with removing the
			// head; a newer durable stretch of the same id still wins (#5732).
			if b.st.SupervisePending == nil {
				b.st.SupervisePending = map[string]superviseSignal{}
			}
			for _, g := range signals {
				cur, exists := b.st.SupervisePending[g.id()]
				if !exists {
					cur = g
					b.st.SupervisePending[g.id()] = cur
				}
				replay = append(replay, cur)
			}
		}
	}
	b.st.Queue[id] = q[1:]
	delete(b.doubted, relayMsgID(id, msg)) // durable and in-memory delivery evidence leave only with the actual head
	if len(b.st.Queue[id]) == 0 {
		delete(b.st.Queue, id)
	}
	return replay
}

// drainRelays retries queued deliveries, and reports whether a listed conversation has a send under way.
func (s *Service) drainRelays(machine string, list []proto.Session) bool {
	blocking, main := s.blockingSessions(machine), s.settings(context.Background()).Main
	nodes, ok := s.physicalDevices().(nodeAnnouncer)
	announced := ok && nodes.NodeAnnounced(machine, nodeproto.SupervisionMidTurn)
	steered := map[string]bool{} // a running turn its head goes into (relayMsg.MidTurn)
	b := &s.relays
	b.mu.Lock()
	if !s.relayLocked(context.Background()) || len(b.st.Queue) == 0 {
		b.mu.Unlock()
		return false
	}
	var due []string
	active := false
	held := map[string]time.Duration{}
	now := time.Now()
	for _, c := range list {
		if b.draining[c.SessionID] {
			active = true
			continue
		}
		if len(b.st.Queue[c.SessionID]) > 0 && !c.Starting {
			running := agentguard.RelayBusy(c) || blocking[c.SessionID]
			steer := supervision.MidTurnOpen(c.SessionID == main, agentguard.TurnActive(c), c.Starting, blocking[c.SessionID], announced)
			i, wait := b.pickLocked(c.SessionID, now, running, steer)
			// A terminal logical receipt can retire the exact source envelope
			// during a running turn. It never authorizes another send.
			confirmed := false
			for pos, msg := range b.st.Queue[c.SessionID] {
				if msg.TriedAt.IsZero() || msg.stopped(c.SessionID) {
					continue
				}
				state, err := s.logicalRelayState(context.Background(), machine, c.SessionID, msg)
				if err == nil && (state == "accepted" || state == "rejected" || state == "cancelled") {
					i, confirmed = pos, true
					break
				}
			}
			if last, stuck := b.stuck[c.SessionID]; !confirmed && stuck && i >= 0 && b.st.Queue[c.SessionID][i] == last {
				// Only the message it failed to take is left to go: tried again after a gap, not on every list.
				if gap := relayRetryGap - now.Sub(b.failedAt[c.SessionID]); gap > 0 {
					held[c.SessionID] = gap
					continue
				}
			}
			if i < 0 {
				if wait > 0 {
					held[c.SessionID] = wait
				}
				continue
			}
			b.frontLocked(c.SessionID, i)
			b.draining[c.SessionID], steered[c.SessionID] = true, running && steer
			due = append(due, c.SessionID)
		}
	}
	b.mu.Unlock()
	for id, wait := range held {
		s.drainAfter(machine, id, wait)
	}
	for _, id := range due {
		go func(id string) {
			// A transfer must finish before a supervision drain selects its routing state.
			s.supervise.routingMu.RLock()
			defer s.supervise.routingMu.RUnlock()
			b.mu.Lock()
			q := b.st.Queue[id]
			if len(q) == 0 {
				delete(b.draining, id)
				b.mu.Unlock()
				return
			}
			msg := q[0]
			original, signals := msg, msg.Signals // signals: all it held when it was queued, whatever a recheck keeps of them
			b.mu.Unlock()
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			// A needs notice may have been answered on the phone after it queued while the agent's node still
			// reported blocked (#4332): ask the task once more right before it would interrupt. A node that cannot
			// be reached is not an answer, so its notice stays queued for a later drain.
			stale, keep := msg.Withdrawn || msg.Tool == prFollowupTool, false
			// Earlier managers queued room closeouts. Decisions share the tool but come from a decision ID.
			if msg.Tool == taskEndTool && strings.HasPrefix(msg.From, "todo_") && s.chatConversation(ctx, id) {
				stale = true
			}
			if !stale && msg.Tool == noticeTool && msg.State == "needs" {
				// The loading read covers a hub restart whose first drain runs before the todos were read in:
				// an unreadable todo is unknown, so the notice is delivered as without the recheck.
				if t, ok, _ := s.todo(ctx, msg.From); ok && t.Quiet {
					if waits, known := s.taskNeedsRecheck(ctx, t); !known {
						keep = true
					} else if !waits {
						stale = true
					}
				}
			}
			var err error
			var retry time.Duration
			landed := false
			logical := false
			// Older queues cleared TriedAt on a definite refusal even though
			// the logical input had a permanent receipt. Check before rendering.
			attempted := !msg.TriedAt.IsZero()
			if attempted || msg.Tool == superviseTool && msg.OnceID != "" {
				state, readErr := s.logicalRelayState(ctx, machine, id, msg)
				logical = readErr != nil || state != ""
				if logical {
					// ReserveAttempt precedes admission. Without proof for this exact
					// review, require the ordinary payload comparison even on restart.
					landed = attempted && state == "accepted" && (msg.Tool != superviseTool || msg.InputProof == msg.inputProof(machine, id))
					keep = state != "accepted" && state != "rejected" && state != "cancelled"
					if state == "cancelled" {
						stale = true
					}
					if landed {
						s.relayDelivered(ctx, id, msg)
						if msg.nativeFollowUp() {
							go s.releaseAsksForInput(id, true)
						}
					}
					if state == "rejected" && !stale {
						if msg.Tool == superviseTool && msg.awaitsMain() {
							err = errReviewRejected
						} else {
							err = logicalRefusal(ctx, "unavailable")
						}
					}
				}
			}
			if !logical && !stale && !keep && !msg.TriedAt.IsZero() {
				landed = s.lookForRelay(machine, id, &msg)
				if !landed && msg.Looks < relayLookLimit {
					keep, retry = true, relayLookGap
				}
			}
			if err == nil && !stale && !keep && !landed && msg.Tool == superviseTool {
				var checked relayMsg
				checked, stale, keep = s.recheckQueuedDigest(ctx, id, original)
				if !stale && !keep {
					original, msg = checked, checked
				}
			}
			midTurn := steered[id] && msg.MidTurn
			if err == nil && !stale && !keep && !landed {
				msg, retry, err = s.tryQueuedRelay(supervision.WithMidTurn(ctx, midTurn), machine, id, &original)
				keep = retry > 0 || errors.Is(err, errLogicalPending)
			}
			if midTurn && err != nil && !errors.Is(err, errLogicalPending) && relayFailureOf(err) == relayFailedBusy { // its agent takes nothing mid-turn: after the turn
				msg.MidTurn, keep = false, true
			}
			// Withdrawing the text does not erase an earlier send's outcome. If its in-doubt line has since landed, the
			// original mixed digest already carried every remaining signal, so none of them may be replayed (#5732).
			landed = landed || !logical && msg.Withdrawn && s.relayLanded(machine, id, msg)
			if !logical && landed && msg.Tool == askAnswerTool {
				s.noteExpiredAnswerDelivery(ctx, msg)
			}
			if msg.Tool == superviseTool && (landed || !stale && !keep && err == nil) {
				if list, ok := decodeDigestSignals(msg.Signals); ok {
					s.supervise.dedupMu.Lock()
					supervision.ConfirmQueuedDigest(ctx, s.supervisionFlow, id, list, &digestRun{s: s})
					s.supervise.dedupMu.Unlock()
					if landed {
						s.consumeDueChecks(ctx, list)
					}
				}
			}
			cancel()
			// What the failure says (relayFailureOf): refused for good, it leaves the queue once unless its kind keeps it
			// (relayRefused), and then is what follows; gone, it leaves; any other, it is tried again after a gap.
			var failure relayFailure
			refused, stays := false, false
			var then func(context.Context)
			if errors.Is(err, errReviewRejected) {
				// The input is terminal but Main still owes this review. Keep the
				// exact envelope out of subsequent merges and timed retries.
				msg.StoppedFor = id
				keep, logical = true, true
			} else if err != nil && !keep {
				failure = relayFailureOf(err)
				if failure == relayFailedRefused {
					refused = true
					stays, then = s.relayRefused(machine, id, msg, err)
				}
			}
			leaves := stale && !keep || refused && !stays || !keep && (err == nil || failure == relayFailedGone && !msg.awaitsMain())
			b.mu.Lock()
			delete(b.draining, id)
			// An inline answer may have committed while this send was in flight. Apply its result to the loaded queue.
			if !b.loaded {
				reloadCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				loaded := s.relayLocked(reloadCtx)
				cancel()
				if !loaded {
					s.drainAfterLocked(machine, id, relayRetryGap)
					b.mu.Unlock()
					return
				}
			}
			delete(b.stuck, id)
			delete(b.failedAt, id)
			if err != nil && !keep && !leaves && failure != relayFailedInDoubt {
				b.failedAt[id] = time.Now()
			}
			taken := false
			var replay []superviseSignal
			if leaves {
				queuedBefore := len(b.st.Queue[id])
				replay = s.takeRelayHeadLocked(id, msg, !landed && !refused)
				taken = len(b.st.Queue[id]) < queuedBefore
				if taken {
					s.saveRelayLocked()
				} else if len(b.st.Queue[id]) > 0 {
					// Another writer replaced the head while this send was outside the lock. The current head still needs
					// its own delivery decision; this copy neither acknowledges it nor records a delivered receipt.
					s.drainAfterLocked(machine, id, 0)
				}
			} else {
				if q := b.st.Queue[id]; len(q) > 0 && q[0] == original && q[0] != msg {
					q[0] = msg
					if err := s.saveRelayLocked(); err != nil {
						q[0], msg = original, original
					} else if msg.stopped(id) {
						then = func(ctx context.Context) { s.reportRelayRefused(ctx, machine, id, msg.Tool) }
					}
				}
				b.stuck[id] = msg // the next drain takes another one first (pickLocked)
			}
			switch {
			case errors.Is(err, errLogicalPending):
				if state, _ := s.logicalRelayState(context.Background(), machine, id, msg); state == "accepted" || state == "rejected" || state == "cancelled" {
					s.drainAfterLocked(machine, id, 0)
				}
			case logical && keep:
				// The dispatcher wakes this relay when it has proof.
			case retry > 0:
				s.drainAfterLocked(machine, id, retry)
			case msg.nativeFollowUp() && taken && len(b.st.Queue[id]) > 0:
				s.drainAfterLocked(machine, id, 0)
			case (msg.nativeFollowUp() || msg.Tool == superviseTool) && !leaves && (!refused || msg.awaitsMain()) && failure != relayFailedSetup && relayRetryGap > 0:
				s.drainAfterLocked(machine, id, relayRetryGap)
			}
			b.mu.Unlock()
			if len(replay) > 0 {
				s.restoreDigest(replay)
			}
			if taken && msg.Tool == superviseTool && stale && !msg.Withdrawn {
				// A now-moot stop is covered by the task decision that made
				// it obsolete. It cannot be recovered as a fresh stop.
				if retired, ok := decodeDigestSignals(msg.Signals); ok && !logical {
					s.turnsTold(context.Background(), retired)
				}
			}
			if taken && msg.Tool == superviseTool {
				s.supervise.forgetQueued(id, signals) // it is no longer waiting there, told or withdrawn
				if !stale && (err == nil || landed) {
					s.supervise.seenRules.Confirm(msg.reviewReceipt)
				}
			}
			if taken && !stale && err == nil {
				s.availQueueDelivered(machine, id, msg, time.Now())
			}
			if taken {
				s.publish(context.Background()) // it no longer shows waiting
			}
			if then != nil {
				then(context.Background())
			}
			if stale && !keep || refused && !stays {
				if list, err := s.sessions(context.Background(), machine); err == nil {
					s.drainRelays(machine, list) // a message queued behind the stale or refused one is due as well
				}
			} else if !keep && err != nil && !refused { // relayRefused logged a refusal
				s.logf("relay to %s: %v", short(id), err)
			}
		}(id)
	}
	return active || len(due) > 0
}

// --- the tools (definitions in prompts/mcp/assistant) ---

// assistantConversation finds an assistant conversation by full id or prefix on the assistant's machine.
func (s *Service) assistantConversation(ctx context.Context, id string) (proto.Session, error) {
	return s.conversation.Find(ctx, id, nil, true)
}

func conversationName(c proto.Session, main string) string {
	if c.SessionID == main {
		return "主对话"
	}
	if t := conversation.ExplicitTitle(c); t != "" {
		return t
	}
	return "新对话"
}

// nameForModel is a conversation's name as a model reads it: those Persona gives (conversationName, relayFrom) are the
// app's own words, any other is the title as it stands.
func nameForModel(name string) string {
	switch name {
	case "主对话": // i18n-ignore: the name a relay queue keeps
		return "Main chat"
	case "新对话": // i18n-ignore: the name a relay queue keeps
		return "New chat"
	case "另一段对话": // i18n-ignore: the name a relay queue keeps
		return "Another chat"
	}
	return name
}

func (s *Service) toolConversationsList(ctx context.Context, self string, args json.RawMessage) (string, error) {
	space, err := s.knownSpace(ctx, self)
	if err != nil {
		return "", err
	}
	return s.conversation.ToolList(ctx, self, space, s.chatConversation(ctx, self), args)
}

func (s *Service) toolConversationRead(ctx context.Context, self string, args json.RawMessage) (string, error) {
	var a struct {
		Conversation string `json:"conversation"`
		readsize.Query
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", err
	}
	c, err := s.ownSpaceConversation(ctx, self, a.Conversation, true)
	if err != nil {
		return "", err
	}
	head := fmt.Sprintf("“%s” %s (%s)", nameForModel(conversationName(c, s.settings(ctx).Main)), c.SessionID, stateNames[c.State])
	return s.readAgentPage(ctx, c.MachineID, c.SessionID, a.Query, head, "", true)
}

// toolConversationSend is agent_send to an assistant conversation c: delivered through the relay, which wakes its receiver.
// Only ordinary relays can carry a verified owner quote or invite an answer.
func (s *Service) toolConversationSend(ctx context.Context, self, room string, c proto.Session, text string) (proto.ToolResult, error) {
	if strings.TrimSpace(text) == "" {
		return proto.ToolResult{}, errors.New("text is empty")
	}
	if c.SessionID == self {
		return proto.ToolResult{}, errors.New("that is this conversation: you can't send a message to yourself")
	}
	// The dispatch policy runs after the target is known and before relayAllowed, whose rate-limit bookkeeping a
	// refused send must not consume.
	if err := s.dispatchSendGuard(ctx, self, c.MachineID, c.SessionID, text); err != nil {
		return proto.ToolResult{}, err
	}
	from, err := s.relayFrom(ctx, self)
	if err != nil {
		return proto.ToolResult{}, err
	}
	sender := s.withTurn(ctx, self)
	turn, _ := turnctx.From(sender)
	cfg := s.settings(ctx)
	if cfg.Main == self && s.chatConversation(ctx, c.SessionID) {
		return proto.ToolResult{}, errors.New("room notices are one-way. Use room_send only for an intended public post")
	}
	var quote *relayRequest
	if room == "" {
		quote = s.turnQuote(sender, self)
	}
	route := conversation.RelayRoute{FromMain: cfg.Main != "" && cfg.Main == self, Queue: true}
	now := time.Now()
	if quote != nil && quote.MessageID != "" && now.Sub(quote.At) <= conversation.RelayHopMemory {
		route.Quote = quote.Conversation + "/" + quote.MessageID // the owner's own request: free once per target (#10400)
	}
	adm, err := s.relayAdmit(route, self, c.SessionID, now)
	if err != nil {
		return proto.ToolResult{}, err
	}
	msg := relayMsg{From: self, FromTitle: from, Tool: "conversation_send", Text: text, Hop: adm.Hop,
		Answer: adm.Answer || room != "", RoomID: room, At: time.Now().UTC(), Quote: quote}
	if turn.Conversation == self && !turn.ByOwner() {
		msg.ScheduleRunID = turn.ScheduleRunID
	}
	if !adm.Due.IsZero() {
		msg.Due = adm.Due.UTC()
	}
	name := nameForModel(conversationName(c, s.settings(ctx).Main))
	target := c
	target.Title = name
	if room != "" {
		target = proto.Session{SessionID: roomagent.Main, Title: name}
	}
	back := quoteNote(quote)
	if s.unarchiveOnSend(c.MachineID, c.SessionID) {
		back = " It was archived; it is back in the list."
	}
	delivery := conversationSend{s: s, target: c, message: msg}
	reply, state, err := s.conversation.SendRelay(ctx, target, back, adm, &delivery)
	inputID := relayMsgID(c.SessionID, delivery.message)
	if err != nil {
		return toolreg.WorkResult(reply, agents.SendFailureReceipt(target, inputID, err, !delivery.message.TriedAt.IsZero() || sendUnknown(err)), err)
	}
	return toolreg.WorkResult(reply, agents.AgentSendReceipt(target, inputID, state, ""), nil)
}

type conversationSend struct {
	s       *Service
	target  proto.Session
	message relayMsg
}

func (send *conversationSend) TrySend(ctx context.Context) (queueable bool, err error) {
	s, target := send.s, send.target
	err = s.tryDirectRelay(ctx, target.MachineID, target.SessionID, &send.message)
	if err == nil {
		return false, nil
	}
	switch relayFailureOf(err) {
	case relayFailedInDoubt:
		return true, err
	case relayFailedNotNow, relayFailedBusy:
		b := &s.relays
		b.mu.Lock()
		if b.failedAt != nil {
			b.failedAt[target.SessionID] = time.Now()
		}
		b.mu.Unlock()
		return true, err
	default:
		return false, err
	}
}

func (send *conversationSend) QueueSend(ctx context.Context, rateLimited bool) int {
	s, target := send.s, send.target
	n := s.queueRelay(target.SessionID, send.message)
	if n == 0 {
		return 0
	}
	s.publish(ctx)
	if rateLimited {
		s.drainRelays(target.MachineID, []proto.Session{target})
	} else {
		s.drainAfter(target.MachineID, target.SessionID, relayRetryGap)
	}
	return n
}

// relayFrom is the sending conversation's name (its message's hop is relayAllowed's).
func (s *Service) relayFrom(ctx context.Context, self string) (string, error) {
	if self == "" {
		return "", errors.New("only a Persona conversation can do this")
	}
	name := "另一段对话"
	if c, err := s.assistantConversation(ctx, self); err == nil {
		name = conversationName(c, s.settings(ctx).Main)
	}
	return name, nil
}

func (s *Service) queuedFor(id string) int {
	b := &s.relays
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.relayLocked(context.Background()) {
		return 0
	}
	return len(b.st.Queue[id])
}

// selfSpace is the space of conversation self ("" the assistant's own, and for a caller that is no conversation), and
// whether it could be told (the assistant's machine lists it).
func (s *Service) selfSpace(ctx context.Context, self string) (string, bool) {
	if self == "" {
		return "", true
	}
	c, ok := s.session(ctx, s.settings(ctx).MachineID, self)
	if !ok {
		return "", false
	}
	return spaceOf(c), true
}

// knownSpace is selfSpace for the tools that reach other conversations. One that can't be told is taken for the
// assistant's own: those tools then reach the assistant's conversations only, never a space's, so a space's
// conversations stay out of reach either way (the worst case is a space's conversation seeing the assistant's list).
func (s *Service) knownSpace(ctx context.Context, self string) (string, error) {
	space, _ := s.selfSpace(ctx, self)
	return space, nil
}

// ownSpaceConversation finds conversation id among those of self's space: the conversations of different spaces (the
// assistant's own included) don't read, rename, archive or message each other.
func (s *Service) ownSpaceConversation(ctx context.Context, self, id string, includeArchived bool) (proto.Session, error) {
	space, err := s.knownSpace(ctx, self)
	if err != nil {
		return proto.Session{}, err
	}
	if row, ok, err := s.deletedConversation(ctx, s.settings(ctx).MachineID, id); err != nil {
		return proto.Session{}, err
	} else if ok && row.Space == space {
		return proto.Session{}, s.conversationAvailable(ctx, row.Machine, id)
	}
	return s.conversation.Find(ctx, id, &space, includeArchived)
}
