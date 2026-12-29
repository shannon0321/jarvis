package assistant

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/usagelimit"
	"github.com/shannon0321/jarvis/server/internal/assistant/workerror"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// ---- acting ----

func stoppedTransientLine(l i18n.Lang, c proto.Session, errText string) string {
	if sessionTurnErrorCode(c) == proto.TurnErrorUpstreamUnavailable || c.TurnErrorCode == proto.TurnErrorUpstreamUnavailable {
		return clip(oneLine(workT(l, "upstream_unavailable_stopped", i18n.Args{"error": errText})), 120)
	}
	return workerror.ModelErrorLine(l, c, errText)
}

// actOn decides what the manager does about e's work state and records it on e (wake_at, a card). It sends nothing:
// the tick does, after checking again.
func (s *Service) actOn(ctx context.Context, v *workView, machine string, c proto.Session, e *managerstore.SessionWork) {
	cfg, sw := s.triageCfg(ctx), s.triageSwitches(ctx)
	w := &e.Work
	if proto.UnrecoverableTurnErrorCode(c.TurnError) != "" || c.TurnErrorKind == proto.TurnErrorUnrecoverable {
		e.WakeAt, w.WakeAt = nil, nil
		return // An invalid conversation needs a replacement, not a retry card or a scheduled Continue.
	}
	now := time.Now()
	k := [2]string{e.MachineID, e.SessionID}
	s.workWould(k, "") // of the stop before this one
	if w.Phase != proto.WorkBlocked || !canSendWorkReply(c) {
		return // nothing to do, or nothing Persona may send it
	}
	switch w.On {
	case proto.WaitExternal, proto.WaitAgent:
		if w.ResetsAt != nil {
			return
		}
		if w.Wait == "" && w.Agent == nil {
			return // a background task or a /loop: it wakes itself
		}
		if !sw.Wake {
			if sw.Enabled {
				s.workWould(k, handWake) // a named wait: only the switch kept it from being woken
			}
			return
		}
		if e.Wakes >= maxWakes(cfg) {
			return
		}
		at := now.Add(wakeAfter(w.Every, e.Wakes)).UTC()
		e.WakeAt, w.WakeAt, w.Attempts, w.Max = &at, &at, e.Wakes, maxWakes(cfg)
		return
	}
	// Missing evidence is not a user decision. Authorization links still run their automatic relay when possible,
	// but synthetic persona_triage cards are retired and no longer emitted to DB/UI.
	if unsupportedUserWait(w) || w.On != proto.WaitUser || !sw.Enabled || v.isMuted(machine, c.SessionID) {
		return
	}
	if w.Link != nil {
		_, _ = s.relayAuth(ctx, machine, c, w)
	}
}

// wakeAfter: the first wake after checkMinutes (2–240, else 10), then each one twice as late, at most an hour (or
// checkMinutes, when that is longer).
func wakeAfter(checkMinutes, wakes int) time.Duration {
	m := checkMinutes
	if m < 2 || m > 240 {
		m = 10
	}
	d := time.Duration(m) * time.Minute * time.Duration(math.Pow(2, float64(wakes)))
	if wakes > 0 && d > time.Hour {
		d = max(time.Hour, time.Duration(m)*time.Minute)
	}
	return d
}

// A synthetic question replies through session.send, independently of native approvals.
func canSendWorkReply(c proto.Session) bool {
	return c.ReadOnlyReason == "" && (c.SourceKind == "" && c.Capabilities == nil || c.Capabilities != nil && c.Capabilities.Send)
}

// workCard is the card asking w's questions about c (shown and pushed like any question, answered with
// manager.action); its answer goes to the agent.
func workCard(machine string, c proto.Session, w proto.WorkState, id string) proto.Interaction {
	ix := proto.Interaction{
		ID: id, MachineID: machine, SessionID: c.SessionID, SessionTitle: agentLabel(c), Cwd: c.Cwd,
		Kind: proto.IxQuestion, ToolName: workCardTool, Summary: w.Line, Questions: w.Questions, CanCancel: true,
		CreatedAt: time.Now().UTC(), ExpiresAt: w.TurnAt.Add(workCardTTL).UTC(),
	}
	if c.Agent != "" && c.Agent != "claude" {
		ix.Agent, ix.AgentLabel = c.Agent, c.AgentLabel
	}
	return markWorkCardDefers(ix)
}

