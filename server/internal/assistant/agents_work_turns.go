package assistant

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/usagelimit"
	"github.com/shannon0321/jarvis/server/internal/assistant/workerror"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/modelretry"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ---- turns ----

// retireTodoWork withdraws the manager's pending follow-ups for the agents of a todo that just ended (completed or a
// failed start): the scheduled wake — one postponed while the machine was offline included — and the open work card
// are cleared, so neither can wake the finished agent nor let a card answer back into the finished turn. The turn's
// own work state is kept, as workStartedObserved keeps it: with no wake and no card the tick never acts on the entry,
// and triage never redoes a turn it already triaged.
func (s *Service) retireTodoWork(keys ...[2]string) {
	now := time.Now().UTC()
	for _, k := range keys {
		s.work.mu.Lock()
		s.work.init()
		if s.work.triaging[k] {
			s.work.generation[k]++ // a late transcript result must not register another wake
		}
		e, ok := s.work.entries[k]
		if !ok {
			e = &db.SessionWork{MachineID: k[0], SessionID: k[1]}
			s.work.entries[k] = e
		}
		if e.InteractionID != "" {
			delete(s.work.cards, e.InteractionID)
		}
		e.WakeAt, e.Work.WakeAt, e.Work.CI, e.InteractionID, e.Work.InteractionID = nil, nil, nil, "", ""
		e.Work.RetiredAt, e.Work.RetiredTurnAt = &now, nil
		e.UpdatedAt = now
		saved := *e
		s.work.mu.Unlock()
		s.saveWork(saved)
		s.publishSoon()
		s.bindRetiredTurn(k, now)
	}
}

// bindRetiredTurn attaches the node's own stopped-turn timestamp to a durable
// retirement. If it cannot be read, the marker stays until a new TurnStarted.
func (s *Service) bindRetiredTurn(k [2]string, retiredAt time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, ok := s.session(ctx, k[0], k[1])
	if !ok || c.Status != proto.StatusDone && c.Status != proto.StatusIdle || c.UpdatedAt.IsZero() {
		return
	}
	s.work.mu.Lock()
	current := s.work.entries[k]
	if current == nil || current.Work.RetiredAt == nil || !current.Work.RetiredAt.Equal(retiredAt) {
		s.work.mu.Unlock()
		return
	}
	turn := c.UpdatedAt.UTC()
	current.Work.RetiredTurnAt = &turn
	current.UpdatedAt = time.Now().UTC()
	saved := *current
	s.work.mu.Unlock()
	s.saveWork(saved)
}

// workStartedObserved: a session began working (again). Whatever the manager was going to do for its last turn is
// off; a card for it is withdrawn. How long the turn waited is recorded.
//
// A first or reconnected working list observes a running turn; it does not
// prove that the turn started while this manager was connected.
func (s *Service) workStartedObserved(ctx context.Context, machine, sid string, now time.Time, newTurn bool) {
	_ = newTurn
	k := [2]string{machine, sid}
	s.work.mu.Lock()
	s.work.init()
	s.work.started[k] = now
	delete(s.work.viewed, k)
	if s.work.triaging[k] {
		s.work.generation[k]++
	}
	e, ok := s.work.entries[k]
	if !ok || e.Work.Phase == proto.WorkWorking && e.Work.RetiredAt == nil {
		s.work.mu.Unlock()
		return
	}
	e.Work.RetiredAt, e.Work.RetiredTurnAt = nil, nil // a later turn can work on a reopened task
	by := "user"
	if now.Sub(s.work.sent[k]) < workSentWindow {
		by = "hub"
	}
	if by == "user" {
		delete(s.work.approved, k) // the user took over: their earlier yes is not for what comes next
	}
	card := e.InteractionID
	prev := *e
	would, managed := s.work.would[k], now.Sub(s.work.told[k]) < workSentWindow
	delete(s.work.would, k)
	if card != "" {
		delete(s.work.cards, card)
	}
	changed := e.WakeAt != nil || card != ""
	e.WakeAt, e.Work.WakeAt, e.InteractionID, e.Work.InteractionID = nil, nil, "", ""
	e.UpdatedAt = now.UTC()
	saved := *e
	s.work.mu.Unlock()
	if card != "" {
		s.workEvent(machine, sid, "withdrawn", map[string]any{"by": by})
	}
	if prev.Work.Phase != "" {
		detail := map[string]any{"after": now.Sub(prev.TurnAt).Seconds(), "phase": prev.Work.Phase, "on": prev.Work.On, "by": by}
		if by == "user" && !managed && would != "" && s.startedByHand(ctx, machine, sid) {
			detail["hand"] = would
		}
		s.workEvent(machine, sid, "resumed", detail)
	}
	s.saveWork(saved)
	if changed {
		s.publishSoon()
	}
}

