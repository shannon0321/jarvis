package assistant

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/acceptance"
	"github.com/shannon0321/jarvis/server/internal/assistant/criteria"
	"github.com/shannon0321/jarvis/server/internal/assistant/ownerfence"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// criterionReport is an agent's reading of one criterion by its number (criteria.Report).
type criterionReport = criteria.Report

func (s *Service) independentVerifier(t Todo) func(string) bool {
	workers := make(map[string]bool, len(t.Agents))
	overOthers := supervisesOthers(t)
	for _, agent := range t.Agents {
		if agent.Source != sourceReview && (agent.Source != sourceLeader || !overOthers) && agent.SessionID != "" {
			workers[leaderRef(s.canonical(agent.MachineID), agent.SessionID)] = true
		}
	}
	return func(verifier string) bool {
		machine, session, ok := parseLeaderRef(verifier)
		return ok && !workers[leaderRef(s.canonical(machine), session)]
	}
}

func (s *Service) criterionVerification(t Todo, v *Supervision, a reviewRequest, ref ownerfence.Ref) (criteria.VerificationReview, error) {
	if len(a.Verification) > 0 && v == nil {
		return criteria.VerificationReview{}, errors.New("structured verification requires a supervised task with criteria")
	}
	if v == nil || len(a.Verification) == 0 && len(v.CriterionEvidence) == 0 || a.Outcome == outcomeCannot ||
		a.Verdict != reviewAccepted && a.Verdict != reviewVerified {
		return criteria.VerificationReview{Checks: a.Checks}, nil
	}
	verifier := ""
	if ref.Machine != "" && ref.Session != "" {
		verifier = leaderRef(ref.Machine, ref.Session)
	}
	return criteria.Verify(v.DoneWhen, v.CriterionEvidence, a.Verification, a.Checks, verifier,
		s.independentVerifier(t), a.handoff, time.Now(), a.Verdict == reviewAccepted)
}

// closeoutHandoff is what Main's acceptance inheriting r, a closeout review, takes over (criteria.Handoff): the
// fresh_required passes the supervisor Agent that wrote r recorded. A conversation's review hands nothing over.
func (s *Service) closeoutHandoff(r TaskReview) criteria.Handoff {
	if machine, session, ok := parseLeaderRef(r.Reviewer); ok {
		return criteria.Handoff{Verifier: leaderRef(s.canonical(machine), session), At: r.At}
	}
	return criteria.Handoff{}
}

// closeoutFresh is what Main's acceptance of t inheriting r, its closeout review, must send now per fresh_required criterion.
func (s *Service) closeoutFresh(t Todo, r TaskReview) []prompts.SuperviseFresh {
	v := t.Supervision
	return criteria.FreshNeeds(v.DoneWhen, v.CriterionEvidence, s.closeoutHandoff(r), s.independentVerifier(t), time.Now())
}

func (s *Service) applyAcceptanceEvidence(t Todo, v *Supervision, a reviewRequest, ref ownerfence.Ref, reviewed criteria.VerificationReview) error {
	if a.Outcome == outcomeCannot || len(a.Verification) == 0 && len(v.CriterionEvidence) == 0 {
		return criteria.Complete(v.DoneWhen, a.Checks)
	}
	current, ok := s.todoNow(t.ID)
	if !ok {
		return managerstore.ErrTodoNotFound
	}
	if len(a.Verification) != 0 && v.Supervisor != t.Supervision.Supervisor {
		return errors.New("the supervisor changed while reviewing evidence; read todo_get and review again")
	}
	review, err := s.criterionVerification(current, v, a, ref)
	if err != nil {
		return err
	}
	if !slices.Equal(review.Used, reviewed.Used) {
		return errors.New("criterion evidence changed while reviewing; read todo_get and review again")
	}
	if err := criteria.Complete(v.DoneWhen, review.Checks); err != nil {
		return err
	}
	v.CriterionEvidence = review.Observations
	return nil
}