// markWorkCardDefers makes the answers the manager settles without messaging the agent explicit to clients. Built-in
// labels and restored legacy cards predate option actions; marking them here keeps those cards dismissible too.
func markWorkCardDefers(ix proto.Interaction) proto.Interaction {
	ix.Questions = append([]proto.Question(nil), ix.Questions...)
	for i, q := range ix.Questions {
		q.Options = append([]proto.QuestionOption(nil), q.Options...)
		for j, o := range q.Options {
			if o.Action != "" || q.MultiSelect {
				continue
			}
			local := deferredWorkOption(q, o.Label)
			switch canonicalAnswer(o.Label) {
			case answerSkip, answerNotNow, answerStop, answerHold:
				local = true
			}
			if local {
				q.Options[j].Action = proto.QuestionOptionDefer
			}
		}
		ix.Questions[i] = q
	}
	return ix
}

// workResolutionSends reports whether this answer reaches sendToSession. Dismiss, defer and an external wait finish
// in the manager; continue, retry and custom answers need a running agent. resolveAnswer uses this before claiming a
// card, so a stopped agent refuses only the answers that would send it a message.
func workResolutionSends(ix proto.Interaction, r proto.Resolution) bool {
	if r.Cancel || r.Dismiss {
		return false
	}
	items, only := workAnswers(ix, r)
	return len(items) > 0 && !(len(only) == 1 && (only[answerSkip] || only[answerNotNow] || only[answerStop] || only[answerHold] || only[answerWait]))
}

func workAnswers(ix proto.Interaction, r proto.Resolution) ([]agentAnswerItem, map[string]bool) {
	var items []agentAnswerItem
	only := map[string]bool{}
	for _, q := range ix.Questions {
		if a := strings.TrimSpace(r.Answers[q.Question]); a != "" {
			items = append(items, agentAnswerItem{q.Question, a})
			if deferredWorkOption(q, a) {
				only[answerSkip] = true
			} else {
				only[canonicalAnswer(a)] = true
			}
		}
	}
	return items, only
}

// workCardPrefix starts the id of every card the manager opens.
const workCardPrefix = "work_"

// errGone is an answer to a card or question that is not there any more (answered, withdrawn, expired): final, the
// hub does not keep it to try again.
func errGone(id string) error {
	return &rpc.Error{Code: CodeGone, Message: "no card or question " + id + " any more"}
}

