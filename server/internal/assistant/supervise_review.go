package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/acceptance"
	"github.com/shannon0321/jarvis/server/internal/assistant/agentguard"
	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/autosupervise"
	"github.com/shannon0321/jarvis/server/internal/assistant/criteria"
	"github.com/shannon0321/jarvis/server/internal/assistant/decisions"
	"github.com/shannon0321/jarvis/server/internal/assistant/ownerfence"
	"github.com/shannon0321/jarvis/server/internal/assistant/parentcloseout"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
	"github.com/shannon0321/jarvis/server/internal/assistant/uplink"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// ---- the assistant's task_review tool ----

const reviewVerified = "verified"

// reviewRequest is a review requested by the supervisor or the manager.
type reviewRequest struct {
	TodoID, Member, Verdict string
	Checks                  []ReviewCheck
	Verification            []assistantwire.CriterionVerification
	Note, Outcome, Reason   string
	ApproveQuestion         string
	AlsoDone                []string
	handoff                 criteria.Handoff
	Park                    Parked     // parked's, as readPark checked it
	lead                    *TodoAgent // authenticated supervisor, never decoded from tool input
}

func (s *Service) toolTaskReview(ctx context.Context, self string, args json.RawMessage) (string, error) {
	v, err := supervision.ReadVerdict(args)
	if err != nil {
		return "", err
	}
	a, err := reviewOf(v, time.Now())
	if err != nil {
		return "", err
	}
	return s.review(ctx, self, a)
}

func reviewOf(v supervision.Verdict, now time.Time) (reviewRequest, error) {
	a := reviewRequest{TodoID: v.TodoID, Verification: v.Verification}
	switch {
	case v.Accept != nil:
		a.Verdict, a.Outcome, a.AlsoDone = reviewAccepted, outcomeDone, v.Accept.AlsoDone
		for _, p := range v.Accept.Evidence {
			a.Checks = append(a.Checks, ReviewCheck{Number: p.Criterion, Met: true, Evidence: p.Proof})
		}
	case v.Rework != nil:
		a.Verdict, a.Member, a.Note = reviewRework, v.Rework.Member, v.Rework.Note()
		a.ApproveQuestion = v.Rework.ApproveQuestion
		for _, n := range v.Rework.Criteria {
			a.Checks = append(a.Checks, ReviewCheck{Number: n})
		}
	case v.Wait != nil:
		p, err := readWait(*v.Wait, now)
		if err != nil {
			return reviewRequest{}, err
		}
		a.Verdict, a.Park = reviewParked, p
	case v.Close == nil:
		a.Verdict = reviewVerified
	case v.Close.Outcome == supervision.CloseCannot:
		a.Verdict, a.Outcome, a.Reason, a.Note = reviewCancelled, outcomeCannot, v.Close.Why, v.Close.Why
	default:
		a.Verdict, a.Note = reviewCancelled, v.Close.Why
	}
	return a, nil
}