func (s *Service) recordCriterionVerification(ctx context.Context, t Todo, a reviewRequest, ref ownerfence.Ref, reviewer string, allowed func(Todo) bool) (string, error) {
	var current Todo
	var refused error
	var read []string // the criteria this call's numbers name
	if t.Supervision != nil {
		read = t.Supervision.DoneWhen
	}
	pinned, byNumber := criteria.Pin(read, a.Verification, time.Now())
	a.Verification = pinned
	guard := s.specReviewGuard(ctx, t, reviewer, ref, func(now Todo) bool {
		current = now
		if now.DoneAt == nil && now.Supervision != nil && allowed(now) {
			return true
		}
		refused = errors.New("verification requires authorization on an open supervised task")
		return false
	}, &refused)
	_, _, err := s.updateSupervisionGuarded(ctx, t.ID, guard, func(v *Supervision) bool {
		if byNumber && !slices.Equal(v.DoneWhen, read) {
			refused = criteria.ErrChanged
			return false
		}
		review, err := s.criterionVerification(current, v, a, ref)
		refused = err
		if err == nil {
			v.CriterionEvidence = review.Observations
		}
		return err == nil
	})
	if err = cmp.Or(err, refused); err != nil {
		return "", err
	}
	return fmt.Sprintf("Recorded verification for task %s (%q), which stays open. Read it with todo_get.", t.ID, t.Title), nil
}

// applyChecks records the criteria a review checked (criteria.ApplyChecks).
func applyReviewChecks(v *Supervision, checks []ReviewCheck, at time.Time, by string) {
	v.Criteria = criteria.ApplyChecks(v.DoneWhen, v.Criteria, checks, at, by)
}

func (s *Service) recordCriterionReports(ctx context.Context, t Todo, machine, session string, reports []criterionReport, at time.Time) error {
	if len(reports) == 0 {
		return nil
	}
	_, changed, err := s.updateSupervision(ctx, t.ID, func(v *Supervision) bool {
		// A concurrent criteria edit must not attach this report to a different entry.
		cur, ok := s.taskOf(ctx, machine, session)
		if !ok || cur.ID != t.ID || cur.DoneAt != nil || !slices.Equal(v.DoneWhen, t.Supervision.DoneWhen) {
			return false
		}
		v.Criteria = criteria.ApplyReports(v.DoneWhen, v.Criteria, reports, at, criteria.ByAgent+machine+"/"+session)
		return true
	})
	if err == nil && !changed {
		return fmt.Errorf("task or done_when changed: read the current task and report again")
	}
	return err
}

// ---- typed checks the hub runs (assistant/acceptance) ----

// reviewerHub marks a review the hub wrote itself (TaskReview.By): every criterion had a typed check and all were met.
const reviewerHub = "hub"

// hubActingKey carries the acceptance.Ran of the run a hub acceptance follows: the call is the hub's own, not a conversation's.
type hubActingKey struct{}

func hubActing(ctx context.Context) bool { return ctx.Value(hubActingKey{}) != nil }

// errHubStale: the to-do moved on while the hub's checks ran; the hub's acceptance is dropped and its results stay.
var errHubStale = errors.New("the to-do changed while the hub's checks ran")

// ranOf is what a hub run reads of t, and what must still hold when the hub writes its acceptance.
func ranOf(t Todo) acceptance.Ran {
	var r acceptance.Ran
	if v := t.Supervision; v != nil {
		r.DoneWhen, r.Checks, r.Pending = v.DoneWhen, acceptance.Align(v.DoneWhen, v.Checks), v.State == reviewPending && t.DoneAt == nil
		if v.PendingSince != nil {
			r.Since = *v.PendingSince
		}
	}
	return r
}

// acceptanceWorkers reads the installed fleet at the ledger guard. With a
// remote inventory, take the snapshot after hooks and outside the ledger lock.
func (s *Service) acceptanceWorkers(ctx context.Context, t Todo) func(string, string) (proto.Session, bool) {
	if s.devs != nil {
		return s.rawNodeSession
	}
	workers := s.taskAgents(ctx, t)
	return func(machine, session string) (proto.Session, bool) {
		for _, row := range workers {
			if row.MachineID == machine && row.SessionID == session {
				return row, true
			}
		}
		return proto.Session{}, false
	}
}