// workSentWindow is how long after the manager sent a session something a turn it starts is the manager's doing.
const workSentWindow = 2 * time.Minute

// The triage actions a resumed event's `hand` names (workWould): the switch that alone would have gone on with the stop.
const (
	handDecide = "decide"
	handWake   = "wake"
)

// workTold notes that this manager sent machine's session sid a message now.
func (s *Service) workTold(machine, sid string) {
	s.work.mu.Lock()
	s.work.init()
	s.work.told[[2]string{machine, sid}] = time.Now()
	s.work.mu.Unlock()
}

// workWould notes, for the session's stop the triage just acted on, the action that was left undone only because its
// switch is off ("" clears it): what a resumed event's `hand` says when the session then goes on without Persona.
func (s *Service) workWould(k [2]string, action string) {
	s.work.mu.Lock()
	s.work.init()
	if action == "" {
		delete(s.work.would, k)
	} else {
		s.work.would[k] = action
	}
	s.work.mu.Unlock()
}

// startedByHand: nothing says the turn machine's session sid just started was the agent's own doing (a background
// task reporting back, a /loop). With no message of this manager's before it (workStartedObserved), that leaves a
// message from outside Persona: the owner's, in an app or typed into the agent's terminal. A session that cannot be
// read is not counted.
func (s *Service) startedByHand(ctx context.Context, machine, sid string) bool {
	sess, ok := s.nodeSession(machine, sid) // as the node listed it; asked only when this manager holds no list
	if !ok {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		sess, ok = s.session(ctx, machine, sid)
	}
	return ok && !sess.WokeByTask && sess.Loop == nil
}

// workSeen: the user looked at a session. The first look after a turn ended is how long it waited for them.
func (s *Service) workSeen(machine, sid string, at time.Time) {
	k := [2]string{machine, sid}
	s.work.mu.Lock()
	s.work.init()
	previousSeen := s.work.seen[k]
	if at.After(previousSeen) {
		s.work.seen[k] = at
	}
	started := s.work.started[k]
	currentView := started.IsZero() || !at.Before(started)
	if currentView {
		s.work.viewed[k] = true
		if s.work.triaging[k] {
			s.work.generation[k]++
		}
	}
	e, ok := s.work.entries[k]
	if !ok || e.Work.Phase == "" {
		s.work.mu.Unlock()
		return
	}
	first := previousSeen.Before(e.TurnAt) && !at.Before(e.TurnAt)
	phase, on, turn := e.Work.Phase, e.Work.On, e.TurnAt
	var cancelled *db.SessionWork
	if currentView && e.Work.CI != nil && e.WakeAt != nil {
		e.Work.CI, e.Work.WakeAt, e.WakeAt = nil, nil, nil
		e.UpdatedAt = time.Now().UTC()
		saved := *e
		cancelled = &saved
	}
	s.work.mu.Unlock()
	if cancelled != nil {
		s.saveWork(*cancelled)
		s.publishSoon()
	}
	if first {
		s.workEvent(machine, sid, "seen", map[string]any{"after": at.Sub(turn).Seconds(), "phase": phase, "on": on})
	}
}

// workTurnEnded: a session on machine stopped. Once it stays stopped a moment, its turn is triaged; agents waiting
// for this one are woken.
func (s *Service) workTurnEnded(ctx context.Context, machine, sid string) {
	if !s.workOn(ctx) || !s.loadWork(ctx) {
		return
	}
	s.wakeWaitersOn(machine, sid)
	// On a timer: a goroutine asleep through the window would hold a stack per pending turn end (#2472).
	s.afterTurnCompletion(settleOf(s.triageCfg(ctx)), func() { s.workTurnSettled(ctx, machine, sid) })
}

// workTurnSettled checks the turn after the settle window.
func (s *Service) workTurnSettled(ctx context.Context, machine, sid string) {
	v := s.newWorkView(ctx)
	c, ok := v.session(machine, sid)
	if !ok || c.Status == proto.StatusWorking {
		return
	}
	s.triageTurn(ctx, v, machine, c)
}

