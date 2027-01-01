package assistant

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agentguard"
	"github.com/shannon0321/jarvis/server/internal/assistant/agentnaming"
	"github.com/shannon0321/jarvis/server/internal/assistant/askroute"
	"github.com/shannon0321/jarvis/server/internal/assistant/fleettext"
	"github.com/shannon0321/jarvis/server/internal/assistant/rollover"
	"github.com/shannon0321/jarvis/server/internal/assistant/sessionread"
	"github.com/shannon0321/jarvis/server/internal/assistant/sessionwait"
	"github.com/shannon0321/jarvis/server/internal/assistant/turnpush"
	"github.com/shannon0321/jarvis/server/internal/assistant/usagelimit"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/transcript"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

// ---- the session lists ----

// setSessions takes a node's session list: the turns it shows starting and ending (the finished push, the
// assistant's own business), then the list the apps get.
func (s *Service) setSessions(machine string, list []proto.Session) {
	list = s.deletionRows(context.Background(), machine, list, false)
	list = slices.DeleteFunc(list, func(row proto.Session) bool { return row.IsDeleted() })
	before, beforeConn := s.fleetPrevious(machine), s.fleetPreviousConn(machine)
	var connected time.Time
	if s.devs != nil {
		connected = s.devs.ConnectedAt(machine)
	}
	// The first list of a new connection after one with a list: a node that started again (an ssh node whose link
	// dropped) can list a turn still running as stopped. Its transcript says whether such a stop ended the turn.
	reconnected := len(before) > 0 && !connected.Equal(beforeConn)
	if s.lifecycle != nil && !s.lifecycleNode(machine) {
		s.lifecycle.ObserveLegacy(machine, connected, !connected.Equal(beforeConn), list, func(id string) bool {
			_, ok := before[id]
			return ok
		})
	}
	var unsure []proto.Session
	var inlineUpdates []SessionRef
	var inlineMain SessionRef
	fm, hasMachine := s.fleetMachine(machine)
	_, hasInlineStore := s.store().(inlineViewStore)
	now := time.Now()
	for i := range list {
		list[i].MachineID, list[i].OwnerNeedsYou = machine, false
		// A node from before titles were stripped first sends a clipped injected tag as the title.
		list[i].Title = transcript.Title(list[i].Title)
		prev := before[list[i].SessionID]
		known, sample := prev.NativeContext, contextpolicy.Native(list[i])
		if known != nil && sample != nil && contextpolicy.Identity(known) == contextpolicy.Identity(sample) &&
			(sample.Sequence < known.Sequence || sample.Cycle < known.Cycle) {
			facets := *list[i].Facets
			facets.NativeContext, facets.ContextBinding = known, prev.ContextBinding
			list[i].Facets = &facets
		}
	}
	for _, sess := range list {
		// Any agent (herdr or headless, started by Persona or not) finishing a turn may notify the phone.
		was, key := before[sess.SessionID], machine+"/"+sess.SessionID
		s.noteUpstreamRow(machine, sess, now) // consecutive upstream 5xx / pool-exhaustion turns (fleet_upstream.go)
		s.availSeen(machine, &sess, was, now) // the owner's wait for a reply (availability.go)
		prev := was.Status
		receipts := sess.TurnReceipts()
		if receipts != nil && len(receipts.Pending) > 0 {
			s.inOrder(func() { s.replayTurns(machine, sess) })
		}
		s.workerLostIf(machine, was, sess, now) // a bound worker lost mid-run: its supervisor hears at once (stallWatch)
		// The turn stopped on background work and its report woke it again within one of the node's list ticks: the
		// stop never showed, only the woken flag turning on. It is held work all the same (#4187, #4419). By the
		// background seen during the turn, not only in the last list: the list's background and its woken flag are
		// not always read together.
		if prev == proto.StatusWorking && sess.WokeByTask && !was.WokeByTask {
			s.turnsBook().HoldIfBackground(key)
		}
		switch {
		case sess.Status == proto.StatusWorking && prev != proto.StatusWorking:
			// A first list or an offline-to-working transition can be a
			// reconnect to the same turn. Only a known stopped turn proves a
			// new one and resets its persisted loop state.
			newTurn := prev == proto.StatusDone || prev == proto.StatusIdle || prev == proto.StatusInterrupted
			s.takeTaskAnswerRetry(machine, sess.SessionID)
			s.turnsBook().Working(key, now)
			s.replyWorked(machine, sess.SessionID) // answered: a question it asks next is a new one (agents_reply.go)
			ref := SessionRef{MachineID: machine, SessionID: sess.SessionID}
			s.inOrder(func() { s.turnStartedObserved(context.Background(), ref, newTurn, now) }) // after the items that came before it
		case prev == proto.StatusWorking && (receipts != nil || was.NativeTurns):
			// Only a committed receipt can end a tracked turn. A stopped
			// inventory is also possible after a failed attachment.
		case prev == proto.StatusWorking && (sess.Status == proto.StatusDone || sess.Status == proto.StatusIdle) && reconnected:
			unsure = append(unsure, sess) // reconnectedTurnEnd, once the list is kept
		case prev == proto.StatusWorking && (sess.Status == proto.StatusDone || sess.Status == proto.StatusIdle):
			s.turnEndSeen(machine, sess, now)
		case (sess.Status == proto.StatusDone || sess.Status == proto.StatusIdle) &&
			(sess.Status != prev || sess.Rev != was.Rev || sess.LastText != was.LastText || !sess.UpdatedAt.Equal(was.UpdatedAt)) &&
			s.takeTaskAnswerRetry(machine, sess.SessionID):
			ref := SessionRef{MachineID: machine, SessionID: sess.SessionID}
			s.inOrder(func() { s.afterTaskEnd(context.Background(), ref.MachineID, ref.SessionID) })
		}
		// A stopped assistant session whose rev or last text advances (for example after an unexported runtime turn
		// flushes to disk with final persisted item ids) registers its latest persona-view blocks without waiting for
		// the full settle window.
		if hasInlineStore && hasMachine &&
			(prev == proto.StatusDone || prev == proto.StatusIdle) &&
			(sess.Status == proto.StatusDone || sess.Status == proto.StatusIdle) &&
			(sess.Rev != was.Rev || sess.LastText != was.LastText) &&
			fm.isAssistant(sess) {
			inlineUpdates = append(inlineUpdates, SessionRef{MachineID: machine, SessionID: sess.SessionID})
		}
		// Agy can export the final reply after the stop edge, with unchanged summary text and revision. Also
		// look at a settled Main when its first list arrives on a new connection, without needing a new turn.
		if hasInlineStore && hasMachine && sess.Launcher == "agy" &&
			(sess.Status == proto.StatusDone || sess.Status == proto.StatusIdle) &&
			(reconnected || sess.Status != prev || sess.Rev != was.Rev || sess.UpdatedAt.After(was.UpdatedAt)) && fm.isAssistant(sess) {
			cfg := s.settings(context.Background())
			if sess.SessionID == cfg.Main && s.sameMachine(machine, cfg.mainRouteMachine()) {
				inlineMain = SessionRef{MachineID: machine, SessionID: sess.SessionID}
			}
		}
		if sess.Status != prev && sess.Status != proto.StatusWorking && !(prev == proto.StatusWorking && (sess.Status == proto.StatusDone || sess.Status == proto.StatusIdle)) {
			if id := sess.SessionID; prev == proto.StatusWorking { // by id: a closure over sess would put every row on the heap
				s.inOrder(func() { s.availStopped(machine, id, now) }) // its round is over (availability.go)
			}
		}
		if sess.Status == proto.StatusWorking && backgroundRunning(sess) {
			s.turnsBook().SawBackground(key, now)
		}
	}
	s.availSweep(machine, list, now) // the waits of conversations no longer listed (availability.go)
	s.pruneGoneQuiet(machine)        // the verdicts and Stops of task Agents no longer listed (silent_turns.go)
	s.pruneGoneUpstream(machine, list)
	next := s.fleetKeep(machine, list, connected, unsure)
	if inlineMain.SessionID != "" {
		go s.reconcileInlineMain(context.Background(), inlineMain)
	}
	for _, ref := range inlineUpdates {
		s.inOrder(func() { go s.registerInlineTurn(context.Background(), ref) })
	}
	for _, sess := range unsure {
		go s.reconnectedTurnEnd(machine, sess, now)
	}
	s.roundsSeen(list)      // whose round each conversation is on (owner_preempt.go)
	s.ownerRoundsSeen(list) // the owner-turn gates end with their rounds (relay_presence.go, #6394)
	s.sessionsChanged(machine)
	if reconnected {
		s.historyMachineReconnected(machine)
	}
	s.historyWake()
	// Messages from other conversations, for those no longer running; the todos' links and herdr marks.
	d := DeviceSessions{MachineID: machine, Sessions: list, Connected: connected}
	s.inOrder(func() {
		if s.computerState(machine).listed {
			s.roomSessionsMissing(before, next)
		}
		s.SessionsChanged(context.Background(), d)
	})
}

