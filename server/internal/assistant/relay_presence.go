package assistant

import (
	"context"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"

	"github.com/shannon0321/jarvis/server/internal/assistant/agentguard"
	"github.com/shannon0321/jarvis/server/internal/assistant/conversation"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Legacy notices and scheduled runs respect owner presence. Native follow-ups leave
// ordering to the target runtime. The relay queue tracks retries and admission.
const (
	// ownerPresentFor is how long after the owner's last message in a conversation nothing from the system is
	// delivered to it.
	ownerPresentFor = 2 * time.Minute
	// relayDecisionMax is the longest a message that waits on a decision is held for a present owner, counted from
	// when it queued: the time a card stays on one rung (askHoldFor).
	relayDecisionMax = 5 * time.Minute
	// ownerTurnStartWait is the safety limit for an owner-turn gate whose round no session list ever shows working
	// (a send the node refused, a conversation the list dropped): it releases anyway so the queue cannot stick.
	ownerTurnStartWait = time.Minute
	// ownerTurnMax is the hard cap for a gate whose round a list keeps showing working without an end (a reconnect
	// back to the same turn, a stuck node). The owner speaking again refreshes it.
	ownerTurnMax = 30 * time.Minute
	// handoverLook is how soon the queue of a conversation handing over is looked at again.
	handoverLook = time.Second
)

// holdLimits are how long the queue waits for the owner: b.limits, else the constants above. b.mu is held.
func (b *relayBook) holdLimits() conversation.RelayHoldPolicy {
	if b.limits != nil {
		return *b.limits
	}
	return conversation.RelayHoldPolicy{Presence: ownerPresentFor, DecisionMax: relayDecisionMax, TurnStart: ownerTurnStartWait, TurnMax: ownerTurnMax, Handover: handoverLook}
}

// The ranks of the queue, first to go first; within a rank the one that queued first.
const (
	relayRankAnswer   = iota // the owner's late answer to a native question question (ask_todo.go)
	relayRankDecision        // a supervision message or task notice that waits on a decision
	relayRankReport          // an outcome the conversation is to report to the owner (a task's notice)
	relayRankOther           // everything else: other supervision messages, messages from conversations, records
)

// decisionWaiting: somebody waits on what msg starts (the owner's late answer, an agent that needs an answer or was
// cut off, a start that failed), so a present owner holds it for relayDecisionMax at most.
func (msg relayMsg) decisionWaiting() bool {
	switch msg.Tool {
	case askAnswerTool:
		return true
	case superviseTool:
		return msg.Urgent
	case noticeTool:
		return msg.State == "needs" || msg.State == "interrupted" || msg.State == "failed"
	}
	return false
}

// rank is msg's rank in a conversation's queue.
func (msg relayMsg) rank() int {
	switch {
	case msg.Tool == askAnswerTool:
		return relayRankAnswer
	case msg.decisionWaiting():
		return relayRankDecision
	case msg.Tool == noticeTool:
		return relayRankReport
	}
	return relayRankOther
}

// waitsOnDecision: somebody waits on what the signal asks for. Narrower than urgent, which is how soon a supervision
// message goes out: a start the supervisor's retry brought about and a report that the work is done are told soon, yet
// nobody waits on them.
func (g superviseSignal) waitsOnDecision() bool {
	return !g.EarlyReport && supervision.Signal(g).WorkerReview() || g.Kind == sigMainCloseout || g.Kind == sigWorkerInput || g.Kind == sigWorkerFault && (g.FaultKind == "start_failed" || g.FaultKind == "turn_error")
}

// anyDecision: one of the signals of a supervision message waits on a decision (relayMsg.Urgent).
func anyDecision(list []superviseSignal) bool {
	return slices.ContainsFunc(list, func(g superviseSignal) bool { return g.waitsOnDecision() })
}

// replacing is msg taking queued message old's place at now. It has waited since old was queued (queuedAs), so a
// message replaced again and again still comes to the end of its hold and its queue wait is the whole wait. One that
// only now waits on a decision counts its relayDecisionMax from now: it starts with the decision, not with the
// ordinary message it merged into.
func (msg relayMsg) replacing(old relayMsg, now time.Time) relayMsg {
	msg = msg.queuedAs(old)
	msg.DecisionAt = time.Time{}
	if msg.decisionWaiting() {
		if old.decisionWaiting() {
			msg.DecisionAt = old.DecisionAt
		} else {
			msg.DecisionAt = now.UTC()
		}
	}
	return msg
}

// decisionSince is when msg began to wait on a decision: when it queued, unless it took the place of a message
// that waited on none (DecisionAt). One queued by a manager from before queued_at counts from its own time.
func (msg relayMsg) decisionSince() time.Time {
	switch {
	case !msg.DecisionAt.IsZero():
		return msg.DecisionAt
	case !msg.QueuedAt.IsZero():
		return msg.QueuedAt
	}
	return msg.At
}

// holdLocked applies owner input priority and releases any gate that reached its safety limit. b.mu is held.
func (b *relayBook) holdLocked(to string, msg relayMsg, now time.Time) time.Duration {
	turn, armed := b.ownerTurns[to]
	spoke, present := b.st.Spoke[to]
	hold, expired := conversation.RelayHold(now, b.holdLimits(), conversation.RelayHoldInput{
		Due: msg.Due, OwnerInput: msg.Owner || msg.nativeFollowUp(),
		TurnAt: turn.at, TurnArmed: armed, TurnWorking: turn.working, MidTurn: msg.MidTurn,
		BypassPresence: msg.MainReview || msg.Tool == superviseTool && msg.MidTurn && msg.Urgent,
		SpokeAt:        spoke, Present: present, Decision: msg.decisionWaiting(), DecisionSince: msg.decisionSince(),
		HandingOver: !msg.Owner && b.rollover.HandingOver(to),
	})
	if expired {
		delete(b.ownerTurns, to)
	}
	return hold
}

// pickLocked selects the next send from the locked queue, allowing native follow-ups and negotiated steering.
func (b *relayBook) pickLocked(to string, now time.Time, running, steer bool) (int, time.Duration) {
	last, stuck := b.stuck[to]
	return conversation.PickRelay(func(yield func(int, conversation.RelayCandidate) bool) {
		for i, m := range b.st.Queue[to] {
			if m.stopped(to) {
				continue
			}
			if running && !m.nativeFollowUp() && !(steer && m.MidTurn) {
				continue
			}
			lookAfter := m.LookAfter.Sub(now)
			if m.Withdrawn {
				lookAfter = 0 // reconcile the in-flight attempt as soon as the owner gate permits
			}
			if !yield(i, conversation.RelayCandidate{Rank: m.rank(), Wait: max(b.holdLocked(to, m, now), lookAfter), Stuck: stuck && m == last}) {
				return
			}
		}
	})
}

// frontLocked moves message i of conversation to's queue to its head, where the message going in is (what replaces
// or drops queued messages leaves the head of a draining queue alone); the others keep their order. b.mu is held.
func (b *relayBook) frontLocked(to string, i int) {
	q := b.st.Queue[to]
	if i <= 0 || i >= len(q) {
		return
	}
	msg := q[i]
	copy(q[1:i+1], q[:i])
	q[0] = msg
}

// ownerSpokeLocked notes that the owner sent conversation id a message at now; b.mu is held. It also arms the
// owner-turn gate (#6394): from now until the round is seen over, nothing of the queue goes into that conversation.
// A gate already armed keeps its working mark, since the owner may have spoken into a round already running (the
// interject case), and the new message refreshes the safety limits.
func (b *relayBook) ownerSpokeLocked(id string, now time.Time) {
	if b.st.Spoke == nil {
		b.st.Spoke = map[string]time.Time{}
	}
	b.st.Spoke[id] = now.UTC()
	if b.ownerTurns == nil {
		b.ownerTurns = map[string]ownerTurn{}
	}
	turn := b.ownerTurns[id]
	turn.at = now.UTC()
	b.ownerTurns[id] = turn
}

// ownerRoundsSeen walks a node's session list and releases owner-turn gates whose rounds are over (#6394). A
// conversation shown working is on its round; one shown stopped after that releases at once. A gate no list ever
// shows working releases after ownerTurnStartWait (the send never ran), and any gate older than ownerTurnMax
// releases as a hard cap, including one whose conversation the list no longer contains.
func (s *Service) ownerRoundsSeen(list []proto.Session) {
	b := &s.relays
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ownerRoundsSeenLocked(list, time.Now())
}

// ownerRoundsSeenLocked is ownerRoundsSeen with b.mu held and the clock given (the unit tests construct a bare
// relayBook).
func (b *relayBook) ownerRoundsSeenLocked(list []proto.Session, now time.Time) {
	if len(b.ownerTurns) == 0 {
		return
	}
	limits := b.holdLimits()
	for id, turn := range b.ownerTurns {
		if now.Sub(turn.at) > limits.TurnMax {
			delete(b.ownerTurns, id)
		}
	}
	for i := range list { // by index: a range value copies every (large) session it passes
		id, status := list[i].SessionID, list[i].Status
		turn, ok := b.ownerTurns[id]
		if !ok {
			continue
		}
		switch {
		case status == proto.StatusWorking:
			if !turn.working {
				turn.working = true
				b.ownerTurns[id] = turn
			}
		case status == proto.StatusDone || status == proto.StatusIdle || status == proto.StatusInterrupted:
			if turn.working || now.Sub(turn.at) > limits.TurnStart {
				delete(b.ownerTurns, id)
			}
		}
	}
}

// ownersPresent is when the owner last spoke in each conversation they are present in at now.
func (s *Service) ownersPresent(now time.Time) map[string]time.Time {
	b := &s.relays
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.relayLocked(context.Background()) {
		return nil
	}
	present, limits := map[string]time.Time{}, b.holdLimits()
	for id, spoke := range b.st.Spoke {
		if now.Sub(spoke) < limits.Presence {
			present[id] = spoke
		}
	}
	return present
}

// runHold is how long the scheduled run of t that was due at due still waits at now, because the owner is talking
// (present: ownersPresent) in the conversation it goes into: the one it came from, else its own. A run has a time
// the owner set, so it waits relayDecisionMax past that time at most, as a message that waits on a decision does;
// "Run now" is the owner's own and is not held (it does not come through runDue).
func (s *Service) runHold(present map[string]time.Time, t schedule.Task, due, now time.Time) time.Duration {
	id := t.RunSessionID
	if t.ContinuesSource() {
		id = t.SessionID
	}
	if s.rollover.HandingOver(id) {
		return handoverLook
	}
	spoke, ok := present[id]
	if !ok || id == "" {
		return 0
	}
	s.relays.mu.Lock()
	limits := s.relays.holdLimits()
	s.relays.mu.Unlock()
	until := spoke.Add(limits.Presence)
	if latest := due.Add(limits.DecisionMax); latest.Before(until) {
		until = latest
	}
	return max(until.Sub(now), 0)
}

func (s *Service) blockingSessions(machine string) map[string]bool {
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	if len(s.fleet.interactions) == 0 {
		return nil
	}
	out := map[string]bool{}
	for _, p := range s.fleet.interactions {
		if !p.ix.AskedWithoutWaiting() && (machine == "" || p.ix.MachineID == machine || s.sameMachine(p.ix.MachineID, machine)) {
			out[p.ix.SessionID] = true
		}
	}
	return out
}

func (s *Service) blockingInteraction(machine, session string) bool {
	return s.blockingSessions(machine)[session]
}

func (s *Service) relayBusy(machine string, c proto.Session) bool {
	return agentguard.RelayBusy(c) || s.blockingInteraction(machine, c.SessionID)
}

func (s *Service) drainReady(machine string, c proto.Session, ok bool) {
	if ok && !s.relayBusy(machine, c) {
		s.drainRelays(machine, []proto.Session{c})
	}
}

// relayWaits: msg can't go into conversation to right now even though it is not running: others wait in its queue
// already or the owner is talking in it. The caller queues
// it and drains (drainRelays), which delivers what may go and comes back when the hold ends.
func (s *Service) relayWaits(to string, msg relayMsg) bool {
	b := &s.relays
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.relayLocked(context.Background()) {
		return false
	}
	return len(b.st.Queue[to]) > 0 || b.holdLocked(to, msg, time.Now()) > 0
}

// drainAfter drains conversation id's queue once more in wait, when the hold on what waits there ends. One timer per
// conversation: a later call replaces it.
func (s *Service) drainAfter(machine, id string, wait time.Duration) {
	b := &s.relays
	b.mu.Lock()
	defer b.mu.Unlock()
	s.drainAfterLocked(machine, id, wait)
}

func (s *Service) drainAfterLocked(machine, id string, wait time.Duration) {
	b := &s.relays
	if t := b.holds[id]; t != nil {
		t.Stop()
	}
	var t *time.Timer
	t = time.AfterFunc(wait, func() {
		b.mu.Lock()
		if b.holds[id] == t {
			delete(b.holds, id)
		}
		b.mu.Unlock()
		s.drainConversations(machine, []string{id})
	})
	b.holds[id] = t
}

// drainConversations drains the queues of machine's conversations ids as its list has them now. A list that can't
// be read (false) leaves them to the next look (drainHeldRelays) or the next change of the list.
func (s *Service) drainConversations(machine string, ids []string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	list, err := s.sessions(ctx, machine)
	if err != nil {
		s.logf("relay: held messages of %d conversation(s) wait on: %v", len(ids), err)
		return false
	}
	list = slices.DeleteFunc(slices.Clone(list), func(c proto.Session) bool { return !slices.Contains(ids, c.SessionID) })
	s.drainRelays(machine, list)
	return true
}

// drainHeldRelays recovers queues whose timers were lost on restart or could not read the session list. It covers
// owner presence, rate limits, and tries in doubt. The owner's last message is forgotten once ownerPresentFor has
// passed and what it held was handed on.
func (s *Service) drainHeldRelays(ctx context.Context, now time.Time) {
	b := &s.relays
	b.mu.Lock()
	if !s.relayLocked(ctx) {
		b.mu.Unlock()
		return
	}
	var due []string
	presence := b.holdLimits().Presence
	for id, q := range b.st.Queue {
		if len(q) == 0 || b.holds[id] != nil || b.draining[id] {
			continue
		}
		if i, _ := b.pickLocked(id, now, false, false); i >= 0 {
			due = append(due, id)
		}
	}
	for id, spoke := range b.st.Spoke {
		if len(b.st.Queue[id]) == 0 && now.Sub(spoke) >= presence {
			delete(b.st.Spoke, id)
		}
	}
	b.mu.Unlock()
	if len(due) == 0 {
		return
	}
	machine := s.settings(ctx).MachineID
	if machine == "" || !s.drainConversations(machine, due) {
		return
	}
	b.mu.Lock()
	for _, id := range due {
		if spoke, ok := b.st.Spoke[id]; ok && now.Sub(spoke) >= presence {
			delete(b.st.Spoke, id) // handed on: a delivery that fails waits for the list to change, as ever
		}
	}
	b.mu.Unlock()
}