// triageTurn works out where c stands after its turn and acts on it. Once per turn.
func (s *Service) triageTurn(ctx context.Context, v *workView, machine string, c proto.Session) {
	quotaWait := s.protectedQuotaWait(ctx, machine, c)
	if c.HiddenByDirectory() || c.Assistant && !turnErrorTransient(c) && !quotaWait || c.Status == proto.StatusOffline || c.Status == proto.StatusWorking || c.Starting {
		return
	}
	if s.isReviewer(machine, c.SessionID) {
		return // a review's reviewer: its turn is the review's (supervise_autoreview.go), never the user's to decide
	}
	k := [2]string{machine, c.SessionID}
	s.work.mu.Lock()
	s.work.init()
	prev, had := s.work.entries[k]
	if had && prev.Work.RetiredAt != nil && (prev.Work.RetiredTurnAt == nil || sameTurn(c, *prev.Work.RetiredTurnAt) || !c.UpdatedAt.After(*prev.Work.RetiredTurnAt)) {
		s.work.mu.Unlock()
		return // the todo ended before this turn settled, or its identity is unknown
	}
	if s.work.triaging[k] {
		s.work.mu.Unlock()
		return
	}
	tried := triedTurn{turn: c.UpdatedAt, at: time.Now()}
	if was, ok := s.work.tried[k]; ok && sameTurn(c, was.turn) {
		tried.read = was.read // the turn as an attempt before read it: not read again (triageRead)
	}
	s.work.tried[k] = tried
	if had && sameTurn(c, prev.TurnAt) && (prev.Work.Phase != "" || prev.Work.By != "") {
		retired, recovered := retiredRetry(c, *prev)
		s.work.mu.Unlock()
		if recovered {
			s.putWork(ctx, retired)
		}
		return
	}
	s.work.triaging[k] = true
	generation := s.work.generation[k]
	var last db.SessionWork
	if had {
		last = *prev
	}
	s.work.mu.Unlock()
	defer func() {
		s.work.mu.Lock()
		delete(s.work.triaging, k)
		delete(s.work.generation, k)
		// A turn with its work state is not tried again: what was read of it goes (kept for the retries, triageRead).
		if e, ok := s.work.entries[k]; ok && sameTurn(c, e.TurnAt) && s.work.tried[k].read != nil {
			t := s.work.tried[k]
			t.read = nil
			s.work.tried[k] = t
		}
		s.work.mu.Unlock()
	}()

	start := time.Now()
	w, by, skip := triageRules(c, s.location(ctx), s.lang(ctx))
	if skip {
		return // the agent asks itself (or its terminal does): the list shows that
	}
	if w == nil || !s.workOn(ctx) && (w.On != proto.WaitTransient && !(quotaWait && w.On == proto.WaitExternal)) {
		// Rule-only tracking: no background model call on stopped turns. A newer clean turn retires any open retry
		// attention and resets the transient-error streak.
		if had {
			if retired, recovered := retiredRetry(c, last); recovered {
				s.putWork(ctx, retired)
			} else if last.Retries > 0 {
				last.Retries = 0
				s.putWork(ctx, last)
			}
		}
		return
	}
	if c.Assistant && w.On != proto.WaitTransient && !(quotaWait && w.On == proto.WaitExternal) {
		return // Assistant participates only in model error and quota status tracking.
	}
	s.endApproval(k)
	w.TurnAt, w.At, w.By = c.UpdatedAt, time.Now().UTC(), by
	e := db.SessionWork{MachineID: machine, SessionID: c.SessionID, TurnAt: c.UpdatedAt, Work: *w}
	carryCounts(&e, last, c)
	if now, ok := s.session(ctx, machine, c.SessionID); ok {
		if !sameTurn(now, e.TurnAt) {
			return // it went on while the model read it: the next end decides
		}
		c = now
	}
	closed, err := s.completedTodo(ctx, machine, c.SessionID)
	if err != nil {
		s.logf("triage %s/%s: cannot read todos: %v", machine, short(c.SessionID), err)
		s.workEvent(machine, c.SessionID, "failed", map[string]any{"error": "todo state unavailable"})
		return // leave the turn retryable when its task state is unknown
	}
	if !closed {
		s.actOn(ctx, v, machine, c, &e)
	}
	// Validate the stored conclusion even when no action was possible, e.g.
	// when the only source for a Codex App thread was read-only history.
	clearUnsupportedUserWait(&e.Work)
	if e.WakeAt != nil && e.Work.On == proto.WaitExternal && e.Work.ResetsAt == nil {
		latest, ok := s.session(ctx, machine, c.SessionID)
		if !ok || latest.Status == proto.StatusWorking || !sameTurn(latest, e.TurnAt) {
			return // activity during the transcript read invalidated this turn
		}
		if latest.Status != proto.StatusDone || latest.PendingInteractions > 0 || len(latest.Queued) > 0 {
			e.WakeAt, e.Work.WakeAt, e.Work.CI = nil, nil, nil
		}
		if !s.putTriageWork(e, generation) {
			return
		}
	} else {
		s.putWork(ctx, e)
	}
	s.logf("triage %s/%s: %s%s (%s %.1fs): %s", machine, short(c.SessionID), e.Work.Phase, orEmpty("/", e.Work.On), by,
		time.Since(start).Seconds(), e.Work.Line)
	s.workEvent(machine, c.SessionID, "triaged", map[string]any{"phase": e.Work.Phase, "on": e.Work.On, "by": by,
		"line": e.Work.Line, "ms": time.Since(start).Milliseconds()})
}

