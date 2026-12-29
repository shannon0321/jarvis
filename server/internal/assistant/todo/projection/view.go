package projection

import (
	"cmp"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The decision table: the first row that holds places the to-do, except
// row 13, which only sets the Inactive mark on a to-do row 14 places. Closed work comes first (rows 6 and 7), so an
// open to-do never reads as done (6.2 invariant 1). Each function below is one row family and says which rows; the
// fields each sets, and every line key, are listed in AGENTS/fixtures/todo-view.md. next_change_at is worked out
// apart from the rows (nextChange): the first moment the whole view reads differently.

// placement is a view and what ranks it within its section, worked out from the facts together with the view (the
// ranking never reads them back off it): the soonest deadline of the decisions on the row, when it wakes (a park's
// end, a usage limit's reset and its grace, the hub's next wake of a run that waits) and when it comes back from
// Someday; a zero time is none.
type placement struct {
	assistantwire.TodoSummary
	deadline, wake, back time.Time
}

// reading is one to-do's facts as the rows read them at now, worked out once.
type reading struct {
	f    *Facts
	now  time.Time
	last time.Time // the last activity
	runs []run
}

func read(f *Facts, now time.Time) *reading {
	return &reading{f: f, now: now, last: lastActivity(f, now), runs: activeRuns(f, now)}
}

// View is the view of to-do f at now: the first row of the decision table that holds, with the steps it carries
// rolled up (proposal 3.4 "Steps roll up") and the next moment time alone changes it. Its rank is 0: Views ranks the
// rows of a list.
func View(f Facts, now time.Time) assistantwire.TodoSummary {
	return place(&f, now).TodoSummary
}

// place is f's placement at now, next_change_at included.
func place(f *Facts, now time.Time) placement {
	p := read(f, now).place()
	p.NextChangeAt = nextChange(f, now, p.TodoSummary)
	return p
}

// place is the placement the rows and the steps give, with who holds the move (actor.go), without next_change_at.
func (r *reading) place() placement {
	own := r.own()
	own.WaitingOn, own.Unblocks = r.f.WaitingOn, r.f.Unblocks
	own.NextActor = r.actor(own)
	out := r.withSteps(own)
	out.SupervisingConversation = r.f.SupervisingConversation
	return out
}

// own places the to-do by its own facts, rows 1 to 14.
func (r *reading) own() placement {
	switch r.stage() {
	case StageClosed: // rows 6, 7
		return r.closedWork()
	case StageStartFailed: // row 1
		return r.failedStart()
	}
	for _, row := range []func() (placement, bool){
		r.runAsks,      // row 2
		r.ownerDecides, // row 3
		r.canWait,      // row 4
		r.working,      // row 5
		r.handedIn,     // row 5a
		r.parked,       // row 8
		r.watched,      // row 8a
		r.queued,
		r.ownWait,        // row 8b
		r.settling,       // row 8c
		r.finishedRecent, // row 9
		r.openPR,         // row 10
		r.finishedSeen,   // row 11
		r.personalReminder,
		r.someday,    // row 12
		r.holding,    // row 12a
		r.checkAhead, // row 12b
	} {
		if p, ok := row(); ok {
			return p
		}
	}
	return r.rest() // rows 13, 14
}

// at is a placement in phase, section and reason, seen when the owner looked at it since its last activity (the
// closed rows compare with the close instead).
func (r *reading) at(phase, section, reason string) placement {
	return placement{TodoSummary: assistantwire.TodoSummary{Phase: phase, Section: section, Reason: reason,
		Seen: r.seenSince(r.last), CanWait: section == assistantwire.TodoListSectionCanWait}}
}

// seenSince: the owner looked at it at or after at.
func (r *reading) seenSince(at time.Time) bool {
	return r.f.SeenAt != nil && !r.f.SeenAt.Before(at)
}

// line is a line 2 with the arguments that have a value (name, value pairs); an empty args map is left out.
func line(key string, args ...string) *assistantwire.TodoLine {
	l := &assistantwire.TodoLine{Key: key}
	for i := 0; i+1 < len(args); i += 2 {
		if args[i+1] == "" {
			continue
		}
		if l.Args == nil {
			l.Args = map[string]string{}
		}
		l.Args[args[i]] = args[i+1]
	}
	return l
}

// stamp is an absolute time for a line argument or a view field: UTC, as Go writes it.
func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// listed is a time as the list writes it, for an ask's id and round: sent back as it is.
func listed(t time.Time) string { return t.Format(time.RFC3339Nano) }

// DecisionAskID is the id of a to-do's own decision asked at askedAt: its ask's in the view, and the one its push
// names (assistantwire.NotifyTodo.Ask), so an answer from the notification reaches the same ask.
func DecisionAskID(askedAt time.Time) string { return "todo:decision@" + listed(askedAt) }

func utc(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.UTC()
}

// clip is s on one line of at most n runes ("…" marks a cut), as a wait carries what others wrote.
func clip(s string, n int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}

// firstLine is the first non-empty line of s, trimmed.
func firstLine(s string) string {
	for l := range strings.Lines(s) {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}

// ---- rows 6 and 7: closed work ----

// closedWork: closed and unseen within 24 hours is Just finished (row 6); then, or once seen, Done with how it ended
// (row 7). A failed start superseded by finished related work reads as closed (proposal 6.3, "Rule 1a").
func (r *reading) closedWork() placement {
	at := *cmp.Or(r.f.DoneAt, r.f.StartFailedAt, &r.f.UpdatedAt)
	reason, l := r.outcome()
	p := r.at(assistantwire.TodoPhaseDone, assistantwire.TodoListSectionDone, reason)
	if p.Seen = r.seenSince(at); !p.Seen && r.now.Before(at.Add(justFinishedFor)) {
		p.Section, p.Reason = assistantwire.TodoListSectionJustFinished, assistantwire.TodoReasonClosedUnseen
	}
	p.Line, p.Since = l, utc(at)
	return p
}

// deliveryGate is what work held short of live waits on: the delivery's own line and the pull request it names;
// nil when neither says anything.
func deliveryGate(f *Facts) *assistantwire.TodoGate {
	var g assistantwire.TodoGate
	if f.Delivery != nil {
		g.Summary = f.Delivery.Gate
	}
	g.Link = f.PRURL
	if g == (assistantwire.TodoGate{}) {
		return nil
	}
	return &g
}

// parkGate is what a park waits on, as whoever parked it said it: its words (the reason when it gave no summary),
// when it is looked at next, how many parks in a row it is from the second, and whether a watch probes it.
func parkGate(pk *Parked) *assistantwire.TodoGate {
	g := &assistantwire.TodoGate{Label: pk.Label, Summary: cmp.Or(pk.Summary, pk.Reason), Actor: pk.Actor, Link: pk.Link,
		Until: utc(pk.Until), Watched: pk.Watch != ""}
	if pk.Count >= 2 {
		g.Count = pk.Count
	}
	return g
}

// outcome is how a closed to-do ended (row 7's reasons) and its line. A cancellation is read off the ledger, as the
// web reads it: the list sends a cancelled to-do's done_by as review, and its ledger says cancelled. done_by review
// with any other ledger state is an accepting review; an owner's close of a once cancelled task is the owner's.
func (r *reading) outcome() (string, *assistantwire.TodoLine) {
	f := r.f

	switch {
	case f.StartError != "", f.DoneBy == doneBySuperseded: // a superseded failed start is closed with its error
		return assistantwire.TodoReasonSuperseded, line(assistantwire.TodoLineKeySuperseded)
	case cancelled(f):
		return assistantwire.TodoReasonCanceled, line(assistantwire.TodoLineKeyCanceled, "reason", cancelNote(f))
	case f.DoneBy == doneByReported:
		return assistantwire.TodoReasonReported, line(assistantwire.TodoLineKeyReported)
	}
	return assistantwire.TodoReasonCompleted, line(assistantwire.TodoLineKeyCompleted, "by", f.DoneBy)
}

// cancelNote is why the to-do was cancelled: the first line of the cancelling review's note, else its
// cancelled_reason. Never its done_reason, which leads with the hub's own word for a cancellation.
func cancelNote(f *Facts) string {
	if v := f.Supervision; v != nil {
		for i := len(v.Reviews) - 1; i >= 0; i-- {
			if v.Reviews[i].Verdict == reviewCancelled {
				if n := firstLine(v.Reviews[i].Note); n != "" {
					return n
				}
				break
			}
		}
	}
	return f.CancelledReason
}

// ---- row 1: a failed start ----

// startFailedAt is when the to-do's start failed.
func (f *Facts) startFailedAt() time.Time { return *cmp.Or(f.StartFailedAt, &f.UpdatedAt) }

// failedStart: a run failed to start; the to-do is open and needs the owner until it is started again or closed. Its
// retry is the ask, safe to answer anywhere, on a to-do a conversation opened: the hub starts no other again, so one with
// no origin only says why it did not start.
func (r *reading) failedStart() placement {
	f := r.f
	failed := f.startFailedAt()
	p := r.at(assistantwire.TodoPhaseNeedsYou, assistantwire.TodoListSectionNeedsYou, assistantwire.TodoReasonFailedStart)
	p.Line, p.Since = line(assistantwire.TodoLineKeyFailedStart, "error", f.StartError), utc(failed)
	if f.Origin != "" {
		p.Asks = []assistantwire.OwnerAsk{withRisk(assistantwire.OwnerAsk{ID: "todo:retry@" + listed(failed),
			Kind: assistantwire.OwnerAskKindRetry, Home: assistantwire.OwnerAskHomeTodo}, assistantwire.OwnerAskRiskSafe)}
	}
	return p
}

// ---- row 2: a run asks, or was cut off ----

// runAsks: a run waits on the owner (agent_asks; every run that asks is an ask, the oldest first) or was cut off by a
// model error the owner holds (interrupted, actor.go cut). stopped_unfinished needs a run's end reason, which the
// session list does not carry yet.
func (r *reading) runAsks() (placement, bool) {
	var asking []run
	for i := range r.f.OwnerCards {
		c := &r.f.OwnerCards[i]
		session := &proto.Session{Asks: c.Summary, UpdatedAt: c.CreatedAt}
		if len(c.Questions) > 0 {
			session.Asks = c.Questions[0].Question
		}
		asking = append(asking, run{link: Agent{MachineID: c.MachineID, SessionID: c.SessionID, Title: c.SessionTitle}, card: c, s: session})
	}
	for _, rn := range r.runs {
		if rn.kind == runAsks {
			asking = append(asking, rn)
		}
	}
	if len(asking) > 0 {
		slices.SortStableFunc(asking, func(a, b run) int { return a.since().Compare(b.since()) })
		p := r.at(assistantwire.TodoPhaseNeedsYou, assistantwire.TodoListSectionNeedsYou, assistantwire.TodoReasonAgentAsks)
		for _, rn := range asking {
			p.Asks = append(p.Asks, runAsk(rn))
		}
		p.Line = line(assistantwire.TodoLineKeyAgentAsks, "run", asking[0].title(), "text", p.Asks[0].Text)
		p.Since = utc(asking[0].since())
		r.withOwnAsk(&p)
		return p, true
	}
	if rn, by, ok := r.cut(); ok && by == assistantwire.TodoNextActorOwner {
		p := r.at(assistantwire.TodoPhaseNeedsYou, assistantwire.TodoListSectionNeedsYou, assistantwire.TodoReasonInterrupted)
		p.Line, p.Since = line(assistantwire.TodoLineKeyInterrupted, "run", rn.title()), utc(rn.since())
		r.withOwnAsk(&p)
		return p, true
	}
	return placement{}, false
}

// runAsk is run rn's ask, at home in its session, its id following the moment the session came to wait: what its
// pending card asks (cardKind), with the card's id to answer it by, safe to answer in place only when a notification
// may answer it too (proto.Interaction.OneTapQuestion: one question with options, no fields, not a Just me turn's or a
// health conversation's, and its asker did not say going ahead cannot be undone); a question, open, while the hub
// holds no card for it (the session list says that it waits, not on what).
func runAsk(rn run) assistantwire.OwnerAsk {
	text := rn.s.Asks
	if text == "" {
		text = rn.s.AttentionReason
	}
	a := assistantwire.OwnerAsk{
		ID:   "run:" + rn.link.MachineID + "/" + rn.link.SessionID + "@" + listed(rn.since()),
		Kind: assistantwire.OwnerAskKindQuestion, Home: assistantwire.OwnerAskHomeRun, Text: text,
		Run: &assistantwire.TodoRunRef{MachineID: rn.link.MachineID, SessionID: rn.link.SessionID, Title: rn.title()},
	}
	risk := assistantwire.OwnerAskRiskOpen
	if c := rn.card; c != nil {
		a.Kind, a.Interaction = cardKind(c), c.ID
		if _, ok := c.OneTapQuestion(); ok {
			risk = assistantwire.OwnerAskRiskSafe
		}
	}
	return withRisk(a, risk)
}

// cardKind is the kind of ask a run's pending card is: secret when it asks for a password (on the screen, or among
// the fields to fill in), form for other fields to fill in or an MCP server's form, tool for an approval, plan for a
// plan, else question (a question card, or a dialog on the screen).
func cardKind(c *proto.Interaction) string {
	switch {
	case c.Secret || slices.ContainsFunc(c.Fields, func(f proto.Field) bool { return f.Secret }):
		return assistantwire.OwnerAskKindSecret
	case len(c.Fields) > 0 || c.Kind == proto.IxElicitation:
		return assistantwire.OwnerAskKindForm
	case c.Kind == proto.IxPermission:
		return assistantwire.OwnerAskKindTool
	case c.Kind == proto.IxPlan:
		return assistantwire.OwnerAskKindPlan
	}
	return assistantwire.OwnerAskKindQuestion
}

// withRisk is ask a with its risk and the lock-screen action that follows from it (Lockscreen); a risk that is neither
// safe nor open (none said) is open.
func withRisk(a assistantwire.OwnerAsk, risk string) assistantwire.OwnerAsk {
	a.Risk = assistantwire.OwnerAskRiskOpen
	if risk == assistantwire.OwnerAskRiskSafe {
		a.Risk = assistantwire.OwnerAskRiskSafe
	}
	a.Lockscreen = Lockscreen(risk)
	return a
}

// Lockscreen is what a push about an ask of the given risk may offer on the lock screen: its answers (answer) only when
// it is safe, else nothing (open_only), a risk none said included. The view's asks and the decision push both take it
// from here.
func Lockscreen(risk string) string {
	if risk == assistantwire.OwnerAskRiskSafe {
		return assistantwire.OwnerAskLockscreenAnswer
	}
	return assistantwire.OwnerAskLockscreenOpenOnly
}

// withOwnAsk adds the to-do's own decision to p's asks when one also waits on the owner.
func (r *reading) withOwnAsk(p *placement) {
	if a, src := r.ownAsk(); src != nil {
		p.addAsk(a, src)
	}
}

// addAsk adds a, read from the to-do's own ask src, to p's asks, and its deadline to p's.
func (p *placement) addAsk(a assistantwire.OwnerAsk, src *Ask) {
	p.Asks = append(p.Asks, a)
	if src.Deadline != nil {
		p.deadline = earliest(p.deadline, *src.Deadline)
	}
}

// decisionAsk is the to-do's open ask when it is a decision or a cannot conclusion.
func (r *reading) decisionAsk() *Ask {
	a := openAsk(r.f)
	if a == nil || (a.Outcome != outcomeDecide && a.Outcome != outcomeCannot) {
		return nil
	}
	return a
}

// ownAsk is the to-do's own decision as an ask at home on the to-do, its id and round the moment it was asked, its
// risk as listed, and the ask it was read from (nil when no decision waits).
func (r *reading) ownAsk() (assistantwire.OwnerAsk, *Ask) {
	a := r.decisionAsk()
	if a == nil {
		return assistantwire.OwnerAsk{}, nil
	}
	round := listed(a.AskedAt)
	out := assistantwire.OwnerAsk{ID: DecisionAskID(a.AskedAt), Kind: assistantwire.OwnerAskKindDecision,
		Home: assistantwire.OwnerAskHomeTodo, Round: round, Text: a.Question, Recommend: a.Recommend,
		Options: a.Options}
	if a.Default == defaultTaken && a.Deadline != nil {
		out.DefaultAt = utc(*a.Deadline)
	}
	return withRisk(out, a.Risk), a
}

// ---- row 3: the owner decides ----

// ownerDecides places a decision request, a cannot conclusion or a delivery only the owner can release in Needs you.
func (r *reading) ownerDecides() (placement, bool) {
	a := r.decisionAsk()
	p := r.at(assistantwire.TodoPhaseNeedsYou, assistantwire.TodoListSectionNeedsYou, assistantwire.TodoReasonOwnerDecides)
	if a == nil {
		if d := r.f.Delivery; d != nil && d.Owner {
			p.Line, p.Since = line(assistantwire.TodoLineKeyDecision, "text", d.Gate), utc(d.At)
			return p, true
		}
		return placement{}, false
	}
	if a.Outcome == outcomeCannot {
		p.Line = line(assistantwire.TodoLineKeyCannot)
	} else {
		p.Line = line(assistantwire.TodoLineKeyDecision, "text", a.Question, "recommend", a.Recommend)
	}
	p.Since = utc(a.AskedAt)
	r.withOwnAsk(&p)
	return p, true
}

// ---- row 4: it can wait ----

// canWait places a run that ended on a plain-text question under Needs you's fold.
func (r *reading) canWait() (placement, bool) {
	if rn, ok := firstRun(r.runs, runAwaitsReply); ok {
		p := r.at(assistantwire.TodoPhaseNeedsYou, assistantwire.TodoListSectionCanWait, assistantwire.TodoReasonAwaitsReply)
		p.Line, p.Since = line(assistantwire.TodoLineKeyAwaitsReply, "run", rn.title(), "text", rn.s.Asks), utc(rn.since())
		return p, true
	}
	return placement{}, false
}

// ---- row 5: someone works on it ----

// working: Persona or an Agent works on it now, its supervisor holds a run cut off by a model error (interrupted,
// actor.go cut) or a question the owner was not asked (heldAbove), else a run starts, else work of one goes on after its
// turn; within each kind the first such run in the list's order (the newest link first) decides. queued needs the start's admission queue, which the plan keeps and the list does not carry yet.
func (r *reading) working() (placement, bool) {
	if v := r.f.Supervision; r.withMain() {
		p := r.at(assistantwire.TodoPhaseWorking, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonPersonaWorking)
		var text string
		p.Since = utc(cmp.Or(r.f.MainPending, r.f.Handed.At))
		if v != nil && v.Escalation != nil {
			text, p.Since = v.Escalation.Text, utc(v.Escalation.At)
		}
		p.Line = line(assistantwire.TodoLineKeyPersonaWorking, "text", text)
		return p, true
	}
	if rn, _, ok := r.cut(); ok { // not the owner's: runAsks placed that
		p := r.at(assistantwire.TodoPhaseWorking, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonInterrupted)
		p.Line, p.Since = line(assistantwire.TodoLineKeyInterrupted, "run", rn.title()), utc(rn.since())
		return p, true
	}
	if rn, ok := firstRun(r.runs, runHeld); ok {
		p := r.at(assistantwire.TodoPhaseWorking, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonPersonaWorking)
		p.Line, p.Since = line(assistantwire.TodoLineKeyPersonaWorking, "text", rn.s.Asks), utc(rn.since())
		return p, true
	}
	for _, rn := range r.runs {
		if rn.kind == runRunning || rn.kind == runPersona {
			return r.atWork(rn), true
		}
	}
	for _, k := range []struct {
		kind   runKind
		reason string
		key    string
	}{
		{runStarting, assistantwire.TodoReasonStarting, assistantwire.TodoLineKeyStarting},
		{runBackground, assistantwire.TodoReasonBackground, assistantwire.TodoLineKeyBackground},
	} {
		if rn, ok := firstRun(r.runs, k.kind); ok {
			p := r.at(assistantwire.TodoPhaseWorking, assistantwire.TodoListSectionWorking, k.reason)
			p.Line, p.Since = line(k.key, "run", rn.title()), utc(rn.since())
			return p, true
		}
	}
	return placement{}, false
}

// atWork places the to-do with run rn, which works on it.
func (r *reading) atWork(rn run) placement {
	text := rn.s.Activity
	if text == "" {
		text = firstLine(rn.s.LastText)
	}
	p := r.at(assistantwire.TodoPhaseWorking, assistantwire.TodoListSectionWorking, assistantwire.TodoReasonAgentRunning)
	p.Line = line(assistantwire.TodoLineKeyWorking, "run", rn.title(), "text", text)
	if rn.kind == runPersona {
		p.Reason, p.Line = assistantwire.TodoReasonPersonaWorking, line(assistantwire.TodoLineKeyPersonaWorking, "text", text)
	}
	p.Since = utc(rn.since())
	return p
}

// withMain: a question about the to-do is with Main: a card passed up to it, its supervisor Agent's escalation, or a
// failed start the owner gave it.
func (r *reading) withMain() bool {
	v := r.f.Supervision
	return !r.f.MainPending.IsZero() || v != nil && v.Escalation != nil || r.f.StartError != "" && r.handed(r.f.startFailedAt())
}

// handed: what the to-do asked the owner at at, they gave to Main, which has yet to answer.
func (r *reading) handed(at time.Time) bool {
	h := r.f.Handed
	return h.At.After(at) && (h.Until.IsZero() || r.now.Before(h.Until))
}

// ---- row 8: parked ----

// parked: its supervisor parked it until something named happens; it waits whatever its run last said. A park on
// someone else says so in its reason. The park's end passing changes nothing by itself (the hub's wake does); it is
// when the row wakes, for its rank.
func (r *reading) parked() (placement, bool) {
	sv := r.f.Supervision
	if sv == nil || sv.State != reviewParked || sv.Parked == nil {
		return placement{}, false
	}
	reason := assistantwire.TodoReasonParked
	if sv.Parked.WaitingOn == parkSomeoneElse {
		reason = assistantwire.TodoReasonSomeoneElse
	}
	p := r.at(assistantwire.TodoPhaseWaiting, assistantwire.TodoListSectionWaiting, reason)
	p.Line = line(assistantwire.TodoLineKeyParked, "reason", sv.Parked.Reason, assistantwire.TodoLineArgUntil, stamp(sv.Parked.Until))
	p.Gate = parkGate(sv.Parked)
	if rv := latestReview(sv); rv != nil && rv.Verdict == reviewParked {
		p.Since = utc(rv.At)
	}
	p.wake = sv.Parked.Until
	if sv.Parked.WaitingOn == parkDate { // nobody outside is named: the time alone, and whose look it is
		p.Wait = r.look(sv.Parked.Until)
	} else {
		p.Wait = &assistantwire.TodoWait{Kind: assistantwire.TodoWaitKindOutside, Who: clip(sv.Parked.Actor, 40),
			What: clip(cmp.Or(sv.Parked.Label, sv.Parked.Summary, sv.Parked.Reason), 80), Until: utc(sv.Parked.Until)}
	}
	p.Wait.Since = p.Since
	return p, true
}

// ---- row 8a: a watch or a lease ----

// watched: an Agent of it registered a watch or stands in line for a lease and ended its turn: the manager wakes it. It is
// probed every minute or so, so no time is said for it.
func (r *reading) watched() (placement, bool) {
	if !r.f.Watched {
		return placement{}, false
	}
	p := r.at(assistantwire.TodoPhaseWaiting, assistantwire.TodoListSectionWaiting, assistantwire.TodoReasonSomeoneElse)
	p.Gate = &assistantwire.TodoGate{Watched: true}
	p.Wait = &assistantwire.TodoWait{Kind: assistantwire.TodoWaitKindOutside, What: clip(r.f.WatchedWhat, 80)}
	return p, true
}

func (r *reading) queued() (placement, bool) {
	if !r.f.Queued && len(r.f.WaitingOn) == 0 {
		return placement{}, false
	}
	p := r.at(assistantwire.TodoPhaseWaiting, assistantwire.TodoListSectionWaiting, assistantwire.TodoReasonQueued)
	p.Since = utc(r.f.CreatedAt)
	p.Wait = &assistantwire.TodoWait{Kind: assistantwire.TodoWaitKindTask, Since: p.Since}
	if on := r.f.WaitingOn; len(on) > 0 {
		p.Wait.What, p.Wait.More = clip(on[0].Title, 80), len(on)-1
	}
	return p, true
}

// ---- row 8b: its Agent waits ----

// ownWait: nobody is at it, and a run of it says what brings it back: a usage limit that resets, else its row's wait
// (sessionwait), the first such run in the list's order.
func (r *reading) ownWait() (placement, bool) {
	if rn, ok := firstRun(r.runs, runLimited); ok {
		p := r.at(assistantwire.TodoPhaseWaiting, assistantwire.TodoListSectionWaiting, assistantwire.TodoReasonUsageLimit)
		p.Line, p.Since = line(assistantwire.TodoLineKeyUsageLimit, "run", rn.title()), utc(rn.since())
		p.Wait = &assistantwire.TodoWait{Kind: assistantwire.TodoWaitKindModel, Since: p.Since}
		if reset := usageLimitReset(*rn.s); reset != nil {
			p.Line = line(assistantwire.TodoLineKeyUsageLimit, "run", rn.title(), assistantwire.TodoLineArgResetsAt, stamp(*reset))
			p.wake, p.Wait.Until = reset.Add(usageLimitGrace), utc(*reset)
		}
		return p, true
	}
	rn, ok := firstRun(r.runs, runWaits)
	if !ok {
		return placement{}, false
	}
	w := *waits(*rn.s, r.now)
	reason, l := assistantwire.TodoReasonSomeoneElse, line(assistantwire.TodoLineKeyRunWaits, "run", rn.title(), "on", proto.WaitExternal)
	switch w.Kind {
	case assistantwire.TodoWaitKindAgent:
		l = line(assistantwire.TodoLineKeyRunWaits, "run", rn.title(), "on", proto.WaitAgent)
	case assistantwire.TodoWaitKindModel: // the hub sends "Continue"
		reason, l = assistantwire.TodoReasonBackground, line(assistantwire.TodoLineKeyBackground, "run", rn.title())
	case assistantwire.TodoWaitKindCommand:
		reason, l = assistantwire.TodoReasonCommand, nil
	case assistantwire.TodoWaitKindTimer:
		reason, l = assistantwire.TodoReasonTimer, nil
	}
	p := r.at(assistantwire.TodoPhaseWaiting, assistantwire.TodoListSectionWaiting, reason)
	p.Line, p.Since, p.Wait, p.wake = l, utc(rn.since()), &w, w.Until
	return p, true
}

// ---- row 8c: it stopped a moment ago ----

// settling: a run's turn ended less than SettleFor ago and nothing says what comes next: it still counts as work. An
// Agent that wakes itself ends a turn many times within one piece of work, and each end would file the to-do anew.
func (r *reading) settling() (placement, bool) {
	for _, rn := range r.runs {
		if rn.kind != runUnread && rn.kind != runIdle {
			continue
		}
		// a computer whose clock is ahead says nothing of when it was
		if at := rn.endedAt(); !at.After(r.now) && r.now.Before(at.Add(SettleFor)) {
			return r.atWork(rn), true
		}
	}
	return placement{}, false
}

// ---- rows 9 and 11: finished work ----

// finish is what says the to-do's work finished, when it did and its line: deployed, a run's turn nobody has seen, a
// review not done yet, or its ask saying done or please verify. An open concern is never deployed: only its report
// closes it.
func (r *reading) finish() (time.Time, *assistantwire.TodoLine, bool) {
	f := r.f
	pending := reviewState(f) == reviewPending
	if pending || r.nextLook().IsZero() { // else whoever supervises it looks at it again without anybody's doing
		if r.settled() {
			at := f.Delivery.At
			if at.IsZero() {
				at = r.last
			}
			return at, line(assistantwire.TodoLineKeyDeployed), true
		}
		if rn, ok := firstRun(r.runs, runUnread); ok {
			return rn.since(), line(assistantwire.TodoLineKeyFinished, "run", rn.title()), true
		}
	}
	if pending {
		at := f.Supervision.UpdatedAt
		if f.Supervision.PendingSince != nil {
			at = *f.Supervision.PendingSince
		}
		return at, line(assistantwire.TodoLineKeyFinished), true
	}
	if a := openAsk(f); a != nil && (a.Outcome == "" || a.Outcome == outcomeDone) {
		return a.AskedAt, line(assistantwire.TodoLineKeyFinished), true
	}
	return time.Time{}, nil, false
}

// settled: deployed, finished whatever its PR facts say; never an open concern.
func (r *reading) settled() bool {
	f := r.f
	return f.Kind != kindConcern && f.Delivery != nil && f.Delivery.State == deliveryLive
}

// ---- row 5a: handed in ----

// handedIn: its work is in and waits for its review, whatever else still stands around it (a timer of its Agent's, an open
// pull request).
func (r *reading) handedIn() (placement, bool) {
	if reviewState(r.f) != reviewPending {
		return placement{}, false
	}
	if p, ok := r.finishedRecent(); ok {
		return p, true
	}
	return r.finishedSeen()
}

// finishedRecent: finished, and nobody has seen it since it last moved (finished_unseen), or seen less than 24 hours
// ago (finished_recent): ready, in Just finished (row 9).
func (r *reading) finishedRecent() (placement, bool) {
	at, l, ok := r.finish()
	if !ok {
		return placement{}, false
	}
	p := r.at(assistantwire.TodoPhaseReady, assistantwire.TodoListSectionJustFinished, assistantwire.TodoReasonFinishedUnseen)
	p.Line, p.Since = l, utc(at)
	if !p.Seen {
		return p, true
	}
	if r.now.Before(r.f.SeenAt.Add(justFinishedFor)) {
		p.Reason = assistantwire.TodoReasonFinishedRecent
		return p, true
	}
	return placement{}, false
}

// finishedSeen: finished, seen more than 24 hours ago and still open: a To do to tick (row 11).
func (r *reading) finishedSeen() (placement, bool) {
	at, _, ok := r.finish()
	if !ok {
		return placement{}, false
	}
	p := r.at(assistantwire.TodoPhaseTodo, assistantwire.TodoListSectionTodo, assistantwire.TodoReasonFinishedSeen)
	p.Line, p.Since = line(assistantwire.TodoLineKeyFinishedSeen, assistantwire.TodoLineArgAt, stamp(at)), utc(at)
	return p, true
}

// ---- row 10: an open pull request ----

// openPR: fresh facts say one of its PRs is open and waits for a merge (never accepted or deployed work).
// computer_offline needs Start When It's Back, scheduled_report a report's schedule: neither is kept yet.
func (r *reading) openPR() (placement, bool) {
	prs := openPRs(r.f, r.now)
	if len(prs) == 0 || r.settled() {
		return placement{}, false
	}
	p := r.at(assistantwire.TodoPhaseWaiting, assistantwire.TodoListSectionWaiting, assistantwire.TodoReasonPrOpen)
	p.Line, p.Gate = line(assistantwire.TodoLineKeyPrOpen), &assistantwire.TodoGate{Link: prs[0].URL}
	p.Wait = &assistantwire.TodoWait{Kind: assistantwire.TodoWaitKindOutside, What: prName(prs[0].URL), More: len(prs) - 1}
	return p, true
}

// prName is what people call the pull request at url: "PR #12".
func prName(url string) string {
	n := normalizePRURL(url)
	if n = n[strings.LastIndexByte(n, '/')+1:]; n == "" || strings.Trim(n, "0123456789") != "" {
		return "PR"
	}
	return "PR #" + n
}

// A scheduled personal reminder can come due while its to-do is filed in Someday.
func (r *reading) personalReminder() (placement, bool) {
	f := r.f
	if f.RemindAt == nil || f.RemindAt.After(r.now) || !personal(f) ||
		f.PlanID != "" || f.HasResponsible || f.Ask != nil || f.Brief != nil || len(f.Steps) != 0 {
		return placement{}, false
	}
	p := r.at(assistantwire.TodoPhaseNeedsYou, assistantwire.TodoListSectionNeedsYou, assistantwire.TodoReasonRest)
	p.Since = utc(*f.RemindAt)
	return p, true
}

// ---- row 12: Someday ----

// someday: the owner put it off, until a day or with no date; back in its place once the day comes.
func (r *reading) someday() (placement, bool) {
	until := r.f.SomedayUntil
	if until == nil || !r.now.Before(*until) {
		return placement{}, false
	}
	p := r.at(assistantwire.TodoPhaseSomeday, assistantwire.TodoListSectionSomeday, assistantwire.TodoReasonDeferred)
	p.Line = line(assistantwire.TodoLineKeySomeday)
	if until.Before(somedayNoDate) {
		p.Line, p.back = line(assistantwire.TodoLineKeySomeday, assistantwire.TodoLineArgUntil, stamp(*until)), *until
	}
	return p, true
}

// ---- row 12a: a request held by a step's delivery ----

// holding: every step of the open to-do is closed and one went out short of live (closeout holding): the request
// waits on that delivery while its conversation was asked to close or park it, so it is Waiting, its line naming the
// step and its gate that step's. Nothing else of its own places it (rows 1 to 12 come first).
func (r *reading) holding() (placement, bool) {
	f := r.f
	if f.Closeout != closeoutHolding {
		return placement{}, false
	}
	s := heldStep(f)
	if s == nil {
		return placement{}, false
	}
	p := r.at(assistantwire.TodoPhaseWaiting, assistantwire.TodoListSectionWaiting, assistantwire.TodoReasonDelivering)
	p.Line, p.Since, p.Gate = line(assistantwire.TodoLineKeyDelivering, "step", s.Title), utc(*s.DoneAt), deliveryGate(s)
	p.Wait = &assistantwire.TodoWait{Kind: assistantwire.TodoWaitKindOutside, What: clip(s.Title, 80), Since: p.Since}
	if s.Delivery.Gate != "" {
		p.Wait.What = clip(s.Delivery.Gate, 80)
	} else if s.PRURL != "" {
		p.Wait.What = prName(s.PRURL)
	}
	return p, true
}

func heldStep(f *Facts) *Facts {
	for i := range f.Steps {
		s := &f.Steps[i]
		if s.DoneAt != nil && !cancelled(s) && heldDelivery(s) {
			return s
		}
		if s.Closeout == closeoutHolding {
			if leaf := heldStep(s); leaf != nil {
				return leaf
			}
		}
	}
	return nil
}

// ---- row 12b: somebody looks again ----

// checkAhead: nobody is at it and nothing else is said of it, but whoever supervises it looks at it again at a set time.
func (r *reading) checkAhead() (placement, bool) {
	at := r.nextLook()
	if at.IsZero() {
		return placement{}, false
	}
	p := r.at(assistantwire.TodoPhaseWaiting, assistantwire.TodoListSectionWaiting, assistantwire.TodoReasonCheckAhead)
	p.Wait, p.wake = r.look(at), at
	return p, true
}

// nextLook is when whoever supervises the to-do looks at it again by itself; zero when no look is set or it is long past,
// and when nobody is left to look.
func (r *reading) nextLook() time.Time {
	v := r.f.Supervision
	if v == nil || v.Supervisor == "" || v.NextCheckAt == nil || r.f.SupervisorGone || !r.now.Before(v.NextCheckAt.Add(lookGrace)) {
		return time.Time{}
	}
	return *v.NextCheckAt
}

// look is the wait for the supervisor's look at at.
func (r *reading) look(at time.Time) *assistantwire.TodoWait {
	who := assistantwire.TodoNextActorMain
	if v := r.f.Supervision; v != nil && supervisorAgent(v.Supervisor) {
		who = assistantwire.TodoNextActorSupervisor
	}
	return &assistantwire.TodoWait{Kind: assistantwire.TodoWaitKindCheck, Who: who, Until: utc(at)}
}

// ---- rows 13 and 14: nothing works on it ----

// rest: a To do with no line (its notes are line 2). Row 13's Inactive mark: a task (an Agent was linked, or a
// conversation handed it out) with no due date ahead, never an open concern, that nothing moved for 48 hours; never while
// a computer one of its runs is on did not answer.
func (r *reading) rest() placement {
	f := r.f
	p := r.at(assistantwire.TodoPhaseTodo, assistantwire.TodoListSectionTodo, assistantwire.TodoReasonRest)
	linked := slices.ContainsFunc(f.Agents, func(a Agent) bool { return a.DismissedAt == nil })
	if f.Unreached || f.Kind == kindConcern || !linked && f.Origin == "" {
		return p
	}
	from := r.last.Add(inactiveAfter)
	if due, ok := dueEnd(f); ok && due.After(from) {
		from = due
	}
	if !r.now.Before(from) {
		p.Inactive = utc(r.last)
	}
	return p
}

// ---- steps ----

// stepOrder: the sections a step carries its parent into, the most urgent first, once no live work leads it
// (leadingStep). A step's Can wait comes after live work: it is listed, not counted (proposal 3.4 row 1b, 3.7), so it
// never pulls a parent that works or waits into the fold, and lifts only a parent in To do, Just finished or Someday.
var stepOrder = []string{assistantwire.TodoListSectionNeedsYou, assistantwire.TodoListSectionWorking,
	assistantwire.TodoListSectionWaiting, assistantwire.TodoListSectionCanWait}

// part is the parent's own placement (step nil) or one of its open steps'.
type part struct {
	placement
	step *Facts
	last time.Time // its last activity
}

// withSteps counts the to-do's steps and rolls them up (proposal 3.4 "Steps roll up", 6.2 invariant 6). An open
// parent takes the phase, section, reason, since, line and wake of its leading step (leadingStep), its line naming the
// step, and has no Inactive mark. A row in Needs you or Can wait lists the asks of the parent and of every open step
// there, the leading part's first, then Needs you's before Can wait's, the oldest first: such a step is no row of its
// own, so its asks are on its parent's, each id saying whose it is. A parent that live work leads (leadingStep) lists
// none, and a step of it in Needs you is a row of its own (carried). seen compares with the latest activity of the
// parts on the row. A closed parent stays done.
func (r *reading) withSteps(own placement) placement {
	f := r.f
	if len(f.Steps) == 0 {
		return own
	}
	own.Steps = &assistantwire.TodoStepCount{}
	var steps []part
	for i := range f.Steps {
		s := &f.Steps[i]
		total := max(1, len(s.Steps))
		own.Steps.Total += total
		if s.closed() {
			own.Steps.Done += total
		} else if !f.closed() {
			sr := read(s, r.now)
			view := sr.place()
			switch {
			case view.Steps != nil:
				own.Steps.Done += view.Steps.Done
				own.Steps.Running += view.Steps.Running
				own.Steps.Queued += view.Steps.Queued
			case view.Section == assistantwire.TodoListSectionWorking:
				own.Steps.Running++
			case view.Reason == assistantwire.TodoReasonQueued:
				own.Steps.Queued++
			}
			steps = append(steps, part{placement: view, step: s, last: sr.last})
		}
	}
	if !f.closed() {
		own.Steps.Closeout = f.Closeout
	}
	// The parts on the row: the one that leads it, then, on a row that lists asks, the others that are in Needs you or
	// Can wait.
	parts := []part{{placement: own, last: r.last}}
	if i := leadingStep(own.Section, steps); i >= 0 {
		parts[0] = steps[i]
	}
	lead := parts[0]
	if holdsAsks(lead.Section) {
		for _, p := range append([]part{{placement: own, last: r.last}}, steps...) {
			if p.step != lead.step && holdsAsks(p.Section) {
				parts = append(parts, p)
			}
		}
		slices.SortStableFunc(parts[1:], func(a, b part) int {
			return cmp.Or(cmp.Compare(sectionIndex(a.Section), sectionIndex(b.Section)), a.Since.Compare(b.Since))
		})
	}
	if len(parts) == 1 && lead.step == nil {
		return own // no step is on the row
	}
	out := lead.placement
	// A step never takes the parent's own wait off the owner. A step at work does take the move off a parent that
	// only reads as the owner's because nobody dispatched it (actor.go personal): its Agents hold it now.
	if own.NextActor == assistantwire.TodoNextActorOwner &&
		(lead.Section != assistantwire.TodoListSectionWorking && lead.Reason != assistantwire.TodoReasonQueued || f.Decisions > 0) {
		out.NextActor = own.NextActor
	}
	out.Asks, out.deadline = nil, time.Time{}
	out.Unblocks = own.Unblocks
	if len(own.WaitingOn) != 0 {
		out.WaitingOn = own.WaitingOn
	}
	for _, pt := range parts {
		for _, a := range pt.Asks {
			if pt.step != nil {
				a.ID = "step:" + pt.step.ID + "/" + a.ID
			}
			out.Asks = append(out.Asks, a)
		}
		out.deadline = earliest(out.deadline, pt.deadline)
	}
	out.Seen = r.seenSince(latest(r.last, latestOf(parts)))
	if lead.step != nil {
		out.Line = withArg(out.Line, "step", lead.step.Title)
		out.Inactive, out.Steps, out.back = time.Time{}, own.Steps, time.Time{}
	}
	return out
}

// withArg is l with one more argument; nil stays nil.
func withArg(l *assistantwire.TodoLine, name, value string) *assistantwire.TodoLine {
	if l == nil {
		return nil
	}
	args := map[string]string{name: value}
	for k, a := range l.Args {
		args[k] = a
	}
	return &assistantwire.TodoLine{Key: l.Key, Args: args}
}

// leadingStep is the index of the step that leads its parent's row: the first in the most urgent of stepOrder's
// sections (the oldest step on a tie), when that is ahead of the parent's own section; -1 when none is.
//
// Live work comes first: while the parent or one of its open steps works (Working: an Agent runs, starts or works in
// the background, Persona works on it, or a supervisor holds a run cut off), the parent is in progress, never filed
// under Needs you or Can wait for what another step asks. The parent itself, else its oldest working step, leads. A step
// that needs the owner is then a row of its own (carried), so nothing that waits on the owner is hidden. A parent whose
// own facts wait on the owner (its decision, its runs' asks, its failed start) stays in Needs you with every ask.
func leadingStep(own string, steps []part) int {
	if !holdsAsks(own) {
		if own == assistantwire.TodoListSectionWorking {
			return -1
		}
		if i := slices.IndexFunc(steps, func(s part) bool { return s.Section == assistantwire.TodoListSectionWorking }); i >= 0 {
			return i
		}
	}
	lead, best := -1, len(stepOrder)
	for i, s := range steps {
		if k := slices.Index(stepOrder, s.Section); k >= 0 && (k < best ||
			k == best && steps[lead].Reason == assistantwire.TodoReasonQueued && s.Reason != assistantwire.TodoReasonQueued) {
			lead, best = i, k
		}
	}
	switch {
	case lead < 0 || sectionIndex(steps[lead].Section) >= sectionIndex(own):
		return -1
	case steps[lead].Section == assistantwire.TodoListSectionCanWait &&
		sectionIndex(own) <= sectionIndex(assistantwire.TodoListSectionWaiting):
		return -1
	}
	return lead
}

// holdsAsks: a section whose rows list asks.
func holdsAsks(section string) bool {
	return section == assistantwire.TodoListSectionNeedsYou || section == assistantwire.TodoListSectionCanWait
}

// latestOf is the latest activity of parts.
func latestOf(parts []part) time.Time {
	var out time.Time
	for _, p := range parts {
		out = latest(out, p.last)
	}
	return out
}

// sectionIndex is the section's place in the list's order; an unknown section goes last.
func sectionIndex(section string) int {
	if i := slices.Index(assistantwire.TodoListSections, section); i >= 0 {
		return i
	}
	return len(assistantwire.TodoListSections)
}

// ---- next_change_at ----

// nextChange is next_change_at: the first moment after now at which time alone changes f's view v (its phase,
// section, reason, line, times, marks or asks); zero when none does. The view changes only where one of the windows
// the rules read ends (moments), so it is the first of those at which the view reads differently.
func nextChange(f *Facts, now time.Time, v assistantwire.TodoSummary) time.Time {
	at := moments(f, now)
	slices.SortFunc(at, time.Time.Compare)
	for _, t := range slices.CompactFunc(at, time.Time.Equal) {
		if !sameView(read(f, t).place().TodoSummary, v) {
			return utc(t)
		}
	}
	return time.Time{}
}

// moments are the ends after now of every window the rules read for f and its steps:
// closed or seen work's 24 hours, a message to Main that starts no turn, a PR's freshness, a usage limit's reset and
// grace, a scheduled retry's, a run's timer's and the supervisor's look's time and grace, the moment a stop is believed,
// Someday's return, and the 48 hours to the Inactive mark or the end of a due day.
func moments(f *Facts, now time.Time) []time.Time {
	var out []time.Time
	add := func(t time.Time) {
		if t.After(now) && t.Before(somedayNoDate) {
			out = append(out, t)
		}
	}
	if f.RemindAt != nil {
		add(*f.RemindAt)
	}
	add(f.Handed.Until)
	if f.DoneAt != nil {
		add(f.DoneAt.Add(justFinishedFor))
	}
	if f.SeenAt != nil {
		add(f.SeenAt.Add(justFinishedFor))
	}
	prs := f.OtherPRs
	if f.PRStatus != nil {
		prs = append([]PRStatus{*f.PRStatus}, prs...)
	}
	for _, p := range prs {
		add(p.CheckedAt)
		add(p.CheckedAt.Add(prFreshFor))
	}
	for _, s := range f.Sessions {
		if reset := usageLimitReset(s); reset != nil {
			add(reset.Add(usageLimitGrace))
		}
		if w := s.Work; w != nil && w.On == proto.WaitTransient && w.WakeAt != nil {
			add(w.WakeAt.Add(retryGrace))
		}
		if w := s.Wait; w != nil && w.Kind == assistantwire.TodoWaitKindTimer && !w.Until.IsZero() {
			add(w.Until.Add(lookGrace))
		}
		add(run{s: &s}.endedAt().Add(SettleFor))
	}
	if v := f.Supervision; v != nil {
		if v.NextCheckAt != nil {
			add(v.NextCheckAt.Add(lookGrace))
		}
		if v.Parked != nil && v.Parked.WaitingOn == parkDate {
			add(v.Parked.Until)
		}
	}
	if u := f.SomedayUntil; u != nil {
		add(*u)
		add(u.Add(inactiveAfter))
	}
	add(lastActivity(f, now).Add(inactiveAfter))
	if due, ok := dueEnd(f); ok {
		add(due)
	}
	for i := range f.Steps {
		out = append(out, moments(&f.Steps[i], now)...)
	}
	return out
}

// sameView: a and b read the same, whatever their next_change_at and rank.
func sameView(a, b assistantwire.TodoSummary) bool {
	a.NextChangeAt, a.Rank, b.NextChangeAt, b.Rank = time.Time{}, 0, time.Time{}, 0
	return reflect.DeepEqual(a, b)
}

func cancelled(f *Facts) bool {
	return f.CancelledAt != nil || f.DoneBy == doneByCancelled ||
		f.DoneBy == doneByReview && f.Supervision != nil && f.Supervision.State == reviewCancelled
}