// review records review a of to-do a.TodoID by conversation self and does what it asks.
func (s *Service) review(ctx context.Context, self string, a reviewRequest) (string, error) {
	a.Note = strings.TrimSpace(a.Note)
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return "", err
	}
	a.TodoID = strings.TrimSpace(a.TodoID)
	if a.Verdict == reviewAccepted || a.Verdict == reviewCancelled || a.Verdict == reviewVerified {
		s.tasks.reviews.acquire(a.TodoID)
		defer s.tasks.reviews.release(a.TodoID)
	}
	t, ok := s.todoNow(a.TodoID)
	if !ok {
		return "", fmt.Errorf("no task %q", a.TodoID)
	}
	s.taskActions.acquire(t.ID)
	defer s.taskActions.release(t.ID)
	t, _ = s.todoNow(t.ID)
	park := a.Park
	// Origin alone never lets an ordinary side conversation accept a task.
	isMain, cannot := s.isMain(ctx, self), a.Outcome == outcomeCannot
	by, reviewBy, reviewer := todorecord.CriterionBySupervisor+self, "", self
	if hubActing(ctx) {
		by, reviewBy, reviewer = reviewerHub, reviewerHub, ""
	}
	allowed := func(cur Todo) bool {
		if a.lead != nil {
			// The supervisor can submit its finished parent for Main's decision, including a
			// grouping task that has no review ledger of its own.
			if a.Verdict == reviewAccepted && !hasOwnWork(cur) && s.signalSupervisor(cur) == self {
				_, pieces := s.closeoutPieces(cur.ID)
				return parentcloseout.Ready(pieces)
			}
			_, err := s.leaderWorker(ctx, *a.lead, cur.ID)
			return err == nil
		}
		main := s.isMain(ctx, self)
		if cur.Origin == "" {
			// An owner's task can have a supervision assignment without a dispatch origin.
			assigned := cur.Supervision != nil && (supervision.AssignedToConversation(cur.Supervision.Supervisor, self) || cur.Supervision.Above == self)
			_, seated := todoSupervisorAgent(cur)
			return main && (assigned || seated || a.Verdict == reviewParked)
		}
		return s.mayReview(ctx, self, cur, main)
	}
	if !allowed(t) {
		if a.lead != nil {
			return "", fmt.Errorf("task %s is not one of your workers", t.ID)
		}
		return "", fmt.Errorf("task %s was not handed out from this conversation", t.ID)
	}
	final := a.lead == nil && !hubActing(ctx) && (isMain || s.ownsTodo(ctx, self, t, true))
	var closeout *TaskReview
	if t.AwaitingMain() {
		closeout = t.Supervision.LastReview()
	}
	// The goal and pieces reserved by the owner go to Main.
	var settles taskleader.Acceptance
	byAgent := a.lead != nil && !hubActing(ctx) && a.Verdict == reviewAccepted && t.DoneAt == nil && closeout == nil
	if byAgent {
		settles = s.acceptance(ctx, *a.lead, t)
		byAgent = settles.AgentCloses()
	}
	submit, acknowledgement, err := supervision.AdmitReview(supervision.ReviewAdmission{
		Task: t.ID, Verdict: a.Verdict, Reviewer: reviewer, Final: final, Hub: hubActing(ctx), Closes: byAgent,
		OpenSupervised: t.DoneAt == nil && (t.Supervision != nil || a.lead != nil), PendingCloseout: closeout,
	})
	if err != nil || acknowledgement != "" {
		return acknowledgement, err
	}
	if t.IsConcern() && t.DoneAt == nil && !submit && (a.Verdict == reviewAccepted || a.Verdict == reviewCancelled) {
		return "", concernOpen(t.ID)
	}
	specVerdict := a.Verdict == reviewRework || a.Verdict == reviewAccepted
	if specVerdict {
		if err := s.specReviewError(ctx, t, self, nil); err != nil {
			return "", err
		}
	}
	cfg := s.settings(ctx)
	reviewerRef := s.ownerInputRef(cfg.mainRouteMachine(), self)
	verifier, _ := ownerfence.ObserverOf(ctx)
	if a.lead != nil {
		reviewerRef = verifier
	}
	if a.Verdict == reviewVerified {
		return s.recordCriterionVerification(ctx, t, a, verifier, self, allowed)
	}
	if specVerdict {
		if err := s.reviewOwnerInput(ctx, t, reviewerRef); err != nil {
			return "", err
		}
	}
	if a.Verdict == reviewAccepted {
		if err := alreadyAccepted(ctx, t); err != nil {
			return "", err
		}
	}
	if lead, ok := todoSupervisorAgent(t); ok && (a.Verdict == reviewAccepted || cannot) && t.DoneAt == nil {
		if open := s.openLeaderWorkers(t); len(open) > 0 { // Main closes the pieces first
			ids := make([]string, 0, len(open))
			for _, w := range open {
				ids = append(ids, w.ID)
			}
			return "", fmt.Errorf("to-do %s has %d open worker(s) (%s): close them first, then accept it (its supervisor is %s)", t.ID, len(open), strings.Join(ids, ", "), lead.SessionID)
		}
	}
	if err := supervision.CheckPredecessors(t.ID, park.After, func(id string) bool { _, ok := s.todoNow(id); return ok }); err != nil {
		return "", err
	}
	if park.RoomID != "" {
		if !isMain {
			return "", errors.New("wait.room_id is only available to Main")
		}
		park.RoomSeq, park.RoomLine, err = s.rooms.WaitCursor(ctx, park.RoomID, self)
		if err != nil {
			return "", fmt.Errorf("wait.room_id: %w", err)
		}
	}
	if e := park.Evidence; a.Verdict == reviewParked && e != nil && e.URL != "" && supervision.PersonaLink(e.URL, s.webBase(ctx)) {
		return "", supervision.WaitRefused(t.ID, "", a.lead != nil)
	}
	reopen := hubClosedTask(&t) && a.Verdict == reviewRework
	if t.DoneAt != nil && !reopen && (a.Verdict == reviewRework || a.Verdict == reviewParked || cannot) {
		if cannot && t.DoneBy == managerstore.DoneByCancelled && t.DoneReason == clip(oneLine(a.Reason), 80) {
			return fmt.Sprintf("Task %s (%q) was already closed as unable to complete. %s", t.ID, t.Title, t.DoneReason) + terminalCleanupWords(devicewire.TaskTerminalSkipped), nil
		}
		return "", fmt.Errorf("task %s is done already (%s): hand out a new task for what is left", t.ID, cmp.Or(t.DoneReason, "closed"))
	}
	if t.FailedStart() && (a.Verdict == reviewRework || a.Verdict == reviewParked) {
		return "", fmt.Errorf("task %s did not start (%s): start it again with task_plan todo_id, or close it", t.ID, clip(oneLine(t.StartError), 80))
	}
	var member string
	var rework *supervision.TaskHandoff
	if a.Verdict == reviewRework {
		if member, err = s.memberFor(t, a.Member); err != nil {
			return "", err
		}
		target, _ := workerAgent(onlyMember(t, member))
		rework = &supervision.TaskHandoff{Session: member, Machine: target.MachineID}
	}

	if t.DoneAt != nil && t.DoneBy == managerstore.DoneByReview && a.Verdict == reviewAccepted {
		plan, _, _ := s.taskTerminalPlan(ctx, t)
		if plan.CloseTabOnAccept || plan.TerminalCleanup != "" {
			s.sendsAccepted(ctx, t.ID, time.Now())
			return fmt.Sprintf("Task %s (%q) is already accepted and closed.", t.ID, t.Title) + terminalCleanupWords(terminalCleanupStatus(plan)), nil
		}
	}
	var current []string
	if t.Supervision != nil {
		current = t.Supervision.DoneWhen
	}
	if a.Verdict == reviewRework && len(current) == 1 && len(a.Checks) == 0 {
		a.Checks = []ReviewCheck{{Number: 1}}
	}
	var byNumber bool
	if a.Checks, a.Verification, byNumber, err = criteria.ResolveReview(current, a.Checks, a.Verification, time.Now()); err != nil {
		return "", err
	}
	var inherited *TaskReview
	if final && a.Verdict == reviewAccepted && t.AwaitingMain() && t.Supervision.Control.Closeout.PR == t.PRURL {
		inherited = t.Supervision.LastReview()
		v := t.Supervision
		a.Checks, a.Verification = criteria.Inherit(v.DoneWhen, inherited.Checks, v.CriterionEvidence, a.Checks, a.Verification)
		a.handoff = s.closeoutHandoff(*inherited)
		a.AlsoDone = append(slices.Clone(v.Control.Closeout.AlsoDone), a.AlsoDone...)
	}
	verification, err := s.criterionVerification(t, t.Supervision, a, verifier)
	if err != nil {
		return "", err
	}
	checks := criteria.ReviewEvidence(verification.Checks)
	verdict, note := a.Verdict, a.Note
	waiting := func(cur Todo) error { return todoAcceptanceWait(cur, a, reviewer, cfg.Main) }
	deliveryNote := ""
	if verdict == reviewAccepted { // Both independent verification and final acceptance must pass the same gates.
		if a.Outcome != outcomeCannot && t.DoneAt == nil {
			open, err := s.decisions.OpenQuestionFor(ctx, t.ID)
			if err != nil {
				return "", fmt.Errorf("check the owner's task decisions: %w", err)
			}
			if open {
				return "", acceptance.WaitForOwner(t.ID)
			}
		}
		if err := waiting(t); err != nil {
			return "", err
		}
		if t.Supervision != nil && a.Outcome != outcomeCannot {
			for _, worker := range s.taskAgents(ctx, t) {
				if supervision.LiveSession(worker) {
					if _, ok := s.reportedTurn(t, worker, s.workerTurnKey(t, worker)); !ok {
						return "", fmt.Errorf("task %s: wait for running worker %s to report completion with report_to_supervisor(kind=done) before accepting", t.ID, worker.SessionID)
					}
				}
			}
			if err := criteria.Complete(t.Supervision.DoneWhen, verification.Checks); err != nil {
				return "", err
			}
		}
		if deliveryNote, err = s.acceptedDeliveryError(ctx, t, a.Outcome); err != nil {
			return "", err
		}
	}
	if submit {
		verdict = supervision.MainCloseout
		criteria.OrderChecks(current, checks)
	}
	if err := s.hooks(ctx).Check(ctx, hookwire.TaskReviewed, hookwire.SessionContext{SessionID: self, TodoID: t.ID},
		map[string]any{"verdict": verdict, "outcome": a.Outcome, "checks": checks, "note": note}).Err(); err != nil {
		return "", err
	}
	// A parent can receive its first ledger when a supervisor submits it or Main reviews it.
	ledger := t.Supervision != nil || byAgent || submit || isMain && verdict == reviewAccepted || verdict == reviewParked
	if t.Supervision == nil && verdict == reviewRework {
		return "", fmt.Errorf("task %s is not supervised: send what is missing to its agent with agent_send, or ask the user in your answer", t.ID)
	}
	if verdict == reviewParked && a.lead == nil && s.agentSupervised(t) && t.Supervision.SupervisorSource != autosupervise.Auto {
		// For manually delegated workers only the current supervisor may park them.
		return "", fmt.Errorf("task %s is supervised by a task leader agent: parking applies to tasks a conversation supervises", t.ID)
	}
	if r := pendingRework(t); r != nil && verdict != reviewAccepted && verdict != reviewCancelled {
		// Authority was checked above. A handover does not change the worker input.
		sameRequest := rework != nil && r.Note == note && slices.Equal(r.Checks, checks)
		sameMember := sameRequest && r.Handoff.Session == member && r.Handoff.Machine == rework.Machine
		confirmed, err := s.reconcileRework(ctx, t, r)
		if err == errReworkLaunch {
			// An explicit retry can settle even after automatic seat checks expired.
			s.settleTaskSeat(ctx, t.ID)
			current, _ := s.todoNow(t.ID)
			confirmed = reworkConfirmed(current.Supervision, r.Handoff.ID)
		}
		if err != nil && !confirmed {
			return "", err
		}
		if confirmed {
			t, _ = s.todoNow(t.ID)
			if sameMember || sameRequest && t.Supervision.LastReview().Handoff.Session == member {
				return reworkResult(t, "confirmed"), nil
			}
		} else if sameMember {
			return s.deliverRework(ctx, self, t)
		} else {
			return "", fmt.Errorf("task %s has an unconfirmed rework for %s. Retry that delivery before another verdict", t.ID, r.Handoff.Session)
		}
	}
	if rework != nil {
		rework.ID = newTurnID()
	}
	running := false
	judgedDone := false                 // it was waiting for review: the judge had found it done
	var ruledOn supervision.VerdictTurn // the worker turn a supervisor Agent's verdict speaks of
	var criteriaErr, stale error
	var v Supervision
	var receipts []supervision.DeliveryReceipt
	var question *supervision.Escalation
	var asked, approvedAbove, reopened bool
	// A final verdict and the close it gives are one write; what comes of the close waits until the verdict is reported.
	var follow func(context.Context)
	closes := (verdict == reviewAccepted || verdict == reviewCancelled) && t.DoneAt == nil
	reason := cmp.Or(clip(oneLine(note), 80), "验收通过")
	if verdict == reviewCancelled && !cannot {
		reason = "取消：" + cmp.Or(clip(oneLine(note), 80), "不做了")
	}
	if !ledger && closes {
		if follow, err = s.writeClose(ctx, t.ID, reviewClose(false, reason), allowed); err != nil {
			return "", err
		}
	}
	if ledger {
		var parkEffect *supervision.ReviewPark
		if verdict == reviewParked {
			parkEffect = &supervision.ReviewPark{At: park.Until, Reason: park.Reason, On: park.WaitingOn, After: park.After, Gate: park.Gate, Agents: s.taskAgents(ctx, t)}
			running = parkEffect.Running()
		}
		guard := s.acceptGuard(ctx, t, a, waiting, &stale)
		if specVerdict {
			guard = s.specReviewGuard(ctx, t, self, reviewerRef, guard, &stale)
		}
		check := guard
		var reviewTodo Todo
		guard = func(current Todo) bool {
			if verdict == reviewRework {
				if (reopen && (current.DoneAt == nil || !current.DoneAt.Equal(*t.DoneAt))) || (!reopen && current.DoneAt != nil) {
					stale = managerstore.ErrTodoChanged
					return false
				}
				if reopen {
					for _, agent := range current.Agents {
						if agent.Active() && s.activeTodoOf(agent.MachineID, agent.SessionID) != "" {
							stale = managerstore.ErrTodoAgentAssigned
							return false
						}
					}
				}
			}
			if !allowed(current) || final && !s.isMain(ctx, self) && !s.ownsTodo(ctx, self, current, true) {
				stale = errors.New("review authority changed; read todo_get again")
				return false
			}
			if (submit || byAgent || inherited != nil) && current.PRURL != t.PRURL {
				stale = errors.New("delivery changed during review; check the current task")
				return false
			}
			if inherited != nil && (!current.AwaitingMain() || !current.Supervision.LastReview().At.Equal(inherited.At)) {
				stale = criteria.ErrChanged
				return false
			}
			if byAgent && s.ownerWaits(current) {
				stale = errors.New("the task changed during review; read todo_get and review it again")
				return false
			}
			reviewTodo = current
			return check == nil || check(current)
		}
		receipts = s.supervise.runs.AppliedReceipts(s.sessionKey(reviewerRef.Machine, reviewerRef.Session), t.ID)
		if machine, session, ok := parseLeaderRef(self); ok {
			receipts = s.supervise.runs.AppliedReceipts(s.sessionKey(machine, session), t.ID)
		}
		covered := s.reviewedTurn(ctx, onlyMember(t, member))
		if a.lead != nil {
			ruledOn = s.verdictTurn(t, a.lead.SessionID)
		}
		change := func(v *Supervision) bool {
			if byNumber && !slices.Equal(v.DoneWhen, current) {
				criteriaErr = criteria.ErrChanged
				return false
			}
			if verdict == reviewRework {
				if reopen {
					v.Reopen(time.Now().UTC())
				}
				open, _ := openTodoEscalation(reviewTodo)
				switch {
				case a.ApproveQuestion != "":
					if !supervision.CanAnswerRework(open, reviewer, cfg.Main) ||
						a.ApproveQuestion != todorecord.QuestionKey(t.ID, open.At) ||
						!supervision.GrantRework(v.Round, &v.Control.ReworkLimit, open) {
						criteriaErr = errors.New("the rework approval does not match a question you can answer; read todo_get again")
						return false
					}
					approvedAbove = true
				case !supervision.ReworkAvailable(v.Round, v.Control.ReworkLimit):
					question = open
					if open != nil && open.ReworkRound != 0 {
						return false
					}
					question = s.newReworkQuestion(cfg, reviewTodo, self, note, v.Round, open)
					v.Escalation, asked = question, true
					v.Control.MarkProcessed(v.Supervisor, v.Revision, receipts)
					return true
				}
			}
			if verdict == reviewParked {
				var question string
				if open, _ := openTodoEscalation(t); open != nil && !(park.RoomID != "" && open.Kind == "blocked") {
					question = t.ID
				}
				criteriaErr = supervision.ReviewParkError(t.ID, question, a.lead != nil, park.After)
				if criteriaErr != nil {
					return false
				}
				if v.Escalation != nil && v.Escalation.ReworkRound == 0 {
					v.Escalation = nil // an escalation from an earlier assignment no longer applies
				}
			}
			if a.Verdict == reviewAccepted && a.Outcome != outcomeCannot {
				if criteriaErr = s.applyAcceptanceEvidence(t, v, a, verifier, verification); criteriaErr != nil {
					return false
				}
			}
			judgedDone = v.State == reviewPending
			if a.lead != nil && v.Supervisor == "" {
				v.Supervise(self, autosupervise.Auto, cfg.Main)
			} else if final && !approvedAbove && !s.isLeaderRef(v.Supervisor) {
				v.Supervisor = self // the main conversation takes over an old main conversation's task, not a task leader's
			} else if v.Supervisor == "" {
				v.Supervisor = cmp.Or(t.Origin, self)
				if submit {
					v.Supervisor = cfg.Main
				}
			}
			state := supervision.ReviewState{State: v.State, CheckNote: v.CheckNote, NextCheckAt: v.NextCheckAt,
				Supervisor: v.Supervisor, Round: v.Round, Reviews: v.Reviews, Control: v.Control}
			at := s.supervisionFlow.ApplyReview(&state, supervision.ReviewEffect{
				Verdict: verdict, Note: note, By: reviewBy, Reviewer: reviewer, Checks: checks,
				Covered: covered, Receipts: receipts, Revision: v.Revision, SpecRevision: v.SpecRev,
				Park: parkEffect, Rework: rework, CloseoutPR: t.PRURL, AlsoDone: a.AlsoDone,
			})
			applyReviewChecks(v, checks, at, by)
			v.State, v.CheckNote, v.NextCheckAt = state.State, state.CheckNote, state.NextCheckAt
			v.Round, v.Reviews, v.Control = state.Round, state.Reviews, state.Control
			if verdict != reviewParked {
				v.Escalation = nil
			}
			return true
		}
		if closes {
			v, follow, err = s.closeByReview(ctx, t.ID, reviewClose(verdict == reviewAccepted, reason), guard, change)
		} else if reopen {
			release, restoreErr := s.prepareTaskReopen(ctx, onlyMember(t, member))
			if restoreErr != nil {
				return "", restoreErr
			}
			unlock := s.lockTodoLedger()
			v, reopened, err = s.writeSupervisionChange(ctx, t.ID, time.Now().UTC(), guard, change, ledgerWrite{reopen: true})
			unlock()
			release()
		} else {
			v, _, err = s.updateSupervisionGuarded(ctx, t.ID, guard, change)
		}
	}
	if err != nil || stale != nil {
		return "", cmp.Or(err, stale)
	}
	if criteriaErr != nil {
		return "", criteriaErr
	}
	s.retireReviewedPending(t.ID, v.Control, receipts)
	if reopened {
		t, _ = s.todoNow(t.ID)
		s.linksChanged(ctx)
		s.resetWakes(ctx, t.ID)
		s.wakeAbove(ctx, t, self)
	}
	if question != nil {
		if asked {
			s.superviseNote(ctx, t, BriefEvent{By: reviewer, Act: uplink.ActEscalate, Change: note, Why: upReportQuestion})
			if a.lead != nil {
				s.noteVerdictTurn(t.ID, a.lead.SessionID, upReportQuestion, ruledOn)
			}
			s.supervise.runs.NoteEffect(reviewerRef.Session, t.ID, supervision.RunSummary{Action: supervision.EffectQuestion}, question.At)
		}
		return s.sendReworkQuestion(ctx, t.ID, question)
	}
	if closes && follow == nil {
		return "", fmt.Errorf("task %s was closed or changed meanwhile, so this review closed nothing: read it again with todo_get", t.ID)
	}
	if ledger && a.lead != nil && !hubActing(ctx) {
		s.noteVerdictTurn(t.ID, a.lead.SessionID, verdict, ruledOn)
	}
	if running { // no review records it
		s.supervise.runs.NoteLook(reviewerRef.Session, t.ID, todorecord.Look{Says: park.Reason, Until: park.Until})
		return fmt.Sprintf("Task %s (%q) keeps running (an Agent still works on it; a wait naming its outside with label, actor or link parks it); next check at %s.", t.ID, t.Title, park.Until.In(s.location(ctx)).Format(toolTimeLayout)), nil
	}
	if a.Verdict == reviewRework { // after the judge's done, a wrong "done" in the work stats (agents_work_wrong_done.go)
		s.workEvent("", "", reviewReworkEvent, map[string]any{"todo": t.ID, "judged_done": judgedDone})
	}
	if a.lead != nil {
		s.leaderTaskReviewed(ctx, *a.lead, t.ID, verdict, v)
	} else if verdict != reviewAccepted { // by the reviewer's model and effort; an acceptance once it closed the task (below)
		s.taskReviewed(ctx, self, t.ID, verdict, v)
	}
	if verdict == reviewRework || cannot {
		s.setTaskStageKind(ctx, t.ID, "unverified", "", "", false)
	}
	// How it ended against what was asked (task_brief_result.go): each criterion of the brief, as scope changes left them.
	var result *BriefResult
	if verdict == reviewAccepted || verdict == reviewCancelled {
		result = s.recordBriefResult(ctx, t, checks, a.AlsoDone, "", verdict)
	}
	body := reviewFeedBody{Title: t.Title, Verdict: verdict, Round: v.Round, Note: note, Checks: checks, Result: result}
	if verdict == reviewRework {
		body.Round = v.LastReview().Round
	}
	if verdict == reviewParked { // what it waits for is what the line says; an older app shows it as the note
		body.Note, body.Until, body.WaitingOn = cmp.Or(note, park.Reason), park.Until, park.WaitingOn
	}
	if hubActing(ctx) {
		body.By = reviewerHub
	}
	feedOwner := t.Origin
	if feedOwner == "" && isMain {
		feedOwner = self
	} else if feedOwner == "" { // a supervisor Agent's verdict on a to-do made by hand
		feedOwner = s.conversationAbove(ctx, t)
	}
	_, _ = s.appendFeed(ctx, feedOwner, feedReview, t.ID, body)
	if submit {
		s.queueSignal(s.mainCloseoutSignal(ctx, Todo{ID: t.ID, Supervision: &v}, *v.LastReview()))
		return prompts.RenderTaskReviewCloseout(prompts.TaskReviewCloseout{ID: t.ID, Owner: settles.Owner}) + deliveryNote, nil
	}
	conclusion := conclusionInput{Outcome: cmp.Or(a.Outcome, outcomeDone), Reason: a.Reason, Note: note, Checks: checks, Member: a.Member}
	switch verdict {
	case reviewAccepted, reviewCancelled:
		carded, acceptedHere := false, false
		if follow != nil {
			follow(supervision.WithSpecEditor(ctx, self))
		}
		// A failed start never ran: its review closes it without inventing completion effects.
		if follow != nil && !t.FailedStart() {
			if acceptedHere = verdict == reviewAccepted; acceptedHere && !byAgent { // accepted and closed (availability_supervision.go)
				s.taskReviewed(ctx, self, t.ID, verdict, v)
			}
			if byAgent {
				s.dropTaskReport(t.ID)
			} else if cannot || ledger && acceptedHere {
				// The conclusion is the one push about it: its card, not a line in the task report (#1226).
				s.dropTaskReport(t.ID)
				if cur, ok := s.todoNow(t.ID); ok {
					conclusion.Verified = !cannot && supervisorVerified(cur) && !s.keepOwnerConfirmation(cur)
					carded = s.askConclusion(ctx, cur, conclusion)
				}
			} else {
				s.taskClosedReport(t, reason) // the bot's task report says it is closed, as for the judge's (reports.go)
			}
		}
		if verdict == reviewCancelled {
			if cannot {
				return fmt.Sprintf("Task %s (%q) is closed as unable to complete. %s", t.ID, t.Title, a.Reason) + terminalCleanupWords(devicewire.TaskTerminalSkipped) + briefResultWords(result), nil
			}
			return prompts.RenderTaskReviewCancelled(t.ID, t.Title), nil
		}
		s.sendsAccepted(ctx, t.ID, time.Now()) // what was sent its agent before is answered: closed already, too (#7539)
		if acceptedHere {
			s.watchDelivery(ctx, t) // its open requests outlive it (artifactwatch)
		}
		cleanup := s.finishTaskTerminal(ctx, t, acceptedHere && (final || byAgent))
		against := terminalCleanupWords(cleanup) + briefResultWords(result) + deliveryNote
		if _, worked := workerAgent(t); worked {
			against += prompts.RenderTaskReviewReuse(t.ID)
		}
		if inherited != nil {
			against += supervision.CloseoutSummary(*inherited)
		}
		if gaps := unsettledBriefCriteria(result); len(gaps) > 0 {
			against += " You accepted it with criteria of its brief not shown met: if one no longer applies, say so with todo_update before accepting next time."
		}
		if ledger {
			// Checked by the supervisor: its "Please verify" is passed, not left for the owner to press (#3240).
			if ok, err := s.verifyBySupervisor(ctx, t.ID); err != nil {
				s.logf("task %s: supervisor verify: %v", t.ID, err)
			} else if ok && !byAgent {
				return fmt.Sprintf("Task %s (%q) is accepted and closed, and marked verified by you: its \"Please verify\" card now says so and the "+
					"user is not asked to pass it. Tell the user the result in a line only if "+
					"they are waiting for it.", t.ID, t.Title) + against, nil
			}
		}
		if byAgent {
			return prompts.RenderTaskReviewCloseout(prompts.TaskReviewCloseout{ID: t.ID, Closed: true}) + against, nil
		}
		if carded {
			return fmt.Sprintf("Task %s (%q) is accepted and closed. Its conclusion card (the verdict, "+
				"why in a sentence, the link) went to the user in Lark, marked checked by you (nothing waits for them): do not push the result again.", t.ID, t.Title) + against, nil
		}
		return fmt.Sprintf("Task %s (%q) is accepted and closed. Tell the user the result in a line or two "+
			"if they are waiting for it.", t.ID, t.Title) + against, nil
	case reviewParked:
		early := supervision.PredecessorCheck(park.After)
		if park.RoomID != "" {
			early = ", or sooner on a new peer message in " + park.RoomID
		}
		return fmt.Sprintf("Task %s (%q) will be checked at %s%s.", t.ID, t.Title, park.Until.In(s.location(ctx)).Format(toolTimeLayout), early), nil
	}
	t.Supervision = &v
	return s.deliverRework(ctx, self, t)
}

