package assistant

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/uplink"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// Conclusion cards (#1226): the owner hands out many tasks and wants one thing of
// each, its conclusion. When the main conversation's review of a supervised task gives a result (task_review accepted, or
// needs_user), the task gets one card: a verdict (done / cannot be done / needs your decision), one sentence of why and
// one link (the PR, the page, the document or the agent's conversation). A decision carries the option the supervisor
// recommends, and "OK" takes it. The conclusion is kept as the task's ask in the acceptance book, the same as a deployed
// task's "Please verify" (acceptance.go), so the briefing, the board and the web app list it the same way, with the same
// verdict line; a deployed task keeps its "Please verify" card, which says the verdict on top of its three lines.

// The verdicts of a conclusion (acceptAsk.Outcome).
const (
	outcomeDone   = "done"
	outcomeCannot = "cannot"
	outcomeDecide = "decide"
)

// decideAsk says a is a conclusion that waits for the owner's decision.
func decideAsk(a *acceptAsk) bool { return a.Conclusion && a.Outcome == outcomeDecide }

func retiredDecision(a *acceptAsk) bool { return a.OutsideID == "" && decideAsk(a) }

// verdictText is an ask's verdict line: the same words on its Lark card, the briefing's card and `brief` item, the board
// and the snapshot. A deployed task's ask is done, deployed.
func verdictText(l i18n.Lang, a *acceptAsk) string {
	label := i18n.T(l, "assistant-reports.verdict_"+cmp.Or(a.Outcome, outcomeDone))
	reason := a.Reason
	if !a.Conclusion {
		reason = i18n.T(l, "assistant-reports.verdict_deployed")
	}
	if reason == "" {
		return label
	}
	return i18n.T(l, "assistant-reports.verdict_line", i18n.Args{"verdict": label, "reason": reason})
}

// recommendText is a decision's recommended option as a line ("" when it is not a decision or recommends nothing).
func recommendText(l i18n.Lang, a *acceptAsk) string {
	if !decideAsk(a) || a.Recommend == "" {
		return ""
	}
	return i18n.T(l, "assistant-reports.verdict_recommend", i18n.Args{"option": a.Recommend})
}

// conclusionInput is what a review says of a task's result, for its conclusion card.
type conclusionInput struct {
	Outcome  string
	Reason   string
	Link     string
	Note     string
	Checks   []ReviewCheck
	Member   string
	Verified bool
}

func (s *Service) askConclusion(ctx context.Context, t Todo, in conclusionInput) bool {
	posted, _ := s.askConclusionOutcome(ctx, t, in)
	return posted
}

func (s *Service) askConclusionOutcome(ctx context.Context, t Todo, in conclusionInput) (bool, bool) {
	b := &s.accept
	b.mu.Lock()
	old, err := s.readAcceptLocked(ctx, t.ID)
	if err != nil {
		b.mu.Unlock()
		return false, false
	}
	var earlier []string
	if old != nil {
		if old.AskedAt.IsZero() || !old.Conclusion && !acceptAskStale(old, t) {
			b.mu.Unlock()
			return false, false
		}
		earlier = lastOf(slices.Concat(old.Earlier, old.Messages), acceptEarlierMost)
	}
	b.asks[t.ID] = &acceptAsk{Earlier: earlier} // claimed, as askAcceptance does
	b.mu.Unlock()
	l := s.botLang(ctx)
	note, _, _ := strings.Cut(strings.TrimSpace(in.Note), "\n")
	a := acceptAsk{Conclusion: true, Outcome: in.Outcome, Reason: clip(oneLine(cmp.Or(strings.TrimSpace(in.Reason), note)), 120),
		Link: s.conclusionLink(ctx, t, in), AskedAt: time.Now().UTC(), Earlier: earlier}
	if a.Reason == "" && in.Outcome == outcomeDone {
		a.Reason = i18n.T(l, "assistant-reports.verdict_done_default")
	}
	if in.Verified {
		a.AcceptedAt, a.BySupervisor = a.AskedAt, true
	}
	if ag := aboutAgent(t, in.Member); ag.SessionID != "" {
		a.MachineID, a.SessionID = ag.MachineID, ag.SessionID
	}
	return s.postAsk(ctx, t, a)
}

// completionUplink sends one conclusion above for an explicit wake, a stranded request or an undelivered root card.
func (s *Service) completionUplink(ctx context.Context, id string, card bool, remaining []Todo) {
	t, ok := s.todoNow(id)
	if !ok || t.DoneAt == nil {
		return
	}
	root := card && s.requestRoot(t)
	presented := !root || s.completionCard(ctx, t)
	if !presented || t.Supervision != nil && t.Supervision.OnDone == uplink.OnDoneWake || s.onlyWaitsRemain(ctx, remaining) {
		s.wakeAbove(ctx, t)
	}
}