// workAnswer is manager.action for one of the cards (false: id is none of them). What the agent is to hear goes to it;
// the answers the manager acts on itself ("Not now", "Wait a bit"…) do not. The work is read back first: an answer the hub kept
// while the manager was away comes right after it is back. When the agent cannot be sent the answer (its machine just
// went away) the card goes up again, under a new id; when its computer no longer has the session, the card goes
// (sessionNotFound). A repeated callback while an answer is being sent is answered OK
// and delivered once: the send can take until its timeout, and the entry still names the card until it comes back.
func (s *Service) workAnswer(ctx context.Context, id string, r proto.Resolution) (bool, error) {
	if !strings.HasPrefix(id, workCardPrefix) {
		return false, nil
	}
	if r.Cancel && !r.IsQuestionCancel() {
		return true, errInvalidQuestionCancel
	}
	if !s.loadWork(ctx) {
		return true, errors.New("the agents' work could not be read yet") // not final: the hub tries again
	}
	s.work.mu.Lock()
	s.work.init()
	if s.work.answering[id] { // this callback's answer is already on its way to the agent
		s.work.mu.Unlock()
		return true, nil
	}
	ix, ok := s.work.cards[id]
	delete(s.work.cards, id)
	if !ok { // read back but not up again yet (its machine was away): its turn's work still has it
		for _, e := range s.work.entries {
			if e.InteractionID == id {
				ix, ok = workCard(e.MachineID, proto.Session{SessionID: e.SessionID}, e.Work, id), true
				break
			}
		}
	}
	if ok { // claimed until the answer is delivered, so a repeated callback cannot send it again
		s.work.answering[id] = true
	}
	s.work.mu.Unlock()
	if !ok {
		return true, errGone(id)
	}
	defer func() {
		s.work.mu.Lock()
		delete(s.work.answering, id)
		s.work.mu.Unlock()
	}()
	key := [2]string{ix.MachineID, ix.SessionID}
	turn := ix.ExpiresAt.Add(-workCardTTL)
	after := time.Since(turn).Seconds()
	// done takes the card off its turn's work as the work is now (the agent may have gone on meanwhile), with change.
	done := func(change func(e *managerstore.SessionWork)) {
		s.work.mu.Lock()
		delete(s.work.cards, ix.ID) // a tick may have put it back while the answer was on its way to the agent
		s.work.mu.Unlock()
		e, ok := s.workEntry(key)
		if ok && e.InteractionID == ix.ID {
			e.InteractionID, e.Work.InteractionID = "", ""
			if change != nil {
				change(&e)
			}
			s.putWork(ctx, e)
			return
		}
		s.publishSoon() // the card goes from the snapshot all the same
	}
	if r.Cancel || r.Dismiss {
		if err := s.deferWorkCard(ctx, ix, ""); err != nil {
			return true, err
		}
		s.workEvent(ix.MachineID, ix.SessionID, "answered", map[string]any{"after": after, "dismissed": true})
		return true, nil
	}
	items, only := workAnswers(ix, r)
	s.workEvent(ix.MachineID, ix.SessionID, "answered", map[string]any{"after": after, "answers": len(items)})
	render := func() string {
		if r.AnsweredBy == proto.AnsweredByAssistant {
			return renderDelegatedAnswer(items, r.Reason, s.replyLang(ctx, s.hello(ctx).Locale))
		}
		return renderAnswer(items, s.replyLang(ctx, s.hello(ctx).Locale))
	}
	if !only[answerGo] {
		s.work.mu.Lock()
		delete(s.work.approved, key) // any other answer ("Don't do it yet", "Not now"…) takes an earlier yes back
		s.work.mu.Unlock()
	}
	var text string
	var sent func(e *managerstore.SessionWork)
	switch {
	case len(items) == 0:
		done(nil)
		return true, nil
	case len(only) == 1 && (only[answerSkip] || only[answerNotNow] || only[answerStop] || only[answerHold]):
		if err := s.deferWorkCard(ctx, ix, workerror.DeferredLine(s.lang(ctx), answerTexts(items))); err != nil {
			return true, err
		}
		return true, nil
	case len(only) == 1 && only[answerWait]:
		l := s.lang(ctx)
		done(func(e *managerstore.SessionWork) {
			at := time.Now().Add(wakeAfter(e.Work.Every, 0)).UTC()
			e.Wakes, e.WakeAt = 0, &at
			e.Work.On, e.Work.WakeAt, e.Work.Attempts, e.Work.Questions = proto.WaitExternal, &at, 0, nil
			e.Work.Line = clip(oneLine(workT(l, "waiting_on", i18n.Args{"wait": e.Work.Wait})), 60)
		})
		return true, nil
	case len(only) == 1 && (only[answerRetry] || only[answerHandled] || only[answerAuthed]):
		retryOnce := workerror.IsRetryOnceAnswer(answerTexts(items))
		text, sent = continueText, func(e *managerstore.SessionWork) {
			if retryOnce {
				if e.Work.ResetsAt == nil {
					e.Work.On = proto.WaitTransient
				}
				e.Work.Questions = nil
				return
			}
			e.Retries = 0
		}
	case only[answerGo]:
		if e, ok := s.workEntry(key); ok {
			s.work.mu.Lock()
			s.work.approved[key] = approval{wait: e.Work.Wait, then: e.Work.Then}
			s.work.mu.Unlock()
		}
		text = render()
	default:
		text = render()
	}
	if err := s.sendWorkText(ctx, ix.MachineID, ix.SessionID, text, len(only) == 1 && (only[answerHandled] || only[answerRetry])); err != nil {
		if sessionNotFound(err) {
			// Its computer has no such session any more (deleted there, or listed under another id since): put up again,
			// the card could never be answered. It goes, and the answer with it (#6709).
			s.logf("work %s/%s: the answer did not go, the session is no longer on its computer: the card goes: %v", ix.MachineID, short(ix.SessionID), err)
			s.workEvent(ix.MachineID, ix.SessionID, "answer_failed", map[string]any{"error": clip(err.Error(), 200), "gone": true})
			s.work.mu.Lock()
			delete(s.work.approved, key)
			s.work.mu.Unlock()
			done(nil)
			return true, nil
		}
		s.logf("work %s/%s: the answer did not go, the card is up again: %v", ix.MachineID, short(ix.SessionID), err)
		s.workEvent(ix.MachineID, ix.SessionID, "answer_failed", map[string]any{"error": clip(err.Error(), 200)})
		s.work.mu.Lock()
		delete(s.work.approved, key) // the card is asked again: the yes goes with the answer that did not
		s.work.mu.Unlock()
		if e, ok := s.workEntry(key); ok && e.InteractionID == id {
			ix.ID, ix.CreatedAt = workCardPrefix+randomHex(6), time.Now().UTC()
			s.work.mu.Lock()
			delete(s.work.cards, id) // a tick may have put the old card back while the send was failing
			s.work.cards[ix.ID] = ix
			s.work.mu.Unlock()
			e.InteractionID, e.Work.InteractionID = ix.ID, ix.ID
			s.putWork(ctx, e)
		} else {
			s.publishSoon()
		}
		return true, nil
	}
	done(sent)
	return true, nil
}