func pendingRework(t Todo) *TaskReview {
	v := t.Supervision
	if r := v.LastReview(); t.DoneAt == nil && r != nil && r.Verdict == reviewRework && r.Handoff != nil && r.Round == v.Round+1 &&
		(t.ReopenedAt == nil || !r.At.Before(*t.ReopenedAt)) {
		return r
	}
	return nil
}

func reworkConfirmed(v *Supervision, input string) bool {
	r := v.LastReview()
	return r != nil && r.Handoff != nil && r.Handoff.ID == input && r.Round == v.Round
}

// confirmRework spends the reserved round once, on the actual recipient.
// A replacement's creation receipt is committed before its reservation is released.
func (s *Service) confirmRework(ctx context.Context, id, input string, agent proto.Session) error {
	v, changed, err := s.updateSupervisionGuarded(context.WithoutCancel(ctx), id, func(t Todo) bool {
		r := pendingRework(t)
		return r != nil && r.Handoff.ID == input
	}, func(v *Supervision) bool {
		r := v.LastReview()
		r.Handoff.Machine, r.Handoff.Session = agent.MachineID, agent.SessionID
		v.Round = r.Round
		return true
	})
	if err != nil {
		return err
	}
	if !reworkConfirmed(&v, input) {
		return managerstore.ErrTodoChanged
	}
	if changed {
		current, _ := s.todoNow(id)
		s.reworkMember(ctx, current, agent.SessionID)
	}
	return nil
}