// acceptGuard is the check the write of an acceptance makes against t as it is then (updateSupervisionGuarded): a
// closed to-do, a pending decision, or a hub acceptance whose evidence is stale. It says why in refused.
func (s *Service) acceptGuard(ctx context.Context, was Todo, a reviewRequest, waiting func(Todo) error, refused *error) func(Todo) bool {
	ran, hub := ctx.Value(hubActingKey{}).(acceptance.Ran)
	if !hub && a.lead == nil && a.Verdict != reviewAccepted {
		return nil
	}
	var observe func(string, string) (proto.Session, bool)
	if a.Verdict == reviewAccepted && was.Supervision != nil && was.DoneAt == nil {
		observe = s.acceptanceWorkers(ctx, was)
	}
	return func(cur Todo) bool {
		switch {
		case hub && (!ranOf(cur).Same(ran) || s.ownerVerifies(cur)):
			*refused = errHubStale
		case was.DoneAt == nil && cur.DoneAt != nil:
			*refused = fmt.Errorf("task %s is already closed (%s): nothing more to record", cur.ID, cmp.Or(cur.DoneReason, "accepted"))
		default:
			if a.Verdict == reviewAccepted {
				*refused = waiting(cur)
				if *refused == nil && observe != nil {
					*refused = s.waitForWorkers(cur, observe)
				}
			}
			return *refused == nil
		}
		return false
	}
}

// A report belongs to its worker. A sibling starting a turn changes the
// task's work timestamp but cannot supersede this worker's native turn.
func (s *Service) waitForWorkers(t Todo, observe func(string, string) (proto.Session, bool)) error {
	for link := range s.activeTaskLinks(t) {
		if link.Supervisor {
			continue
		}
		row, listed := observe(link.Machine, link.Session)
		if listed && !supervision.LiveSession(row) {
			continue
		}
		report, done := t.FinishedBy(link.Machine, link.Session, row)
		turn := workerTurn(row)
		if !done || turn != nil && turn.ID != "" && !supervision.SameNativeTurn(report.Turn, turn.ID) {
			return fmt.Errorf("task %s: wait for worker %s to report completion with report_to_supervisor(kind=done) before accepting", t.ID, link.Session)
		}
	}
	return nil
}

// todoAcceptanceWait keeps an open question with whoever can settle it.
func todoAcceptanceWait(t Todo, a reviewRequest, reviewer, main string) error {
	if t.DoneAt != nil {
		return nil
	}
	e, _ := openTodoEscalation(t)
	if a.Outcome == outcomeCannot || e == nil || e.Kind != upReportQuestion {
		return nil
	}
	if e.OwnerReworkQuestion() {
		return acceptance.WaitForOwner(t.ID)
	}
	if e.ReworkRound != 0 {
		if supervision.CanAnswerRework(e, reviewer, main) {
			return nil
		}
		return acceptance.WaitForReworkApproval(t.ID)
	}
	return acceptance.OpenDecision(t.ID, e.Text, a.lead != nil)
}

// dirBranch is the branch of a's working directory as its node says now ("" when it cannot say: offline, not a
// repository, detached, or a node that does not return one).
// runHubChecks runs t's declared checks, records each criterion's result on its ledger as the hub's own (a check that
// cannot be made leaves the criterion not met, with the reason as evidence) and says whether the hub may accept.
func (s *Service) runHubChecks(ctx context.Context, t Todo) (verdicts []acceptance.Criterion, all bool, err error) {
	v := t.Supervision
	if v == nil || len(acceptance.Align(v.DoneWhen, v.Checks)) == 0 {
		return nil, false, nil
	}
	run, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	checks := acceptance.Align(v.DoneWhen, v.Checks)
	results := acceptance.Run(run, checks, s.acceptanceFetcher, time.Now)
	verdicts = acceptance.Fold(v.DoneWhen, results)
	_, _, err = s.updateSupervision(ctx, t.ID, func(cur *Supervision) bool {
		if cur.State != v.State || !slices.Equal(cur.DoneWhen, v.DoneWhen) || !slices.Equal(acceptance.Align(cur.DoneWhen, cur.Checks), checks) {
			return false // the scope changed while the checks ran: they read the old criteria
		}
		cur.Criteria = acceptance.Record(cur.DoneWhen, cur.Criteria, verdicts, reviewerHub)
		return true
	})
	return verdicts, acceptance.AllMet(v.DoneWhen, checks, results), err
}

// hubDue says the hub has typed checks to run for t's review this round: t is waiting for review and has not been run
// since it began.
func hubDue(t Todo) bool {
	v := t.Supervision
	return v != nil && t.DoneAt == nil && v.State == reviewPending && acceptance.Due(v.DoneWhen, v.Checks, v.Criteria, v.PendingSince, reviewerHub)
}

