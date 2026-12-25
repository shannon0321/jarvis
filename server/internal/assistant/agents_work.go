package assistant

import (
	"context"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/workerror"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Where an agent stands in its work (#1686), the manager's: when a turn ends it triages it — rules
// first, then a cheap model reading the last reply — into done or blocked on a named precondition, and acts on what it
// can: "Continue" after a transient model error (with capped backoff), a wake when what it waits for should be over, a
// card for what the user is to decide (the answer goes back to the agent). Everything else (pushing code, deploying,
// messaging people, touching someone else's MR) is only ever a card. Each action checks, the moment before, that the
// session is still stopped on the same turn with nothing pending or queued: whatever the user did meanwhile wins.
//
// The hub carries it (assistantwire/agents.go): it says when a turn starts and ends (session.turn_started / ended)
// and when the user looked at a session (session.seen); the work states go to it in the snapshot (Snapshot.Work, put
// on the session lists), the cards among the snapshot's interactions (answered with manager.action); what the manager
// sends an agent goes through device.call session.send.

// TriageSwitches turn the triage and each of its actions on, all off until the user turns them on (Settings › Session Triage,
// settings agents.triage): the triage calls a model on every stopped turn, and an enabled wake runs a turn of the
// agent on its own model.
type TriageSwitches struct {
	Enabled      bool `json:"enabled"`       // triage stopped turns: the lists' line, done no longer unread
	AutoContinue bool `json:"auto_continue"` // Legacy usage-limit setting, retained in the existing response.
	Wake         bool `json:"wake"`          // wake agents whose wait should be over
	Decide       bool `json:"decide"`        // cards for what the user is to decide
	// ReplyReminder: push once when an agent the user looked at still waits on their answer (agents_reply.go,
	// #5096). Rules only, no tokens: unset is on.
	ReplyReminder *bool `json:"reply_reminder,omitempty"`
	// ReplyReminderMinutes: after how long since the user looked. 0: 30 (a PUT with 0 keeps it, a negative one clears it).
	ReplyReminderMinutes int `json:"reply_reminder_minutes,omitempty"`
	// TransientRetry keeps the retired manager setting readable by older clients.
	TransientRetry *bool `json:"transient_retry,omitempty"`
}

// wakes reports whether a saved wake may still dispatch.
func (sw TriageSwitches) wakes(w proto.WorkState) bool {
	return sw.Enabled && sw.Wake && w.ResetsAt == nil && (w.On == proto.WaitExternal || w.On == proto.WaitAgent)
}

const triageSettingKey = "agents.triage"

func set(b *bool) bool { return b != nil && *b }

func switchesOf(c assistantwire.TriageConfig) TriageSwitches {
	return TriageSwitches{Enabled: set(c.Enabled), Wake: set(c.Wake), Decide: set(c.Decide), TransientRetry: new(false)}
}

func maxWakes(c assistantwire.TriageConfig) int { return cmp0(c.MaxWakes, 6) }
func settleOf(c assistantwire.TriageConfig) time.Duration {
	return time.Duration(cmp0(c.SettleSeconds, 15)) * time.Second
}

// justFinishedFor is how long a done turn nobody has seen stays Just finished (#9751).
func justFinishedFor(c assistantwire.TriageConfig) time.Duration {
	return time.Duration(cmp0(c.JustFinishedHours, 3)) * time.Hour
}

func cmp0(n, def int) int {
	if n > 0 {
		return n
	}
	return def
}

// workEvery is how often the manager looks for due wakes and expired cards; workBackfillEvery how often it looks for
// turns that ended unseen (while it was away, or whose triage failed a while ago).
var (
	workEvery         = 15 * time.Second
	workBackfillEvery = time.Minute
)

const (
	workCardTool  = assistantwire.WorkCardTool // the card's tool_name: who asks is Persona, about the agent's turn
	workCardTTL   = 24 * time.Hour
	workKeep      = 30 * 24 * time.Hour
	workBackfill  = 24 * time.Hour // turns that ended this long ago still get triaged when they were missed
	workSampleGap = 5 * time.Minute
)

// continueText (tasks_start.go) is what goes on a turn the model service cut off, as the chat's "Retry" on an API error card.

// Card answers the manager acts on itself instead of handing them to the agent: each one's default-language label,
// which names it here. A card shows answerLabel's (the user's language); canonicalAnswer reads any language's back.
const (
	answerSkip    = "先不管"
	answerRetry   = "再试一次"
	answerHandled = "已处理，继续"
	answerAuthed  = "已授权，继续"
	answerWait    = "再等等"
	answerStop    = "不等了"
	answerGo      = "等好了就去做"
	answerHold    = "先别做"
	answerNotNow  = "先不"
	answerOK      = "好，按你说的做"
)

// answerKeys are the answers' texts in this file's namespace.
var answerKeys = map[string]string{answerSkip: "answer_skip", answerRetry: "answer_retry", answerHandled: "answer_handled",
	answerAuthed: "answer_authed", answerWait: "answer_wait", answerStop: "answer_stop", answerGo: "answer_go",
	answerHold: "answer_hold", answerNotNow: "answer_not_now", answerOK: "answer_ok"}

// answerLabel is answer a's label in l.
func answerLabel(l i18n.Lang, a string) string {
	if k, ok := answerKeys[a]; ok {
		return workT(l, k)
	}
	return a
}

// canonicalAnswer is the answer a card's label a stands for, whatever language the card was shown in (a card stays
// up across a change of language); any other text as it is.
func canonicalAnswer(a string) string {
	for name, k := range answerKeys {
		for _, l := range i18n.Langs {
			if workT(l, k) == a {
				return name
			}
		}
	}
	return workerror.CanonicalAnswer(a, answerRetry, answerHandled, answerSkip)
}

// workT is one of this file's texts in l.
func workT(l i18n.Lang, name string, args ...i18n.Args) string {
	return i18n.T(l, "assistant-agents_work."+name, args...)
}

// workStore is the database's session_work and session_work_events (db/session_work.go): only the manager reads and
// writes them.
type workStore interface {
	PutSessionWork(ctx context.Context, w db.SessionWork) error
	SessionWorks(ctx context.Context, since time.Time) ([]db.SessionWork, error)
	PruneSessionWork(ctx context.Context, before time.Time) error
	AddWorkEvent(ctx context.Context, e db.WorkEvent) error
	WorkEvents(ctx context.Context, since time.Time) ([]db.WorkEvent, error)
}

// workBook is the manager's copy of session_work, plus what only matters while it runs.
type workBook struct {
	mu         sync.Mutex
	entries    map[[2]string]*db.SessionWork
	cards      map[string]proto.Interaction // the cards out, by id (the snapshot's interactions)
	loaded     bool
	triaging   map[[2]string]bool
	retrying   map[[2]string]bool      // one due-wake delivery per session at a time
	ciPolling  map[[2]string]bool      // bounded concurrent check reads
	switchMu   sync.Mutex              // serialize settings updates
	generation map[[2]string]uint64    // user activity invalidates in-flight triage
	tried      map[[2]string]triedTurn // the turn a triage was last attempted on, and when
	sent       map[[2]string]time.Time // when the manager itself last sent the session something
	// told is when anything of this manager last sent the session a message (Service.call), the triage's own sends
	// and every other (a supervisor's rework, a task's follow-up, the assistant's session tool); would is the triage
	// action that alone would have gone on with the session's last stop had its switch been on (actOn). Both are for
	// the weekly setup block's counts (setup_suggest.go) and are not kept over a restart: what they cannot say is
	// not counted.
	told     map[[2]string]time.Time
	would    map[[2]string]string
	seen     map[[2]string]time.Time // the turn whose first look was recorded
	started  map[[2]string]time.Time // local time of the latest turn-start event
	viewed   map[[2]string]bool      // a view since that event
	approved map[[2]string]approval  // a risky next step the user said yes to, for the wait it ends
	// answering marks cards whose answer is being delivered to the agent: a repeated callback in the send window
	// (a redelivered webhook, a second tap, phone and watch together) is the same answer, not a second one.
	answering map[string]bool
	writes    map[[2]string]*sync.Mutex
	// gone is when the session of a card (by its id) was first found missing from its machine's list, the machine up
	// and listing (cardSessionGone): kept in memory only, a restart starts the wait over.
	gone     map[string]time.Time
	switches *TriageSwitches // the saved switches, once read (nil: not read yet)

	sampleAt, pruneAt, backfillAt time.Time
	publishing                    atomic.Bool // a snapshot is on its way (publishSoon)
	// testEvents collects the events when there is no store (tests).
	testEvents []db.WorkEvent
	// eventWrites are the event inserts still on their way to the store (the tests wait on them).
	eventWrites sync.WaitGroup
}

func (b *workBook) init() {
	if b.entries == nil {
		b.entries = map[[2]string]*db.SessionWork{}
		b.cards = map[string]proto.Interaction{}
		b.triaging = map[[2]string]bool{}
		b.ciPolling = map[[2]string]bool{}
		b.generation = map[[2]string]uint64{}
		b.tried = map[[2]string]triedTurn{}
		b.sent = map[[2]string]time.Time{}
		b.told = map[[2]string]time.Time{}
		b.would = map[[2]string]string{}
		b.seen = map[[2]string]time.Time{}
		b.started = map[[2]string]time.Time{}
		b.viewed = map[[2]string]bool{}
		b.approved = map[[2]string]approval{}
		b.answering = map[string]bool{}
		b.writes = map[[2]string]*sync.Mutex{}
		b.gone = map[string]time.Time{}
	}
}

// approval is the user's "Do it once it's ready" on a wait's card: once the wait is over, the agent may take that
// step. It holds while the agent keeps waiting (a wake, the agent's own check), so the same question is not asked again
// each turn; anything the user does themselves, or a newly triaged turn, ends it.
type approval struct {
	wait, then string
}

// covers: a stands for w's next step: w still waits, for the very step the user said yes to. No link: an
// authorization is the user's to give each time.
func (a approval) covers(w *proto.WorkState) bool {
	return a.then != "" && a.then == w.Then && w.Phase == proto.WorkBlocked && w.Wait != "" && w.Link == nil
}

// triedTurn is a turn a triage was attempted on: a failed one is tried again after workRetryTriage, not every tick.
// read is what an attempt read of the turn (triageRead), which the attempts after it on the same turn use again.
type triedTurn struct {
	turn, at time.Time
	read     *turnRead
}

// turnRead is a session's latest turn as triage read it: what the user asked, its last reply and the exact items.
type turnRead struct {
	ask, reply string
	items      []proto.Item
}

// triageCfg is manager.json's agents.triage, as the hello has it.
func (s *Service) triageCfg(ctx context.Context) assistantwire.TriageConfig {
	return s.hello(ctx).Agents.Triage
}

// triageSwitches are the switches in force: the saved ones, else hub.json's. Read from the database once; while it
// cannot be read, hub.json's (off when unset).
func (s *Service) triageSwitches(ctx context.Context) TriageSwitches {
	sw, _ := s.readTriageSwitches(ctx)
	return sw
}

// readTriageSwitches keeps read failures separate from an unset setting. Internal triage may use the returned
// defaults on failure, but the settings API must report the error so clients cannot save those defaults back.
func (s *Service) readTriageSwitches(ctx context.Context) (TriageSwitches, error) {
	s.work.mu.Lock()
	sw := s.work.switches
	s.work.mu.Unlock()
	if sw != nil {
		return *sw, nil
	}
	def := switchesOf(s.triageCfg(ctx))
	st := s.store()
	if st == nil {
		return def, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var saved TriageSwitches
	ok, err := st.Setting(ctx, triageSettingKey, &saved)
	if err != nil {
		return def, err // read again next time
	}
	if !ok {
		saved = def
	}
	saved.AutoContinue = false
	saved.TransientRetry = new(false)
	s.work.mu.Lock()
	// A settings PUT or another initial read may have finished while the store was answering.
	if s.work.switches == nil {
		s.work.switches = &saved
	}
	saved = *s.work.switches
	s.work.mu.Unlock()
	return saved, nil
}

func (s *Service) workOn(ctx context.Context) bool { return s.triageSwitches(ctx).Enabled }

// putTriageSwitches saves the switches. What they turn off stops at once: the cards are withdrawn, due retries and
// wakes dropped. The lists follow the next snapshot.
func (s *Service) putTriageSwitches(ctx context.Context, sw TriageSwitches) error {
	sw.AutoContinue = false
	sw.TransientRetry = new(false)
	s.work.switchMu.Lock()
	defer s.work.switchMu.Unlock()
	if st := s.store(); st != nil {
		if err := st.PutSetting(ctx, triageSettingKey, sw); err != nil {
			return err
		}
	}
	s.work.mu.Lock()
	s.work.init()
	s.work.switches = &sw
	var stale []db.SessionWork
	for _, e := range s.work.entries {
		off := !sw.wakes(e.Work)
		if e.InteractionID != "" && (!sw.Enabled || !sw.Decide) {
			delete(s.work.cards, e.InteractionID)
			e.InteractionID, e.Work.InteractionID = "", ""
			stale = append(stale, *e)
		} else if e.WakeAt != nil && off {
			e.WakeAt, e.Work.WakeAt = nil, nil
			stale = append(stale, *e)
		}
	}
	s.work.mu.Unlock()
	for _, e := range stale {
		s.saveWork(e)
	}
	s.publish(ctx)
	return nil
}

func (s *Service) workDB() workStore { return storeOf[workStore](s)() }

// sameTurn: c is still on the turn that ended at turnAt (a stopped transcript does not change).
func sameTurn(c proto.Session, turnAt time.Time) bool {
	d := c.UpdatedAt.Sub(turnAt)
	return d > -2*time.Second && d < 2*time.Second
}

// retiredRetry retires a transient retry when a later stopped row no longer carries its model failure. The node has
// already required closing evidence before dropping an old error-only preview; an offline or running row is not recovery.
// With no newer words the work stays unsure rather than becoming an invented textual conclusion.
func retiredRetry(c proto.Session, e db.SessionWork) (db.SessionWork, bool) {
	retry := e.Work.On == proto.WaitTransient || e.Work.On == proto.WaitUser && e.Retries > 0
	failure, _ := latestTurnError(c)
	if !retry || c.Status != proto.StatusDone || !c.UpdatedAt.After(e.TurnAt) || failure != "" {
		return e, false
	}
	e.TurnAt = c.UpdatedAt
	e.Work = proto.WorkState{TurnAt: c.UpdatedAt, At: time.Now().UTC(), By: "rule"}
	e.WakeAt, e.InteractionID = nil, ""
	e.Retries, e.Wakes = 0, 0
	return e, true
}

// loadWork reads session_work back (once; false while it cannot be read). A card the hub still has up (only the
// manager restarted) stays up as it is, until it is answered, its agent goes on or it expires, as when the triage was
// the hub's; the others (the hub restarted too, or it was answered meanwhile and the hub keeps the answer) are put back
// under the same id while their turn still waits, those whose machine is not back yet by a later tick (cardTick).
func (s *Service) loadWork(ctx context.Context) bool {
	s.work.mu.Lock()
	s.work.init()
	loaded := s.work.loaded
	s.work.mu.Unlock()
	if loaded {
		return true
	}
	var rows []db.SessionWork
	if st := s.workDB(); st != nil {
		lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		var err error
		rows, err = st.SessionWorks(lctx, time.Now().Add(-workBackfill*2))
		cancel()
		if err != nil {
			s.logf("work: load: %v", err)
			return false // tried again next time
		}
	}
	v := s.newWorkView(ctx)
	now := time.Now()
	var forgot []db.SessionWork
	var forgotIDs []string
	cards := map[string]proto.Interaction{}
	var up map[string]proto.Interaction
	for i := range rows {
		e := rows[i]
		if c, ok := v.session(e.MachineID, e.SessionID); ok {
			if retired, recovered := retiredRetry(c, e); recovered {
				rows[i] = retired
				forgot = append(forgot, retired)
				if e.InteractionID != "" {
					forgotIDs = append(forgotIDs, e.InteractionID)
				}
				continue
			}
		}
		if e.WakeAt != nil && (e.Work.On == proto.WaitTransient || e.Work.ResetsAt != nil) {
			e.WakeAt, e.Work.WakeAt, e.Work.CI = nil, nil, nil
			rows[i] = e
			forgot = append(forgot, e)
		}
		if e.InteractionID == "" {
			continue
		}
		if up == nil {
			up = s.cardsUp(ctx)
		}
		if ix, ok := up[e.InteractionID]; ok && !now.After(e.TurnAt.Add(workCardTTL)) {
			ix = markWorkCardDefers(ix) // older hubs did not say which choices the manager settles locally
			ix.CanCancel = true         // The manager can retire its own cards, including cards restored from older hubs.
			cards[e.InteractionID] = ix
			continue
		}
		switch ix, keep := s.cardBack(v, e, now); {
		case ix != nil:
			cards[e.InteractionID] = *ix
		case !keep:
			forgotIDs = append(forgotIDs, e.InteractionID)
			rows[i].InteractionID, rows[i].Work.InteractionID = "", ""
			forgot = append(forgot, rows[i])
		}
	}
	s.work.mu.Lock()
	if s.work.loaded { // loaded meanwhile by another caller
		s.work.mu.Unlock()
		return true
	}
	for i := range rows {
		r := rows[i]
		k := [2]string{r.MachineID, r.SessionID}
		if _, ok := s.work.entries[k]; !ok {
			s.work.entries[k] = &r
		}
	}
	for id, ix := range cards {
		s.work.cards[id] = ix
	}
	s.work.loaded = true
	s.work.mu.Unlock()
	for _, e := range forgot {
		s.saveWork(e)
	}
	for _, id := range forgotIDs {
		s.recordEnd(id, "cancelled", nil) // kept pending across the restart for this (db ExpireStaleInteractions)
	}
	return true
}

func (s *Service) saveWork(e db.SessionWork) {
	unlock := s.lockWorkWrite([2]string{e.MachineID, e.SessionID})
	defer unlock()
	// A caller may have captured e before a newer answer was committed. Write
	// the current state after acquiring the session's write lock, never that
	// stale snapshot over a durable cancellation.
	if current, ok := s.workEntry([2]string{e.MachineID, e.SessionID}); ok {
		e = current
	}
	st := s.workDB()
	if st == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := st.PutSessionWork(ctx, e); err != nil {
		s.logf("work: save %s/%s: %v", e.MachineID, e.SessionID, err)
	}
}

// startWorkEventWrite serializes new event writes with fixture teardown. A stopped service starts no new write; every
// write already counted finishes normally, including its original error logging.
func (s *Service) startWorkEventWrite(write func()) {
	s.work.mu.Lock()
	if s.runCtx().Err() != nil {
		s.work.mu.Unlock()
		return
	}
	s.work.eventWrites.Add(1)
	s.work.mu.Unlock()
	go func() {
		defer s.work.eventWrites.Done()
		write()
	}()
}

func (s *Service) workEvent(machine, session, kind string, detail map[string]any) {
	e := db.WorkEvent{At: time.Now().UTC(), MachineID: machine, SessionID: session, Kind: kind, Detail: detail}
	st := s.workDB()
	if st == nil {
		s.rememberWorkEvent(e)
		return
	}
	s.startWorkEventWrite(func() { s.writeWorkEvent(st, e) })
}

// workEventNow writes on the caller's stack: a synchronous hub report is already bounded by its caller, while an
// asynchronous operation must first be accepted by startWorkEventWrite and keep its final write in that counted unit.
func (s *Service) workEventNow(machine, session, kind string, detail map[string]any) {
	e := db.WorkEvent{At: time.Now().UTC(), MachineID: machine, SessionID: session, Kind: kind, Detail: detail}
	st := s.workDB()
	if st == nil {
		s.rememberWorkEvent(e)
		return
	}
	s.writeWorkEvent(st, e)
}

func (s *Service) rememberWorkEvent(e db.WorkEvent) {
	s.work.mu.Lock()
	s.work.testEvents = append(s.work.testEvents, e)
	s.work.mu.Unlock()
}

func (s *Service) writeWorkEvent(st workStore, e db.WorkEvent) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := st.AddWorkEvent(ctx, e); err != nil {
		s.logf("work: event: %v", err)
	}
}

// workEntry is a copy of a session's stored work state.
func (s *Service) workEntry(k [2]string) (db.SessionWork, bool) {
	s.work.mu.Lock()
	defer s.work.mu.Unlock()
	s.work.init()
	e, ok := s.work.entries[k]
	if !ok {
		return db.SessionWork{}, false
	}
	return *e, true
}

// putWork stores e (memory and database) and reports it (the snapshot: the hub pushes the lists that changed).
func (s *Service) putWork(_ context.Context, e db.SessionWork) {
	e.UpdatedAt = time.Now().UTC()
	s.work.mu.Lock()
	s.work.init()
	key := [2]string{e.MachineID, e.SessionID}
	current := s.work.entries[key]
	if current != nil && (current.Work.Deferred || current.Work.RetiredAt != nil) && current.TurnAt.Equal(e.TurnAt) {
		e.Work.Deferred = true
		e.Work.RetiredAt, e.Work.RetiredTurnAt = current.Work.RetiredAt, current.Work.RetiredTurnAt
		e.InteractionID, e.Work.InteractionID, e.WakeAt, e.Work.WakeAt = "", "", nil, nil
	}
	old, out := s.supersededCardLocked(current, e)
	c := e
	s.work.entries[key] = &c
	s.work.mu.Unlock()
	s.cardSuperseded(e, old, out)
	s.saveWork(e)
	s.publishSoon()
}

// supersededCardLocked takes down the card current still has when e, the work of a later turn of the same session,
// replaces it (a turn whose start the manager did not hear of, triaged afterwards): one card per session, the latest
// turn's (#6709). A retired retry needs only a strictly later row: retiredRetry has already checked its failure is gone.
// Returns the card's id ("" when none goes) and whether it was out. Callers hold s.work.mu.
func (s *Service) supersededCardLocked(current *db.SessionWork, e db.SessionWork) (string, bool) {
	if current == nil || current.InteractionID == "" || current.InteractionID == e.InteractionID {
		return "", false
	}
	later := e.TurnAt.After(current.TurnAt.Add(2 * time.Second))
	retired := current.Work.On == proto.WaitUser && current.Retries > 0 && e.Work.Phase == "" && e.Work.By == "rule" && e.TurnAt.After(current.TurnAt)
	if !later && !retired {
		return "", false
	}
	_, out := s.work.cards[current.InteractionID]
	delete(s.work.cards, current.InteractionID)
	return current.InteractionID, out
}

// cardSuperseded records the card supersededCardLocked took down for e's later turn. One that was out ends as the
// snapshot leaves it out; one read back and not out yet ends in the history here.
func (s *Service) cardSuperseded(e db.SessionWork, id string, out bool) {
	if id == "" {
		return
	}
	if !out {
		s.recordEnd(id, "cancelled", nil)
	}
	s.logf("work %s/%s: card %s withdrawn: a later turn's work replaces it", e.MachineID, short(e.SessionID), id)
	s.workEvent(e.MachineID, e.SessionID, "withdrawn", map[string]any{"by": "turn"})
}

// putTriageWork commits a scheduled external wait only if no session activity
// arrived while triage was reading its transcript.
func (s *Service) putTriageWork(e db.SessionWork, generation uint64) bool {
	key := [2]string{e.MachineID, e.SessionID}
	s.work.mu.Lock()
	s.work.init()
	current := s.work.entries[key]
	retired := current != nil && current.Work.RetiredAt != nil && (current.Work.RetiredTurnAt == nil || !e.TurnAt.After(current.Work.RetiredTurnAt.Add(2*time.Second)))
	if s.work.generation[key] != generation || current != nil && (current.TurnAt.After(e.TurnAt) || retired || current.Work.Deferred && current.TurnAt.Equal(e.TurnAt)) {
		s.work.mu.Unlock()
		return false
	}
	if e.Work.CI != nil && s.work.viewed[key] {
		e.WakeAt, e.Work.WakeAt, e.Work.CI = nil, nil, nil
	}
	e.UpdatedAt = time.Now().UTC()
	old, out := s.supersededCardLocked(current, e)
	saved := e
	s.work.entries[key] = &saved
	s.work.mu.Unlock()
	s.cardSuperseded(e, old, out)
	s.saveWork(e)
	s.publishSoon()
	return true
}

// workPublishDelay is how long the changes of a pass (a tick, a triage, an answer) are gathered into one snapshot.
var workPublishDelay = 200 * time.Millisecond

// publishSoon reports the snapshot a moment from now, once for whatever changed meanwhile (at once when the delay is
// 0: unit tests).
func (s *Service) publishSoon() {
	if workPublishDelay == 0 {
		s.publish(context.Background())
		return
	}
	if !s.work.publishing.CompareAndSwap(false, true) {
		return
	}
	time.AfterFunc(workPublishDelay, func() {
		s.work.publishing.Store(false)
		s.publish(context.Background())
	})
}

// ---- what the hub shows ----

// workReport is the snapshot's work: the stored states (with the switches' On), nil while they could not be read.
func (s *Service) workReport(ctx context.Context) *WorkReport {
	sw := s.triageSwitches(ctx)
	if !s.loadWork(ctx) {
		return nil
	}
	r := &WorkReport{On: sw.Enabled, Sessions: []SessionWork{}}
	if !sw.Enabled {
		return r
	}
	s.work.mu.Lock()
	for _, e := range s.work.entries {
		if !workShown(&e.Work) {
			continue // unsure: nothing shown
		}
		w := e.Work
		w.CI, w.RetiredAt, w.RetiredTurnAt = nil, nil, nil // internal state stays in the manager's store
		w.TurnAt = e.TurnAt
		r.Sessions = append(r.Sessions, SessionWork{MachineID: e.MachineID, SessionID: e.SessionID, Work: w})
	}
	s.work.mu.Unlock()
	sort.Slice(r.Sessions, func(i, j int) bool {
		a, b := r.Sessions[i], r.Sessions[j]
		return a.MachineID+"/"+a.SessionID < b.MachineID+"/"+b.SessionID
	})
	return r
}

// workCards are the cards out (the snapshot's interactions besides assistant-owned questions), oldest first.
func (s *Service) workCards() []proto.Interaction {
	s.work.mu.Lock()
	defer s.work.mu.Unlock()
	out := make([]proto.Interaction, 0, len(s.work.cards))
	for _, ix := range s.work.cards {
		out = append(out, ix)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// ---- the hub's events ----

// workReconnected: the manager is connected again (or for the first time): the hub sent nothing meanwhile (a hub that
// just started serves its bus last, after its nodes came up), so the next tick looks for the turns that ended unseen.
func (s *Service) workReconnected() {
	s.work.mu.Lock()
	s.work.backfillAt = time.Time{}
	s.work.mu.Unlock()
}

// SessionSeen is session.seen: the user looked at a session in an app.
func (s *Service) SessionSeen(_ context.Context, p SessionSeen) {
	s.workSeen(p.MachineID, p.SessionID, p.At)
}