var errReworkLaunch = i18n.Err("assistant-tasks.route_waited_unconfirmed")

// reconcileRework checks the receipt owned by the launch or the original
// worker. An open launch must settle before another input can be admitted.
func (s *Service) reconcileRework(ctx context.Context, t Todo, r *TaskReview) (bool, error) {
	h := r.Handoff
	ctx, cancel := context.WithTimeout(ctx, agentStartListTimeout)
	defer cancel()
	launch, err := s.taskWorkflow.SeatLaunch(ctx, t.ID)
	if err != nil {
		return false, err
	}
	if launch.Agent.SessionID != "" {
		// The seat settlement pass owns this receipt. Loading the ledger can run
		// inside snapshot publication, which linking a replacement also requires.
		return false, errReworkLaunch
	}
	if state, err := s.sessionDriver(h.Machine).InspectReceipt(ctx, h.Session, h.ID); err == nil && state == proto.EchoSeen {
		err := s.confirmRework(ctx, t.ID, h.ID, proto.Session{MachineID: h.Machine, SessionID: h.Session})
		return err == nil, err
	}
	return false, nil
}

func (s *Service) deliverRework(ctx context.Context, self string, t Todo) (string, error) {
	r := t.Supervision.LastReview()
	text := prompts.RenderSuperviseRework(prompts.SuperviseRework{Round: r.Round, Checks: reworkChecks(r.Checks), Note: r.Note})
	sent, err := s.sendToMember(agentguard.WithFeedConversation(ctx, self), t, r.Handoff.Session, text, seatReplace)
	if err != nil {
		current, _ := s.todoNow(t.ID)
		if reworkConfirmed(current.Supervision, r.Handoff.ID) {
			s.logf("task %s: after rework confirmation: %v", t.ID, err)
			return reworkResult(current, "confirmed"), nil
		}
		return "", fmt.Errorf("rework delivery for task %s is unconfirmed: %w (repeat task_review to retry the same delivery)", t.ID, err)
	}
	return reworkResult(t, sent), nil
}