func unsupportedUserWait(w *proto.WorkState) bool {
	return w.Phase == proto.WorkBlocked && w.On == proto.WaitUser && w.By == "model" && len(w.Questions) == 0 && w.Link == nil
}

func clearUnsupportedUserWait(w *proto.WorkState) {
	if unsupportedUserWait(w) {
		line := ""
		if w.Closeout != nil {
			line = w.Line // keep the historical report summary
		}
		*w = proto.WorkState{TurnAt: w.TurnAt, At: w.At, By: w.By, Artifacts: w.Artifacts, Closeout: w.Closeout, Line: line}
	}
}

// carryCounts: the same wait goes on (the manager woke or continued it, it still waits), so e's counts are last's
// (none: a zero last). A usage limit's count is its own: it carries from the turn before only when that one stopped
// on a usage limit too (its card after the continues included), with no later reset (a later one is the next window),
// and this one did no work before the limit refused it again; a turn that did work starts it again. An ordinary wait never takes a usage limit's count, nor the other way.
func carryCounts(e *db.SessionWork, last db.SessionWork, c proto.Session) {
	w := &e.Work
	switch limit := w.ResetsAt != nil; {
	case last.Work.Phase != proto.WorkBlocked || w.Phase != proto.WorkBlocked:
	case limit != (last.Work.ResetsAt != nil):
	case limit:
		// The same reset still (a later one is another window: the earlier was read right) and no work since.
		if !c.TurnErrorAfterWork && !w.ResetsAt.After(*last.Work.ResetsAt) {
			e.Retries = last.Retries
		}
	case last.Work.On == w.On:
		if w.On != proto.WaitTransient || !c.TurnErrorAfterWork {
			e.Retries, e.Wakes = last.Retries, last.Wakes
		}
	case w.On == proto.WaitTransient && last.Work.On == proto.WaitUser && last.Retries > 0 && !c.TurnErrorAfterWork && last.Work.Wait == w.Wait:
		e.Retries = last.Retries
	}
}

// endApproval: a newly triaged turn ends the user's yes to the step its wait before was for, so what is left in
// s.work.approved always held for the latest triaged turn.
func (s *Service) endApproval(k [2]string) {
	s.work.mu.Lock()
	defer s.work.mu.Unlock()
	delete(s.work.approved, k)
}

func orEmpty(sep, s string) string {
	if s == "" {
		return ""
	}
	return sep + s
}