// turnEndSeen is what a working → stopped edge of sess starts: its finished push, the next message's suggestion and
// the turn's end for the conversations and tasks (TurnEnded).
func (s *Service) turnEndSeen(machine string, sess proto.Session, now time.Time) {
	ref := SessionRef{MachineID: machine, SessionID: sess.SessionID}
	s.sessionReads.Complete(machine, sess.SessionID, now)
	s.finishedTurn(machine, sess, now)
	s.inOrder(func() { s.queueTurnEnded(context.Background(), ref, now) })
}

func (s *Service) finishedTurn(machine string, sess proto.Session, now time.Time) {
	s.notifyFinished(machine, sess.SessionID, s.turnsBook().Ended(machine+"/"+sess.SessionID, now, backgroundRunning(sess)))
}

// replayTurns runs on the ordered fleet queue. The physical source owns
// the cursor, the Manager owns the epoch and the visible input position.
func (s *Service) replayTurns(machine string, sess proto.Session) {
	st, ok := s.store().(sessionread.TerminalStore)
	if !ok {
		return
	}
	ctx := context.Background()
	id := sess.SessionID
	c, err := st.LogicalConversation(ctx, machine, id)
	if err != nil {
		s.logf("turn receipts: resolve session: %v", err)
		return
	}
	physical, sid, epoch := machine, id, int64(1)
	var segment conversationlog.Segment
	if c != nil {
		segment, ok = c.Active()
		if !ok || c.Deleted || c.MachineID != machine || c.SessionID != id {
			return
		}
		physical, sid, epoch = segment.MachineID, segment.SessionID, c.Epoch
	}
	log := sess.TurnReceipts()
	for _, end := range log.Pending {
		if end.SessionID != sid || end.Cursor <= 0 || end.NativeID == "" || end.At.IsZero() {
			return
		}
		if end.InputSeq > 0 {
			seq, visible, err := segment.ProjectSeq(int(end.InputSeq))
			if err != nil || !visible {
				return
			}
			end.InputSeq = uint32(seq)
		}
		fresh, err := s.sessionReads.Replay(ctx, st, machine, id, epoch, end)
		if err != nil {
			s.logf("turn receipts: commit: %v", err)
			return
		}
		if !fresh {
			continue
		}
		foreground := end.Cursor == log.Foreground
		if foreground && end.Turn > 0 {
			if err := s.causal.End(ctx, s.canonical(machine), id, strconv.FormatUint(uint64(end.Turn), 10)); err != nil {
				s.logf("causality: native turn boundary: %v", err)
				return
			}
		}
		if end.Turn > 0 {
			end.SessionID = id
			raw, err := json.Marshal(proto.TurnPublication{TerminalTurn: end, Epoch: epoch})
			if err == nil {
				err = s.hub.Tell(devicewire.EventNode, devicewire.NodeEvent{MachineID: machine, Event: proto.EventTurnEnded, Params: raw})
			}
			if err != nil {
				s.logf("turn receipts: publish: %v", err)
				return
			}
		}
		if foreground {
			s.finishedTurn(machine, sess, end.At)
			s.queueTurnEnded(ctx, SessionRef{MachineID: machine, SessionID: id}, end.At)
			s.publishSessions(machine)
		}
		if err := st.MarkTerminalPublished(ctx, machine, id, epoch, end.NativeID); err != nil {
			s.logf("turn receipts: confirm publication: %v", err)
			return
		}
	}
	if nodes, ok := s.physicalDevices().(nodeAnnouncer); ok && nodes.NodeAnnounced(physical, nodeproto.TurnReceipts) {
		last := log.Pending[len(log.Pending)-1]
		ack := proto.TurnAck{SessionID: sid, NativeID: last.NativeID, Cursor: last.Cursor}
		go func() {
			ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			if _, err := s.logicalPhysical(ctx, physical, proto.MethodAckTurns, ack); err != nil {
				s.logf("turn receipts: acknowledge: %v", err)
			}
		}()
	}
}