func reworkResult(t Todo, sent string) string {
	hint := ""
	if repeated := supervision.RepeatedCriteria(t.Supervision.Reviews); len(repeated) > 0 {
		hint = prompts.RenderReworkHint(repeated)
	}
	return fmt.Sprintf("Rework round %d of task %s (%q) is %s. When the agent stops again you get a supervision message to review it again.", t.Supervision.LastReview().Round, t.ID, t.Title, sent) + hint
}

func (s *Service) newReworkQuestion(cfg Settings, t Todo, self, gaps string, round int, previous *supervision.Escalation) *supervision.Escalation {
	from := t.Supervision.Supervisor
	if lead, seated := todoSupervisorAgent(t); seated {
		from = leaderRef(lead.MachineID, lead.SessionID)
	}
	to := ""
	if self != cfg.Main {
		to = s.conversationAboveIn(cfg, t)
		if to == self {
			to = cfg.Main
		}
	}
	var earlier string
	if previous != nil {
		earlier = cmp.Or(previous.Body, previous.Text)
	}
	at := time.Now().UTC()
	body := prompts.RenderReworkQuestion(prompts.ReworkQuestion{
		Task: t.ID, Round: round, More: supervision.ReworkBatch, Gaps: gaps, Earlier: earlier,
		Question: todorecord.QuestionKey(t.ID, at),
	})
	e := supervision.Escalate(upReportQuestion, body, from, at)
	e.Text = clip(oneLine(gaps+"\n"+earlier), supervision.EscalationTextMost)
	e.ReworkRound, e.ReplyTo = round, to
	return e
}