// A finished set belongs to parent closeout. An unfinished set needs a handoff when no piece can advance.
func (s *Service) onlyWaitsRemain(ctx context.Context, remaining []Todo) bool {
	if len(remaining) == 0 {
		return false
	}
	s.fillTodoHolds(remaining)
	now := s.closeoutNow()
	closed := func(id string) bool { t, ok := s.todos.Snapshot(id); return ok && t.DoneAt != nil }
	for _, piece := range remaining {
		if piece.FailedStart() || piece.Holds.Card && !piece.Holds.Owner {
			return false
		}
		if v := piece.Supervision; v != nil && supervision.StillWaiting(v.ControlPhaseFor(piece), v.Parking(), now, closed) {
			continue
		}
		if !s.awaitingPrerequisites(ctx, piece) {
			return false
		}
	}
	return true
}

// wakeAbove tells the conversation above that closed to-do t ended: one signal per closing.
func (s *Service) wakeAbove(ctx context.Context, t Todo) {
	s.signal(superviseSignal{Todo: t.ID, Kind: sigAccepted, To: s.conversationAbove(ctx, t), Key: "accepted@" + t.DoneAt.UTC().Format(time.RFC3339Nano)})
}

// closedWake: to-do id was cancelled, or closed as cannot-do, by who. A to-do planned with on_done "wake" tells the
// conversation above, unless that conversation is who closed it: it knows.
func (s *Service) closedWake(ctx context.Context, id, who string) {
	t, ok := s.todoNow(id)
	if !ok || t.DoneAt == nil || t.Supervision == nil || t.Supervision.OnDone != uplink.OnDoneWake {
		return
	}
	if above := s.conversationAbove(ctx, t); above != "" && above != who {
		s.wakeAbove(ctx, t)
	}
}

// completionCard posts the conclusion card of closed request root t and updates the Web UI feed.
func (s *Service) completionCard(ctx context.Context, t Todo) bool {
	s.dropTaskReport(t.ID)
	rolled := rolledUp(t)
	in := conclusionInput{Outcome: outcomeDone, Reason: rolledReason(t, rolled), Verified: (rolled || supervisorVerified(t)) && !s.ownerVerifies(t)}
	if r := t.Supervision.LastReview(); r != nil {
		in.Note, in.Checks = r.Note, r.Checks
		if !rolled && r.Verdict == reviewAccepted && s.isLeaderRef(r.Reviewer) {
			if to := cmp.Or(t.Origin, s.conversationAbove(ctx, t)); to != "" {
				_, _ = s.appendFeed(ctx, to, feedReview, t.ID, reviewFeedBody{Title: t.Title, Verdict: r.Verdict, Round: t.Supervision.Round, Note: r.Note, Checks: r.Checks})
			}
		}
	}
	_, presented := s.askConclusionOutcome(ctx, t, in)
	if in.Verified && !rolled {
		if _, err := s.verifyBySupervisor(ctx, t.ID); err != nil {
			s.logf("task %s: supervisor verify: %v", t.ID, err)
		}
	}
	return presented
}

// rolledUp: request container t was closed by the hub's roll-up of its pieces, with no review of its own.
func rolledUp(t Todo) bool {
	return t.DoneBy == managerstore.DoneByAuto && (t.Supervision == nil || len(t.Supervision.Reviews) == 0)
}

// rolledReason is the one line of why a roll-up's card gives: the roll-up's last line, its tally.
func rolledReason(t Todo, rolled bool) string {
	if !rolled {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(t.DoneReason), "\n")
	return lines[len(lines)-1]
}

// piecesCarded: every piece of a request the hub's roll-up closed that was accepted already gave the owner a card of its
// own (the main conversation's acceptance), so the roll-up gives none.
func (s *Service) piecesCarded(children []Todo) bool {
	for _, c := range children {
		if c.DoneAt == nil || c.Cancelled() {
			continue
		}
		if a, ok := s.askCopy(c.ID); !ok || !a.Conclusion {
			return false
		}
	}
	return true
}

func (s *Service) requestRoot(t Todo) bool {
	if slices.ContainsFunc(t.Agents, func(a TodoAgent) bool { return a.Source == sourceWorker && a.Via != "" }) {
		return false
	}
	p, ok := s.todoNow(t.PartOf)
	return !ok || p.DoneAt != nil || p.Cancelled()
}