// reconnectedTurnEnd takes up the end of a reconnected session's turn when its runtime confirms the interruption or
// its transcript shows the turn closed.
func (s *Service) reconnectedTurnEnd(machine string, sess proto.Session, observedAt time.Time) {
	if !sess.TurnInterrupted {
		items, read := s.lastTurnItems(context.Background(), machine, sess.SessionID)
		if _, closed := turnEndOf(items); !read || !closed {
			s.logf("agent %s/%s listed stopped as its node connected again, with no turn end in its transcript: not taken as one", machine, short(sess.SessionID))
			return
		}
	}
	if p, ok := s.fleetPrevious(machine)[sess.SessionID]; !ok || p.Status == proto.StatusWorking {
		return // no longer listed, or working again: that is its turn now
	}
	s.turnEndSeen(machine, sess, observedAt)
	s.publishSessions(machine)
}

// turnPrev is what setSessions reads of a session's previous row: the turn's starts and ends are against it. Only
// these fields, not the whole row: a session is about 1.5 KB, and the manager would keep a copy of every list.
type turnPrev struct {
	NativeContext          *proto.NativeObservation
	ContextBinding         *proto.LaunchBinding
	Status                 string
	NativeTurns            bool
	WokeByTask, Background bool // Background: it ran background work (BackgroundWorking)
	Rev                    int64
	LastText               string
	UpdatedAt              time.Time
	// Launcher is what the session runs on: the admission gate's launcher groups count by it (admission.go).
	Launcher string
}

// fleetPrevious is the machine's list setSessions saw last, by session id (the turns' starts and ends are against
// it). The map is never written once kept: fleetKeepPrevious replaces it.
func (s *Service) fleetPrevious(machine string) map[string]turnPrev {
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	return s.fleet.prev[machine]
}

// fleetPreviousConn is the node connection the machine's previous list came on (zero: none, or no devices).
func (s *Service) fleetPreviousConn(machine string) time.Time {
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	return s.fleet.prevConn[machine]
}