type agentAnswerItem struct{ question, answer string }

func answerTexts(items []agentAnswerItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.answer
	}
	return out
}

// codeSessionNotFound is what a node, or the runtime it asks, answers for a session it does not have.
const codeSessionNotFound = "not_found"

// sessionNotFound: err says the session is not on its computer (not that the computer or its engine is away).
func sessionNotFound(err error) bool {
	var re *rpc.Error
	return errors.As(err, &re) && re.Code == codeSessionNotFound
}

// sendToSession sends text to sid as the manager (the next working is its doing, not the user's).
func (s *Service) sendToSession(ctx context.Context, machine, sid, text string) error {
	return s.sendWorkText(ctx, machine, sid, text, false)
}

// sendWorkText marks the origin and applies a model switch only for an answered recovery card.
func (s *Service) sendWorkText(ctx context.Context, machine, sid, text string, modelRecovery bool) error {
	s.work.mu.Lock()
	s.work.init()
	s.work.sent[[2]string{machine, sid}] = time.Now()
	s.work.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	params := map[string]any{"session_id": sid, "text": text}
	if modelRecovery {
		params["apply_switch"] = true
	}
	return s.call(ctx, machine, DeviceSessionSend, params, nil)
}

func (s *Service) protectedModelConversation(ctx context.Context, machine, sid string) bool {
	cfg := s.settings(ctx)
	return cfg.Main != "" && cfg.Main == sid && cfg.mainRouteMachine() == machine
}

// protectedQuotaWait admits only mechanical quota waits to assistant work tracking. Other assistant failures never
// enter the worker's semantic triage or automatic actions. A runtime's own continuation must remain undisturbed.
func (s *Service) protectedQuotaWait(ctx context.Context, machine string, c proto.Session) bool {
	if !c.Assistant || c.TurnErrorKind != proto.TurnErrorUsageLimit || !s.protectedModelConversation(ctx, machine, c.SessionID) {
		return false
	}
	_, reset := usagelimit.Reset(c)
	return reset || c.TurnErrorResumes
}