// hubClaim marks a run of the hub's checks of id in flight, held until until; false when one is in flight already.
func (s *Service) hubClaim(id string, until time.Time) bool {
	_, loaded := s.tasks.hubRuns.LoadOrStore(id, until)
	return !loaded
}

// hubDone ends the run hubClaim marked and lets the review it held go on to its supervisor.
func (s *Service) hubDone(id string) {
	s.tasks.hubRuns.Delete(id)
}

// hubReview submits complete typed evidence for Main. Partial results remain on the ledger.
func (s *Service) hubReview(ctx context.Context, id string) {
	defer s.hubDone(id)
	t, ok := s.todoNow(id)
	if !ok || !hubDue(t) {
		return
	}
	verdicts, all, err := s.runHubChecks(ctx, t)
	if err != nil || !all || s.ownerVerifies(t) {
		if err != nil {
			s.logf("task %s: hub checks: %v", id, err)
		}
		return
	}
	checks := make([]ReviewCheck, len(verdicts))
	for i, c := range verdicts {
		checks[i] = ReviewCheck{Criterion: c.Criterion, Met: true, Evidence: c.Evidence}
	}
	review := reviewRequest{TodoID: id, Verdict: reviewAccepted, Outcome: outcomeDone, Checks: checks,
		Note: i18n.T(s.lang(ctx), "assistant-reports.review_by_hub_note")}
	ran := ranOf(t)
	ctx = context.WithValue(ctx, hubActingKey{}, ran) // the acceptance is written only while the to-do is as the run read it
	lead, supervised, reachable := s.leaderSupervisor(t)
	if supervised && reachable {
		_, err = s.leaderReview(ctx, lead, review)
	} else {
		_, err = s.review(ctx, t.Supervision.Supervisor, review)
	}
	switch {
	case errors.Is(err, errHubStale): // dropped quietly: the results stay on the criteria
	case err != nil:
		s.logf("task %s: hub acceptance: %v", id, err)
	}
}

// setChecks keeps declared on v, on the criteria v has now.
// A declaration is validated before anything is written (todo_update), so an error here is a race: the old checks stay.
func setReviewChecks(v *Supervision, d []acceptance.Declared) {
	if merged, err := acceptance.Apply(v.DoneWhen, v.Checks, d); err == nil {
		v.Checks = merged
	}
}

// mayReview says conversation self may review t: main, the owning conversation
// that supervises it, the conversation above a task leader, or the hub itself.
func (s *Service) mayReview(ctx context.Context, self string, t Todo, isMain bool) bool {
	return hubActing(ctx) || isMain || s.ownsTodo(ctx, self, t, false) || s.mayReviewForLeader(ctx, self, t)
}

// alreadyAccepted refuses a second acceptance of a closed to-do when either one is the hub's: of the hub's and a
// reviewer's at the same moment exactly one takes effect, and the other is told so.
func alreadyAccepted(ctx context.Context, t Todo) error {
	v := t.Supervision
	if t.DoneAt == nil || v == nil || len(v.Reviews) == 0 {
		return nil
	}
	if last := v.Reviews[len(v.Reviews)-1]; last.Verdict == reviewAccepted && (hubActing(ctx) || last.By == reviewerHub) {
		return fmt.Errorf("task %s is already accepted: nothing more to record", t.ID)
	}
	return nil
}

// reviewStoppedWorkers marks a settled task for review and starts any declared HTTP checks.
func (s *Service) reviewStoppedWorkers(ctx context.Context, t Todo) {
	if t.Supervision == nil {
		return
	}
	if _, _, err := s.updateSupervisionGuarded(ctx, t.ID, func(now Todo) bool {
		if now.DoneAt != nil || now.Supervision == nil {
			return false
		}
		switch now.ReviewState() {
		case "", reviewRework, reviewPending:
			return true
		}
		return false
	}, func(v *Supervision) bool {
		if v.State == reviewPending {
			return false
		}
		v.State = reviewPending
		return true
	}); err != nil {
		s.logf("task %s: prepare HTTP acceptance: %v", t.ID, err)
		return
	}
	if current, ok := s.todoNow(t.ID); ok && hubDue(current) && s.hubClaim(t.ID, time.Now()) {
		s.tasks.outcomeRuns.Add(1)
		go func() {
			defer s.tasks.outcomeRuns.Done()
			s.hubReview(context.WithoutCancel(ctx), t.ID)
		}()
	}
}