// fleetKeep is fleetKeepPrevious for a list that came on the node connection conn. The rows of unsure are kept as
// unknown: a stop not taken as the end of a turn, so its working again is no new turn either.
func (s *Service) fleetKeep(machine string, list []proto.Session, conn time.Time, unsure []proto.Session) map[string]turnPrev {
	next := make(map[string]turnPrev, len(list))
	for i := range list { // by index: a range value copies every (large) session it passes
		sess := &list[i]
		next[sess.SessionID] = turnPrev{Status: sess.Status, NativeTurns: sess.TurnReceipts() != nil, WokeByTask: sess.WokeByTask, Rev: sess.Rev,
			LastText: sess.LastText, UpdatedAt: sess.UpdatedAt, Launcher: sess.Launcher, Background: sess.BackgroundWorking,
			NativeContext: contextpolicy.Native(*sess), ContextBinding: contextpolicy.Binding(*sess)}
	}
	for i := range unsure {
		p := next[unsure[i].SessionID]
		p.Status = proto.StatusUnknown
		next[unsure[i].SessionID] = p
	}
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	if s.fleet.prev == nil {
		s.fleet.prev = map[string]map[string]turnPrev{}
	}
	if s.fleet.prevConn == nil {
		s.fleet.prevConn = map[string]time.Time{}
	}
	s.fleet.prev[machine] = next
	s.fleet.prevConn[machine] = conn
	return next
}

// Only a transition off a complete list wakes a missing room session.
// The delivery queue verifies the current session before settling the call.
func (s *Service) roomSessionsMissing(before, next map[string]turnPrev) {
	for id := range before {
		if _, ok := next[id]; !ok {
			s.roomAgent.Unlisted(id)
		}
	}
}

func (s *Service) turnsBook() *turnpush.Tracker {
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	if s.fleet.turns == nil {
		s.fleet.turns = turnpush.New(turnpush.Dependencies{Child: completionChild, Background: backgroundRunning})
	}
	return s.fleet.turns
}

// sessionsChanged: what the apps get of the machine's sessions may have changed: the hub is told, the screen and
// plan cards follow.
func (s *Service) sessionsChanged(machine string) {
	if _, ok := s.fleetMachine(machine); !ok {
		return
	}
	s.reconcileCommandInputs(machine)
	list := s.publishList(machine)
	s.syncScreenInteractions(machine, list)
	s.syncPlanInteractions(machine)
}

// publishSessions tells the hub the machine's session list as the apps get it now.
func (s *Service) publishSessions(machine string) {
	if _, ok := s.fleetMachine(machine); !ok {
		return
	}
	s.publishList(machine)
}

// publishList tells the hub the machine's list as the apps get it now, when it is not what it was told last
// (fleet.sessions); the fleet follows. It returns the list.
//
// The list is decorated and told under sentMu: two publishers (FleetUp's lists, a snapshot's changed machines) would
// otherwise each decorate, then tell in either order, and an older list could land last on the hub and stay there.
func (s *Service) publishList(machine string) []proto.Session {
	return s.publishListAtArchiveMark(machine)
}

// publishListAtArchiveMark publishes with a fixed archive read marker when an operation supplies one. Otherwise it
// takes the current marker under sentMu, as publishList always has. A fixed marker keeps a close completion's publish
// from treating a newer archive write as activity visible to that close.
func (s *Service) publishListAtArchiveMark(machine string, fixed ...uint64) []proto.Session {
	f := &s.fleet
	f.sentMu.Lock()
	defer f.sentMu.Unlock()
	// A hub that takes the archived rows apart (#6836) gets the rows the apps see here and the archived ones on their
	// own, when they change: they are the most of a machine that has been used for months, and the hub leaves them
	// out of everything it sends the apps.
	apart := s.hello(context.Background()).ArchivedApart
	mark := s.archiveMark()
	if len(fixed) > 0 {
		mark = fixed[0]
	}
	var list []proto.Session
	var archived archivedPart
	if apart {
		list, archived = s.decoratedApart(machine, mark)
	} else {
		var err error
		list, _, err = s.archivedInventoryAtMark(context.Background(), machine, mark)
		if err != nil {
			s.logf("load agent archives: %v", err)
		}
	}
	// A deleted conversation's row is the assistant's, never an archived one: it goes with the rows the apps see.
	list = s.deletionRows(context.Background(), machine, list, true)
	s.projectOwnerAttention(machine, list, true)
	// A review's reviewer is no agent of the user's (supervise_autoreview.go): its result is on the task it reviewed.
	hide := s.reviewerSessions()
	if len(hide) > 0 {
		kept := make([]proto.Session, 0, len(list))
		for _, sess := range list {
			if !hide[[2]string{machine, sess.SessionID}] {
				kept = append(kept, sess)
			}
		}
		list = kept
	}
	if apart {
		// Before the list: a session just archived is never in neither of them on the hub.
		s.tellArchived(machine, archived, hide)
	}
	// Whether told now or the same as told last: when its first Just finished row runs out (republishFinished).
	s.noteFinishedDue(machine, finishedDue(list, justFinishedFor(s.triageCfg(context.Background()))))
	msg := assistantwire.FleetSessions{MachineID: machine, Sessions: list, Muted: s.mutedSessions(machine, list), Listed: s.computerState(machine).listed}
	// json.Marshal's bytes, encoded into the one buffer and compared with the list told last by length and SHA-256: a
	// list that is the same (most of them) is not told again, and none of them is kept (#3197: 3.6 MB at 20 computers
	// of 200 sessions, when each computer's last bytes were).
	told := f.encodeList(msg)
	if told == f.sent[machine] {
		return list
	}
	var b []byte // nil when the list does not encode, as json.Marshal gives
	if told.n != 0 {
		b = bytes.Clone(f.enc.Bytes()) // enc is the next list's: what is told is never written again
	}
	if f.sent == nil {
		f.sent = map[string]sentList{}
	}
	f.sent[machine] = told
	f.shownMu.Lock()
	if f.shown == nil {
		f.shown = map[string][]proto.Session{}
	}
	f.shown[machine] = awaitingReply(list)
	f.shownMu.Unlock()
	// As json.Marshal wrote them (rpc.Marshaled): the bus puts them into its line as they are. As json.RawMessage its
	// encoder checked and copied the whole list twice more to write the same line. Nil (the list does not encode) is
	// told as null either way.
	s.hub.Tell(assistantwire.EventFleetSessions, rpc.Marshaled(b))
	s.liveChanged()
	s.todoRunsChanged(machine) // a card, a seen turn: a to-do's view may file it elsewhere (todo_view_push.go)
	return list
}