func (s *Service) sendReworkQuestion(ctx context.Context, todo string, e *supervision.Escalation) (string, error) {
	if e.ReplyTo != "" {
		machine, session, _ := parseLeaderRef(e.From)
		err := s.queueSignal(superviseSignal{Todo: todo, Kind: sigWorkerInput, Report: upReportQuestion, SupervisorUp: true,
			To: e.ReplyTo, Key: todorecord.QuestionKey(todo, e.At), At: e.At, Machine: machine, Session: session,
			Detail: e.Body, SourcePermission: devicewire.SourcePermissionFrom(ctx)})
		if err != nil {
			return "", fmt.Errorf("recorded the rework question for task %s but could not queue it: %w", todo, err)
		}
		return fmt.Sprintf("Task %s is at round %d. The question %s is queued for the conversation above. Approval through task_review grants %d more rounds on this task.", todo, e.ReworkRound, todorecord.QuestionKey(todo, e.At), supervision.ReworkBatch), nil
	}
	return s.askReworkOwner(ctx, todo, e)
}

func (s *Service) askReworkOwner(ctx context.Context, todo string, e *supervision.Escalation) (string, error) {
	if e.ReplyTo != "" {
		v, moved, err := s.updateSupervisionGuarded(ctx, todo, func(current Todo) bool {
			q, _ := openTodoEscalation(current)
			return q != nil && q.At.Equal(e.At)
		}, func(v *Supervision) bool {
			v.Escalation.ReplyTo = ""
			return true
		})
		if err != nil {
			return "", err
		}
		if !moved {
			return "", fmt.Errorf("the rework question for task %s changed; read todo_get again", todo)
		}
		e = v.Escalation
	}
	lang := s.lang(ctx)
	args := i18n.Args{"more": supervision.ReworkBatch}
	question := i18n.T(lang, "assistant-tasks.rework_question_title", args)
	approve := i18n.T(lang, "assistant-tasks.rework_question_recommend", args)
	decline := i18n.T(lang, "assistant-tasks.rework_question_decline")
	summary := i18n.T(lang, "assistant-tasks.rework_question_context", i18n.Args{"gaps": e.Text})
	in := decisions.OpenQuestion(todo, e.At, summary, question, approve, []string{approve, decline})
	in.ResumePolicy = decisions.ResumeWakeMain
	res, err := s.decisions.Ask(ctx, in)
	if err != nil {
		return "", fmt.Errorf("recorded the rework question for task %s: its decision card could not be queued: %w", todo, err)
	}
	return prompts.RenderDecisionQueued(prompts.DecisionQueued{ID: res.Decision.ID, Todo: todo, Created: res.Created}), nil
}