// completionFacts are what the hub knows of to-do t's completion as the card and the on_done wake tell it.
func (s *Service) completionFacts(ctx context.Context, t Todo) uplink.Facts {
	f := uplink.Facts{PR: t.PRURL, By: uplink.BySupervisor}
	if rolledUp(t) {
		f.By = uplink.ByRollUp
	}
	if st := t.PRStatus; st != nil && st.URL == t.PRURL {
		f.PRState = st.State
	}
	if lead, ok := todoSupervisorAgent(t); ok {
		f.Agent = short(lead.SessionID)
	}
	if v := t.Supervision; v != nil {
		for _, c := range managerstore.AlignTodoCriteria(v.DoneWhen, v.Criteria) {
			if ref, ok := strings.CutPrefix(c.By, "supervisor:"); ok && !s.isLeaderRef(ref) {
				c.By = uplink.ByMain // a conversation's own record is not the supervisor Agent's
			}
			f.Criteria = append(f.Criteria, uplink.Criterion{Text: c.Criterion, State: c.State, Evidence: c.Evidence, By: c.By})
		}
		if n := len(v.Reviews); n > 0 {
			switch r := v.Reviews[n-1]; {
			case r.By == reviewerHub:
				f.By = uplink.ByHub
			case r.Reviewer != "" && !s.isLeaderRef(r.Reviewer): // accepted by a conversation, not by the supervisor Agent
				f.By = uplink.ByMain
			case r.Reviewer != "":
				_, session, _ := parseLeaderRef(r.Reviewer)
				f.Agent = short(session)
			}
		}
	}
	for _, a := range t.Agents {
		if a.Source == sourceLeader {
			continue
		}
		m := uplink.Member{Title: t.Title, Agent: short(a.SessionID), Machine: a.MachineID}
		if a.Assignment != nil {
			m.Title = a.Assignment.Title
		}
		if d, ok := s.device(ctx, a.MachineID); ok {
			m.Machine = d.Name
		}
		f.Members = append(f.Members, m)
	}
	_, pieces := s.closeoutPieces(t.ID)
	for _, p := range pieces {
		verdict := "open"
		if p.Cancelled {
			verdict = reviewCancelled
		} else if p.Done {
			verdict = reviewAccepted
		}
		f.Pieces = append(f.Pieces, uplink.Piece{Title: p.Title, Verdict: verdict})
	}
	return f
}

// lastAgent is the member that works on t, the latest one; when none does (the to-do ended), the latest row that is no
// supervisor's and no reviewer's. None: zero. aboutAgent is the member a conclusion or decision is about: the one named
// (its session), else lastAgent.
func lastAgent(t Todo) TodoAgent {
	if w := todoWorkingMembers(t); len(w) > 0 {
		for i := len(t.Agents) - 1; i >= 0; i-- {
			if a := t.Agents[i]; a.Active() && a.SessionID == w[len(w)-1].Session {
				return a
			}
		}
	}
	for i := len(t.Agents) - 1; i >= 0; i-- {
		if a := t.Agents[i]; !isTodoSupervisorRow(t, a) && a.Source != sourceReview { // a supervisor Agent over members is none of the work's
			return a
		}
	}
	return TodoAgent{}
}

func aboutAgent(t Todo, session string) TodoAgent {
	if i := slices.IndexFunc(t.Agents, func(a TodoAgent) bool { return session != "" && a.SessionID == session && !isTodoSupervisorRow(t, a) }); i >= 0 {
		return t.Agents[i]
	}
	return lastAgent(t)
}

// conclusionLink is the one link of a conclusion: the one the review gave, when it is a web address; else the task's PR;
// else the first web address in the review's note and evidence; else the agent's conversation; else the task's page.
func (s *Service) conclusionLink(ctx context.Context, t Todo, in conclusionInput) string {
	if u := strings.TrimSpace(in.Link); u != "" && urlRe.FindString(u) == u {
		return u
	}
	if stage, err := s.readTodoStage(ctx, t.ID); err == nil && stage.PR != "" {
		return stage.PR
	}
	texts := []string{in.Note}
	for _, c := range in.Checks {
		texts = append(texts, c.Evidence)
	}
	if u := urlRe.FindString(strings.Join(texts, "\n")); u != "" {
		return strings.TrimRight(u, ".,;:!?")
	}
	web := s.webBase(ctx)
	if ag := aboutAgent(t, in.Member); web != "" && ag.SessionID != "" {
		return sessionLink(web, ag.MachineID, ag.SessionID, false)
	}
	return todoLink(web, t.ID)
}

func (s *Service) askCopy(id string) (acceptAsk, bool) {
	b := &s.accept
	b.mu.Lock()
	defer b.mu.Unlock()
	a, err := s.readAcceptLocked(context.Background(), id)
	if err != nil || a == nil || a.AskedAt.IsZero() {
		return acceptAsk{}, false
	}
	return *a, true
}