// decoratedApart is decorated told apart at mark (archiveApplied.apart): the rows the apps see, folded as the whole
// list folds them, and the archived rows.
func (s *Service) decoratedApart(machine string, mark uint64) ([]proto.Session, archivedPart) {
	a, _, err := s.applyArchives(context.Background(), machine, s.decoratedUnarchived(machine), mark, true)
	if err != nil {
		s.logf("load agent archives: %v", err)
	}
	shown, archived := a.apart()
	// The archived rows are not listed in a fold (foldSessions): the visible ones fold as in the whole list.
	s.foldInventory(machine, shown)
	s.foldSubset(machine, archived.rows)
	return shown, archived
}

// archivedSent is what was told of a machine's archived rows last (fleet.archived): the record set and listed keys
// the archive's own rows came from (archiveTail), the reviewers left out, and the node's archived rows by the length
// and SHA-256 of their JSON. While it is the same, the archive's rows are not made again, let alone told.
type archivedSent struct {
	of     *map[string]agentArchive
	listed string
	hidden string
	sentList
}

// tellArchived tells the hub machine's archived rows (fleet.archived) when they are not what it was told last, the
// reviewers in hide left out as from the list. sentMu is held.
func (s *Service) tellArchived(machine string, part archivedPart, hide map[[2]string]bool) {
	f := &s.fleet
	var hidden []string
	for k := range hide {
		if k[0] == machine {
			hidden = append(hidden, k[1])
		}
	}
	sort.Strings(hidden)
	rows := part.rows
	if len(hidden) != 0 {
		rows = slices.DeleteFunc(rows, func(r proto.Session) bool {
			return hide[[2]string{machine, r.SessionID}]
		})
	}
	sent := archivedSent{of: part.of, listed: part.listed, hidden: strings.Join(hidden, "\n"), sentList: f.encodeList(rows)}
	if last, ok := f.archived[machine]; ok && last == sent {
		return
	}
	rows = slices.Grow(rows, len(part.keys))
	for _, key := range part.keys {
		if r := archiveRow(part.records[key]); !hide[[2]string{machine, r.SessionID}] {
			rows = append(rows, r)
		}
	}
	if f.archived == nil {
		f.archived = map[string]archivedSent{}
	}
	f.archived[machine] = sent
	s.hub.Tell(assistantwire.EventFleetArchived, assistantwire.FleetArchived{MachineID: machine, Sessions: rows})
}

// awaitingReply are the rows of list the reply reminders can pick (replyWaits' first check), copied: only those are read
// of the list told last, and the whole decorated list is several KB a session. Never nil, even when none qualifies:
// a machine told once is not decorated again for the reminders (shownList).
func awaitingReply(list []proto.Session) []proto.Session {
	out := []proto.Session{}
	for i := range list {
		if list[i].AwaitsReply && list[i].State == proto.StateIdle {
			out = append(out, list[i])
		}
	}
	return out
}

// sentList is what is kept of the list last told the hub for a machine: the length and SHA-256 of its JSON. Zero: none,
// or one that did not encode (told as null), so the next list that encodes is told.
type sentList struct {
	n   int
	sum [sha256.Size]byte
}

// encodeList leaves the encoded bytes in the fleet's one scratch buffer.
// The caller holds sentMu and copies only bytes that must outlive this publication.
func (f *fleetBook) encodeList(v any) sentList {
	f.enc.Reset()
	if jsonv2.MarshalWrite(&f.enc, v, json.DefaultOptionsV1()) != nil {
		return sentList{}
	}
	return sentList{n: f.enc.Len(), sum: sha256.Sum256(f.enc.Bytes())}
}

// decorated returns a machine's sessions as the apps get them: the unified states, the pending interaction counts,
// what the assistant says of its conversations, the work and todos.
func (s *Service) decoratedUnarchived(machine string) []proto.Session {
	return s.decorateInventory(machine, s.nodeSessions(machine), true) // a copy already: the devices' list stays as it is
}

