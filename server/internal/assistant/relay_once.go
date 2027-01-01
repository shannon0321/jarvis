package assistant

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/conversation"
	"github.com/shannon0321/jarvis/server/internal/assistant/inbox"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const (
	relayLookGap    = conversation.RelayLookGap
	relayLookLimit  = conversation.RelayLookLimit
	relayCheckWait  = conversation.RelayCheckWait
	relayClockSlack = conversation.RelayClockSlack
)

type queuedRelayKey struct{}

func queuedRelay(ctx context.Context) *queuedRelayDelivery {
	q, _ := ctx.Value(queuedRelayKey{}).(*queuedRelayDelivery)
	return q
}

// The logical store binds the full input (including the delivery-time
// targets and receipts) to its ID. Pin the source envelope that passed that
// check so a later task revision cannot change the meaning of its receipt.
func (msg relayMsg) inputProof(machine, to string) string {
	msg.InputProof = ""
	body, _ := json.Marshal([]any{machine, to, msg})
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func (q *queuedRelayDelivery) bindInput(machine, to, client string) {
	if q != nil && q.machine == machine && q.to == to && client == "segment-once:"+relayMsgID(to, q.current) {
		q.current.InputProof = q.current.inputProof(machine, to)
	}
}

// A withdrawn digest can no longer start a turn, even when an earlier
// unadmitted send left its logical position waiting for idle.
func (s *Service) relayStillPending(ctx context.Context, to, id string) (bool, error) {
	b := &s.relays
	b.mu.Lock()
	if !s.relayLocked(ctx) {
		b.mu.Unlock()
		return false, errors.New("cannot load supervision relay")
	}
	var source relayMsg
	for _, m := range b.st.Queue[to] {
		if relayMsgID(to, m) == id {
			source = m
			break
		}
	}
	b.mu.Unlock()
	if source.Tool == "" || source.Withdrawn {
		return false, nil
	}
	list, structured := decodeDigestSignals(source.Signals)
	if !structured {
		return true, nil
	}
	here, web := s.settings(ctx), s.webBase(ctx)
	for _, g := range list {
		_, live, retry := s.digestEntryWithDeferral(ctx, g, web, false)
		if retry {
			return false, errLogicalPending
		}
		if !live || s.recheckDigestTo(ctx, here, g) != to {
			// Withdraw this occurrence and let the existing source regather
			// the rest after the cancelled input settles.
			s.supervise.dedupMu.Lock()
			s.retractSuperviseSignalLocked(g)
			s.supervise.dedupMu.Unlock()
			return false, nil
		}
	}
	return true, nil
}

var errLogicalPending = errors.New("logical delivery awaits a receipt")
var errReviewRejected = errors.New("logical input rejected the Main review")

func (msg relayMsg) stopped(to string) bool {
	return msg.StoppedFor != "" && msg.StoppedFor == to && !msg.Withdrawn
}

// The source relay retains its effects until the ordered input settles. A
// transcript search cannot supersede a logical delivery record.
func (s *Service) logicalRelayState(ctx context.Context, machine, to string, msg relayMsg) (string, error) {
	st, ok := s.store().(logicalSwitchStore)
	if !ok {
		return "", nil
	}
	return st.ConversationInputState(ctx, machine, to, "segment-once:"+relayMsgID(to, msg))
}

// A settlement may race the return of the original relay admission. The
// draining writer checks once more on release, under the same relay lock.
func (s *Service) logicalRelaySettled(ctx context.Context, machine, to, id string) {
	b := &s.relays
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.relayLocked(ctx) || b.draining[to] {
		return
	}
	for _, msg := range b.st.Queue[to] {
		if !msg.stopped(to) && ("segment-once:"+relayMsgID(to, msg) == id || msg.TriedAt.IsZero()) {
			delete(b.stuck, to)
			s.drainAfterLocked(machine, to, 0)
			return
		}
	}
}

func relayMsgID(to string, msg relayMsg) string {
	if msg.OnceID != "" {
		return msg.OnceID
	}
	return conversation.RelayID(to, msg.From, msg.Tool, msg.State, msg.At, msg.Text)
}

// relayInDoubt: a message the manager sent by itself may have gone in: no answer came to it, or its node says so.
func relayInDoubt(err error) bool {
	return inbox.ReplyInDoubt(err) || errors.Is(err, rpc.ErrClosed) || nodeDelivered(err) == "unknown" || refusedWith(err, assistantwire.CodeDeliveryUnknown)
}

func relayWords(s string) string { return conversation.RelayWords(s) }

func (s *Service) relayArrived(machine, to string, msg relayMsg) (bool, error) {
	return s.conversation.RelayArrived(machine, to, conversation.RelayEvidence{
		Text: relayDeliveryText(to, msg), From: msg.From, OnceID: relayMsgID(to, msg),
		FromConversation: msg.Tool == "conversation_send" || msg.Tool == "conversation_new", TriedAt: msg.TriedAt,
	})
}

// lookForRelay notes a match as delivered. Otherwise it advances the relay's look schedule.
func (s *Service) lookForRelay(machine, to string, msg *relayMsg) bool {
	landed, err := s.relayArrived(machine, to, *msg)
	if landed {
		s.logf("relay to %s: a try in doubt is in the conversation, taken as delivered", short(to))
		s.relayDelivered(context.Background(), to, *msg)
		return true
	}
	if err != nil {
		s.logf("relay to %s: transcript check failed: %v", short(to), err)
	}
	msg.Looks, msg.LookAfter = s.conversation.NextRelayLook(msg.Looks)
	return false
}

// tryDirectRelay carries an immediate try's start into the queue if the send ends in doubt.
func (s *Service) tryDirectRelay(ctx context.Context, machine, to string, msg *relayMsg) error {
	tried := time.Now().UTC()
	err := s.deliverRelay(ctx, machine, to, *msg)
	if errors.Is(err, errLogicalPending) {
		msg.TriedAt = tried
	} else if relayInDoubt(err) {
		msg.TriedAt = tried
		if msg.Tool == superviseTool {
			if s.lookForRelay(machine, to, msg) {
				return nil
			}
			s.releasePushes(context.Background(), to)
		}
	}
	return err
}

// queuedRelayDelivery keeps the reserved head and its persisted attempt metadata in the relay transaction.
type queuedRelayDelivery struct {
	s                 *Service
	machine, to       string
	head              *relayMsg
	previous, current relayMsg
}

func (s *Service) tryQueuedRelay(ctx context.Context, machine, to string, head *relayMsg) (relayMsg, time.Duration, error) {
	q := queuedRelayDelivery{s: s, machine: machine, to: to, head: head, previous: *head, current: *head}
	retry, err := s.conversation.TryQueuedRelay(ctx, to, head.TriedAt, relayRetryGap, &q)
	return q.current, retry, err
}

func (q *queuedRelayDelivery) ReserveAttempt(triedAt time.Time) (bool, error) {
	b := &q.s.relays
	b.mu.Lock()
	defer b.mu.Unlock()
	head := b.st.Queue[q.to]
	if !b.loaded || len(head) == 0 || head[0] != q.previous {
		return false, nil
	}
	msg := q.previous
	msg.InputProof = ""
	msg.TriedAt, msg.Looks, msg.LookAfter = triedAt, 0, time.Time{}
	head[0] = msg
	if err := q.s.saveRelayLocked(); err != nil {
		head[0] = q.previous
		return false, err
	}
	*q.head, q.current = msg, msg
	return true, nil
}

func (q *queuedRelayDelivery) SendAttempt(ctx context.Context) (inDoubt bool, err error) {
	if q.current.Tool == superviseTool {
		ctx = context.WithValue(ctx, queuedRelayKey{}, q)
	}
	err = q.s.deliverRelay(ctx, q.machine, q.to, q.current)
	inDoubt = relayInDoubt(err)
	if !inDoubt && !errors.Is(err, errLogicalPending) {
		q.current = q.previous // a refusal adds no doubt; keep any earlier try's mark
	}
	return inDoubt, err
}

func (q *queuedRelayDelivery) LookForAttempt() bool {
	return q.s.lookForRelay(q.machine, q.to, &q.current)
}

func (q *queuedRelayDelivery) RememberDoubt(ctx context.Context) {
	b := &q.s.relays
	b.mu.Lock()
	if b.doubted == nil {
		b.doubted = map[string]time.Time{}
	}
	msg := q.current
	id := relayMsgID(q.to, msg)
	triedAt, ok := b.doubted[id]
	if !ok {
		triedAt = msg.TriedAt
		b.doubted[id] = triedAt
	}
	if msg.Tool == superviseTool {
		// Keep ambiguous delivery evidence with its durable head through a restart or a concurrent signal rewrite.
		head := b.st.Queue[q.to]
		for i := range head {
			if relayMsgID(q.to, head[i]) != id || !head[i].DoubtedAt.IsZero() {
				continue
			}
			head[i].DoubtedAt = triedAt
			head[i].Looks, head[i].LookAfter = msg.Looks, msg.LookAfter
			b.st.Queue[q.to] = head
			_ = q.s.saveRelayLocked()
			break
		}
	}
	b.mu.Unlock()
	if msg.Tool == superviseTool && !supervision.MidTurn(ctx) {
		q.s.releasePushes(context.Background(), q.to)
	}
}

// relayLanded says whether an earlier try of msg that ended in doubt has gone in since: its line may come after the
// look (relaySettled), and a node restarted in between no longer knows the once_id. Found, it is noted as delivered.
func (s *Service) relayLanded(machine, to string, msg relayMsg) bool {
	b := &s.relays
	b.mu.Lock()
	tried, ok := b.doubted[relayMsgID(to, msg)]
	b.mu.Unlock()
	if !ok && !msg.DoubtedAt.IsZero() {
		tried, ok = msg.DoubtedAt, true // the durable head survived a manager restart
	}
	if !ok && msg.Withdrawn && !msg.At.IsZero() {
		// The original send may have landed just before a restart removed the process, after withdrawal but before the
		// queue head was removed. No doubt was recorded for that acknowledged send; its original timestamp still bounds
		// the transcript lookup, so an older identical line is not accepted as this delivery.
		tried, ok = msg.At, true
	}
	if !ok {
		return false
	}
	msg.TriedAt = tried
	landed, err := s.relayArrived(machine, to, msg)
	if err != nil || !landed {
		return false
	}
	s.logf("relay to %s: an earlier try in doubt is in the conversation, taken as delivered", short(to))
	s.relayDelivered(context.Background(), to, msg)
	s.forgetDoubt(to, msg)
	return true
}

func (s *Service) forgetDoubt(to string, msg relayMsg) {
	b := &s.relays
	b.mu.Lock()
	delete(b.doubted, relayMsgID(to, msg))
	b.mu.Unlock()
}
