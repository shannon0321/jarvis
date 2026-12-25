package assistant

import (
	"context"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// The fixed part of the morning and evening routines: with a task's
// `facts` on, Persona works out what waits for the owner, what happened in the last briefWindow and what is to be
// verified when the run starts, once. The Lark card, the push text and the facts the model is given all come from that one
// computation, so their numbers agree; the model only writes a sentence or two on top.

const (
	// briefWindow is how far back "overnight" looks from the start of the run.
	briefWindow = 12 * time.Hour
	// briefRowsMax is the most rows one section lists; the rest are counted ("and N more").
	briefRowsMax = 10
	// briefModelRows is the most rows of a list the model is given (the counts still say how many there are).
	briefModelRows = 30
	// briefProgressMax is the most tasks "in progress" lists.
	briefProgressMax = 8
)

// briefFleetWait is how many seconds a run waits for the pending cards to be read after a restart (FleetUp) before it
// works out its facts without them.
var briefFleetWait = 20

// briefFacts is what one run of a routine with facts on says, as it was when the run started.
type briefFacts struct {
	At                time.Time
	NorthStar         briefNorthStar
	NorthStarLines    []string
	Confirmations     briefConfirmations
	ConfirmationLines []string
	// l, web and loc are what the rows are said in: the bot's language, the hub's web address and the owner's time zone.
	l   i18n.Lang
	web string
	loc *time.Location
	// Waiting are the board's rows that hold an Agent up (cards waiting for an answer); Accept the board's rows for
	// to-dos waiting to be verified (the same rows, in the same order, as boardRows gives them).
	Waiting []boardRow
	Accept  []boardRow
	// Later are the questions an Agent left to wait for a briefing (later.go), the oldest first, at most briefRowsMax; LaterTotal
	// counts all of them. They are not on the board: nothing is held up by them.
	Later      []boardRow
	LaterTotal int
	// WaitingUnknown: the pending cards were not read yet (the hub had just started), so Waiting is empty for want of
	// knowing and the briefing does not say that nothing waits.
	WaitingUnknown bool
	// Card: the Lark card goes out with this run (the bot is on with its pushes), so the model need not list the rows for the
	// user. Without it the rows are only in the apps' `brief` item, which the web app draws, so the model lists them.
	Card bool
	// Done are the tasks closed in the window (those still waiting to be verified are under Accept only), Failed the
	// ones that did not start and the scheduled runs that failed or were skipped; the totals count all of them (the
	// lists are cut at briefRowsMax and todayFailedMax).
	Done        []todayDone
	DoneTotal   int
	Failed      []todayFailed
	FailedTotal int
	// Progress are the tasks being worked on (their Agents running), the longest running first, cut at briefProgressMax;
	// ProgressTotal counts all of them.
	Progress      []briefProgress
	ProgressTotal int
	// Changed is what each task to verify changed, in the words of its "Please verify" card (by task id).
	Changed map[string]string
	// Asks are the asks of the tasks to verify (by task id): their verdict line and a decision's recommended option, the
	// same as their cards say (conclusion.go).
	Asks map[string]acceptAsk
	// Directions: the main conversation, with deterministic stopped-work rows; DisabledRoutines are the daily reports
	// and patrols currently off. These are fixed card/feed facts and survive a model failure.
	Directions       []prompts.BriefDirection
	DisabledRoutines []prompts.BriefDisabledRoutine
	// Briefs, BriefsDone: the pieces of work handed out that need the owner or changed since the last briefing, and
	// those that ended since, from their briefs (task_brief_digest.go), for the model only.
	Briefs, BriefsDone []prompts.BriefTask
	// Unshipped are the tasks that closed short of live since the last briefing, newest first, cut at briefRowsMax: the
	// brief asks about each one once, ship it or leave it. UnshippedTotal counts all of them.
	Unshipped      []briefUnshipped
	UnshippedTotal int
}

// briefFactsAt works out the facts for a run that starts at now. self is the routine that is running: its own earlier
// failed attempt (this run is its retry) is not news.
func (s *Service) briefFactsAt(ctx context.Context, now time.Time, self string) *briefFacts {
	l, web, loc := s.botLang(ctx), s.webBase(ctx), s.location(ctx)
	f := &briefFacts{At: now, l: l, web: web, loc: loc, WaitingUnknown: !s.fleetReady(), Changed: map[string]string{}, Asks: map[string]acceptAsk{}}
	waiting := map[string]bool{}
	for _, r := range s.boardRows(ctx, l, web, now) {
		if r.blocking {
			if !f.WaitingUnknown {
				f.Waiting = append(f.Waiting, r)
			}
		} else {
			f.Accept = append(f.Accept, r)
			waiting[r.id] = true
			if a, ok := s.askCopy(r.id); ok {
				f.Changed[r.id], f.Asks[r.id] = a.Changed, a
			}
		}
	}
	since := now.Add(-briefWindow)
	for _, d := range s.todayFinished(ctx, "*", since, loc) {
		if !waiting[d.ID] {
			f.Done = append(f.Done, d)
		}
	}
	f.DoneTotal = len(f.Done)
	if len(f.Done) > briefRowsMax {
		f.Done = f.Done[:briefRowsMax]
	}
	failed, total := s.todayFailures(ctx, "*", since, loc)
	for _, x := range failed {
		if x.Kind == "routine" && x.ID == self {
			total--
			continue
		}
		f.Failed = append(f.Failed, x)
	}
	f.FailedTotal = total
	f.Progress, f.ProgressTotal = s.briefProgress(ctx, waiting)
	f.NorthStar = s.briefNorthStarAt(ctx, now, loc) // what the report opens with (north_star.go)
	f.NorthStarLines = f.NorthStar.lines(l)
	f.Confirmations = s.briefConfirmationsAt(ctx, now, loc)
	f.ConfirmationLines = s.confirmationLines(l, f.Confirmations)
	f.Directions, f.DisabledRoutines = s.briefDirections(ctx, now, l, web)
	return f
}

// briefProgress are the open tasks whose Agents are working, the longest open first (those waiting to be verified are
// listed there, not here), cut at briefProgressMax, and how many there are.
func (s *Service) briefProgress(ctx context.Context, skip map[string]bool) ([]briefProgress, int) {
	var open []Todo
	for _, t := range s.todosOf(ctx, "*") {
		if t.DoneAt == nil && !skip[t.ID] {
			open = append(open, t)
		}
	}
	slices.SortFunc(open, func(a, b Todo) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	var out []briefProgress
	total := 0
	lists := machineSessions{}
	for _, t := range open {
		if st := taskState(t, s.taskAgentsIn(ctx, t, lists)); st != "working" && st != "waiting" { // under way either way (#3274)
			continue
		}
		total++
		if len(out) < briefProgressMax {
			out = append(out, briefProgress{ID: t.ID, Title: t.Title, Stage: t.Stage, StageKind: t.StageKind})
		}
	}
	return out, total
}

// briefUnshipped is one finished task that is not live: the step its delivery stopped at and its PR ("" for none).
type briefUnshipped struct {
	ID    string    `json:"id"`
	Title string    `json:"title"`
	State string    `json:"state"` // pr, merged or off
	PRURL string    `json:"pr_url,omitempty"`
	At    time.Time `json:"at"` // when the task closed
}

// briefUnshippedAt are the tasks that closed in (since, now] with their delivery short of live and that the owner has not
// seen since, newest first, cut at briefRowsMax, and how many there are.
func (s *Service) briefUnshippedAt(ctx context.Context, since, now time.Time) ([]briefUnshipped, int) {
	var out []briefUnshipped
	for _, t := range s.todosOf(ctx, "*") {
		if deliveryUnfiled(t) && !t.Cancelled() && t.DoneAt.After(since) && !t.DoneAt.After(now) {
			out = append(out, briefUnshipped{ID: t.ID, Title: t.Title, State: t.Delivery.State, PRURL: t.PRURL, At: *t.DoneAt})
		}
	}
	slices.SortFunc(out, func(a, b briefUnshipped) int {
		if c := b.At.Compare(a.At); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out[:min(len(out), briefRowsMax)], len(out)
}

// briefProgress is one task being worked on, and how far (its stage, "" when not known).
type briefProgress struct{ ID, Title, Stage, StageKind string }

func (f *briefFacts) BriefingTime() time.Time { return f.At }

// briefStart works out the facts for the run of t that is starting, and returns them as the model is given them.
func (s *Service) briefStart(ctx context.Context, t schedule.Task, now time.Time) string {
	for i := 0; i < briefFleetWait && !s.fleetReady(); i++ { // just after a restart the cards waiting are not read yet
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
	facts := s.briefFactsAt(ctx, now, t.ID)
	// Only a real run advances the brief digest watermark.
	since := s.briefDigestSince(ctx, now)
	facts.Briefs, facts.BriefsDone = s.briefDigest(ctx, now, since, facts.loc)
	facts.Unshipped, facts.UnshippedTotal = s.briefUnshippedAt(ctx, since, now)
	s.briefDigestTold(ctx, now)
	s.brief.Start(t.ID, facts, t.Label(), false)
	return facts.modelText()
}

// briefSent: the run of task id went into conversation session; its facts are said when that conversation's turn ends, and
// are written into the conversation as a `brief` item at once (briefing_feed.go), whether or not a Lark card follows. The
// retry of a run that failed (retried) adds no item: the conversation has the first one, and the retry's facts are the
// card's and the model's.
func (s *Service) briefSent(id, session string, retried bool) {
	run := s.brief.Attach(id, session)
	if run == nil {
		return
	}
	if !retried && !run.FallbackOnly {
		s.briefFeed(session, id, run.Label, run.Facts)
	}
}

// acceptTryFromBrief is the Accept button of a briefing card: it accepts task id when the round the button was made for
// (askedAt, as the card wrote it) is the round that waits now. The card is not one of the ask's own messages, so
// acceptTry cannot tell an old round's button from a current one by its message id. The errors are acceptTry's: a
// decision whose recommendation did not reach the agent, or errAcceptStore (the asks cannot be read or the acceptance
// saved), which is not "another round".
func (s *Service) acceptTryFromBrief(ctx context.Context, id, askedAt string) (acceptResult, error) {
	at, err := time.Parse(timeKeyLayout, askedAt)
	if err != nil {
		return acceptResult{}, nil
	}
	s.taskActions.acquire(id)
	defer s.taskActions.release(id)
	return s.acceptTryAsDismissalLocked(ctx, id, "", at)
}

// briefGrace is how long after the morning briefing's time the acceptance reminders wait when that briefing lists the tasks
// to verify itself: if it has not gone out by then they are sent one by one as before.
const briefGrace = 60

// briefingGrace is the minutes remindAcceptance waits after briefingClock (start, in minutes of the day) on the day of local:
// briefGrace when the morning routine has facts on, is due that day and its card can go out (the Lark bot is on with its
// pushes), else none; never past the end of the day.
func (s *Service) briefingGrace(ctx context.Context, local time.Time, start int) int {
	tasks, err := s.sched.Tasks(ctx)
	if err != nil {
		return 0
	}
	day := int(local.Weekday()) // the weekdays of a task are 1 = Monday … 7 = Sunday
	if day == 0 {
		day = 7
	}
	for _, t := range tasks {
		if t.ID == "morning" && t.Enabled && t.Repeat == schedule.RepeatDaily && t.Facts && hhmm.MatchString(t.Time) &&
			(len(t.Weekdays) == 0 || slices.Contains(t.Weekdays, day)) {
			return max(0, min(briefGrace, 24*60-1-start))
		}
	}
	return 0
}

// modelText is the facts as the model is given them (prompts assistant/routine_facts): the card's rows plus the
// model-only follow-ups, briefs and optional day recap.
func (f *briefFacts) modelText() string {
	b := prompts.BriefFacts{Hours: int(briefWindow / time.Hour), WaitingTotal: len(f.Waiting), DoneTotal: f.DoneTotal,
		FailedTotal: f.FailedTotal, AcceptTotal: len(f.Accept), LaterTotal: f.LaterTotal, WaitingUnknown: f.WaitingUnknown, Card: f.Card}
	for _, r := range f.Waiting {
		if len(b.Waiting) < briefModelRows {
			b.Waiting = append(b.Waiting, boardRowPlain(f.l, len(b.Waiting)+1, r))
		}
	}
	for _, d := range f.Done {
		b.Done = append(b.Done, clip(oneLine(d.Title), 60))
	}
	for _, x := range f.Failed {
		b.Failed = append(b.Failed, prompts.BriefFailed{Title: clip(oneLine(x.Title), 60), Why: x.Why, Run: x.Kind == "routine", Skipped: x.Skipped})
	}
	b.NorthStar = f.NorthStarLines
	b.ConfirmationSummary = f.Confirmations.summary(f.l)
	b.Confirmations = f.ConfirmationLines
	b.ProgressTotal = f.ProgressTotal
	b.Directions, b.DisabledRoutines = f.Directions, f.DisabledRoutines
	b.Briefs, b.BriefsDone = f.Briefs, f.BriefsDone
	b.UnshippedTotal = f.UnshippedTotal
	for _, u := range f.Unshipped {
		b.Unshipped = append(b.Unshipped, clip(oneLine(u.Title), 60))
	}
	for _, p := range f.Progress {
		b.Progress = append(b.Progress, prompts.BriefProgress{Title: clip(oneLine(p.Title), 60), Stage: p.Stage})
	}
	for _, r := range f.Accept {
		if len(b.Accept) < briefModelRows {
			b.Accept = append(b.Accept, prompts.BriefAccept{Line: boardRowPlain(f.l, len(b.Accept)+1, r), Changed: f.Changed[r.id]})
		}
	}
	return prompts.RenderBriefFacts(b)
}

// briefPush is the text of the finished push of the routine run that conversation session is on: the counts Persona
// worked out, "" when it is on none or its counts were said already. report: the turn is the one a scheduled run started
// (reportTurn), not a message the owner sent into the conversation later. With that push the briefing has reached the
// owner.
func (s *Service) briefPush(session string, l i18n.Lang, report bool) string {
	if !report {
		return ""
	}
	if run := s.brief.ClaimPush(session); run != nil {
		return run.Facts.countsIn(l)
	}
	return ""
}

const boardSummaryRunes = 60

// fleetReady: the pending cards can be read. Without devices there is no fleet and nothing to wait for.
func (s *Service) fleetReady() bool { return !s.fleetOn() || s.fleetUp.Load() }

// boardFleetUp records that FleetUp has read the pending cards.
func (s *Service) boardFleetUp() {
	s.fleetUp.Store(true)
}

// boardRow is one thing waiting for the owner.
type boardRow struct {
	blocking         bool
	waited           time.Duration
	id               string
	summary          string
	from             string
	link             string
	nudged           bool
	machine, session string
	asked            time.Time
}

// boardRows are the things waiting: what holds up an Agent first, longest waiting first, then the to-dos waiting for
// verification, longest waiting first.
func (s *Service) boardRows(ctx context.Context, l i18n.Lang, web string, now time.Time) []boardRow {
	var rows []boardRow
	for _, ix := range s.visiblePendingInteractions() {
		if s.interactionEnded(ix.ID) {
			continue
		}
		link := web
		if ix.SessionID != "" {
			link = sessionLink(web, ix.MachineID, ix.SessionID, s.sessionAssistantLocal(ix.MachineID, ix.SessionID))
		}
		rows = append(rows, boardRow{blocking: true, waited: boardWaited(now, ix.CreatedAt), id: ix.ID,
			summary: boardSummary(l, ix), from: s.boardFrom(l, ix.MachineID, ix.SessionID, ix.SessionTitle), link: link,
			machine: ix.MachineID, session: ix.SessionID})
	}
	for _, a := range s.awaitingAcceptance(ctx) {
		summary := i18n.T(l, "assistant-briefing.board_verify", i18n.Args{"title": clip(oneLine(a.title), 40)})
		if a.ask.Conclusion {
			summary = i18n.T(l, "assistant-briefing.board_verdict", i18n.Args{"title": clip(oneLine(a.title), 40), "verdict": verdictText(l, &a.ask)})
		}
		rows = append(rows, boardRow{waited: boardWaited(now, a.since), id: a.todo, summary: summary,
			from: s.boardFrom(l, a.machine, a.session, ""), link: todoLink(web, a.todo), asked: a.since})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].blocking != rows[j].blocking {
			return rows[i].blocking
		}
		if rows[i].waited != rows[j].waited {
			return rows[i].waited > rows[j].waited
		}
		return rows[i].id < rows[j].id
	})
	return rows
}

func boardWaited(now, since time.Time) time.Duration {
	if since.IsZero() || since.After(now) {
		return 0
	}
	return now.Sub(since)
}

func boardSummary(l i18n.Lang, ix proto.Interaction) string {
	switch ix.Kind {
	case proto.IxPermission:
		return i18n.T(l, "assistant-briefing.board_needs_approval")
	case proto.IxScreen:
		return answeredT(l, "needs_you")
	}
	return clip(oneLine(interactionQuestion(l, ix)), boardSummaryRunes)
}

func (s *Service) boardFrom(l i18n.Lang, machine, session, title string) string {
	if session == "" || s.sessionAssistantLocal(machine, session) {
		return i18n.T(l, "assistant-briefing.board_from_persona")
	}
	name := transcript.Title(title)
	if name == "" {
		if sess, ok := s.nodeSession(machine, session); ok {
			name = transcript.Title(sess.Title)
		}
	}
	if name == "" {
		return i18n.T(l, "assistant-briefing.board_from_agent_unnamed")
	}
	return i18n.T(l, "assistant-briefing.board_from_agent", i18n.Args{"name": clip(oneLine(name), 30)})
}

func boardWait(l i18n.Lang, d time.Duration) string {
	switch {
	case d < time.Minute:
		return i18n.T(l, "assistant-briefing.board_wait_now")
	case d < time.Hour:
		return i18n.T(l, "assistant-briefing.board_wait_minutes", i18n.Args{"count": int(d / time.Minute)})
	case d < 24*time.Hour:
		h, m := int(d/time.Hour), int(d%time.Hour/time.Minute)
		if m == 0 {
			return i18n.T(l, "assistant-briefing.board_wait_hours", i18n.Args{"count": h})
		}
		return i18n.T(l, "assistant-briefing.board_wait_hours_minutes", i18n.Args{"hours": h, "minutes": m})
	}
	return i18n.T(l, "assistant-briefing.board_wait_days", i18n.Args{"count": int(d / (24 * time.Hour))})
}

type awaitingAccept struct {
	todo, title, machine, session string
	since                         time.Time
	ask                           acceptAsk
}

func (s *Service) awaitingAcceptance(ctx context.Context) []awaitingAccept {
	b := &s.accept
	b.mu.Lock()
	active, err := s.activeAcceptLocked(ctx)
	if err != nil {
		b.mu.Unlock()
		return nil
	}
	asks := map[string]acceptAsk{}
	for id, a := range active {
		if !a.AskedAt.IsZero() && a.AcceptedAt.IsZero() {
			asks[id] = *a
		}
	}
	b.mu.Unlock()
	var out []awaitingAccept
	for id, a := range asks {
		t, ok := s.todoNow(id)
		if !ok || acceptAskEnded(&a, t) || acceptAskStale(&a, t) {
			continue
		}
		out = append(out, awaitingAccept{todo: id, title: t.Title, machine: a.MachineID, session: a.SessionID, since: a.AskedAt, ask: a})
	}
	slices.SortFunc(out, func(x, y awaitingAccept) int {
		if c := x.since.Compare(y.since); c != 0 {
			return c
		}
		return strings.Compare(x.todo, y.todo)
	})
	return out
}

func boardLinkOK(u string) bool {
	p, err := url.Parse(u)
	return err == nil && u != "" && (p.Scheme == "http" || p.Scheme == "https") && p.Host != "" && !strings.ContainsAny(u, "() \t\r\n")
}