// addHeldRows keeps held messages reachable when their Agent is absent from a complete node list. It only changes
// the displayed inventory: a real listed row always wins, and the placeholder goes when no message is held for it.
func (s *Service) addHeldRows(machine string, list []proto.Session, held map[string][]proto.UndeliveredMessage) []proto.Session {
	f := &s.fleet
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(held) == 0 {
		delete(f.heldRows, machine)
		return list
	}
	previous := f.heldRows[machine]
	next := make(map[string]proto.Session, len(held))
	listed := make(map[string]bool, len(list))
	for i := range list {
		sid := list[i].SessionID
		listed[sid] = true
		if len(held[sid]) > 0 {
			next[sid] = agentguard.ArchiveSnapshot(list[i])
		}
	}
	missing := make([]string, 0, len(held))
	for sid, messages := range held {
		if len(messages) > 0 && !listed[sid] {
			missing = append(missing, sid)
		}
	}
	sort.Strings(missing)
	for _, sid := range missing {
		if row, ok := previous[sid]; ok {
			next[sid] = row
			list = append(list, agentguard.ArchiveSnapshot(row)) // a fresh copy: decoration must not change the cache
		} else {
			list = append(list, proto.Session{MachineID: machine, SessionID: sid, Status: proto.StatusOffline})
		}
	}
	if len(next) == 0 {
		delete(f.heldRows, machine)
	} else {
		if f.heldRows == nil {
			f.heldRows = map[string]map[string]proto.Session{}
		}
		f.heldRows[machine] = next
	}
	return list
}

// contextLimit is how many tokens fill row's context: where the main conversation goes on in a fresh segment, or where
// another one's CLI compacts it, else its window. 0 when nothing says.
func contextLimit(cfg Settings, machine string, row proto.Session) int {
	if row.Assistant && row.SessionID == cfg.Main && machine == cfg.mainRouteMachine() {
		target := rollover.SessionTargetFromProto(machine, cfg.Main, row, mainCompactWindowOf(cfg))
		if target.NativeContext && target.ContextWindow == 0 {
			return 0
		}
		return target.FullAt()
	}
	_, limit := harnesspolicy.LegacyContextUsage(row)
	return limit
}