// restoreReworkQuestions reconciles worker receipts and restores open budget questions.
func (s *Service) restoreReworkQuestions(ctx context.Context) {
	tasks := s.openTodos(ctx, func(t *Todo) bool {
		return pendingRework(*t) != nil || t.Supervision != nil && t.Supervision.Escalation != nil && t.Supervision.Escalation.ReworkRound != 0
	})
	for _, t := range tasks {
		if r := pendingRework(t); r != nil {
			if confirmed, err := s.reconcileRework(ctx, t, r); err != nil {
				s.logf("task %s: restore rework receipt: %v", t.ID, err)
			} else if !confirmed {
				h := r.Handoff
				s.signal(superviseSignal{Todo: t.ID, Kind: sigWorkerFault, FaultKind: supervision.FaultTaskStalled, Key: h.ID,
					Machine: h.Machine, Session: h.Session, Detail: r.Note})
			}
		}
		if q, _ := openTodoEscalation(t); q != nil && q.ReworkRound != 0 {
			if _, err := s.sendReworkQuestion(ctx, t.ID, q); err != nil {
				s.logf("task %s: restore rework question: %v", t.ID, err)
			}
		}
	}
}

func reworkChecks(list []ReviewCheck) []prompts.SuperviseCheck {
	out := make([]prompts.SuperviseCheck, 0, len(list))
	for _, c := range list {
		out = append(out, prompts.SuperviseCheck{Criterion: c.Criterion, Met: c.Met, Evidence: c.Evidence})
	}
	return out
}

// feedReview is a review in the conversation's feed: ref the todo id, body reviewFeedBody.
const feedReview = "review"

type reviewFeedBody struct {
	Title   string        `json:"title"`
	Verdict string        `json:"verdict"`
	Round   int           `json:"round,omitempty"`
	Note    string        `json:"note,omitempty"`
	Checks  []ReviewCheck `json:"checks,omitempty"`
	// By identifies the automatic reviewer when there was one.
	By string `json:"by,omitempty"`
	// A parked review's (parked.go): until when it waits and on what kind of thing; Note says for what.
	Until     time.Time `json:"until,omitzero"`
	WaitingOn string    `json:"waiting_on,omitempty"`
	// Result: an accepted or cancelled review against the task's brief (task_brief_result.go): each criterion met,
	// not_met, unchecked or dropped, then what was done beyond it.
	Result *BriefResult `json:"result,omitempty"`
}

// reviewClose is the close a final verdict gives.
func reviewClose(accepted bool, reason string) managerstore.Close {
	if accepted {
		return managerstore.Close{By: managerstore.DoneByReview, Reason: reason}
	}
	return managerstore.Close{By: managerstore.DoneByCancelled, Reason: reason}
}

// pickTaskAgent is the agent of a task that most needs what is sent to it: one waiting for the user, then working,
// then done unseen, then the latest.
func pickTaskAgent(agents []proto.Session) proto.Session {
	rank := map[string]int{proto.StateNeedsYou: 0, proto.StateWorking: 1, proto.StateUnread: 2}
	list := slices.Clone(agents)
	sort.SliceStable(list, func(i, j int) bool {
		ri, ok := rank[list[i].State]
		if !ok {
			ri = 3
		}
		rj, ok := rank[list[j].State]
		if !ok {
			rj = 3
		}
		if ri != rj {
			return ri < rj
		}
		return list[i].UpdatedAt.After(list[j].UpdatedAt)
	})
	return list[0]
}

// sendToTask sends text to task t's agent (pickTaskAgent) and keeps it in the conversation's feed as Persona's
// (routedFromAssistant); an agent closed after a stretch of work is resumed first (that can take minutes: it goes on in
// the background). What it says about it: "sent to the agent" or "being sent".
func (s *Service) sendToTask(ctx context.Context, t Todo, text string) (string, error) {
	res, err := s.deliverTaskInput(ctx, t, text, false, seatDeliver, "", nil)
	if err != nil {
		return "", err
	}
	return res.Content[0].Text, nil
}

func (s *Service) sendToMember(ctx context.Context, t Todo, member, text string, mode taskSeatMode) (string, error) {
	var inputID string
	if mode == seatReplace {
		inputID = t.Supervision.LastReview().Handoff.ID
	}
	res, err := s.deliverTaskInput(withMember(ctx, member), onlyMember(t, member), text, inputID != "", mode, inputID, nil)
	if err != nil {
		return "", err
	}
	return res.Content[0].Text, nil
}