// triageRules settles what needs no model. skip: the agent waits for the user on its own card or dialog.
// What it says is in l (the user's language).
func triageRules(c proto.Session, loc *time.Location, l i18n.Lang) (w *proto.WorkState, by string, skip bool) {
	if c.PendingInteractions > 0 || c.Status == proto.StatusBlocked {
		return nil, "", true
	}
	if e := c.TurnError; e != "" {
		if proto.UnrecoverableTurnErrorCode(e) != "" || c.TurnErrorKind == proto.TurnErrorUnrecoverable {
			return &proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitUser,
				Line: workT(l, "conversation_invalid")}, "rule", false
		}
		if proto.SilentTurnKind(c.TurnErrorKind) {
			// The hub's word on a task Agent's turn with no output (silent_turns.go): no model error to ask the user about
			// and none to continue by itself. Its task's receipt has the "Continue"; a turn Persona's Stop ended stays stopped.
			return nil, "", true
		}
		if sessionTurnErrorCode(c) == proto.TurnErrorModelFallbackUnavailable {
			return &proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitUser,
				Line: i18n.T(l, "assistant-readiness.model_fallback_unavailable_title"),
				Questions: []proto.Question{{Question: i18n.T(l, "assistant-readiness.model_fallback_unavailable_detail"), Header: workT(l, "header_model"),
					Options: []proto.QuestionOption{{Label: answerLabel(l, answerSkip)}}}}}, "rule", false
		}
		if c.TurnErrorKind == proto.TurnErrorUsageLimit {
			return limitWork(c, time.Now(), loc, l), "rule", false
		}
		if turnErrorTransient(c) {
			return &proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitTransient,
				Line: stoppedTransientLine(l, c, e), Wait: clip(oneLine(e), 200)}, "rule", false
		}
		return workerror.ManualErrorWork(l, c), "rule", false
	}
	if n := runningInBackground(c); n > 0 {
		return &proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitExternal, Line: workT(l, "background_running", i18n.Args{"n": n})},
			"rule", false
	}
	if c.Loop != nil {
		line := workT(l, "loop_running")
		if !c.Loop.NextAt.IsZero() {
			line = workT(l, "loop_running_next", i18n.Args{"time": c.Loop.NextAt.In(loc).Format("15:04")})
		}
		return &proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitExternal, Line: line}, "rule", false
	}
	return nil, "", false
}

// limitWork shows the subscription reset when one is known, including whether the CLI will resume on its own.
// An unknown reset on a stopped CLI requires the owner's decision.
func limitWork(c proto.Session, now time.Time, loc *time.Location, l i18n.Lang) *proto.WorkState {
	reset, ok := usagelimit.Reset(c)
	if !ok && c.TurnErrorResumes {
		// Its CLI goes on by itself after the reset, whenever that is: nothing to ask, and nothing may be typed into it.
		return &proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitExternal, Line: workT(l, "limit_resumes_later")}
	}
	if !ok {
		return workerror.LimitUnknownWork(l, c)
	}
	// The session's TurnError supplies the error detail. ResetsAt supplies the display deadline.
	return &proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitExternal, ResetsAt: &reset,
		Line: limitLine(l, reset, c.TurnErrorResumes, now, loc)}
}

// limitLine is a usage-limit wait's line in l: when it goes on by itself (resumes), else when the limit resets.
func limitLine(l i18n.Lang, reset time.Time, resumes bool, now time.Time, loc *time.Location) string {
	if resumes {
		return workT(l, "limit_resumes", i18n.Args{"time": limitClock(reset, now, loc)})
	}
	return workT(l, "limit_resets", i18n.Args{"time": limitClock(reset, now, loc)})
}

// limitClock is when a usage limit resets, as a line says it in loc: the time of day when that is today, with the
// month and day when it is another day (tomorrow morning, a weekly limit). The same in every language.
func limitClock(reset, now time.Time, loc *time.Location) string {
	r, n := reset.In(loc), now.In(loc)
	if r.YearDay() == n.YearDay() && r.Year() == n.Year() {
		return r.Format("15:04")
	}
	return r.Format("01-02 15:04")
}

func runningInBackground(c proto.Session) int {
	n := len(c.Background)
	for _, a := range c.Subagents {
		if a.Running {
			n++
		}
	}
	return n
}

// turnErrorTransient: c's turn error is worth a "Continue". The agent's record says so when it gives a kind (Codex's error
// kinds, #2185); otherwise the text does. A usage limit never is: a "Continue" before its reset is refused at once.
func turnErrorTransient(c proto.Session) bool {
	if proto.UnrecoverableTurnErrorCode(c.TurnError) != "" || c.TurnErrorKind == proto.TurnErrorUnrecoverable {
		return false
	}
	if code := sessionTurnErrorCode(c); code == proto.TurnErrorModelFallbackUnavailable || code == proto.TurnErrorImagesTooLarge {
		return false
	}
	switch c.TurnErrorKind {
	case proto.TurnErrorTransient:
		// Structured classification cannot override explicit permanent evidence.
		return !modelretry.Permanent(c.TurnError)
	case proto.TurnErrorUser, proto.TurnErrorUsageLimit, proto.TurnErrorNoOutput, proto.TurnErrorStopped:
		return false
	}
	return workerror.LegacyTransientTurnError(c) || transientError(c.TurnError)
}

func transientError(text string) bool { return workerror.TransientError(text) }