// decorateInventory owns list. A subset gets the same live fields as the full
// inventory, but must not forget state marks belonging to rows it did not read.
func (s *Service) decorateInventory(machine string, list []proto.Session, complete bool) []proto.Session {
	m, _ := s.fleetMachine(machine)
	s.fleet.mu.Lock()
	counts := map[string]int{}
	asking := map[string]proto.Interaction{} // a session's card: its own before the manager's
	ownerQuestions := map[string]bool{}
	ownerCards := map[string]bool{} // agents with a card only the owner is told of (askroute.OwnerAtOnce)
	for _, p := range s.fleet.interactions {
		if p.ix.MachineID == machine {
			counts[p.ix.SessionID]++
			if cur, ok := asking[p.ix.SessionID]; !ok || cur.ToolName == assistantwire.WorkCardTool {
				asking[p.ix.SessionID] = p.ix
			}
			if p.told && !p.claimed && p.ix.Kind == proto.IxQuestion && p.ix.ToolName != assistantwire.WorkCardTool {
				ownerQuestions[p.ix.SessionID] = true
			}
			// Shown again after a restart it is not told a second time; a dialog not read yet is still a guess.
			if askroute.OwnerAtOnce(p.ix) && !p.claimed && p.route == nil && (p.told || p.ix.Kind != proto.IxScreen) {
				ownerCards[p.ix.SessionID] = true
			}
		}
	}
	s.fleet.mu.Unlock()
	r := &s.fleet.rep
	r.mu.RLock()
	shown, via, supervisors := r.sessions, r.marks, r.supervisors
	r.mu.RUnlock()
	lang := s.lang(context.Background())
	var held map[string][]proto.UndeliveredMessage
	if s.devs != nil {
		held = s.devs.HeldMessages(machine, lang)
	}
	if complete {
		list = s.addHeldRows(machine, list, held)
	}
	s.sessionReads.Decorate(machine, list)
	dir := m.assistantCwd()
	for i := range list {
		if list[i].TurnReceipts() != nil {
			list[i].SetTurnReceipts(nil)
		}
		isSupervisor := supervisors[[2]string{machine, list[i].SessionID}]
		list[i].Assistant = !isSupervisor && isAssistantSession(&list[i], dir, m.manager)
		if isSupervisor {
			list[i].SetTodoRole(proto.TodoRoleLeader)
		} else {
			list[i].SetTodoRole("")
		}
	}
	names := s.namesForInventory(context.Background(), machine, list)
	now := time.Now()
	// A done turn nobody has seen is Just finished when it ended after this (#9751).
	finishedSince := now.Add(-justFinishedFor(s.triageCfg(context.Background())))
	quiet := s.quietMarks(machine)       // turns of task Agents that had no output (silent_turns.go)
	upstream := s.upstreamMarks(machine) // consecutive no-work upstream 5xx turns (fleet_upstream.go)
	var cfg Settings                     // names the main conversation; read with the first of the assistant's that has a reading
	for i := range list {
		list[i].MachineID, list[i].OwnerNeedsYou = machine, false
		list[i].LastText = textfmt.LiveReply(list[i].LastText)
		turnmodel.ApplyLegacyOverview(&list[i])
		list[i].ProjectHistory()
		list[i].ProjectChild()
		list[i].PendingInteractions = counts[list[i].SessionID]
		if list[i].Assistant && list[i].Space == "" {
			list[i].Space = identity.SpaceOf(list[i].Cwd)
		}
		native := contextpolicy.Native(list[i]) != nil || contextpolicy.Binding(list[i]) != nil
		if f := list[i].Facets; f != nil && (native || f.ContextTelemetry != nil) {
			if list[i].Assistant && cfg.Main == "" {
				cfg, _ = s.settingsLastGood(context.Background()) // as the rollover reads them (SessionsChanged)
			}
			if native {
				row := &list[i]
				facets, reading := *row.Facets, contextpolicy.Project(*row)
				if row.Assistant && row.SessionID == cfg.Main && machine == cfg.mainRouteMachine() {
					reading.LimitTokens, reading.LimitKind = 0, ""
					if limit := contextLimit(cfg, machine, *row); limit > 0 {
						reading.LimitTokens, reading.LimitKind = int64(limit), contextpolicy.MainRollover
					}
				}
				facets.ContextTelemetry, row.Facets = &reading, &facets
			} else {
				turnmodel.ApplyContextLimit(&list[i], contextLimit(cfg, machine, list[i]))
			}
		}
		if t := shown[list[i].SessionID].Title; t != "" && list[i].Assistant {
			list[i].Title = t // "MMDD | type | topic", the user's own, "Persona" for the main one (titles.go)
		}
		if !list[i].Assistant {
			title, requested := agentnaming.Display(names[list[i].SessionID], list[i])
			s.applyAgentName(lang, machine, &list[i], title, requested)
		}
		if ch := via[[2]string{machine, list[i].SessionID}]; len(ch) > 0 {
			list[i].Channels = ch // where its messages came from
		}
		kept := held[list[i].SessionID]
		if list[i].Assistant {
			v := shown[list[i].SessionID]
			list[i].Archived = v.Archived
			list[i].Origin, list[i].OriginRef, list[i].OpenedBy = v.Origin, v.OriginRef, v.OpenedBy // origins.go
			list[i].ModelPick = v.ModelPick                                                         // what its next messages run on (model_pick.go)
			// Messages from other conversations wait in the assistant while it runs: shown like typed-ahead input, after
			// the user's own (the node's), and counted so the apps leave them alone: the assistant delivers them when the
			// turn ends, and the queue's actions are claude's (#4342).
			if q := v.Queued; len(q) > 0 {
				list[i].Queued = append(slices.Clip(list[i].Queued), q...) // the node's slice is shared: never write into it
				list[i].QueuedRelayed = uint16(min(len(q), math.MaxUint16))
			}
			direct := slices.DeleteFunc(kept, func(m proto.UndeliveredMessage) bool { return !m.HeldForInteraction })
			kept = slices.Concat(v.Undelivered, direct)
		}
		if len(kept) > 0 {
			list[i].Undelivered = &kept
		}
		fleettext.LocalizeSession(lang, &list[i]) // the node's Chinese activity line… (fleettext)
		if list[i].StartErrorCode != "" {
			list[i].StartError = fleettext.StartErrorText(lang, cmp.Or(m.Name, machine), list[i])
		}
		list[i].State, list[i].BackgroundWorking = stateWithBackground(agentState(list[i], list[i].SeenAt), list[i])
		if list[i].IsSupervisor() && list[i].State == proto.StateUnread {
			list[i].State = proto.StateIdle
		}
		list[i].TurnError, list[i].TurnErrorKind = turnError(list[i])
		// A task Agent's turn with no output: interrupted or stopped, not done (silent_turns.go, #10187).
		putQuietTurn(&list[i], quiet, lang)
		usagelimit.Decorate(&list[i]) // a subscription's usage limit and when it resets (usage_limit.go)
		list[i].TurnErrorCode = sessionTurnErrorCode(list[i])
		putUpstreamTurn(&list[i], upstream)
		if list[i].TurnError != "" {
			if proto.UnrecoverableTurnErrorCode(list[i].TurnError) != "" {
				list[i].TurnErrorKind = proto.TurnErrorUnrecoverable
			}
			if list[i].TurnErrorCode == proto.TurnErrorModelFallbackUnavailable {
				list[i].TurnErrorKind = proto.TurnErrorUser
			}
			// Not worth a "Continue": the user signs in, fixes the key or the model. Only where agents_work would not retry it
			// anyway: a gateway's 5xx that mentions the model stays transient.
			if list[i].TurnErrorKind == "" && userTurnError(list[i].TurnErrorCode) && !transientError(list[i].TurnError) {
				list[i].TurnErrorKind = proto.TurnErrorUser
			}
		}
		s.decorateWork(machine, &list[i], asking, finishedSince)
		if list[i].IsSupervisor() && list[i].Work != nil && list[i].Work.JustFinished {
			w := *list[i].Work
			w.JustFinished = false
			list[i].Work = &w
		}
		decorateAwaits(&list[i])
		decorateSuggestion(&list[i])
		// Whether it goes on by itself, and what for, is said here alone: every list, view and page reads it off the row.
		list[i].BackgroundWaiting = list[i].BackgroundWorking && !sessionwait.Moving(&list[i], now)
		list[i].Wait = sessionwait.Of(&list[i], now)
	}
	s.decorateTodos(machine, list)
	s.settleClosedTaskGoals(machine, list)
	for i := range list {
		if list[i].IsSupervisor() && ownerQuestions[list[i].SessionID] || ownerCards[list[i].SessionID] {
			// Keep protected owner actions visible on quiet tasks.
			list[i].Quiet = false
		}
		// The todos' alone, stripped before push to client (#762).
		list[i].SpawnFrom = ""
	}
	s.fillStateMarks(machine, list, time.Now(), complete)
	if !complete {
		s.foldSubset(machine, list) // a complete list is folded once its archive is applied (archivedInventory)
	}
	return s.deletionRows(context.Background(), machine, list, false)
}