func (s *Service) sendTaskInput(ctx context.Context, t Todo, text string, wait, rework bool, inputID string, binding *proto.LaunchBinding) (proto.ToolResult, error) {
	mode := seatDeliver
	if rework {
		mode = seatResume
	}
	return s.deliverTaskInput(ctx, t, text, wait, mode, inputID, binding)
}

func (s *Service) deliverTaskInput(ctx context.Context, t Todo, text string, wait bool, mode taskSeatMode, inputID string, binding *proto.LaunchBinding) (proto.ToolResult, error) {
	if _, err := s.forMember(ctx, t); err != nil {
		return proto.ToolResult{}, err
	}
	var sent proto.ToolResult
	guard := func(current Todo) bool {
		if mode == seatReplace {
			r := pendingRework(current)
			if r == nil || r.Handoff.ID != inputID {
				return false
			}
		}
		return current.DoneAt == nil && sameSeatRound(t, current)
	}
	result, err := s.seat(ctx, t, taskSeatRequest{text: text, inputID: inputID, binding: binding, mode: mode, guard: guard, why: "rework of this task",
		forOwner: mode == seatReplace && s.isMain(ctx, agentguard.FeedConversationOf(ctx)),
		send: func(ctx context.Context, c proto.Session) error {
			var err error
			sent, err = s.sendTaskInputTo(ctx, t, c, text, wait, inputID, binding)
			return err
		},
	})
	if len(sent.Content) == 0 {
		sent = result.receipt
	}
	if err != nil {
		return sent, err
	}
	c := result.agent
	if mode == seatReplace && !result.new {
		if err := s.confirmRework(ctx, t.ID, inputID, c); err != nil {
			return sent, err
		}
	}
	if len(sent.Content) != 0 && len(result.receipt.Content) == 0 {
		return sent, nil
	}
	message := "sent to the agent after resuming it"
	if result.new {
		message = "sent to the new agent on the same task"
	}
	sup := ""
	if t.Supervision != nil {
		sup = t.Supervision.Supervisor
	}
	observerRef := ""
	if observer, ok := ownerfence.ObserverOf(ctx); ok {
		observerRef = leaderRef(observer.Machine, observer.Session)
	}
	_, err = s.appendFeed(ctx, agentguard.RoutedFeedTarget(t.Origin, sup, agentguard.FeedConversationOf(ctx), observerRef), feedRouted, t.ID,
		map[string]string{"text": text, "from": routedFromAssistant, "machine_id": c.MachineID, "session_id": c.SessionID})
	if len(sent.Content) != 0 {
		return sent, err
	}
	return toolreg.WorkResult(message, agents.AgentSendReceipt(c, inputID, "delivered", t.ID), err)
}

func sameSeatRound(before, current Todo) bool {
	if before.ReopenedAt == nil || current.ReopenedAt == nil {
		return before.ReopenedAt == nil && current.ReopenedAt == nil
	}
	return before.ReopenedAt.Equal(*current.ReopenedAt)
}

func (s *Service) sendTaskInputTo(ctx context.Context, t Todo, c proto.Session, text string, wait bool, inputID string, binding *proto.LaunchBinding) (proto.ToolResult, error) {
	observerRef := ""
	if supervisor, ok := ownerfence.ObserverOf(ctx); ok {
		observerRef = leaderRef(supervisor.Machine, supervisor.Session)
		var err error
		ctx, err = s.supervisoryAction(ctx, supervisor.Machine, supervisor.Session, c.MachineID, c.SessionID)
		if err != nil {
			return proto.ToolResult{}, err
		}
	}
	receipt := func(text, delivery string, err error) (proto.ToolResult, error) {
		if delivery == "" && err != nil {
			return agentSendFailure(c, inputID, err, err)
		}
		return toolreg.WorkResult(text, agents.AgentSendReceipt(c, inputID, delivery, ""), err)
	}
	params := sendParamsWithInputID(c.SessionID, text, inputID)
	if binding != nil {
		params["context_binding_fingerprint"] = binding.Fingerprint
	}
	sendWait := 90 * time.Second
	if contextFull(c) && agentguard.Compactable(c) {
		params["compact_if_full"] = true
		sendWait += compactSendWait
	}
	delivery := ""
	send := func(ctx context.Context) error {
		// The user may complete or reopen the task during session lookup or before an offline send starts.
		cur, ok := s.todoNow(t.ID)
		if !ok {
			return managerstore.ErrTodoNotFound
		}
		if cur.DoneAt != nil || cur.ReopenedAt != nil && (t.ReopenedAt == nil || !cur.ReopenedAt.Equal(*t.ReopenedAt)) {
			return managerstore.ErrTodoCompleted
		}
		var sent agentSendReply
		r := pendingRework(t)
		rework := r != nil && r.Handoff.ID == inputID
		if rework {
			if err := supervision.DeliverWithReceipt(ctx, s.sessionDriver(c.MachineID), DeviceSessionSend, params); err != nil {
				return err
			}
		} else if err := s.call(ctx, c.MachineID, DeviceSessionSend, params, &sent); err != nil {
			return err
		}
		delivery = "delivered"
		if sent.Queued {
			delivery = "waiting"
		}
		sup := ""
		if t.Supervision != nil {
			sup = t.Supervision.Supervisor
		}
		_, err := s.appendFeed(ctx, agentguard.RoutedFeedTarget(t.Origin, sup, agentguard.FeedConversationOf(ctx), observerRef), feedRouted, t.ID, map[string]string{"text": text, "from": routedFromAssistant,
			"machine_id": c.MachineID, "session_id": c.SessionID}) // the run it told (#10465)
		if rework && err != nil {
			s.logf("task %s: record delivered rework in feed: %v", t.ID, err)
			return nil
		}
		return err
	}
	if c.Status == proto.StatusOffline && wait {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		err := send(sctx)
		return receipt("sent to the agent after resuming it", delivery, err)
	}
	if c.Status == proto.StatusOffline {
		go func() {
			sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
			defer cancel()
			if err := send(sctx); err != nil {
				s.logf("task %s: rework: %v", t.ID, err)
			}
		}()
		return receipt("being sent: its agent was closed and is resuming first", "delivering", nil)
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sendWait)
	defer cancel()
	err := send(sctx)
	return receipt("sent to the agent", delivery, err)
}