// decoratedSession is one of the machine's sessions as the apps get it. Each row is decorated on its own, so the one
// the node lists is decorated alone (listedSession, as readinessMain does), not the machine's whole list for each
// finished turn; one the node does not list may still be an archived row (archivedSessions), read from its record
// alone (archivedRow): the records only grow, and the whole list carries every one of them.
func (s *Service) decoratedSession(machine, sid string) (proto.Session, bool) {
	if row, ok, err := s.deletedConversation(context.Background(), machine, sid); err == nil && ok {
		return s.deletedRow(context.Background(), row), true
	}
	if row, ok := s.listedSession(machine, sid); ok {
		return row, true
	}
	row, ok, err := s.archivedRow(context.Background(), machine, sid)
	if err != nil {
		s.logf("load agent archives: %v", err)
	}
	if !ok {
		return proto.Session{}, false
	}
	row.SetHiddenByDirectory(s.hiddenByDirectory(machine, row))
	one := []proto.Session{row}
	s.foldSubset(machine, one) // what the last complete list folded it as, as for a row the node lists
	return one[0], true
}

// listedSession is decoratedSession for a row machine's node lists: false for one only the archive keeps.
func (s *Service) listedSession(machine, sid string) (proto.Session, bool) {
	mark := s.archiveMark()
	row, ok := s.nodeSession(machine, sid)
	if !ok {
		return proto.Session{}, false
	}
	list, err := s.archivedListed(context.Background(), machine, s.decorateInventory(machine, []proto.Session{row}, false), mark)
	if err != nil {
		s.logf("load agent archives: %v", err)
	}
	if len(list) == 0 {
		return proto.Session{}, false // an unreadable deletion ledger hides assistant rows rather than exposing them
	}
	row = list[0]
	row.SetHiddenByDirectory(s.hiddenByDirectory(machine, row))
	return row, true
}

// listedSessions are the sessions machine's node lists, each as the apps get it (listedSession, for the whole list,
// folded as the last complete list was): sessions without the rows only the archive keeps, for a reader of what runs
// on a machine. Those rows are offline, and every record of the machine is one (they only grow). Without the fleet
// in this process it is sessions, archive rows and all.
func (s *Service) listedSessions(ctx context.Context, machine string) ([]proto.Session, error) {
	if !s.fleetOn() || machine == DeviceAll {
		return s.sessions(ctx, machine)
	}
	m, ok := s.fleetMachine(machine)
	if !ok {
		return nil, ErrNoDevice // as sessions.list says
	}
	mark := s.archiveMark()
	list, err := s.archivedListed(context.Background(), m.ID, s.decorateInventory(m.ID, s.nodeSessions(m.ID), true), mark)
	if err != nil {
		s.logf("load agent archives: %v", err)
	}
	for i := range list {
		list[i].SetHiddenByDirectory(s.hiddenByDirectory(m.ID, list[i]))
	}
	s.foldSubset(m.ID, list) // never stored: the fold is the complete list's, archive rows and all (foldInventory)
	return list, nil
}

// decorateTodos keeps active work and completed ownership separate, with quiet still decided by its own report.
func (s *Service) decorateTodos(mid string, list []proto.Session) {
	r := &s.fleet.rep
	r.mu.RLock()
	defer r.mu.RUnlock()
	for i := range list {
		key := [2]string{mid, list[i].SessionID}
		list[i].Todo = nil
		list[i].SetCompletedTodo(nil)
		if l, ok := r.links[key]; ok {
			list[i].Todo = &proto.TodoRef{ID: l.TodoID, Title: l.Title}
		} else if l, ok := r.completed[key]; ok {
			list[i].SetCompletedTodo(&proto.TodoRef{ID: l.TodoID, Title: l.Title})
		}
		list[i].Quiet = r.quiet[key]
		if r.supervisors[key] {
			list[i].SetTodoRole(proto.TodoRoleLeader)
		} else {
			list[i].SetTodoRole("")
		}
	}
}
